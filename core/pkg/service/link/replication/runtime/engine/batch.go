// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// mostHeld is the most bytes of a part that a sender holds in memory. A part whose
// copies lose samples must be in memory before they do: once this Core deletes the
// samples too, such as for room on a full disk, nobody else has them.
const mostHeld = 16 << 20

// errTooLarge ends the read of a part that does not fit in mostHeld.
var errTooLarge = errors.New("the part is too large to hold in memory")

// mostOf returns the most bytes that a part of w may hold in memory. The shortest part
// has no limit, as the sender could not go on.
func mostOf(w Window) int64 {
	if w.Span <= w.Min {
		return math.MaxInt64
	}
	return mostHeld
}

// atMost returns to, which takes the size of each frame from left, and returns
// errTooLarge once that is below zero.
func atMost(
	left *int64, to func(framer.Frame) error,
) func(framer.Frame) error {
	return func(fr framer.Frame) error {
		for s := range fr.Series() {
			*left -= int64(len(s.Data))
		}
		if *left < 0 {
			return errTooLarge
		}
		return to(fr)
	}
}

func each(frames []framer.Frame, to func(framer.Frame) error) error {
	for _, fr := range frames {
		if err := to(fr); err != nil {
			return err
		}
	}
	return nil
}

// readStored gives the samples that this Core stores of keys in tr to to.
func (e *Engine) readStored(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
	to func(framer.Frame) error,
) (err error) {
	it, err := e.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: keys, Bounds: tr, ChunkSize: chunkSize,
		Units: framer.UnitSelection{Stored: true},
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	for ok := it.SeekFirst(); ok && it.Next(framer.IteratorAutoSpan); {
		if err := to(it.Value()); err != nil {
			return err
		}
	}
	return it.Error()
}

// batch is a part of the time of some channels which all have samples for the same
// times in it, so one read gives the same slots for each.
type batch struct {
	keys channel.Keys
	// held is the time from the first sample to the last one.
	held telem.TimeRange
	// frames holds what the copies get of the batch.
	frames []framer.Frame
}

// batches returns the parts of ranges with samples, in time order.
func (e *Engine) batches(
	ctx context.Context,
	ranges map[channel.Key][]telem.TimeRange,
) ([]batch, error) {
	type times struct {
		batch
		ranges []telem.TimeRange
	}
	var (
		found []times
		// starting holds the indexes in found of those that start at a time.
		starting = make(map[telem.TimeStamp][]int)
	)
	for _, key := range slices.Sorted(maps.Keys(ranges)) {
		for _, tr := range ranges[key] {
			held, err := e.cfg.Channel.TimesWithData(ctx, key, tr)
			if err != nil {
				return nil, err
			}
			if len(held) == 0 {
				continue
			}
			from := held[0].Start
			at, ok := lo.Find(starting[from], func(i int) bool {
				return slices.Equal(found[i].ranges, held)
			})
			if ok {
				found[at].keys = append(found[at].keys, key)
				continue
			}
			starting[from] = append(starting[from], len(found))
			found = append(found, times{ranges: held, batch: batch{
				keys: channel.Keys{key}, held: from.Range(held[len(held)-1].End),
			}})
		}
	}
	batches := lo.Map(found, func(t times, _ int) batch { return t.batch })
	slices.SortStableFunc(batches, func(a, b batch) int {
		return cmp.Compare(a.held.Start, b.held.Start)
	})
	return batches, nil
}

// fill reads what the copies get of each of batches. That is the points of reducer, or
// the samples as they are when it is nil. It takes their size from left, as atMost
// does.
func (e *Engine) fill(
	ctx context.Context,
	batches []batch,
	reducer *reduce.Reducer,
	left *int64,
	wait func() error,
) error {
	var at int
	add := atMost(left, func(fr framer.Frame) error {
		if !fr.Empty() {
			batches[at].frames = append(batches[at].frames, fr)
		}
		return nil
	})
	for at = range batches {
		b := batches[at]
		if err := e.readStored(ctx, b.keys, b.held, func(fr framer.Frame) error {
			if err := wait(); err != nil {
				return err
			}
			if reducer == nil {
				return add(fr)
			}
			points, err := reducer.Add(fr)
			if err != nil {
				return err
			}
			return add(points)
		}); err != nil {
			return err
		}
		if reducer == nil {
			continue
		}
		if err := add(reducer.End()); err != nil {
			return err
		}
	}
	return nil
}

// outside returns the parts of batches from outside there, the times for which the
// copy of each channel holds samples. No part goes on over a time in there.
func outside(
	batches []batch, there map[channel.Key][]telem.TimeRange,
) ([]batch, error) {
	var parts []batch
	for _, b := range batches {
		// Most channels have the same times there.
		for _, keys := range lo.PartitionBy(b.keys, func(key channel.Key) string {
			return timesKey(within(there[key], b.held))
		}) {
			for _, tr := range without([]telem.TimeRange{b.held}, there[keys[0]]) {
				part := batch{keys: keys, held: tr}
				for _, fr := range b.frames {
					fr, err := during(fr, keys, tr)
					if err != nil {
						return nil, err
					}
					if !fr.Empty() {
						part.frames = append(part.frames, fr)
					}
				}
				if len(part.frames) > 0 {
					parts = append(parts, part)
				}
			}
		}
	}
	return parts, nil
}

// timesKey returns a text that only equal ranges share.
func timesKey(ranges []telem.TimeRange) string {
	return fmt.Sprint(lo.FlatMap(ranges, func(tr telem.TimeRange, _ int) []int64 {
		return []int64{int64(tr.Start), int64(tr.End)}
	}))
}

// during returns the samples of keys in fr that are in tr, with their times.
func during(
	fr framer.Frame, keys channel.Keys, tr telem.TimeRange,
) (part framer.Frame, err error) {
	clocks := make(map[uint32]telem.MultiSeries)
	for _, key := range keys {
		for _, s := range fr.Get(key).Series {
			if s.Len() == 0 {
				continue
			}
			clock, known := clocks[s.Clock]
			if !known {
				clock = fr.Get(channel.Key(s.Clock))
				clocks[s.Clock] = clock
			}
			stamps, ok := clock.Within(s.AlignmentBounds())
			if !ok {
				return part, reduce.ErrNoTimes
			}
			times := unsafe.CastSlice[byte, telem.TimeStamp](stamps.Data)
			first := sort.Search(len(times), func(i int) bool {
				return times[i] >= tr.Start
			})
			last := sort.Search(len(times), func(i int) bool {
				return times[i] >= tr.End
			})
			if first >= last {
				continue
			}
			s, _ = s.SplitAt(int64(last))
			_, s = s.SplitAt(int64(first))
			part = part.Append(key, s)
		}
	}
	if part.Empty() {
		return part, nil
	}
	for clock, all := range clocks {
		for _, s := range all.Series {
			part = part.Append(channel.Key(clock), s)
		}
	}
	return part, nil
}

// withoutKeys returns batches without keys.
func withoutKeys(batches []batch, keys set.Set[channel.Key]) []batch {
	if len(keys) == 0 {
		return batches
	}
	out := lo.Keys(keys)
	return lo.FilterMap(batches, func(b batch, _ int) (batch, bool) {
		b.keys = lo.Without(b.keys, out...)
		b.frames = lo.Map(b.frames, func(fr framer.Frame, _ int) framer.Frame {
			return fr.ExcludeKeys(out)
		})
		return b, len(b.keys) > 0
	})
}
