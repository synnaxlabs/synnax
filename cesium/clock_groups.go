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
	if err := db.waitForRange(ctx, tr); err != nil {
		return nil, err
	}
	// The registered count keeps each part that the reads of parts use.
	count := db.engine.register()
	defer db.engine.unregister(count)
	var (
		groups  [][]ChannelKey
		seen    = make(set.Set[ChannelKey], len(keys))
		byClock = make(map[string]int)
		id      []byte
	)
	for _, key := range keys {
		if seen.Contains(key) {
			continue
		}
		seen.Add(key)
		id = id[:0]
		for _, clock := range db.engine.clocksIn(key, tr) {
			id = binary.LittleEndian.AppendUint32(id, clock)
		}
		i, ok := byClock[string(id)]
		if !ok {
			i = len(groups)
			byClock[string(id)] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], key)
	}
	return groups, nil
}

// clocksIn returns, in rising order, the clocks of the segments of key that can reach
// tr, in memory or in parts, or of all of its segments when tr is zero. A part that it
// cannot read goes to the error handler, and the clocks of key in parts stay out.
func (e *engine) clocksIn(key ChannelKey, tr telem.TimeRange) []ChannelKey {
	ch := e.state.Channel(key)
	if ch == nil || (!tr.IsZero() && tr.Start == tr.End) {
		return nil
	}
	clocks := memoryClocks(ch, tr)
	if ch.Oldest != 0 {
		inParts, err := e.partClocks(ch, tr)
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

// memoryClocks returns the clocks of the segments of ch in memory that can reach tr, or
// of all of them when tr is zero.
func memoryClocks(ch *state.Channel, tr telem.TimeRange) set.Set[ChannelKey] {
	clocks := set.New[ChannelKey]()
	for seg := range ch.All() {
		if tr.IsZero() || reaches(seg.Pointers, tr) {
			clocks.Add(seg.Clock)
		}
	}
	return clocks
}
