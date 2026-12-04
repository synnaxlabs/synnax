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
	"cmp"
	"context"
	"encoding/binary"
	"maps"
	"os"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// deleteLog deletes keys as Delete does on the pointer log layout. It logs a delete
// intent for each key in one entry, and returns once the entry is durable. Run then
// removes their files. The caller holds db.mu.
func (db *DB) deleteLog(keys []ChannelKey) error {
	keys = lo.Filter(lo.Uniq(keys), func(key ChannelKey, _ int) bool {
		_, ok := db.mu.channels[key]
		return ok || db.mu.skippedDirs.Contains(key) || db.mu.torn.Contains(key)
	})
	if len(keys) == 0 {
		return nil
	}
	var entry log.Entry
	for _, key := range keys {
		entry.Add(&log.Intent{Key: key})
	}
	if _, err := db.engine.log.Append(&entry).Wait(); err != nil {
		return err
	}
	for _, key := range keys {
		delete(db.mu.channels, key)
		db.mu.skippedDirs.Remove(key)
		db.mu.torn.Remove(key)
		db.mu.deleting.Add(key)
	}
	db.engine.askDelete()
	return nil
}

// removeDeleted removes the files of each key with a live delete intent. A clock goes
// only once no other key stores a segment on it and no channel names it as its index,
// so it keeps its intent until then. A failed removal goes to the error handler, and
// the next Open finishes it. removeDeleted returns when ctx ends, and the next Run goes
// on.
func (db *DB) removeDeleted(ctx context.Context) {
	snapshot, err := db.engine.state.Snapshot()
	if err != nil {
		db.errorHandler(errors.Mark(
			errors.Wrap(err, "failed to remove the files of the deleted channels"),
			ErrRemoveFailed,
		))
		return
	}
	pending := set.New(snapshot.Intents...)
	users := clockUsers(snapshot)
	for progress := true; progress; {
		progress = false
		for _, key := range slices.Sorted(maps.Keys(pending)) {
			if ctx.Err() != nil {
				return
			}
			if len(users[key]) > 0 || db.namedAsIndex(key) {
				continue
			}
			pending.Remove(key)
			if err = db.removeLogKey(ctx, key); err != nil {
				if ctx.Err() == nil {
					db.errorHandler(channel.Wrap(key, errors.Mark(
						errors.Wrap(
							err,
							"failed to remove the files of a deleted channel",
						),
						ErrRemoveFailed,
					)))
				}
				continue
			}
			for _, u := range users {
				u.Remove(key)
			}
			db.mu.Lock()
			db.mu.deleting.Remove(key)
			db.mu.Unlock()
			progress = true
		}
	}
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

// removeLogKey removes the files of the deleted key: its channel file first, so that a
// crash after the Drop leaves no channel to load, then the Drop, which takes its
// segments out of the state and clears its intent. The engine unlinks each segment
// file once the log covers the Drop and no read may use it, and removeLogKey then
// removes the rest of the files of key with removeLogDir.
func (db *DB) removeLogKey(ctx context.Context, key ChannelKey) error {
	dir := keyToDirName(key)
	exists, err := db.fs.Exists(dir)
	if err != nil {
		return err
	}
	if exists {
		if err = db.fs.Remove(path.Join(dir, channelFile)); err != nil {
			return err
		}
		if err = db.fs.SyncDir(dir); err != nil {
			return err
		}
	}
	var entry log.Entry
	entry.Add(&log.Drop{Key: key})
	sequence, err := db.engine.log.Append(&entry).Wait()
	if err != nil {
		return err
	}
	// Once Settle returns, the state has pushed the Deads of the Drop into cover.
	if err = db.engine.state.Settle(); err != nil {
		return err
	}
	if err = db.engine.waitCovered(ctx, sequence); err != nil {
		return err
	}
	return db.removeLogDir(ctx, key)
}

// removeLogDir removes the files of a dropped key but its segment files, which the
// engine unlinks, and then the directory once no segment file is left in it. It waits
// for the unlinks of the key in flight, or returns the error of ctx. A segment that a
// read may still use keeps its file, and the next Open loads the directory that it or
// ctx leaves as torn.
func (db *DB) removeLogDir(ctx context.Context, key ChannelKey) error {
	if err := db.engine.waitUnlinks(ctx, func() bool {
		return db.engine.cover.unlinking[key] > 0
	}); err != nil {
		return err
	}
	dir := keyToDirName(key)
	infos, err := db.fs.List(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	kept := false
	for _, info := range infos {
		if strings.HasSuffix(info.Name(), ".seg") {
			kept = true
			continue
		}
		if err = db.fs.Remove(path.Join(dir, info.Name())); err != nil {
			return err
		}
	}
	if kept {
		return db.fs.SyncDir(dir)
	}
	if err = db.fs.Remove(dir); err != nil {
		return err
	}
	return db.fs.SyncDir("")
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
	select {
	case <-db.engine.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	chs, end, err := db.readRangeDelete(keys)
	if err != nil {
		return nil, err
	}
	defer end()
	if tr.Start == tr.End {
		return nil, nil
	}
	deleted, err := db.engine.deleteRange(chs, tr)
	if err != nil {
		return nil, err
	}
	changes := make([]HistoryChange, len(deleted))
	for i, key := range deleted {
		changes[i] = HistoryChange{Key: key, TimeRange: tr}
	}
	return changes, nil
}

// readRangeDelete returns the channels of keys, the data channels first, under db.mu.
// It records the indexes among them until end runs, so that CreateChannel waits to add
// a channel on one of them. It returns ErrDBClosed after Close.
func (db *DB) readRangeDelete(
	keys []ChannelKey,
) (chs []Channel, end func(), err error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed.Load() {
		return nil, nil, ErrDBClosed
	}
	var (
		data, indexes []Channel
		indexKeys     = set.New[ChannelKey]()
	)
	for _, k := range lo.Uniq(keys) {
		ch, ok := db.mu.channels[k]
		if !ok || ch.Virtual {
			return nil, nil, channel.Wrap(k, channel.ErrNotFound)
		}
		if ch.IsIndex {
			indexes = append(indexes, ch)
			indexKeys.Add(k)
		} else {
			data = append(data, ch)
		}
	}
	return append(data, indexes...), db.recordIndexDelete(indexKeys), nil
}

// deleteRange logs a durable Tombstone of tr for each of chs with data in tr, in one
// entry in the order of chs, and returns their keys. A claim of the state keeps commits
// out of tr from the cuts to the end of the delete.
func (e *engine) deleteRange(chs []Channel, tr telem.TimeRange) ([]ChannelKey, error) {
	keys := make([]uint32, len(chs))
	byKey := make(map[ChannelKey]Channel, len(chs))
	for i, ch := range chs {
		keys[i], byKey[ch.Key] = ch.Key, ch
	}
	d, err := e.state.BeginDelete(keys, tr.Start, tr.End)
	if err != nil {
		return nil, err
	}
	ts := make([]*log.Tombstone, len(d.Keys))
	deleted := make([]ChannelKey, len(d.Keys))
	for i, ends := range d.Keys {
		if ts[i], err = e.tombstone(byKey[ends.Key], ends, tr); err != nil {
			return nil, errors.Join(err, d.Release())
		}
		deleted[i] = ends.Key
	}
	if err = d.Log(ts); err != nil {
		if ce, ok := errors.AsType[state.ClockError](err); ok {
			return nil, indexInUse(ce.Clock, ce.Key, tr)
		}
		return nil, err
	}
	return deleted, nil
}

// tombstone returns the Tombstone of tr for ch, with the cuts of the pointers at ends.
func (e *engine) tombstone(
	ch Channel,
	ends state.Ends,
	tr telem.TimeRange,
) (*log.Tombstone, error) {
	var (
		t   = &log.Tombstone{Key: ch.Key, Start: int64(tr.Start), End: int64(tr.End)}
		err error
	)
	if ends.Left != nil {
		t.Left, err = e.cutPointer(ch.Key, ch.DataType, ch.Clock(), ends.Left, tr.Start,
			true)
		if err != nil {
			return nil, channel.Wrap(ch.Key, err)
		}
	}
	if ends.Right != nil {
		t.Right, err = e.cutPointer(ch.Key, ch.DataType, ch.Clock(), ends.Right, tr.End,
			false)
		if err != nil {
			return nil, channel.Wrap(ch.Key, err)
		}
	}
	return t, nil
}

// cutPointer returns the cut of the pointer of edge at the first sample whose stamp is
// at or after at: a left cut, which keeps the samples before it, or a right cut, which
// keeps it and the samples after it. It reads the stamps of the pointer from clock.
func (e *engine) cutPointer(
	key ChannelKey,
	dt telem.DataType,
	clock ChannelKey,
	edge *state.Edge,
	at telem.TimeStamp,
	left bool,
) (*log.Cut, error) {
	p := edge.Pointer
	c, err := e.openStamps(clock, p.Alignment, p.Samples)
	if err != nil {
		return nil, err
	}
	k, stamp, err := c.search(at, left)
	if err = errors.Join(err, c.close()); err != nil {
		return nil, err
	}
	var offset uint32
	if dt.IsVariable() {
		if offset, err = e.variableOffset(key, edge, k); err != nil {
			return nil, err
		}
	} else {
		offset = p.Offset + uint32(dt.Density().Size(int64(k)))
	}
	return &log.Cut{
		Segment:   edge.Segment.ID,
		Offset:    offset,
		Alignment: uint64(p.Alignment.AddSamples(uint32(k))),
		Stamp:     int64(stamp),
	}, nil
}

// stampSpan is the run of stamps of a stampReader that one pointer of the clock holds:
// those of samples lo to below hi, the first at stream offset off of seg.
type stampSpan struct {
	seg    state.Segment
	lo, hi int
	off    int64
}

// stampReader reads the stamps of samples of a clock for a search by time. It reads one
// block of the clock at a time and keeps the last one, so a search reads a few blocks,
// not every stamp.
type stampReader struct {
	e       *engine
	clock   ChannelKey
	samples int
	spans   []stampSpan
	// h is the handle of segment hSeg. buf holds stream bytes of span from stream
	// offset from, or nothing when span is -1.
	h    *segment.Handle
	hSeg uint64
	span int
	from int64
	buf  []byte
}

// openStamps returns the reader of the stamps of samples samples of clock from
// alignment on, which the pointers of clock at the same domain hold. The caller closes
// it.
func (e *engine) openStamps(
	clock ChannelKey,
	alignment telem.Alignment,
	samples uint32,
) (*stampReader, error) {
	ch := e.state.Channel(clock)
	if ch == nil {
		return nil, errors.Newf("clock %d holds no stamps", clock)
	}
	r := &stampReader{e: e, clock: clock, samples: int(samples), span: -1}
	from, found := alignment.SampleIndex(), uint32(0)
	for seg := range ch.All() {
		for _, q := range seg.Pointers {
			if q.Alignment.DomainIndex() != alignment.DomainIndex() {
				continue
			}
			lo, hi := max(from, q.Alignment.SampleIndex()),
				min(from+samples, q.Alignment.SampleIndex()+q.Samples)
			if lo >= hi {
				continue
			}
			r.spans = append(r.spans, stampSpan{
				seg: *seg,
				lo:  int(lo - from),
				hi:  int(hi - from),
				off: int64(q.Offset) + int64(lo-q.Alignment.SampleIndex())*8,
			})
			found += hi - lo
		}
	}
	if found != samples {
		return nil, errors.Newf("clock %d holds %d of the %d stamps from alignment %d",
			clock, found, samples, uint64(alignment))
	}
	slices.SortFunc(
		r.spans,
		func(a, b stampSpan) int { return cmp.Compare(a.lo, b.lo) },
	)
	return r, nil
}

// search returns k, the index of the first stamp at or after at, by a binary search
// that reads one block at each step that leaves the block it holds. It also returns the
// stamp at k-1 when left is true, and the stamp at k otherwise, or zero when that index
// holds no stamp.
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
	return k, stamp, err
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
	off := r.spans[s].off + int64(i-r.spans[s].lo)*8
	if s != r.span || off < r.from || off+8 > r.from+int64(len(r.buf)) {
		if err := r.load(s, off); err != nil {
			return 0, err
		}
	}
	return telem.TimeStamp(binary.LittleEndian.Uint64(r.buf[off-r.from:])), nil
}

// load reads the bytes of span s in the block of stream offset off, and the rest of the
// stamp at off when it crosses the end of that block.
func (r *stampReader) load(s int, off int64) error {
	sp := r.spans[s]
	if r.h == nil || r.hSeg != sp.seg.ID {
		if err := r.close(); err != nil {
			return err
		}
		r.h = r.e.budget.Open(r.e.fs, segmentName(r.clock, sp.seg.ID))
		r.hSeg = sp.seg.ID
	}
	start := off - off%segment.BlockSize
	from := max(start, sp.off)
	to := min(max(start+segment.BlockSize, off+8), sp.off+int64(sp.hi-sp.lo)*8)
	r.buf = slices.Grow(r.buf[:0], int(to-from))[:to-from]
	r.span = -1
	com := r.e.committed(r.clock, sp.seg)
	if err := com.ReadStored(r.h, r.buf, from); err != nil {
		return err
	}
	r.span, r.from = s, from
	return nil
}

// close closes the handle of the segment that r reads.
func (r *stampReader) close() error {
	if r.h == nil {
		return nil
	}
	h := r.h
	r.h = nil
	return h.Close()
}

// variableOffset returns the stream offset of sample k of the pointer of edge, whose
// samples each hold a uint32 length and then that many bytes. It reads the trailers of
// a few blocks, not the whole pointer.
func (e *engine) variableOffset(
	key ChannelKey,
	edge *state.Edge,
	k int,
) (uint32, error) {
	p := edge.Pointer
	h := e.budget.Open(e.fs, segmentName(key, edge.Segment.ID))
	com := e.committed(key, edge.Segment)
	buf := make([]byte, segment.BlockSize)
	at, err := com.SeekFrom(h, buf, int64(p.Offset), uint32(k))
	if err = errors.Join(err, h.Close()); err != nil {
		return 0, err
	}
	return uint32(at), nil
}
