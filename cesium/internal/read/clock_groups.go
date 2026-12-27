// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"context"
	"encoding/binary"
	"maps"
	"slices"
	"sort"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// ClockGroups groups keys by their clocks in tr, as DB.ClockGroups does.
func ClockGroups(
	ctx context.Context,
	e *store.Engine,
	keys []channel.Key,
	tr telem.TimeRange,
) ([][]channel.Key, error) {
	if err := e.CheckRange(ctx, tr); err != nil {
		return nil, err
	}
	// The registered count keeps each part that the reads of parts use.
	count := e.Register()
	defer e.Unregister(count)
	return groupKeys(keys, func(key channel.Key) string {
		var id []byte
		for _, clock := range clocksIn(e, key, tr) {
			id = binary.LittleEndian.AppendUint32(id, clock)
		}
		return string(id)
	}), nil
}

// LatestClockGroups groups keys by their newest clock, as DB.LatestClockGroups does.
func LatestClockGroups(
	ctx context.Context,
	e *store.Engine,
	keys []channel.Key,
) ([][]channel.Key, error) {
	if err := e.CheckRange(ctx, telem.TimeRange{}); err != nil {
		return nil, err
	}
	// The registered count keeps each part that the reads of parts use.
	count := e.Register()
	defer e.Unregister(count)
	clocks := make(map[channel.Key]channel.Key, len(keys))
	stored, empty := lo.FilterReject(lo.Uniq(keys), func(key channel.Key, _ int) bool {
		clock, ok := latestClock(e, key)
		clocks[key] = clock
		return ok
	})
	groups := groupKeys(
		stored,
		func(key channel.Key) channel.Key { return clocks[key] },
	)
	if len(empty) > 0 {
		groups = append(groups, empty)
	}
	return groups, nil
}

// latestClock returns the clock of the newest visible sample of key, in memory or in
// parts, and false when it finds none. The caller holds a registered count.
func latestClock(e *store.Engine, key channel.Key) (channel.Key, bool) {
	ch := e.LoadChannel(key)
	if ch == nil {
		return 0, false
	}
	newest, ok := ch.At(ch.After(telem.TimeStampMax) - 1)
	if ch.Oldest != 0 && (!ok || newest.Pointer.Last < ch.PartedLast) {
		// PartedLast can be past each sample, so the newest one can still be in memory.
		r, found, err := e.Ckpt.Cache().Newest(ch)
		if err != nil {
			e.ErrorHandler(errors.Wrapf(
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
	keys []channel.Key,
	id func(channel.Key) ID,
) [][]channel.Key {
	var (
		groups [][]channel.Key
		seen   = make(set.Set[channel.Key], len(keys))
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
func clocksIn(e *store.Engine, key channel.Key, tr telem.TimeRange) []channel.Key {
	ch := e.State.Channel(key)
	if ch == nil || (!tr.IsZero() && tr.Start == tr.End) {
		return nil
	}
	times := lo.Ternary(tr.IsZero(), nil, []telem.TimeRange{tr})
	clocks := MemoryClocks(ch, times...)
	if ch.Oldest != 0 {
		inParts, err := PartClocks(e, ch, times...)
		if err != nil {
			e.ErrorHandler(errors.Wrapf(
				err, "failed to read the clocks of channel %d in parts", key,
			))
		} else {
			clocks.Add(inParts...)
		}
	}
	return slices.Sorted(maps.Keys(clocks))
}

// MemoryClocks returns the clocks of the segments of ch in memory that can reach one of
// times, which rise and do not overlap, or of all of them when there is no time.
func MemoryClocks(ch *state.Channel, times ...telem.TimeRange) set.Set[channel.Key] {
	clocks := set.New[channel.Key]()
	for seg := range ch.All() {
		if len(times) == 0 || reaches(seg.Pointers, times...) {
			clocks.Add(seg.Clock)
		}
	}
	return clocks
}

// PartClocks returns the clocks of the records of ch in parts: those whose pointers
// reach one of times, which rise and do not overlap, or each clock of a part that holds
// a record of ch when there is no time.
func PartClocks(
	e *store.Engine,
	ch *state.Channel,
	times ...telem.TimeRange,
) ([]channel.Key, error) {
	if len(times) == 0 {
		return e.Ckpt.Cache().Clocks(ch)
	}
	p := &state.Preload{}
	first, last := times[0].Start, times[len(times)-1].End-1
	if _, err := e.Ckpt.Cache().Reaching(p, ch, first, last, false); err != nil {
		return nil, err
	}
	return lo.FilterMap(p.Segments, func(s state.Segment, _ int) (channel.Key, bool) {
		return s.Clock, len(times) == 1 || reaches(s.Pointers, times...)
	}), nil
}

// reaches reports whether a pointer of ptrs holds a stamp in one of times, which rise
// and do not overlap.
func reaches(ptrs state.Pointers, times ...telem.TimeRange) bool {
	for _, p := range ptrs.All() {
		if i := TimeAfter(times, p.First); i < len(times) && times[i].Start <= p.Last {
			return true
		}
	}
	return false
}

// TimeAfter returns the index of the first of times, which rise and do not overlap,
// that ends after stamp, or their count when none does.
func TimeAfter(times []telem.TimeRange, stamp telem.TimeStamp) int {
	return sort.Search(len(times), func(i int) bool { return times[i].End > stamp })
}
