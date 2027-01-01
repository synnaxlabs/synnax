// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remove

import (
	"context"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// DeleteTimeRanges deletes as DB.DeleteTimeRange does, an entry at a time, from the
// newest of times to the oldest. After each entry, it gives notify the history changes
// of each key that the entry removed data from, with kind as their kind. It refuses a
// time that starts after it ends.
func DeleteTimeRanges(
	ctx context.Context,
	e *store.Engine,
	notify func(context.Context, store.HistoryChange),
	kind store.HistoryKind,
	keys, clocks []channel.Key,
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
		changes, older, err := deleteNewest(ctx, e, kind, keys, clocks, times)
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
	e *store.Engine,
	kind store.HistoryKind,
	keys, clocks []channel.Key,
	times []telem.TimeRange,
) (deleted []store.HistoryChange, older []telem.TimeRange, _ error) {
	if err := e.WaitForRange(ctx, telem.TimeRange{}); err != nil {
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
		if !e.Appends.Enter() {
			return nil, nil, store.ErrDBClosed
		}
		e.Appends.Exit()
		return nil, nil, nil
	}
	first := max(0, len(times)-timesInEntry(e, n))
	deleted, ended, err := deleteTimes(e, kind, keys, clocks, drops, times[first:])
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
func timesInEntry(e *store.Engine, n int) int { return max(1, timesLimit(e)/n) }

// timesLimit returns the most Tombstones of an entry with several times. It takes at
// most half of the delete reserve, so that a full log still takes the entry and the
// Seals that free its files.
func timesLimit(e *store.Engine) int { return log.Tombstones(e.Reserve / 2) }

// ClocksOfDelete returns the clocks that a delete of keys can end, as DB.Clocks does.
// It takes a snapshot of the state only for a zero tr, and only when keys use a clock
// with no channel.
func ClocksOfDelete(
	ctx context.Context,
	e *store.Engine,
	keys []channel.Key,
	tr telem.TimeRange,
) ([]channel.Key, error) {
	if err := e.WaitForRange(ctx, tr); err != nil {
		return nil, err
	}
	if !tr.IsZero() && tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the reads of parts use.
	count := e.Register()
	defer e.Unregister(count)
	e.Keys.RLock()
	maybe := e.Keys.MayHideAmong(e.State.Keys(), keys)
	e.Keys.RUnlock()
	if len(maybe) == 0 {
		return nil, nil
	}
	clocks, err := clocksOf(e, keys, tr, set.New(maybe...))
	if err != nil {
		e.ErrorHandler(errors.Wrap(
			err, "failed to read the clocks of channels, so a delete keeps them",
		))
	}
	// read.IsClock can read a part, so it runs only on the clocks that keys use.
	clocks = lo.Filter(clocks, func(key channel.Key, _ int) bool {
		return read.IsClock(e, key)
	})
	if len(clocks) == 0 || !tr.IsZero() {
		return clocks, nil
	}
	snap, err := e.State.Snapshot()
	if err != nil {
		return nil, store.ClosedError(err)
	}
	gone := set.New(keys...)
	gone.Add(snap.Intents...)
	return unusedClocks(e, snap, clocks, gone), nil
}

// unusedClocks returns each of clocks that no key outside gone uses in snap or in the
// parts of the state. A part that it cannot read goes to the error handler, and the
// clocks whose users it could not read stay out.
func unusedClocks(
	e *store.Engine,
	snap *state.Snapshot,
	clocks []channel.Key,
	gone set.Set[channel.Key],
) []channel.Key {
	users := store.SnapshotClockUsers(snap)
	kills := lo.GroupBy(snap.Kills, func(k state.Kill) channel.Key { return k.Key })
	var ended []channel.Key
	for _, clock := range clocks {
		if !users[clock].IsSubsetOf(gone) {
			continue
		}
		used, err := e.UsedInParts(clock, kills, gone)
		if err != nil {
			e.ErrorHandler(errors.Wrapf(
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

// clocksOf returns, in rising order, each of asked that the segments of another key of
// keys name as their clock in tr, or at any time when tr is zero. A part that reaches
// tr adds each clock that its records of keys name, also those outside tr. It loads
// keys at once, because a switch can move a record to a part between two loads. It
// reads parts only while a key of asked is not found. With the error of each part that
// it cannot read, it returns the clocks of the others. The caller holds a registered
// count.
func clocksOf(
	e *store.Engine,
	keys []channel.Key,
	tr telem.TimeRange,
	asked set.Set[channel.Key],
) (_ []channel.Key, err error) {
	keys = lo.Uniq(keys)
	var (
		clocks = set.New[channel.Key]()
		chs    = make([]*state.Channel, len(keys))
		parts  []state.Part
	)
	// A published Channel holds the part range that a snapshot leaves out.
	e.State.Load(keys, chs)
	for i, ch := range chs {
		if ch == nil {
			continue
		}
		for clock := range read.MemoryClocks(ch, tr) {
			if clock != keys[i] && asked.Contains(clock) {
				clocks.Add(clock)
			}
		}
		if ch.Oldest != 0 {
			parts = ch.Parts
		}
	}
	if tr.IsZero() {
		tr = telem.TimeRangeMax
	}
	for _, p := range parts {
		if len(clocks) == len(asked) {
			break
		}
		inPart := lo.Filter(keys, func(_ channel.Key, i int) bool {
			return chs[i].MayHold(p.ID)
		})
		if len(inPart) == 0 {
			continue
		}
		named, partErr := e.Ckpt.Cache().ClocksOf(p, inPart, tr.Start, tr.End-1)
		err = errors.Join(err, partErr)
		for _, clock := range named {
			if asked.Contains(clock) {
				clocks.Add(clock)
			}
		}
	}
	return slices.Sorted(maps.Keys(clocks)), err
}

// readRangeDelete returns each key of keys once, the hidden clocks among clocks, and
// the count of Drops that the state applied when it read the keys. A hidden clock with
// a part that it cannot read counts as a clock (see read.IsClock). It returns the
// error of a key whose delete has not finished or whose directory Open skipped, and
// ErrDBClosed after Close. For an empty tr, it returns no hidden clock and reads no
// part.
func readRangeDelete(
	e *store.Engine,
	keys, clocks []channel.Key,
	tr telem.TimeRange,
) (stored, hidden []channel.Key, drops uint64, _ error) {
	keys = lo.Uniq(keys)
	maybe, drops, err := readRangeKeys(e, keys, clocks)
	if err != nil {
		return nil, nil, 0, err
	}
	if tr.Start == tr.End {
		return keys, nil, drops, nil
	}
	// read.IsClock can read a part, so it runs after the lock of the keys is free.
	hidden = lo.Filter(maybe, func(k channel.Key, _ int) bool {
		return read.IsClock(e, k)
	})
	return keys, hidden, drops, nil
}

// clocksLast returns the keys of the Ends of d, a delete in tr, with each key before
// the clocks of its samples. The state refuses the Tombstones of a clock ahead of those
// of a key that it times. A key can be the clock of its old samples and have another
// clock for its new ones, so the clocks come from every record that can reach tr. No
// order serves keys that time each other in the times that d takes, and the state then
// refuses the delete. It returns the error of a part that it cannot read. The caller
// holds a registered count.
func clocksLast(
	e *store.Engine,
	d *state.Delete,
	tr telem.TimeRange,
) ([]channel.Key, error) {
	left := lo.UniqMap(d.Ends, func(ends state.Ends, _ int) channel.Key {
		return ends.Key
	})
	order := make([]channel.Key, 0, len(left))
	for len(left) > 1 {
		found, err := clocksOf(e, left, tr, set.New(left...))
		if err == nil && len(found) == len(left) {
			// clocksOf also finds the clocks of samples that d keeps.
			found, err = clocksOfTaken(e, d, left)
		}
		if err != nil {
			return nil, err
		}
		if len(found) == len(left) {
			break
		}
		clocks := set.New(found...)
		free, timing := lo.FilterReject(left, func(key channel.Key, _ int) bool {
			return !clocks.Contains(key)
		})
		order, left = append(order, free...), timing
	}
	return append(order, left...), nil
}

// clocksOfTaken returns each of keys that is the clock of samples that d takes of
// another one. Unlike clocksOf, it reads the parts once for each key and time. The
// caller holds a registered count.
func clocksOfTaken(
	e *store.Engine,
	d *state.Delete,
	keys []channel.Key,
) ([]channel.Key, error) {
	clocks := set.New[channel.Key]()
	for _, key := range keys {
		ch := e.LoadChannel(key)
		if ch == nil {
			continue
		}
		for _, tr := range d.Times(key) {
			if tr.Start == tr.End {
				continue
			}
			found := read.MemoryClocks(ch, tr)
			if ch.Oldest != 0 {
				inParts, err := read.PartClocks(e, ch, tr)
				if err != nil {
					return nil, err
				}
				found.Add(inParts...)
			}
			for clock := range found.Remove(key) {
				clocks.Add(clock)
			}
		}
	}
	return lo.Filter(keys, func(key channel.Key, _ int) bool {
		return clocks.Contains(key)
	}), nil
}

// readRangeKeys returns the keys of clocks outside keys for which MayHideClock reports
// true, and the count of Drops that the state applied, all under the lock of the keys.
// It returns the errors of readRangeDelete.
func readRangeKeys(
	e *store.Engine,
	keys, clocks []channel.Key,
) (maybe []channel.Key, drops uint64, err error) {
	e.Keys.Lock()
	defer e.Keys.Unlock()
	if e.Keys.Closed.Load() {
		return nil, 0, store.ErrDBClosed
	}
	for _, k := range keys {
		if err := e.Usable(k); err != nil {
			return nil, 0, err
		}
	}
	maybe = e.Keys.MayHideAmong(slices.Values(lo.Uniq(clocks)), keys)
	return maybe, e.State.Drops(), nil
}

// endClocks marks the clocks whose delete intent a range delete logged as deleting,
// and asks Run to remove their files.
func endClocks(e *store.Engine, clocks []channel.Key) {
	e.Keys.MarkDeleting(clocks)
	e.AskDelete()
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
	e *store.Engine,
	kind store.HistoryKind,
	keys []channel.Key,
	clocks []channel.Key,
	drops uint64,
	times []telem.TimeRange,
) (deleted []store.HistoryChange, ended []channel.Key, _ error) {
	if !e.Appends.Enter() {
		return nil, nil, store.ErrDBClosed
	}
	defer e.Appends.Exit()
	// The registered count keeps each segment that BeginDelete returns until the delete
	// ends, so the cuts read no file that an unlink took.
	count := e.Register()
	defer e.Unregister(count)
	// A channel Delete of a key that the delete claims waits for it to end.
	defer e.AskDelete()
	rd := e.Files.Reader()
	defer e.Files.GiveReader(rd)
	d, err := beginDelete(e, rd, keys, clocks, drops, times)
	if err != nil {
		return nil, nil, err
	}
	// The begin can wait for a cut that gives a key samples in times, so the order
	// comes from the records that the claim holds in place.
	order, err := clocksLast(e, d, times[0].Union(times[len(times)-1]))
	if err != nil {
		return nil, nil, errors.Join(err, d.Release())
	}
	c := &cutter{e: e, rd: rd, found: make(map[cutSearch]foundCut)}
	ts, deleted, err := c.addKeys(d, order, kind)
	if err != nil {
		return nil, nil, errors.Join(err, d.Release())
	}
	limit := log.Tombstones(e.EntryLimit)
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
		e.ErrorHandler(errors.Wrapf(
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
	e  *store.Engine
	rd *segment.Reader
	// buf is scratch space of a block for the segments of variable data types, or nil
	// before the first.
	buf   []byte
	found map[cutSearch]foundCut
}

// cutSearch is a search of a StampReader for at in the stamps of clock: those of the
// samples that start at first.
type cutSearch struct {
	clock   channel.Key
	first   telem.Alignment
	samples uint32
	at      telem.TimeStamp
	left    bool
}

// foundCut is what the search of a StampReader returns.
type foundCut struct {
	k     int
	stamp telem.TimeStamp
}

// addKeys returns the Tombstones of the keys of d in the order of order, and the change
// of each key and time range that one takes samples from, with kind as its kind.
func (c *cutter) addKeys(
	d *state.Delete,
	order []channel.Key,
	kind store.HistoryKind,
) ([]*log.Tombstone, []store.HistoryChange, error) {
	byKey := lo.GroupBy(d.Ends, func(ends state.Ends) channel.Key { return ends.Key })
	ts := make([]*log.Tombstone, 0, len(d.Ends)+len(d.Free))
	deleted := make([]store.HistoryChange, 0, len(d.Ends))
	for _, key := range order {
		for _, ends := range byKey[key] {
			n := len(ts)
			var err error
			if ts, err = c.add(ts, ends); err != nil {
				return nil, nil, err
			}
			if len(ts) > n {
				deleted = append(deleted, store.HistoryChange{
					Key:       key,
					TimeRange: ends.TimeRange,
					Kind:      kind,
				})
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
) ([]*log.Tombstone, []channel.Key, error) {
	for i, ends := range d.Free {
		if len(ts) >= limit {
			return ts, lo.UniqMap(d.Free[i:], func(ends state.Ends, _ int) channel.Key {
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
	clocks []channel.Key,
	ended *[]channel.Key,
	times []telem.TimeRange,
	limit int,
) error {
	for {
		clocks = lo.Without(clocks, *ended...)
		if len(clocks) == 0 {
			return nil
		}
		d, err := c.e.State.BeginDelete(nil, nil, 0, times, clocks...)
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
	key channel.Key,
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
	return c.e.CutAt(c.rd, &c.buf, key, edge.Segment, p, cut, found.stamp)
}

// search does the search of a StampReader in the stamps of the pointer of edge, or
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
	r := read.OpenStamps(c.e, c.rd, key.clock, edge)
	var err error
	found.k, found.stamp, err = r.Search(at, left)
	if err = errors.Join(err, r.Close()); err != nil {
		return foundCut{}, err
	}
	c.found[key] = found
	return found, nil
}

// clockInUse returns the refusal of a delete of tr from clock while dependent, a
// channel that clock times, holds data in tr.
func clockInUse(clock, dependent channel.Key, tr telem.TimeRange) error {
	return channel.Wrap(clock, errors.Wrapf(
		channel.Wrap(dependent, errors.New("needs these timestamps")),
		"cannot delete the timestamps in the time range %s",
		tr,
	))
}

// uncheckedFall returns the refusal of a delete of tr from key, which would cut a
// pointer at a stamp above its last one, where converted stamps fall that no check
// cut yet.
func uncheckedFall(key channel.Key, tr telem.TimeRange) error {
	return channel.Wrap(key, errors.Wrapf(
		validate.ErrValidation,
		"cannot delete the time range %s yet, since the stamps of the converted data "+
			"fall at one of its ends; the delete works once the check has checked "+
			"those samples",
		tr,
	))
}
