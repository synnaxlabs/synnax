// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"maps"
	"os"
	"path"
	"slices"
	"sort"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// deleteLog deletes keys as Delete does on the pointer log layout. It logs a delete
// intent for each key in one entry, and returns once the entry is durable. Run then
// removes their files. A key that already has a live intent gets no new intent, and Run
// tries its removal again. It returns ErrDBClosed when the stop of Run closed the log
// first. The caller holds db.mu.
func (db *DB) deleteLog(keys []ChannelKey) error {
	asked := lo.Uniq(keys)
	keys = lo.Filter(asked, func(key ChannelKey, _ int) bool {
		_, ok := db.mu.channels[key]
		return ok || db.mu.skippedDirs.Contains(key) || db.mu.torn.Contains(key) ||
			db.hiddenClock(key)
	})
	if len(keys) == 0 {
		retried := lo.Filter(asked, func(key ChannelKey, _ int) bool {
			return db.mu.deleting.Contains(key)
		})
		for _, key := range retried {
			delete(db.mu.removeFailed, key)
		}
		if len(retried) > 0 {
			db.engine.askDelete()
		}
		return nil
	}
	var entry log.Entry
	for _, key := range keys {
		entry.Add(&log.Intent{Key: key})
	}
	if _, err := db.engine.log.Append(&entry).Wait(); err != nil {
		if errors.Is(err, log.ErrClosed) {
			err = errors.Join(err, ErrDBClosed)
		}
		return err
	}
	for _, key := range keys {
		delete(db.mu.channels, key)
		db.mu.skippedDirs.Remove(key)
		db.mu.torn.Remove(key)
		db.mu.deleting.Add(key)
	}
	// The delete asks again for the removal of each key of asked that a failed removal
	// left, as well as of keys.
	for _, key := range asked {
		if db.mu.deleting.Contains(key) {
			delete(db.mu.removeFailed, key)
		}
	}
	db.deletes.Add(1)
	db.engine.askDelete()
	return nil
}

// removeDeleted removes the files of each key with a live delete intent that no open
// writer claims. The close of a writer asks for it again. A clock goes only once no
// other key stores a segment on it and no channel names it as its index, so it keeps
// its intent until then. It first marks torn each key whose directory a removal on the
// executor left. removeDeleted returns when ctx ends.
func (db *DB) removeDeleted(ctx context.Context) {
	db.mu.Lock()
	db.mu.torn.Add(db.engine.takeFailed()...)
	idle := len(db.mu.deleting) == 0
	db.mu.Unlock()
	if idle {
		return
	}
	// A key with a live intent gains no writer claim, as OpenWriter refuses it. A
	// delete may still claim it, and the state then refuses its Tombstone of the key.
	snapshot, claimed, err := db.engine.state.Claimed()
	if err != nil {
		db.errorHandler(errors.Mark(
			errors.Wrap(err, "failed to remove the files of the deleted channels"),
			ErrRemoveFailed,
		))
		return
	}
	pending := set.New(snapshot.Intents...)
	users := clockUsers(snapshot)
	kills := lo.GroupBy(
		snapshot.Kills,
		func(k state.Kill) ChannelKey { return k.Key },
	)
	for progress := true; progress; {
		progress = false
		for _, key := range slices.Sorted(maps.Keys(pending)) {
			if ctx.Err() != nil {
				return
			}
			if len(users[key]) > 0 || claimed.Contains(key) || db.namedAsIndex(key) {
				continue
			}
			used, err := db.usedInParts(key, kills)
			if err != nil {
				pending.Remove(key)
				db.failRemoval(key, err)
				continue
			}
			if used {
				continue
			}
			pending.Remove(key)
			if !db.removeKey(ctx, key) {
				continue
			}
			for _, u := range users {
				u.Remove(key)
			}
			progress = true
		}
	}
	db.mu.Lock()
	db.mu.held = pending
	db.signalRemoved()
	db.mu.Unlock()
}

// removeKey removes the files of the deleted key, and reports whether its Drop is
// durable. A failure goes to the error handler, and a stop of Run to the Debug log. A
// key whose removal fails before its Drop keeps its intent, so a Delete of the key, a
// later pass, or the next Open finishes it. A key whose directory a failed or stopped
// removal leaves after the Drop is torn, so a Delete of the key or the next Open
// removes the directory.
func (db *DB) removeKey(ctx context.Context, key ChannelKey) (dropped bool) {
	sequence, err := db.dropKey(key)
	if dropped = err == nil; dropped {
		err = db.removeDropped(ctx, key, sequence)
	}
	stopped := err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err())
	db.mu.Lock()
	if dropped {
		db.mu.deleting.Remove(key)
		if err != nil && !errors.Is(err, errUnsynced) {
			db.mu.torn.Add(key)
		}
	}
	if err == nil {
		delete(db.mu.removeFailed, key)
	} else if !stopped {
		err = removeFailedError(key, err)
		db.mu.removeFailed[key] = err
	}
	db.signalRemoved()
	db.mu.Unlock()
	switch {
	case err == nil:
	case stopped:
		db.L.Debug(
			"removal of a deleted channel stopped with Run; the next Open removes its "+
				"directory",
			zap.Uint32("key", key),
		)
	default:
		db.errorHandler(err)
	}
	return dropped
}

// failRemoval keeps the failed removal err of key for WaitRemoved, and sends it to the
// error handler.
func (db *DB) failRemoval(key ChannelKey, err error) {
	err = removeFailedError(key, err)
	db.mu.Lock()
	db.mu.removeFailed[key] = err
	db.signalRemoved()
	db.mu.Unlock()
	db.errorHandler(err)
}

// signalRemoved wakes each WaitRemoved. The caller holds db.mu.
func (db *DB) signalRemoved() {
	close(db.mu.removed)
	db.mu.removed = make(chan struct{})
}

// WaitRemoved returns nil once the removal by Run ended for each key of keys. It
// returns at once for a key with no pending removal, and a key whose directory a
// removal left after its Drop counts as done. A read that still uses the files of a key
// keeps its directory until the read ends, and a failure of that later removal goes
// only to the error handler. It returns the failed removal of a key of keys, marked
// with ErrRemoveFailed, until a later delete of the key asks for its removal again.
// While a key of keys waits for other keys to go, such as an index for its deleted data
// channels, it also returns the failed removal of another key, as Run tries that key
// again only at its next delete or at the next Open. Otherwise a failed removal of
// another key does not end the wait. It returns an error when Run returns before the
// removals end, and ctx.Err() when ctx ends. On the old layout it returns nil.
func (db *DB) WaitRemoved(ctx context.Context, keys []ChannelKey) error {
	if db.engine == nil {
		return nil
	}
	for {
		db.mu.RLock()
		done, err := db.removalsDone(keys)
		changed := db.mu.removed
		db.mu.RUnlock()
		if done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// removalsDone reports whether the removals of keys ended, and returns the failed
// removal of a key, the failed removal of another key while a key of keys waits for
// other keys, or an error when Run returned first. The caller holds db.mu.
func (db *DB) removalsDone(keys []ChannelKey) (bool, error) {
	var pending []ChannelKey
	for _, key := range keys {
		if err, failed := db.mu.removeFailed[key]; failed {
			return true, err
		}
		if db.mu.deleting.Contains(key) {
			pending = append(pending, key)
		}
	}
	if len(pending) == 0 {
		return true, nil
	}
	if slices.ContainsFunc(pending, db.mu.held.Contains) {
		for _, key := range slices.Sorted(maps.Keys(db.mu.removeFailed)) {
			return true, db.mu.removeFailed[key]
		}
	}
	if db.mu.runEnded {
		return true, errors.Newf(
			"run returned before the removal of the files of channels %v",
			pending,
		)
	}
	return false, nil
}

// usedInParts reports whether a part holds a live record of another key on the deleted
// key. It reads no part when the channel file of key names a data channel: an index
// keeps its files while a part holds a record on it, so no record names a later data
// channel of the same key.
func (db *DB) usedInParts(
	key ChannelKey,
	kills map[ChannelKey][]state.Kill,
) (bool, error) {
	ch, ok, err := db.readChannel(key)
	if err != nil {
		return false, err
	}
	if ok && !ch.IsIndex {
		return false, nil
	}
	return db.engine.usedInParts(key, kills)
}

// usedInParts reports whether a part holds a live record of another key on clock. kills
// are those of each key in a state that holds the intent of clock, after which clock
// gains no user.
func (e *engine) usedInParts(
	clock ChannelKey,
	kills map[ChannelKey][]state.Kill,
) (bool, error) {
	count := e.register()
	defer e.unregister(count)
	// Load waits out a request of the state that drops parts.
	e.state.Load(nil, nil)
	return e.ckpt.Cache().Used(
		clock,
		e.state.Parts(),
		func(key ChannelKey) ([]state.Kill, bool) {
			return kills[key], e.state.Channel(key) != nil
		},
	)
}

// clockUsers returns, for each clock in s, the other keys that store a segment on it.
func clockUsers(s *state.Snapshot) map[ChannelKey]set.Set[ChannelKey] {
	users := make(map[ChannelKey]set.Set[ChannelKey])
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			if seg.Clock == ch.Key {
				continue
			}
			if users[seg.Clock] == nil {
				users[seg.Clock] = set.New[ChannelKey]()
			}
			users[seg.Clock].Add(ch.Key)
		}
	}
	return users
}

// namedAsIndex reports whether a channel other than index names it as its index.
func (db *DB) namedAsIndex(index ChannelKey) bool {
	db.mu.RLock()
	defer db.mu.RUnlock()
	for key, ch := range db.mu.channels {
		if key != index && ch.Index == index {
			return true
		}
	}
	return false
}

// dropKey removes the channel file of the deleted key, so that a crash after the Drop
// leaves no channel to load, then logs the Drop, which takes the key's segments out of
// the state and clears its intent. It returns the sequence of the Drop.
func (db *DB) dropKey(key ChannelKey) (uint64, error) {
	dir := keyToDirName(key)
	exists, err := db.fs.Exists(dir)
	if err != nil {
		return 0, err
	}
	if exists {
		if err = db.fs.Remove(path.Join(dir, channelFile)); err != nil {
			return 0, err
		}
		if err = db.fs.SyncDir(dir); err != nil {
			return 0, err
		}
	}
	var entry log.Entry
	entry.Add(&log.Drop{Key: key})
	return db.engine.log.Append(&entry).Wait()
}

// removeLogDir removes the channel directory name from fs, with the files in it, and
// reports whether it kept the directory. It keeps the files of an undone pointer log
// layout, as a delete on the old layout does, and the segment files that a repair set
// aside, and then syncs the directory so that the removals of the other files last. A
// failed sync is marked with errUnsynced. A missing directory counts as removed.
func removeLogDir(fs xfs.FS, name string) (kept bool, err error) {
	entries, err := fs.List(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	keep := func(e xfs.FileInfo) bool {
		return undoneFile(e.Name()) || unrecoveredFile(e.Name())
	}
	if !slices.ContainsFunc(entries, keep) {
		return false, fs.Remove(name)
	}
	for _, e := range entries {
		if keep(e) {
			continue
		}
		if err = fs.Remove(path.Join(name, e.Name())); err != nil {
			return true, err
		}
	}
	if err = fs.SyncDir(name); err != nil {
		return true, errors.Mark(err, errUnsynced)
	}
	return true, nil
}

// removeDropped hands the directory of the dropped key to the engine once the log
// covers the Drop of sequence. The engine removes the directory when no read may use a
// segment file in it.
func (db *DB) removeDropped(
	ctx context.Context,
	key ChannelKey,
	sequence uint64,
) error {
	// Once Settle returns, the state has pushed the Deads of the Drop into cover.
	if err := db.engine.state.Settle(); err != nil {
		return err
	}
	if err := db.engine.waitCovered(ctx, sequence); err != nil {
		return err
	}
	return db.engine.dropDir(key)
}

// restartError returns the error that refuses the stored writes of db while its
// recovery entry is pending, which is ErrDBClosed after Close. It returns nil when none
// is.
func (db *DB) restartError() error {
	err := db.engine.restartError()
	if err != nil && db.closed.Load() {
		return ErrDBClosed
	}
	return err
}

// deleteTimeRangeLog deletes as DeleteTimeRange does on the pointer log layout. It
// claims tr in every key at once, builds the cuts of each key with data in tr, and logs
// their Tombstones in one entry, the data keys first, so the delete is all or nothing.
// It holds db.mu only while it reads the channels. It returns the history change of
// each key that it removed data from. It refuses a range that starts after it ends. It
// waits for the orphan pass of Run, or returns the error of ctx.
func (db *DB) deleteTimeRangeLog(
	ctx context.Context,
	keys []ChannelKey,
	tr telem.TimeRange,
) ([]HistoryChange, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !tr.Valid() {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"delete start %d cannot be after delete end %d",
			tr.Start,
			tr.End,
		)
	}
	if err := db.restartError(); err != nil {
		return nil, err
	}
	select {
	case <-db.engine.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	chs, drops, end, err := db.readRangeDelete(keys)
	if err != nil {
		return nil, err
	}
	defer end()
	if tr.Start == tr.End {
		return nil, nil
	}
	deleted, err := db.engine.deleteRange(chs, drops, tr)
	if err != nil {
		return nil, err
	}
	changes := make([]HistoryChange, len(deleted))
	for i, key := range deleted {
		changes[i] = HistoryChange{Key: key, TimeRange: tr}
	}
	return changes, nil
}

// readRangeDelete returns the channels of keys, the data channels first, and the count
// of Drops that the state applied, both under db.mu. It records the indexes among them
// until end runs, so that CreateChannel waits to add a channel on one of them. It
// returns ErrDBClosed after Close.
func (db *DB) readRangeDelete(
	keys []ChannelKey,
) (chs []Channel, drops uint64, end func(), err error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed.Load() {
		return nil, 0, nil, ErrDBClosed
	}
	var (
		data, indexes []Channel
		indexKeys     = set.New[ChannelKey]()
	)
	for _, k := range lo.Uniq(keys) {
		ch, ok := db.mu.channels[k]
		if !ok || ch.Virtual {
			return nil, 0, nil, db.noChannelError(k)
		}
		if ch.IsIndex {
			indexes = append(indexes, ch.Channel)
			indexKeys.Add(k)
		} else {
			data = append(data, ch.Channel)
		}
	}
	return append(data, indexes...),
		db.engine.state.Drops(),
		db.recordIndexDelete(indexKeys),
		nil
}

// deleteRange logs a durable Tombstone of tr for each of chs with data in tr, in one
// entry in the order of chs, and returns their keys. drops is the count of Drops when
// the caller read chs. A claim of the state keeps commits out of tr from the cuts to
// the end of the delete. It returns an error that wraps channel.ErrNotFound when a Drop
// after drops took one of chs, and ErrDBClosed once the engine starts to close.
func (e *engine) deleteRange(
	chs []Channel,
	drops uint64,
	tr telem.TimeRange,
) ([]ChannelKey, error) {
	if !e.appends.enter() {
		return nil, ErrDBClosed
	}
	defer e.appends.exit()
	keys := make([]uint32, len(chs))
	byKey := make(map[ChannelKey]Channel, len(chs))
	var buf []byte
	for i, ch := range chs {
		keys[i], byKey[ch.Key] = ch.Key, ch
		if buf == nil && ch.DataType.IsVariable() {
			buf = make([]byte, segment.BlockSize)
		}
	}
	// The registered count keeps each segment that BeginDelete returns until the delete
	// ends, so the cuts read no file that an unlink took.
	count := e.register()
	defer e.unregister(count)
	d, err := e.state.BeginDelete(keys, drops, tr.Start, tr.End)
	if err != nil {
		return nil, err
	}
	// A channel Delete of a key that d claims waits for d to end.
	defer e.askDelete()
	rd := e.segmentReader()
	defer e.giveSegmentReader(rd)
	ts := make([]*log.Tombstone, 0, len(d.Ends))
	deleted := make([]ChannelKey, 0, len(d.Ends))
	for _, ends := range d.Ends {
		t, err := e.tombstone(rd, buf, byKey[ends.Key], ends, tr)
		if err != nil {
			return nil, errors.Join(err, d.Release())
		}
		if t != nil {
			ts, deleted = append(ts, t), append(deleted, ends.Key)
		}
	}
	if err = d.Log(ts); err != nil {
		if ce, ok := errors.AsType[state.ClockError](err); ok {
			return nil, indexInUse(ce.Clock, ce.Key, tr)
		}
		if fe, ok := errors.AsType[state.FallError](err); ok {
			return nil, uncheckedFall(fe.Key, tr)
		}
		return nil, err
	}
	return deleted, nil
}

// tombstone returns the Tombstone of tr for ch, with the cuts of the pointers at ends,
// which it reads through rd, or nil when tr falls between two samples of one pointer
// and holds no sample. buf is scratch space of a block for a variable-density ch.
func (e *engine) tombstone(
	rd *segment.Reader,
	buf []byte,
	ch Channel,
	ends state.Ends,
	tr telem.TimeRange,
) (*log.Tombstone, error) {
	var (
		t   = &log.Tombstone{Key: ch.Key, Start: int64(tr.Start), End: int64(tr.End)}
		err error
	)
	if ends.Left != nil {
		t.Left, err = e.cutPointer(rd, buf, ch, ends.Left, tr.Start, true)
		if err != nil {
			return nil, channel.Wrap(ch.Key, err)
		}
	}
	if ends.Right != nil {
		t.Right, err = e.cutPointer(rd, buf, ch, ends.Right, tr.End, false)
		if err != nil {
			return nil, channel.Wrap(ch.Key, err)
		}
	}
	if t.Left != nil && t.Right != nil && t.Left.Segment == t.Right.Segment &&
		t.Left.Alignment == t.Right.Alignment {
		return nil, nil
	}
	return t, nil
}

// cutPointer returns the cut of the pointer of edge, a pointer of ch, at the first
// sample whose stamp is at or after at: a left cut, which keeps the samples before it,
// or a right cut, which keeps it and the samples after it. The stamp of a left cut is
// at least the first stamp of the pointer, which an unchecked stamp of a converted
// clock can fall below. It reads through rd.
func (e *engine) cutPointer(
	rd *segment.Reader,
	buf []byte,
	ch Channel,
	edge *state.Edge,
	at telem.TimeStamp,
	left bool,
) (*log.Cut, error) {
	p := edge.Pointer
	c := e.openStamps(rd, edge.Segment.Clock, edge)
	k, stamp, err := c.search(at, left)
	if err = errors.Join(err, c.close()); err != nil {
		return nil, err
	}
	if left {
		stamp = max(stamp, p.First)
	}
	var offset uint32
	if ch.DataType.IsVariable() {
		if offset, err = e.variableOffset(rd, buf, ch.Key, edge, k); err != nil {
			return nil, err
		}
	} else {
		offset = p.Offset + uint32(ch.DataType.Density().Size(int64(k)))
	}
	return &log.Cut{
		Segment:   edge.Segment.ID,
		Offset:    offset,
		Alignment: uint64(p.Alignment.AddSamples(uint32(k))),
		Stamp:     int64(stamp),
	}, nil
}

// stampSpan is the run of stamps of a stampReader that one pointer of the clock holds:
// those of samples lo to below hi of the reader. The pointer starts at stream offset
// off of seg, and its first sample has index start in the domain.
type stampSpan struct {
	seg    state.Segment
	lo, hi int
	off    int64
	start  uint32
}

// stampReader reads the stamps of samples of a clock for a search by time, through rd.
type stampReader struct {
	e     *engine
	rd    *segment.Reader
	clock ChannelKey
	// from is the index in the domain of the first sample.
	from    uint32
	samples int
	spans   []stampSpan
	// h is the handle of segment hSeg, whose committed part is com, or nil.
	h    *segment.Handle
	hSeg uint64
	com  segment.Committed
	// own is the reader that r takes to decode a version 2 segment when rd is nil.
	own *segment.Reader
}

// openStamps returns the reader of the stamps of the samples of the pointer of edge,
// which the pointers in edge.Stamps of clock hold, through rd. The caller closes it.
func (e *engine) openStamps(
	rd *segment.Reader,
	clock ChannelKey,
	edge *state.Edge,
) *stampReader {
	p := edge.Pointer
	r := &stampReader{
		e:       e,
		rd:      rd,
		clock:   clock,
		from:    p.Alignment.SampleIndex(),
		samples: int(p.Samples),
		spans:   make([]stampSpan, 0, len(edge.Stamps)),
	}
	for _, q := range edge.Stamps {
		start := q.Pointer.Alignment.SampleIndex()
		lo := max(r.from, start)
		hi := min(r.from+p.Samples, start+q.Pointer.Samples)
		r.spans = append(r.spans, stampSpan{
			seg:   q.Segment,
			lo:    int(lo - r.from),
			hi:    int(hi - r.from),
			off:   int64(q.Pointer.Offset),
			start: start,
		})
	}
	return r
}

// search returns k, the index of the first stamp at or after at, by a binary search
// that reads one stamp at each step. It also returns the stamp at k-1 when left is
// true, and the stamp at k otherwise, or zero when that index holds no stamp.
func (r *stampReader) search(
	at telem.TimeStamp,
	left bool,
) (int, telem.TimeStamp, error) {
	var err error
	n := r.samples
	k := sort.Search(n, func(i int) bool {
		if err != nil {
			return true
		}
		var stamp telem.TimeStamp
		stamp, err = r.at(i)
		return err != nil || stamp >= at
	})
	if err != nil {
		return 0, 0, err
	}
	i := k
	if left {
		i = k - 1
	}
	if i < 0 || i >= n {
		return k, 0, nil
	}
	stamp, err := r.at(i)
	if err != nil {
		return 0, 0, err
	}
	return k, stamp, nil
}

// at returns the stamp of sample i.
func (r *stampReader) at(i int) (telem.TimeStamp, error) {
	s, _ := slices.BinarySearchFunc(r.spans, i, func(sp stampSpan, i int) int {
		if i >= sp.hi {
			return -1
		}
		if i < sp.lo {
			return 1
		}
		return 0
	})
	sp := r.spans[s]
	if r.h == nil || r.hSeg != sp.seg.ID {
		if err := r.closeHandle(); err != nil {
			return 0, err
		}
		com, err := r.e.readCommitted(r.clock, sp.seg)
		if err != nil {
			return 0, err
		}
		r.h = r.e.budget.Open(
			r.e.dataFS(sp.seg.File),
			dataFileName(r.clock, sp.seg.ID, sp.seg.File),
		)
		r.hSeg, r.com = sp.seg.ID, com
	}
	rd := r.rd
	if rd == nil && sp.seg.Version == segment.ProgressionVersion {
		if r.own == nil {
			r.own = r.e.decoder()
		}
		rd = r.own
	}
	stamp, err := r.com.Stamp(rd, r.h, sp.off, int(r.from+uint32(i)-sp.start))
	return telem.TimeStamp(stamp), err
}

// close closes the handle of the segment that r reads, and gives back the reader that r
// took to decode a version 2 segment.
func (r *stampReader) close() error {
	r.e.giveSegmentReader(r.own)
	r.own = nil
	return r.closeHandle()
}

func (r *stampReader) closeHandle() error {
	if r.h == nil {
		return nil
	}
	h := r.h
	r.h = nil
	return h.Close()
}

// variableOffset returns the stream offset of sample k of the pointer of edge, whose
// samples each hold a uint32 length and then that many bytes, through rd, with buf as
// scratch space. It reads the trailers of a few blocks, and in a version 0 segment,
// which has none, the pointer from its start to the sample.
func (e *engine) variableOffset(
	rd *segment.Reader,
	buf []byte,
	key ChannelKey,
	edge *state.Edge,
	k int,
) (uint32, error) {
	p := edge.Pointer
	com, err := e.readCommitted(key, edge.Segment)
	if err != nil {
		return 0, err
	}
	h := e.budget.Open(
		e.dataFS(edge.Segment.File),
		dataFileName(key, edge.Segment.ID, edge.Segment.File),
	)
	at, err := com.SeekFrom(rd, h, buf, int64(p.Offset), uint32(k))
	if err = errors.Join(err, h.Close()); err != nil {
		return 0, err
	}
	return uint32(at), nil
}
