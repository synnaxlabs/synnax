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
	"github.com/synnaxlabs/cesium/internal/names"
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
// tries its removal again. A clock with no channel gets an intent only when no key
// outside keys stays on it. It takes db.mu only for the entry: the wait for a delete in
// flight on a clock of keys, and the load of the users of each clock in parts, come
// before it. It returns ErrDBClosed after Close, or when the stop of Run closed the log
// first.
func (db *DB) deleteLog(asked []ChannelKey) error {
	asked = lo.Uniq(asked)
	for {
		// isClock can read a part, so it runs between the locks, and only for the keys
		// that can be hidden clocks. A writer can turn a clock into a data key in
		// between. The delete then ends it as a clock, which logs the same intent.
		db.mu.RLock()
		maybe := lo.Filter(asked, func(key ChannelKey, _ int) bool {
			return db.mayHideClock(key)
		})
		db.mu.RUnlock()
		checked, own := set.New(maybe...), db.engine.clocksAmong(maybe)
		db.mu.Lock()
		if db.closed.Load() {
			db.mu.Unlock()
			return ErrDBClosed
		}
		keys, clocks, ok := db.splitDelete(asked, own, checked)
		db.mu.Unlock()
		if !ok {
			continue
		}
		var (
			d   *state.Delete
			err error
		)
		if len(clocks) > 0 {
			if d, err = db.engine.beginIntents(keys, clocks); err != nil {
				return err
			}
		}
		db.mu.Lock()
		err = db.logDelete(asked, own, checked, keys, clocks, d)
		db.mu.Unlock()
		if !errors.Is(err, state.ErrStale) {
			return err
		}
	}
}

// splitDelete returns the keys of asked that Delete gives an intent, and apart from
// them the hidden clocks of asked, where own holds the keys of checked that store their
// own stamps. It returns false when a key outside checked can now be a hidden clock.
// The caller holds db.mu.
func (db *DB) splitDelete(
	asked []ChannelKey,
	own, checked set.Set[ChannelKey],
) (keys, clocks []ChannelKey, ok bool) {
	for _, key := range asked {
		switch {
		case db.mu.deleting.Contains(key):
		case db.mayHideClock(key) && !checked.Contains(key):
			return nil, nil, false
		case own.Contains(key) && db.mayHideClock(key):
			clocks = append(clocks, key)
		// A key with no data takes an intent too, as a writer that opened on it can
		// still commit, and the removal then takes those commits.
		default:
			keys = append(keys, key)
		}
	}
	return keys, clocks, true
}

// logDelete logs the entry of deleteLog for keys and clocks, which splitDelete gave for
// asked, own and checked, through d, the delete that the engine began for clocks, or
// nil when clocks is empty. It returns an error that wraps state.ErrStale, and logs
// nothing, when keys or clocks changed since the split, or when d must begin again. The
// caller holds db.mu.
func (db *DB) logDelete(
	asked []ChannelKey,
	own, checked set.Set[ChannelKey],
	keys, clocks []ChannelKey,
	d *state.Delete,
) error {
	if db.closed.Load() {
		return ErrDBClosed
	}
	if now, nowClocks, ok := db.splitDelete(asked, own, checked); !ok ||
		!slices.Equal(now, keys) || !slices.Equal(nowClocks, clocks) {
		return errors.Wrap(state.ErrStale, "the keys of a delete changed")
	}
	if d != nil {
		ended, err := db.engine.logIntents(d)
		if err != nil {
			return err
		}
		keys = append(keys, ended...)
	} else if len(keys) > 0 {
		var entry log.Entry
		for _, key := range keys {
			entry.Add(&log.Intent{Key: key})
		}
		if _, err := db.engine.log.Append(&entry).Wait(); err != nil {
			return closedError(err)
		}
	}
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
	for _, key := range keys {
		db.engine.dropReads(key)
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

// closedError joins ErrDBClosed to err when the log closed before it took an entry.
func closedError(err error) error {
	if errors.Is(err, log.ErrClosed) {
		return errors.Join(err, ErrDBClosed)
	}
	return err
}

// beginIntents begins the delete of keys and clocks through their delete intents, as
// state.BeginIntents does. It returns ErrDBClosed once the engine starts to close.
func (e *engine) beginIntents(keys, clocks []ChannelKey) (*state.Delete, error) {
	if !e.appends.enter() {
		return nil, ErrDBClosed
	}
	defer e.appends.exit()
	d, err := e.state.BeginIntents(keys, clocks)
	return d, closedError(err)
}

// logIntents logs the entry of d, a delete of beginIntents, and returns the clocks
// that the entry ends. It returns ErrDBClosed once the engine starts to close.
func (e *engine) logIntents(d *state.Delete) ([]ChannelKey, error) {
	if !e.appends.enter() {
		return nil, ErrDBClosed
	}
	defer e.appends.exit()
	if err := d.LogIntents(); err != nil {
		return nil, closedError(err)
	}
	return d.EndedClocks, nil
}

// removeDeleted removes the files of each key with a live delete intent that no open
// writer claims. The close of a writer asks for it again. A clock goes only once no
// other key stores a segment on it and no channel names it as its index, so it keeps
// its intent until then. A key whose removal failed waits for its next delete or the
// next Open. It first marks torn each key whose directory a removal on the executor
// left. removeDeleted returns when ctx ends.
func (db *DB) removeDeleted(ctx context.Context) {
	db.mu.Lock()
	db.mu.torn.Add(db.engine.takeFailed()...)
	idle := len(db.mu.deleting) == 0
	failed := set.New(slices.Collect(maps.Keys(db.mu.removeFailed))...)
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
	for key := range failed {
		pending.Remove(key)
	}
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
			if len(users[key]) > 0 || claimed.Contains(key) {
				continue
			}
			used, err := db.engine.usedInParts(key, kills)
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
// removal left after its Drop counts as done. The directory of a key can outlast the
// wait, until each read that uses its files and each removal of one of its files in
// progress ends. A failure of that later removal goes only to the error handler. It
// returns the failed removal of a key of keys, marked with ErrRemoveFailed, until a
// later delete of the key asks for its removal again. While a key of keys waits for
// other keys to go, such as an index for its deleted data channels, it also returns the
// failed removal of another key, as Run tries that key again only at its next delete or
// at the next Open. Otherwise a failed removal of another key does not end the wait. It
// returns an error when Run returns before the removals end, and ctx.Err() when ctx
// ends.
func (db *DB) WaitRemoved(ctx context.Context, keys []ChannelKey) error {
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

// clockUsers returns, for each clock, the other keys with samples on it. It reads the
// records of all keys in one pass. A part that it cannot read goes to the error
// handler, and the users that only that part names can stay out.
func (e *engine) clockUsers() (map[ChannelKey]set.Set[ChannelKey], error) {
	users := make(map[ChannelKey]set.Set[ChannelKey])
	return users, e.scanSegments(
		slices.Sorted(e.state.Keys()),
		func(key ChannelKey, seg state.Segment) {
			if seg.Clock == key || seg.Pointers.Len() == 0 {
				return
			}
			if users[seg.Clock] == nil {
				users[seg.Clock] = set.New[ChannelKey]()
			}
			users[seg.Clock].Add(key)
		},
		func(state.Part, []*state.Channel) {},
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

// markDropped writes names.Dropped in the channel directory dir when dir holds a file
// that cutShortFile does not report. The caller syncs dir.
func markDropped(fs xfs.FS, dir string) error {
	infos, err := fs.List(dir)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(infos, func(info xfs.FileInfo) bool {
		return !cutShortFile(info)
	}) {
		return nil
	}
	f, err := fs.Open(path.Join(dir, names.Dropped), os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// dropKey marks the directory of the deleted key as markDropped does and removes its
// channel file, so that a crash after the Drop leaves no channel to load, then logs the
// Drop, which takes the key's segments out of the state and clears its intent. It
// returns the sequence of the Drop.
func (db *DB) dropKey(key ChannelKey) (uint64, error) {
	dir := names.Dir(key)
	exists, err := db.fs.Exists(dir)
	if err != nil {
		return 0, err
	}
	if exists {
		if err = markDropped(db.fs, dir); err != nil {
			return 0, err
		}
		if err = db.fs.Remove(path.Join(dir, names.Channel)); err != nil {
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
// layout and the segment files that a repair set aside, and then syncs the directory
// so that the removals of the other files last. A failed sync is marked with
// errUnsynced. It removes names.Dropped only once the removals of the other files last,
// so a removal that a crash or a failed sync cuts short leaves it for the next Open. A
// missing directory counts as removed.
func removeLogDir(fs xfs.FS, name string) (kept bool, err error) {
	entries, err := fs.List(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	dropped := false
	for _, e := range entries {
		dropped = dropped || e.Name() == names.Dropped
		kept = kept || names.IsUndone(e.Name()) || names.IsUnrecovered(e.Name())
	}
	if !kept && !dropped {
		return false, fs.Remove(name)
	}
	for _, e := range entries {
		file := e.Name()
		if names.IsUndone(file) || names.IsUnrecovered(file) || file == names.Dropped {
			continue
		}
		if err = fs.Remove(path.Join(name, file)); err != nil {
			return true, err
		}
	}
	if err = fs.SyncDir(name); err != nil {
		return true, errors.Mark(err, errUnsynced)
	}
	if !dropped {
		return true, nil
	}
	if !kept {
		return false, fs.Remove(name)
	}
	if err = fs.Remove(path.Join(name, names.Dropped)); err != nil {
		return true, err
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

// deleteTimeRangesLog deletes as DeleteTimeRange does on the pointer log layout, an
// entry at a time, from the newest of times to the oldest. After each entry, it reports
// the history changes of each key that the entry removed data from. It refuses a time
// that starts after it ends.
func (db *DB) deleteTimeRangesLog(
	ctx context.Context,
	keys, clocks []ChannelKey,
	times []telem.TimeRange,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, tr := range times {
		if !tr.Valid() {
			return errors.Wrapf(
				validate.ErrValidation,
				"delete start %d cannot be after delete end %d",
				tr.Start,
				tr.End,
			)
		}
	}
	// This merges the times that touch and leaves out the empty ones.
	times = telem.SubtractTimeRanges(times, nil)
	for {
		changes, older, err := db.deleteNewest(ctx, keys, clocks, times)
		for _, c := range changes {
			db.historyChanges.Notify(ctx, c)
		}
		if err != nil || len(older) == 0 {
			return err
		}
		times = older
	}
}

// deleteNewest deletes the newest of times, which rise and do not touch, that fit in
// one entry, and returns the older ones. It claims those times in every key at once,
// builds the cuts of each key with data in them, and logs their Tombstones, each key
// before its clocks, so it deletes them all or none. It holds db.mu only while it reads
// the channels. It waits for the orphan pass of Run, or returns the error of ctx.
func (db *DB) deleteNewest(
	ctx context.Context,
	keys, clocks []ChannelKey,
	times []telem.TimeRange,
) (deleted []HistoryChange, older []telem.TimeRange, _ error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := db.restartError(); err != nil {
		return nil, nil, err
	}
	select {
	case <-db.engine.ready:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	var whole telem.TimeRange
	if len(times) > 0 {
		whole = times[0].Union(times[len(times)-1])
	}
	keys, clocks, drops, err := db.readRangeDelete(keys, clocks, whole)
	if err != nil {
		return nil, nil, err
	}
	n := len(keys) + len(clocks)
	if len(times) == 0 || n == 0 {
		// A delete that changes nothing still fails once the stop of Run closed the
		// log.
		if !db.engine.appends.enter() {
			return nil, nil, ErrDBClosed
		}
		db.engine.appends.exit()
		return nil, nil, nil
	}
	first := max(0, len(times)-db.engine.timesInEntry(n))
	deleted, ended, err := db.engine.deleteTimes(keys, clocks, drops, times[first:])
	if err != nil {
		return nil, nil, err
	}
	if len(ended) > 0 {
		db.endClocks(ended)
	}
	return deleted, times[:first], nil
}

// timesInEntry returns the most times of a delete of n keys and clocks that go in one
// entry.
func (e *engine) timesInEntry(n int) int { return max(1, e.timesLimit()/n) }

// timesLimit returns the most Tombstones of an entry with several times. It takes at
// most half of the delete reserve, so that a full log still takes the entry and the
// Seals that free its files.
func (e *engine) timesLimit() int { return log.Tombstones(e.reserve / 2) }

// clocksLog returns the clocks of Clocks on the pointer log layout. It takes a
// snapshot of the state only for a zero tr, and only when keys use a clock with no
// channel.
func (db *DB) clocksLog(
	ctx context.Context,
	keys []ChannelKey,
	tr telem.TimeRange,
) ([]ChannelKey, error) {
	if err := db.waitForRange(ctx, tr); err != nil {
		return nil, err
	}
	if !tr.IsZero() && tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the reads of parts use.
	count := db.engine.register()
	defer db.engine.unregister(count)
	db.mu.RLock()
	maybe := db.mayHideClocks(keys)
	db.mu.RUnlock()
	if len(maybe) == 0 {
		return nil, nil
	}
	// isClock can read a part, so it runs only on the clocks that keys use.
	clocks := lo.Filter(
		db.engine.clocksOf(keys, tr, set.New(maybe...)),
		func(key ChannelKey, _ int) bool { return db.engine.isClock(key) },
	)
	if len(clocks) == 0 || !tr.IsZero() {
		return clocks, nil
	}
	snap, err := db.engine.state.Snapshot()
	if err != nil {
		return nil, closedError(err)
	}
	gone := set.New(keys...)
	gone.Add(snap.Intents...)
	return db.engine.unused(snap, clocks, gone), nil
}

// checkRange returns an error that wraps validate.ErrValidation when tr starts after
// its end, ErrDBClosed after Close, and the error of ctx when ctx ended.
func (db *DB) checkRange(ctx context.Context, tr telem.TimeRange) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !tr.Valid() {
		return errors.Wrapf(
			validate.ErrValidation,
			"time range start %d cannot be after time range end %d",
			tr.Start,
			tr.End,
		)
	}
	if db.closed.Load() {
		return ErrDBClosed
	}
	return nil
}

// waitForRange waits until db can change what tr holds. It returns the errors of
// checkRange, and the cause while the recovery entry of Open is pending.
func (db *DB) waitForRange(ctx context.Context, tr telem.TimeRange) error {
	if err := db.checkRange(ctx, tr); err != nil {
		return err
	}
	if err := db.restartError(); err != nil {
		return err
	}
	select {
	case <-db.engine.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	return db.checkRange(ctx, tr)
}

// mayHideClocks returns each stored key that is not one of keys and for which
// mayHideClock reports true. The caller holds db.mu.
func (db *DB) mayHideClocks(keys []ChannelKey) []ChannelKey {
	asked := set.New(keys...)
	var maybe []ChannelKey
	for key := range db.engine.state.Keys() {
		if !asked.Contains(key) && db.mayHideClock(key) {
			maybe = append(maybe, key)
		}
	}
	return maybe
}

// unused returns each of clocks that no key outside gone uses in snap or in the parts
// of the state. A part that it cannot read goes to the error handler, and the clocks
// whose users it could not read stay out. The caller holds a registered count.
func (e *engine) unused(
	snap *state.Snapshot,
	clocks []ChannelKey,
	gone set.Set[ChannelKey],
) []ChannelKey {
	users := clockUsers(snap)
	kills := lo.GroupBy(snap.Kills, func(k state.Kill) ChannelKey { return k.Key })
	held := func(key ChannelKey) ([]state.Kill, bool) {
		return kills[key], !gone.Contains(key) && e.state.Channel(key) != nil
	}
	var ended []ChannelKey
	for _, clock := range clocks {
		if !users[clock].IsSubsetOf(gone) {
			continue
		}
		// Load waits out a request of the state that drops parts.
		e.state.Load(nil, nil)
		used, err := e.ckpt.Cache().Used(clock, e.state.Parts(), held)
		if err != nil {
			e.errorHandler(errors.Wrapf(
				err,
				"failed to read the users of clock %d in parts, so a delete keeps it",
				clock,
			))
			continue
		}
		if !used {
			ended = append(ended, clock)
		}
	}
	return ended
}

// clocksOf returns, in rising order, the clocks of hidden that the segments of keys, in
// memory or in parts, use in tr, or that they use at all when tr is zero. With a zero
// tr, a record in a part that is not packed adds each clock of that part. It reads
// parts only while a clock of hidden is not found, and for a non-zero tr only the
// parts that reach tr. A part that it cannot read goes to the error handler, and the
// clocks of that key in parts stay out.
func (e *engine) clocksOf(
	keys []ChannelKey,
	tr telem.TimeRange,
	hidden set.Set[ChannelKey],
) []ChannelKey {
	var (
		clocks = set.New[ChannelKey]()
		times  = lo.Ternary(tr.IsZero(), nil, []telem.TimeRange{tr})
	)
	add := func(clock ChannelKey) {
		if hidden.Contains(clock) {
			clocks.Add(clock)
		}
	}
	for _, key := range lo.Uniq(keys) {
		// A published Channel holds the part range that a snapshot leaves out.
		ch := e.state.Channel(key)
		if ch == nil {
			continue
		}
		for clock := range memoryClocks(ch, times...) {
			add(clock)
		}
		if ch.Oldest == 0 || len(clocks) == len(hidden) {
			continue
		}
		inParts, err := e.partClocks(ch, times...)
		if err != nil {
			e.errorHandler(errors.Wrapf(
				err,
				"failed to read the clocks of channel %d in parts, so a delete keeps "+
					"them",
				key,
			))
			continue
		}
		for _, clock := range inParts {
			add(clock)
		}
	}
	return slices.Sorted(maps.Keys(clocks))
}

// partClocks returns the clocks of the records of ch in parts: those whose pointers
// reach one of times, which rise and do not overlap, or each clock of a part that holds
// a record of ch when there is no time.
func (e *engine) partClocks(
	ch *state.Channel,
	times ...telem.TimeRange,
) ([]ChannelKey, error) {
	if len(times) == 0 {
		return e.ckpt.Cache().Clocks(ch)
	}
	p := &state.Preload{}
	first, last := times[0].Start, times[len(times)-1].End-1
	if _, err := e.ckpt.Cache().Reaching(p, ch, first, last, false); err != nil {
		return nil, err
	}
	return lo.FilterMap(p.Segments, func(s state.Segment, _ int) (ChannelKey, bool) {
		return s.Clock, len(times) == 1 || reaches(s.Pointers, times...)
	}), nil
}

// reaches reports whether a pointer of ptrs holds a stamp in one of times, which rise
// and do not overlap.
func reaches(ptrs state.Pointers, times ...telem.TimeRange) bool {
	for _, p := range ptrs.All() {
		if i := timeAfter(times, p.First); i < len(times) && times[i].Start <= p.Last {
			return true
		}
	}
	return false
}

// timeAfter returns the index of the first of times, which rise and do not overlap,
// that ends after stamp, or their count when none does.
func timeAfter(times []telem.TimeRange, stamp telem.TimeStamp) int {
	return sort.Search(len(times), func(i int) bool { return times[i].End > stamp })
}

// readRangeDelete returns each key of keys once, the hidden clocks among clocks, and
// the count of Drops that the state applied when it read the keys. A hidden clock with
// a part that it cannot read counts as a clock (see isClock). It returns the error of a
// key whose delete has not finished or whose directory Open skipped, and ErrDBClosed
// after Close. For an empty tr, it returns no hidden clock and reads no part.
func (db *DB) readRangeDelete(
	keys, clocks []ChannelKey,
	tr telem.TimeRange,
) (stored, hidden []ChannelKey, drops uint64, _ error) {
	keys = lo.Uniq(keys)
	maybe, drops, err := db.readRangeKeys(keys, clocks)
	if err != nil {
		return nil, nil, 0, err
	}
	if tr.Start == tr.End {
		return keys, nil, drops, nil
	}
	// isClock can read a part, so it runs after db.mu is free.
	hidden = lo.Filter(maybe, func(k ChannelKey, _ int) bool {
		return db.engine.isClock(k)
	})
	return keys, hidden, drops, nil
}

// clocksLast returns the keys of the Ends of d with each key before the clocks of its
// samples in its times. The state refuses the Tombstones of a clock ahead of those of a
// key that it times. A key can be the clock of its old samples and have another clock
// for its new ones, so the clocks come from every record in the times. No order serves
// two keys that time each other there, and the state then refuses the delete. It
// returns the error of a part that it cannot read. The caller holds a registered count.
func (e *engine) clocksLast(d *state.Delete) ([]ChannelKey, error) {
	keys := lo.UniqMap(d.Ends, func(ends state.Ends, _ int) ChannelKey {
		return ends.Key
	})
	if len(keys) < 2 {
		return keys, nil
	}
	clocks := make(map[ChannelKey]set.Set[ChannelKey], len(keys))
	for _, key := range keys {
		clocks[key] = nil
		ch := e.state.Channel(key)
		if ch == nil {
			continue
		}
		times := lo.Reject(d.Times(key), func(tr telem.TimeRange, _ int) bool {
			return tr.Start == tr.End
		})
		clocks[key] = memoryClocks(ch, times...)
		if ch.Oldest == 0 {
			continue
		}
		inParts, err := e.partClocks(ch, times...)
		if err != nil {
			return nil, err
		}
		clocks[key].Add(inParts...)
	}
	var (
		sorted = make([]ChannelKey, 0, len(keys))
		placed = make(set.Set[ChannelKey], len(keys))
		place  func(key ChannelKey)
	)
	// place adds the clocks of key and then key, so sorted ends up in reverse.
	place = func(key ChannelKey) {
		if placed.Contains(key) {
			return
		}
		placed.Add(key)
		for _, clock := range slices.Sorted(maps.Keys(clocks[key])) {
			if _, ok := clocks[clock]; ok {
				place(clock)
			}
		}
		sorted = append(sorted, key)
	}
	for _, key := range slices.Backward(keys) {
		place(key)
	}
	slices.Reverse(sorted)
	return sorted, nil
}

// readRangeKeys returns the keys of clocks outside keys for which mayHideClock reports
// true, and the count of Drops that the state applied, all under db.mu. It returns the
// errors of readRangeDelete.
func (db *DB) readRangeKeys(
	keys, clocks []ChannelKey,
) (maybe []ChannelKey, drops uint64, err error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed.Load() {
		return nil, 0, ErrDBClosed
	}
	for _, k := range keys {
		if db.mu.skippedDirs.Contains(k) || db.deleteRunning(k) {
			return nil, 0, db.noChannelError(k)
		}
	}
	maybe = lo.Filter(lo.Uniq(clocks), func(k ChannelKey, _ int) bool {
		return !slices.Contains(keys, k) && db.mayHideClock(k)
	})
	return maybe, db.engine.state.Drops(), nil
}

// endClocks marks the clocks whose delete intent a range delete logged as deleting,
// and asks Run to remove their files.
func (db *DB) endClocks(clocks []ChannelKey) {
	db.mu.Lock()
	db.mu.deleting.Add(clocks...)
	db.mu.Unlock()
	db.deletes.Add(1)
	db.engine.askDelete()
}

// deleteTimes logs a durable Tombstone of each of times for each of keys with data in
// it, in one entry in the order of clocksLast, and returns the change of each of those
// keys and times. The times rise and do not touch, and the entry holds those of a key
// newest first. A time can end early for a key, as beginDelete says. After them, the
// entry holds the Tombstones of the parts of times in the stamps of each of clocks that
// no key outside keys uses, as many as fit in the entry. Further entries take the free
// parts that do not fit, and a failure of one goes to the error handler. It ends a
// clock that no key uses after an entry with a delete intent in place of its
// Tombstones, and returns it in ended. drops is the count of Drops when the caller read
// keys. A claim of the state keeps commits out of times from the cuts to the end of the
// delete. It returns an error that wraps channel.ErrNotFound when a Drop after drops
// took one of keys, and ErrDBClosed once the engine starts to close.
func (e *engine) deleteTimes(
	keys []ChannelKey,
	clocks []ChannelKey,
	drops uint64,
	times []telem.TimeRange,
) (deleted []HistoryChange, ended []ChannelKey, _ error) {
	if !e.appends.enter() {
		return nil, nil, ErrDBClosed
	}
	defer e.appends.exit()
	// The registered count keeps each segment that BeginDelete returns until the delete
	// ends, so the cuts read no file that an unlink took.
	count := e.register()
	defer e.unregister(count)
	// A channel Delete of a key that the delete claims waits for it to end.
	defer e.askDelete()
	rd := e.segmentReader()
	defer e.giveSegmentReader(rd)
	d, err := e.beginDelete(rd, keys, clocks, drops, times)
	if err != nil {
		return nil, nil, err
	}
	byKey := lo.GroupBy(d.Ends, func(ends state.Ends) ChannelKey { return ends.Key })
	// The begin can wait for a cut that gives a key samples in times, so the order
	// comes from the records that the claim holds in place.
	order, err := e.clocksLast(d)
	if err != nil {
		return nil, nil, errors.Join(err, d.Release())
	}
	c := &cutter{e: e, rd: rd, found: make(map[cutSearch]foundCut)}
	ts := make([]*log.Tombstone, 0, len(d.Ends)+len(d.Free))
	deleted = make([]HistoryChange, 0, len(d.Ends))
	for _, key := range order {
		for _, ends := range byKey[key] {
			n := len(ts)
			if ts, err = c.add(ts, ends); err != nil {
				return nil, nil, errors.Join(err, d.Release())
			}
			if len(ts) > n {
				deleted = append(
					deleted,
					HistoryChange{Key: key, TimeRange: ends.TimeRange},
				)
			}
		}
	}
	limit := log.Tombstones(e.entryLimit)
	if len(times) > 1 {
		limit = e.timesLimit()
	}
	limit -= len(clocks)
	ts, rest, err := c.addFree(d, ts, limit)
	if err != nil {
		return nil, nil, errors.Join(err, d.Release())
	}
	if err = d.Log(ts); err != nil {
		if ce, ok := errors.AsType[state.ClockError](err); ok {
			return nil, nil, clockInUse(ce.Clock, ce.Key, ce.TimeRange)
		}
		if fe, ok := errors.AsType[state.FallError](err); ok {
			return nil, nil, uncheckedFall(fe.Key, fe.TimeRange)
		}
		return nil, nil, err
	}
	ended = slices.Clone(d.EndedClocks)
	if err = c.freeRest(rest, &ended, times, limit); err != nil {
		e.errorHandler(errors.Wrapf(
			err,
			"failed to cut the free stamps of clocks %v from %v",
			rest,
			times,
		))
	}
	return deleted, ended, nil
}

// cutter makes the Tombstones of a delete, and reads segments through rd. The channels
// that a writer wrote together mostly hold the same samples of a clock, so it does each
// search of the clock once for all of them.
type cutter struct {
	e  *engine
	rd *segment.Reader
	// buf is scratch space of a block for the segments of variable data types, or nil
	// before the first.
	buf   []byte
	found map[cutSearch]foundCut
}

// cutSearch is a search of a stampReader for at in the stamps of clock: those of the
// samples that start at first.
type cutSearch struct {
	clock   ChannelKey
	first   telem.Alignment
	samples uint32
	at      telem.TimeStamp
	left    bool
}

// foundCut is what the search of a stampReader returns.
type foundCut struct {
	k     int
	stamp telem.TimeStamp
}

// addFree appends to ts the Tombstones of the free parts of d, up to limit Tombstones
// in ts. It returns the clocks of the free parts that do not fit.
func (c *cutter) addFree(
	d *state.Delete,
	ts []*log.Tombstone,
	limit int,
) ([]*log.Tombstone, []ChannelKey, error) {
	for i, ends := range d.Free {
		if len(ts) >= limit {
			return ts, lo.UniqMap(d.Free[i:], func(ends state.Ends, _ int) ChannelKey {
				return ends.Key
			}), nil
		}
		var err error
		if ts, err = c.add(ts, ends); err != nil {
			return nil, nil, err
		}
	}
	return ts, nil, nil
}

// freeRest logs, an entry of at most limit Tombstones at a time, those of the parts of
// times in the stamps of clocks that no key uses, until none is left or an entry takes
// none, and adds each clock that an entry ends to ended. The keys of the delete hold no
// samples in times any more, so the delete of each entry names no key.
func (c *cutter) freeRest(
	clocks []ChannelKey,
	ended *[]ChannelKey,
	times []telem.TimeRange,
	limit int,
) error {
	for {
		clocks = lo.Without(clocks, *ended...)
		if len(clocks) == 0 {
			return nil
		}
		d, err := c.e.state.BeginDelete(nil, nil, 0, times, clocks...)
		if err != nil {
			return err
		}
		ts, rest, err := c.addFree(d, nil, limit)
		if err != nil {
			return errors.Join(err, d.Release())
		}
		if err = d.Log(ts); err != nil {
			return err
		}
		*ended = append(*ended, d.EndedClocks...)
		if len(ts) == 0 {
			return nil
		}
		clocks = rest
	}
}

// add appends to ts the Tombstone of ends, with the cuts of its pointers. It appends
// none when the time range of ends falls between two samples of one pointer and holds
// no sample. Those of one key follow each other in ts, from the newest range to the
// oldest.
func (c *cutter) add(ts []*log.Tombstone, ends state.Ends) ([]*log.Tombstone, error) {
	var (
		key, tr = ends.Key, ends.TimeRange
		t       = &log.Tombstone{Key: key, Start: int64(tr.Start), End: int64(tr.End)}
		err     error
	)
	if ends.Left != nil {
		if t.Left, err = c.cut(key, ends.Left, tr.Start, true); err != nil {
			return nil, channel.Wrap(key, err)
		}
	}
	if ends.Right != nil {
		if t.Right, err = c.cut(key, ends.Right, tr.End, false); err != nil {
			return nil, channel.Wrap(key, err)
		}
	}
	if sameSample(t.Left, t.Right) {
		return ts, nil
	}
	if n := len(ts); n > 0 && ts[n-1].Key == key && sameSample(ts[n-1].Left, t.Right) {
		// The Tombstone before t takes the samples from this cut on, so t keeps none
		// on its right side.
		t.Right = nil
	}
	return append(ts, t), nil
}

// sameSample reports whether a and b cut at the same sample.
func sameSample(a, b *log.Cut) bool {
	return a != nil && b != nil && a.Segment == b.Segment && a.Alignment == b.Alignment
}

// cut returns the cut of the pointer of edge, a pointer of key, at the first sample
// whose stamp is at or after at: a left cut, which keeps the samples before it, or a
// right cut, which keeps it and the samples after it. The stamp of a left cut is at
// least the first stamp of the pointer, which an unchecked stamp of a converted clock
// can fall below.
func (c *cutter) cut(
	key ChannelKey,
	edge *state.Edge,
	at telem.TimeStamp,
	left bool,
) (*log.Cut, error) {
	p := edge.Pointer
	found, err := c.search(edge, at, left)
	if err != nil {
		return nil, err
	}
	if left {
		found.stamp = max(found.stamp, p.First)
	}
	var offset uint32
	dt := telem.DataTypeCode(edge.Segment.DataType).DataType()
	if dt.IsVariable() {
		if c.buf == nil {
			c.buf = make([]byte, segment.BlockSize)
		}
		offset, err = c.e.variableOffset(c.rd, c.buf, key, edge, found.k)
		if err != nil {
			return nil, err
		}
	} else {
		offset = p.Offset + uint32(dt.Density().Size(int64(found.k)))
	}
	return &log.Cut{
		Segment:   edge.Segment.ID,
		Offset:    offset,
		Alignment: uint64(p.Alignment.AddSamples(uint32(found.k))),
		Stamp:     int64(found.stamp),
	}, nil
}

// search does the search of a stampReader in the stamps of the pointer of edge, or
// returns what it found for another pointer of the same samples.
func (c *cutter) search(
	edge *state.Edge,
	at telem.TimeStamp,
	left bool,
) (foundCut, error) {
	key := cutSearch{
		clock:   edge.Segment.Clock,
		first:   edge.Pointer.Alignment,
		samples: edge.Pointer.Samples,
		at:      at,
		left:    left,
	}
	found, ok := c.found[key]
	if ok {
		return found, nil
	}
	r := c.e.openStamps(c.rd, key.clock, edge)
	var err error
	found.k, found.stamp, err = r.search(at, left)
	if err = errors.Join(err, r.close()); err != nil {
		return foundCut{}, err
	}
	c.found[key] = found
	return found, nil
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
	rd, err := r.open(sp)
	if err != nil {
		return 0, err
	}
	stamp, err := r.com.Stamp(rd, r.h, sp.off, int(r.from+uint32(i)-sp.start))
	return telem.TimeStamp(stamp), err
}

// read reads the stamps of every sample into dst, each an int64, little-endian, in one
// read for each stored pointer.
func (r *stampReader) read(dst []byte) error {
	for _, sp := range r.spans {
		rd, err := r.open(sp)
		if err != nil {
			return err
		}
		to := dst[sp.lo*stampSize : sp.hi*stampSize]
		i := int(r.from + uint32(sp.lo) - sp.start)
		if err = r.com.Stamps(rd, r.h, to, sp.off, i); err != nil {
			return err
		}
	}
	return nil
}

// open makes r hold the handle of the segment of sp, and returns the reader that
// decodes it.
func (r *stampReader) open(sp stampSpan) (*segment.Reader, error) {
	if r.h == nil || r.hSeg != sp.seg.ID {
		if err := r.closeHandle(); err != nil {
			return nil, err
		}
		com, err := r.e.readCommitted(r.clock, sp.seg)
		if err != nil {
			return nil, err
		}
		r.h = r.e.budget.Open(
			r.e.dataFS(sp.seg.File),
			names.Data(r.clock, sp.seg.ID, sp.seg.File),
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
	return rd, nil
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
		names.Data(key, edge.Segment.ID, edge.Segment.File),
	)
	at, err := com.SeekFrom(rd, h, buf, int64(p.Offset), uint32(k))
	if err = errors.Join(err, h.Close()); err != nil {
		return 0, err
	}
	return uint32(at), nil
}
