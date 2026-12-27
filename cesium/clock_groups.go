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
	"encoding/binary"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// ClockGroups returns keys in groups that a read can step together: the keys of a
// group use the same clocks in their segments that can reach tr, or in all of their
// segments when tr is zero. An index is its own clock, so it is in the group of its
// data. The keys with no such segment, and those with no channel, form one group. The
// groups are in the order of their first key in keys, and the keys of a group in the
// order of keys. A key that comes twice counts once. The answer can be old once it
// returns. With a zero tr, it can also group keys by the clocks of other keys that
// share a part with them. A part that it cannot read goes to the error handler, and the
// clocks in that part stay out. It returns ErrDBClosed after Close, and the error of
// ctx when ctx ends first.
func (db *DB) ClockGroups(
	ctx context.Context,
	keys []ChannelKey,
	tr telem.TimeRange,
) ([][]ChannelKey, error) {
	db.guard.check()
	if err := db.engine.checkRange(ctx, tr); err != nil {
		return nil, err
	}
	// The registered count keeps each part that the reads of parts use.
	count := db.engine.register()
	defer db.engine.unregister(count)
	return groupKeys(keys, func(key ChannelKey) string {
		var id []byte
		for _, clock := range clocksIn(db.engine, key, tr) {
			id = binary.LittleEndian.AppendUint32(id, clock)
		}
		return string(id)
	}), nil
}

// LatestClockGroups returns keys in groups by the clock of the newest visible sample of
// each key. The keys with no sample, and those with no channel, form the last group.
// The other groups are in the order of their first key in keys, and the keys of a group
// in the order of keys. A key that comes twice counts once. The answer can be old once
// it returns. A part that it cannot read goes to the error handler, and a key whose
// newest sample can lie in that part is in the last group. It returns ErrDBClosed after
// Close, and the error of ctx when ctx ends first.
func (db *DB) LatestClockGroups(
	ctx context.Context,
	keys []ChannelKey,
) ([][]ChannelKey, error) {
	db.guard.check()
	if err := db.engine.checkRange(ctx, telem.TimeRange{}); err != nil {
		return nil, err
	}
	// The registered count keeps each part that the reads of parts use.
	count := db.engine.register()
	defer db.engine.unregister(count)
	clocks := make(map[ChannelKey]ChannelKey, len(keys))
	stored, empty := lo.FilterReject(lo.Uniq(keys), func(key ChannelKey, _ int) bool {
		clock, ok := latestClock(db.engine, key)
		clocks[key] = clock
		return ok
	})
	groups := groupKeys(stored, func(key ChannelKey) ChannelKey { return clocks[key] })
	if len(empty) > 0 {
		groups = append(groups, empty)
	}
	return groups, nil
}

// latestClock returns the clock of the newest visible sample of key, in memory or in
// parts, and false when it finds none. The caller holds a registered count.
func latestClock(e *engine, key ChannelKey) (ChannelKey, bool) {
	ch := e.loadChannel(key)
	if ch == nil {
		return 0, false
	}
	newest, ok := ch.At(ch.After(telem.TimeStampMax) - 1)
	if ch.Oldest != 0 && (!ok || newest.Pointer.Last < ch.PartedLast) {
		// PartedLast can be past each sample, so the newest one can still be in memory.
		r, found, err := e.ckpt.Cache().Newest(ch)
		if err != nil {
			e.errorHandler(errors.Wrapf(
				err, "failed to read the newest sample of channel %d in parts", key,
			))
			return 0, false
		}
		if found && (!ok || newest.Pointer.Last < r.Pointer.Last) {
			return r.Segment.Clock, true
		}
	}
	if !ok {
		return 0, false
	}
	return newest.Segment.Clock, true
}

// groupKeys returns the distinct keys in groups of one id each, in the order of their
// first key, and the keys of a group in the order of keys.
func groupKeys[ID comparable](
	keys []ChannelKey,
	id func(ChannelKey) ID,
) [][]ChannelKey {
	var (
		groups [][]ChannelKey
		seen   = make(set.Set[ChannelKey], len(keys))
		byID   = make(map[ID]int)
	)
	for _, key := range keys {
		if seen.Contains(key) {
			continue
		}
		seen.Add(key)
		of := id(key)
		i, ok := byID[of]
		if !ok {
			i = len(groups)
			byID[of] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], key)
	}
	return groups
}

// clocksIn returns, in rising order, the clocks of the segments of key that can reach
// tr, in memory or in parts, or of all of its segments when tr is zero. A part that it
// cannot read goes to the error handler, and the clocks of key in parts stay out.
func clocksIn(e *engine, key ChannelKey, tr telem.TimeRange) []ChannelKey {
	ch := e.state.Channel(key)
	if ch == nil || (!tr.IsZero() && tr.Start == tr.End) {
		return nil
	}
	times := lo.Ternary(tr.IsZero(), nil, []telem.TimeRange{tr})
	clocks := memoryClocks(ch, times...)
	if ch.Oldest != 0 {
		inParts, err := partClocks(e, ch, times...)
		if err != nil {
			e.errorHandler(errors.Wrapf(
				err, "failed to read the clocks of channel %d in parts", key,
			))
		} else {
			clocks.Add(inParts...)
		}
	}
	return slices.Sorted(maps.Keys(clocks))
}

// memoryClocks returns the clocks of the segments of ch in memory that can reach one of
// times, which rise and do not overlap, or of all of them when there is no time.
func memoryClocks(ch *state.Channel, times ...telem.TimeRange) set.Set[ChannelKey] {
	clocks := set.New[ChannelKey]()
	for seg := range ch.All() {
		if len(times) == 0 || reaches(seg.Pointers, times...) {
			clocks.Add(seg.Clock)
		}
	}
	return clocks
}
