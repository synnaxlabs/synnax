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
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/x/telem"
)

// span is a late span that a sender took.
type span struct {
	late.Taken
	// ranges holds the times still to send, in time order. It is nil until load.
	ranges []telem.TimeRange
	// asked is set once the other Core said which times of the span it holds, and held
	// is what it said last, without what the sender deleted there since.
	asked bool
	held  []telem.TimeRange
}

// owed holds the late spans that a sender took, and the times in them still to send.
type owed struct {
	fills   *late.Fills
	channel *channel.Service
	spans   []*span
}

// add adds taken. One that holds an older span replaces it.
func (o *owed) add(taken []late.Taken) {
	if len(taken) == 0 {
		return
	}
	added := make(map[channel.Key][]telem.TimeRange, len(taken))
	for _, t := range taken {
		added[t.Channel] = append(added[t.Channel], t.TimeRange)
	}
	for _, sp := range o.spans {
		if slices.ContainsFunc(added[sp.Channel], func(tr telem.TimeRange) bool {
			return tr.ContainsRange(sp.TimeRange)
		}) {
			sp.ranges = []telem.TimeRange{}
		}
	}
	o.confirm()
	for _, t := range taken {
		o.spans = append(o.spans, &span{Taken: t})
	}
}

// load reads the times that this Core stores for each new span, without those that
// another span still sends, so that no two spans hold the same time of a channel. The
// Engine makes a span only of samples that this Core stored before, so nothing in it
// comes later.
func (o *owed) load(ctx context.Context) error {
	for _, sp := range o.spans {
		if sp.ranges != nil {
			continue
		}
		ranges, err := o.channel.TimesWithData(ctx, sp.Channel, sp.TimeRange)
		if err != nil {
			return err
		}
		ranges = within(ranges, sp.TimeRange)
		for _, other := range o.spans {
			if other.Channel == sp.Channel {
				ranges = without(ranges, other.ranges)
			}
		}
		sp.ranges = ranges
	}
	o.confirm()
	return nil
}

// within returns the parts of ranges in tr, and never nil.
func within(ranges []telem.TimeRange, tr telem.TimeRange) []telem.TimeRange {
	parts := []telem.TimeRange{}
	for _, r := range ranges {
		r.Start, r.End = max(r.Start, tr.Start), min(r.End, tr.End)
		if r.Start < r.End {
			parts = append(parts, r)
		}
	}
	return parts
}

// overlap returns the parts of ranges in others. Both are in time order.
func overlap(ranges, others []telem.TimeRange) []telem.TimeRange {
	parts := make([]telem.TimeRange, 0, len(others))
	for _, tr := range others {
		parts = append(parts, within(ranges, tr)...)
	}
	return parts
}

// confirm drops the times after the last one still to send of each span.
func (o *owed) confirm() {
	through := make(map[uint64]telem.TimeStamp)
	o.spans = slices.DeleteFunc(o.spans, func(sp *span) bool {
		if sp.ranges == nil {
			return false
		}
		if len(sp.ranges) == 0 {
			through[sp.Key] = sp.TimeRange.Start
			return true
		}
		through[sp.Key] = sp.ranges[len(sp.ranges)-1].End
		return false
	})
	o.fills.ConfirmFrom(through)
}

// without returns the parts of ranges outside held. Both are in time order.
func without(ranges, held []telem.TimeRange) []telem.TimeRange {
	parts := []telem.TimeRange{}
	for _, r := range ranges {
		start := r.Start
		for _, h := range held {
			if h.End <= start || h.Start >= r.End {
				continue
			}
			if h.Start > start {
				parts = append(parts, telem.TimeRange{Start: start, End: h.Start})
			}
			start = h.End
		}
		if start < r.End {
			parts = append(parts, telem.TimeRange{Start: start, End: r.End})
		}
	}
	return parts
}

// newest returns the times still to send of each span before the limit of its channel,
// and the newest part of them, which is at most length long. The part is empty when
// there are none.
func (o *owed) newest(
	limits map[channel.Key]telem.TimeStamp, length telem.TimeSpan,
) (free [][]telem.TimeRange, part telem.TimeRange) {
	free = make([][]telem.TimeRange, len(o.spans))
	for i, sp := range o.spans {
		free[i] = within(sp.ranges, telem.TimeRange{End: limits[sp.Channel]})
		if n := len(free[i]); n > 0 {
			part.End = max(part.End, free[i][n-1].End)
		}
	}
	part.Start = max(0, part.End-telem.TimeStamp(length))
	return free, part
}

// join returns ranges in time order, with those that touch as one.
func join(ranges []telem.TimeRange) []telem.TimeRange {
	if len(ranges) == 0 {
		return ranges
	}
	slices.SortFunc(ranges, func(a, b telem.TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	joined := ranges[:1]
	for _, r := range ranges[1:] {
		if last := &joined[len(joined)-1]; r.Start <= last.End {
			last.End = max(last.End, r.End)
		} else {
			joined = append(joined, r)
		}
	}
	return joined
}
