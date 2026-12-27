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

// deleteChannels deletes keys as Delete does. It logs a delete intent for each key in
// one entry, and returns once the entry is durable. Run then removes their files. A key
// that already has a live intent gets no new intent, and Run tries its removal again. A
// clock with no channel gets an intent only when no key outside keys stays on it. It
// takes the lock of the keys only for the entry: the wait for a delete in flight on a
// clock of keys, and the load of the users of each clock in parts, come before it. It
// returns ErrDBClosed after Close, or when the stop of Run closed the log first.
func deleteChannels(r *reads, asked []ChannelKey) error {
	asked = lo.Uniq(asked)
	for {
		// isClock can read a part, so it runs between the locks, and only for the keys
		// that can be hidden clocks. A writer can turn a clock into a data key in
		// between. The delete then ends it as a clock, which logs the same intent.
		r.e.keys.RLock()
		maybe := lo.Filter(asked, func(key ChannelKey, _ int) bool {
			return r.e.keys.mayHideClock(key)
		})
		r.e.keys.RUnlock()
		checked, own := set.New(maybe...), clocksAmong(r.e, maybe)
		r.e.keys.Lock()
		if r.e.keys.closed.Load() {
			r.e.keys.Unlock()
			return ErrDBClosed
		}
		keys, clocks, ok := splitDelete(r.e, asked, own, checked)
		r.e.keys.Unlock()
		if !ok {
			continue
		}
		var (
			d   *state.Delete
			err error
		)
		if len(clocks) > 0 {
			if d, err = beginIntents(r.e, keys, clocks); err != nil {
				return err
			}
		}
		r.e.keys.Lock()
		err = logDelete(r, asked, own, checked, keys, clocks, d)
		r.e.keys.Unlock()
		if !errors.Is(err, state.ErrStale) {
			return err
		}
	}
}

// splitDelete returns the keys of asked that Delete gives an intent, and apart from
// them the hidden clocks of asked, where own holds the keys of checked that store their
// own stamps. It returns false when a key outside checked can now be a hidden clock.
// The caller holds the lock of the keys.
func splitDelete(
	e *engine,
	asked []ChannelKey,
	own, checked set.Set[ChannelKey],
) (keys, clocks []ChannelKey, ok bool) {
	for _, key := range asked {
		switch {
		case e.keys.deleting.Contains(key):
		case e.keys.mayHideClock(key) && !checked.Contains(key):
			return nil, nil, false
		case own.Contains(key) && e.keys.mayHideClock(key):
			clocks = append(clocks, key)
		// A key with no data takes an intent too, as a writer that opened on it can
		// still commit, and the removal then takes those commits.
		default:
			keys = append(keys, key)
		}
	}
	return keys, clocks, true
}

// logDelete logs the entry of deleteChannels for keys and clocks, which splitDelete
// gave for asked, own and checked, through d, the delete that the engine began for
// clocks, or nil when clocks is empty. It returns an error that wraps state.ErrStale,
// and logs nothing, when keys or clocks changed since the split, or when d must begin
// again. The caller holds the lock of the keys.
func logDelete(
	r *reads,
	asked []ChannelKey,
	own, checked set.Set[ChannelKey],
	keys, clocks []ChannelKey,
	d *state.Delete,
) error {
	if r.e.keys.closed.Load() {
		return ErrDBClosed
	}
	if now, nowClocks, ok := splitDelete(r.e, asked, own, checked); !ok ||
		!slices.Equal(now, keys) || !slices.Equal(nowClocks, clocks) {
		return errors.Wrap(state.ErrStale, "the keys of a delete changed")
	}
	if d != nil {
		ended, err := logIntents(r.e, d)
		if err != nil {
			return err
		}
		keys = append(keys, ended...)
	} else if len(keys) > 0 {
		var entry log.Entry
		for _, key := range keys {
			entry.Add(&log.Intent{Key: key})
		}
		if _, err := r.e.log.Append(&entry).Wait(); err != nil {
			return closedError(err)
		}
	}
	r.e.askAgain(asked)
	if len(keys) == 0 {
		if r.e.keys.retry(asked) {
			r.e.askDelete()
		}
		return nil
	}
	for _, key := range keys {
		r.drop(key)
	}
	r.e.keys.markAsked(keys, asked)
	r.e.askDelete()
	return nil
}

// beginIntents begins the delete of keys and clocks through their delete intents, as
// state.BeginIntents does. It returns ErrDBClosed once the engine starts to close.
func beginIntents(e *engine, keys, clocks []ChannelKey) (*state.Delete, error) {
	if !e.appends.enter() {
		return nil, ErrDBClosed
	}
	defer e.appends.exit()
	d, err := e.state.BeginIntents(keys, clocks)
	return d, closedError(err)
}

// logIntents logs the entry of d, a delete of beginIntents, and returns the clocks
// that the entry ends. It returns ErrDBClosed once the engine starts to close.
func logIntents(e *engine, d *state.Delete) ([]ChannelKey, error) {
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
// next Open. removeDeleted returns when ctx ends.
func removeDeleted(ctx context.Context, e *engine) {
	idle, failed := e.keys.removals()
	if idle {
		return
	}
	// A key with a live intent gains no writer claim, as OpenWriter refuses it. A
	// delete may still claim it, and the state then refuses its Tombstone of the key.
	snapshot, claimed, err := e.state.Claimed()
	if err != nil {
		e.errorHandler(errors.Mark(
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
			used, err := e.usedInParts(key, kills, nil)
			if err != nil {
				pending.Remove(key)
				err = removeFailedError(key, err)
				e.removalEnded(key, false, false, err)
				e.errorHandler(err)
				continue
			}
			if used {
				continue
			}
			pending.Remove(key)
			if !removeKey(ctx, e, key) {
				continue
			}
			for _, u := range users {
				u.Remove(key)
			}
			progress = true
		}
	}
	e.keys.hold(pending)
}

// removeKey removes the files of the deleted key, and reports whether its Drop is
// durable. A failure goes to the error handler, and a stop of Run to the Debug log. A
// key whose removal fails before its Drop keeps its intent, so a Delete of the key, a
// later pass, or the next Open finishes it. A key whose directory a failed or stopped
// removal leaves after the Drop is torn, so a Delete of the key or the next Open
// removes the directory.
func removeKey(ctx context.Context, e *engine, key ChannelKey) (dropped bool) {
	sequence, err := dropKey(e, key)
	if dropped = err == nil; dropped {
		err = removeDropped(ctx, e, key, sequence)
	}
	stopped := err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err())
	if err != nil && !stopped {
		err = removeFailedError(key, err)
	}
	for e.removalEnded(key, dropped, stopped, err) {
		if err = e.dropDir(key); err != nil {
			err = removeFailedError(key, err)
		}
	}
	switch {
	case err == nil:
	case stopped:
		e.L.Debug(
			"removal of a deleted channel stopped with Run; the next Open removes its "+
				"directory",
			zap.Uint32("key", key),
		)
	default:
		e.errorHandler(err)
	}
	return dropped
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
func dropKey(e *engine, key ChannelKey) (uint64, error) {
	dir := names.Dir(key)
	exists, err := e.fs.Exists(dir)
	if err != nil {
		return 0, err
	}
	if exists {
		if err = markDropped(e.fs, dir); err != nil {
			return 0, err
		}
		if err = e.fs.Remove(path.Join(dir, names.Channel)); err != nil {
			return 0, err
		}
		if err = e.fs.SyncDir(dir); err != nil {
			return 0, err
		}
	}
	var entry log.Entry
	entry.Add(&log.Drop{Key: key})
	return e.log.Append(&entry).Wait()
}

// removeDropped hands the directory of the dropped key to the engine once the log
// covers the Drop of sequence. The engine removes the directory when no read may use a
// segment file in it.
func removeDropped(
	ctx context.Context,
	e *engine,
	key ChannelKey,
	sequence uint64,
) error {
	// Once Settle returns, the state has pushed the Deads of the Drop into cover.
	if err := e.state.Settle(); err != nil {
		return err
	}
	if err := e.waitCovered(ctx, sequence); err != nil {
		return err
	}
	return e.dropDir(key)
}

// deleteTimeRanges deletes as DeleteTimeRange does, an entry at a time, from the newest
// of times to the oldest. After each entry, it gives notify the history changes of each
// key that the entry removed data from. It refuses a time that starts after it ends.
func deleteTimeRanges(
	ctx context.Context,
	e *engine,
	notify func(context.Context, HistoryChange),
	keys, clocks []ChannelKey,
	times []telem.TimeRange,
) error {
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
		changes, older, err := deleteNewest(ctx, e, keys, clocks, times)
		for _, c := range changes {
			notify(ctx, c)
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
// before its clocks, so it deletes them all or none. It holds the lock of the keys only
// while it reads the channels. It waits for the orphan pass of Run, or returns the
// error of ctx.
func deleteNewest(
	ctx context.Context,
	e *engine,
	keys, clocks []ChannelKey,
	times []telem.TimeRange,
) (deleted []HistoryChange, older []telem.TimeRange, _ error) {
	if err := waitForRange(ctx, e, telem.TimeRange{}); err != nil {
		return nil, nil, err
	}
	var whole telem.TimeRange
	if len(times) > 0 {
		whole = times[0].Union(times[len(times)-1])
	}
	keys, clocks, drops, err := readRangeDelete(e, keys, clocks, whole)
	if err != nil {
		return nil, nil, err
	}
	n := len(keys) + len(clocks)
	if len(times) == 0 || n == 0 {
		// A delete that changes nothing still fails once the stop of Run closed the
		// log.
		if !e.appends.enter() {
			return nil, nil, ErrDBClosed
		}
		e.appends.exit()
		return nil, nil, nil
	}
	first := max(0, len(times)-timesInEntry(e, n))
	deleted, ended, err := deleteTimes(e, keys, clocks, drops, times[first:])
	if err != nil {
		return nil, nil, err
	}
	if len(ended) > 0 {
		endClocks(e, ended)
	}
	return deleted, times[:first], nil
}

// timesInEntry returns the most times of a delete of n keys and clocks that go in one
// entry.
func timesInEntry(e *engine, n int) int { return max(1, timesLimit(e)/n) }

// timesLimit returns the most Tombstones of an entry with several times. It takes at
// most half of the delete reserve, so that a full log still takes the entry and the
// Seals that free its files.
func timesLimit(e *engine) int { return log.Tombstones(e.reserve / 2) }

// clocksOfDelete returns the clocks of Clocks on the pointer log layout. It takes a
// snapshot of the state only for a zero tr, and only when keys use a clock with no
// channel.
func clocksOfDelete(
	ctx context.Context,
	e *engine,
	keys []ChannelKey,
	tr telem.TimeRange,
) ([]ChannelKey, error) {
	if err := waitForRange(ctx, e, tr); err != nil {
		return nil, err
	}
	if !tr.IsZero() && tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the reads of parts use.
	count := e.register()
	defer e.unregister(count)
	e.keys.RLock()
	maybe := mayHideClocks(e, keys)
	e.keys.RUnlock()
	if len(maybe) == 0 {
		return nil, nil
	}
	// isClock can read a part, so it runs only on the clocks that keys use.
	clocks := lo.Filter(
		clocksOf(e, keys, tr, set.New(maybe...)),
		func(key ChannelKey, _ int) bool { return isClock(e, key) },
	)
	if len(clocks) == 0 || !tr.IsZero() {
		return clocks, nil
	}
	snap, err := e.state.Snapshot()
	if err != nil {
		return nil, closedError(err)
	}
	gone := set.New(keys...)
	gone.Add(snap.Intents...)
	return unusedClocks(e, snap, clocks, gone), nil
}

// waitForRange waits until e can change what tr holds. It returns the errors of
// checkRange, and the cause while the recovery entry of Open is pending.
func waitForRange(ctx context.Context, e *engine, tr telem.TimeRange) error {
	if err := e.checkRange(ctx, tr); err != nil {
		return err
	}
	if err := e.writeError(); err != nil {
		return err
	}
	select {
	case <-e.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	return e.checkRange(ctx, tr)
}

// mayHideClocks returns each stored key that is not one of keys and for which
// mayHideClock reports true. The caller holds the lock of the keys.
func mayHideClocks(e *engine, keys []ChannelKey) []ChannelKey {
	asked := set.New(keys...)
	var maybe []ChannelKey
	for key := range e.state.Keys() {
		if !asked.Contains(key) && e.keys.mayHideClock(key) {
			maybe = append(maybe, key)
		}
	}
	return maybe
}

// unusedClocks returns each of clocks that no key outside gone uses in snap or in the
// parts of the state. A part that it cannot read goes to the error handler, and the
// clocks whose users it could not read stay out.
func unusedClocks(
	e *engine,
	snap *state.Snapshot,
	clocks []ChannelKey,
	gone set.Set[ChannelKey],
) []ChannelKey {
	users := clockUsers(snap)
	kills := lo.GroupBy(snap.Kills, func(k state.Kill) ChannelKey { return k.Key })
	var ended []ChannelKey
	for _, clock := range clocks {
		if !users[clock].IsSubsetOf(gone) {
			continue
		}
		used, err := e.usedInParts(clock, kills, gone)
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
func clocksOf(
	e *engine,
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
		inParts, err := partClocks(e, ch, times...)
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

// readRangeDelete returns each key of keys once, the hidden clocks among clocks, and
// the count of Drops that the state applied when it read the keys. A hidden clock with
// a part that it cannot read counts as a clock (see isClock). It returns the error of a
// key whose delete has not finished or whose directory Open skipped, and ErrDBClosed
// after Close. For an empty tr, it returns no hidden clock and reads no part.
func readRangeDelete(
	e *engine,
	keys, clocks []ChannelKey,
	tr telem.TimeRange,
) (stored, hidden []ChannelKey, drops uint64, _ error) {
	keys = lo.Uniq(keys)
	maybe, drops, err := readRangeKeys(e, keys, clocks)
	if err != nil {
		return nil, nil, 0, err
	}
	if tr.Start == tr.End {
		return keys, nil, drops, nil
	}
	// isClock can read a part, so it runs after the lock of the keys is free.
	hidden = lo.Filter(maybe, func(k ChannelKey, _ int) bool {
		return isClock(e, k)
	})
	return keys, hidden, drops, nil
}

// clocksLast returns the keys of the Ends of d with each key before the clocks of its
// samples in its times. The state refuses the Tombstones of a clock ahead of those of a
// key that it times. A key can be the clock of its old samples and have another clock
// for its new ones, so the clocks come from every record in the times. No order serves
// two keys that time each other there, and the state then refuses the delete. It
// returns the error of a part that it cannot read. The caller holds a registered count.
func clocksLast(e *engine, d *state.Delete) ([]ChannelKey, error) {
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
		inParts, err := partClocks(e, ch, times...)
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
// true, and the count of Drops that the state applied, all under the lock of the keys.
// It returns the errors of readRangeDelete.
func readRangeKeys(
	e *engine,
	keys, clocks []ChannelKey,
) (maybe []ChannelKey, drops uint64, err error) {
	e.keys.Lock()
	defer e.keys.Unlock()
	if e.keys.closed.Load() {
		return nil, 0, ErrDBClosed
	}
	for _, k := range keys {
		if err := e.usable(k); err != nil {
			return nil, 0, err
		}
	}
	maybe = lo.Filter(lo.Uniq(clocks), func(k ChannelKey, _ int) bool {
		return !slices.Contains(keys, k) && e.keys.mayHideClock(k)
	})
	return maybe, e.state.Drops(), nil
}

// endClocks marks the clocks whose delete intent a range delete logged as deleting,
// and asks Run to remove their files.
func endClocks(e *engine, clocks []ChannelKey) {
	e.keys.markDeleting(clocks)
	e.askDelete()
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
func deleteTimes(
	e *engine,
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
	rd := e.files.reader()
	defer e.files.giveReader(rd)
	d, err := beginDelete(e, rd, keys, clocks, drops, times)
	if err != nil {
		return nil, nil, err
	}
	// The begin can wait for a cut that gives a key samples in times, so the order
	// comes from the records that the claim holds in place.
	order, err := clocksLast(e, d)
	if err != nil {
		return nil, nil, errors.Join(err, d.Release())
	}
	c := &cutter{e: e, rd: rd, found: make(map[cutSearch]foundCut)}
	ts, deleted, err := c.addKeys(d, order)
	if err != nil {
		return nil, nil, errors.Join(err, d.Release())
	}
	limit := log.Tombstones(e.entryLimit)
	if len(times) > 1 {
		limit = timesLimit(e)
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

// addKeys returns the Tombstones of the keys of d in the order of order, and the change
// of each key and time range that one takes samples from.
func (c *cutter) addKeys(
	d *state.Delete,
	order []ChannelKey,
) ([]*log.Tombstone, []HistoryChange, error) {
	byKey := lo.GroupBy(d.Ends, func(ends state.Ends) ChannelKey { return ends.Key })
	ts := make([]*log.Tombstone, 0, len(d.Ends)+len(d.Free))
	deleted := make([]HistoryChange, 0, len(d.Ends))
	for _, key := range order {
		for _, ends := range byKey[key] {
			n := len(ts)
			var err error
			if ts, err = c.add(ts, ends); err != nil {
				return nil, nil, err
			}
			if len(ts) > n {
				deleted = append(
					deleted,
					HistoryChange{Key: key, TimeRange: ends.TimeRange},
				)
			}
		}
	}
	return ts, deleted, nil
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
	cut := p.Alignment.AddSamples(uint32(found.k))
	return c.e.cutAt(c.rd, &c.buf, key, edge.Segment, p, cut, found.stamp)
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
	r := openStamps(c.e, c.rd, key.clock, edge)
	var err error
	found.k, found.stamp, err = r.search(at, left)
	if err = errors.Join(err, r.close()); err != nil {
		return foundCut{}, err
	}
	c.found[key] = found
	return found, nil
}

// waitForRanges returns the errors of waitForRange for each of trs, and waits once.
func waitForRanges(ctx context.Context, e *engine, trs []telem.TimeRange) error {
	for _, tr := range trs {
		if err := e.checkRange(ctx, tr); err != nil {
			return err
		}
	}
	return waitForRange(ctx, e, telem.TimeRange{})
}

// recordedAmong returns each of keys whose samples the records tell of, and apart from
// them each one whose directory Open skipped or found torn. It leaves out a key that a
// delete removes, whose records stay until Run drops them.
func recordedAmong(e *engine, keys []ChannelKey) (recorded, others []ChannelKey) {
	e.keys.RLock()
	defer e.keys.RUnlock()
	for _, key := range keys {
		switch {
		case e.deleteRunning(key):
		case e.keys.skipped.Contains(key) || e.keys.torn.Contains(key):
			others = append(others, key)
		default:
			recorded = append(recorded, key)
		}
	}
	return recorded, others
}

// hiddenAmong returns each of clocks, the clocks of samples, that has no channel and
// that keys, which rise, do not hold.
func hiddenAmong(e *engine, clocks, keys []ChannelKey) []ChannelKey {
	e.keys.RLock()
	defer e.keys.RUnlock()
	return lo.Filter(clocks, func(clock ChannelKey, _ int) bool {
		_, asked := slices.BinarySearch(keys, clock)
		return !asked && e.keys.mayHideClock(clock)
	})
}

// clockInUse returns the refusal of a delete of tr from clock while dependent, a
// channel that clock times, holds data in tr.
func clockInUse(clock, dependent ChannelKey, tr telem.TimeRange) error {
	return channel.Wrap(clock, errors.Wrapf(
		channel.Wrap(dependent, errors.New("needs these timestamps")),
		"cannot delete the timestamps in the time range %s",
		tr,
	))
}

// uncheckedFall returns the refusal of a delete of tr from key, which would cut a
// pointer at a stamp above its last one, where converted stamps fall that no check
// cut yet.
func uncheckedFall(key ChannelKey, tr telem.TimeRange) error {
	return channel.Wrap(key, errors.Wrapf(
		validate.ErrValidation,
		"cannot delete the time range %s yet, since the stamps of the converted data "+
			"fall at one of its ends; the delete works once the check has checked "+
			"those samples",
		tr,
	))
}
