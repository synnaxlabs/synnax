// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"cmp"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/x/telem"
)

// advance returns prev with what a pass finds at now: the channels under r, and the
// time that each entry of KeepLonger keeps. ranges must hold each range that starts
// before the limit of r retention.Grace after now. Time that an entry no longer keeps
// stays for retention.Grace.
func advance(
	prev retention.Coverage,
	r retention.Rule,
	channels channel.Keys,
	ranges []ranger.Range,
	now telem.TimeStamp,
) retention.Coverage {
	next := retention.Coverage{
		Rule:     prev.Rule,
		Starts:   prev.Starts,
		Channels: make(map[channel.Key]telem.TimeStamp, len(channels)),
	}
	if prev.Held != nil {
		// A clock that goes back never makes a wait longer.
		next.Held = new(min(*prev.Held, now))
	}
	for _, k := range channels {
		next.Channels[k] = now
		if found, ok := prev.Channels[k]; ok {
			next.Channels[k] = min(found, now)
		}
	}
	end := limitAt(r.Keep, now.Add(retention.Grace))
	for _, p := range r.KeepLonger {
		window := telem.TimeRange{Start: limitAt(p.Keep, now), End: end}
		if window.Start >= window.End {
			continue
		}
		var matched []telem.TimeRange
		for _, rng := range ranges {
			if !covers(p, rng) {
				continue
			}
			if tr, ok := clip(rng.TimeRange.MakeValid(), window); ok {
				matched = append(matched, tr)
			}
		}
		matched = telem.MergeTimeRanges(matched)
		for _, tr := range matched {
			next.Kept = append(next.Kept, retention.Kept{Label: p.Label, TimeRange: tr})
		}
		next.Kept = append(next.Kept, lostOf(prev, p.Label, window, matched, now)...)
	}
	return next
}

// lostOf returns the time inside window that the entry with label l of prev kept, that
// matched does not hold, and that was lost less than retention.Grace before now.
func lostOf(
	prev retention.Coverage,
	l *label.Key,
	window telem.TimeRange,
	matched []telem.TimeRange,
	now telem.TimeStamp,
) []retention.Kept {
	var lost []retention.Kept
	for _, k := range prev.Kept {
		if lo.FromPtr(k.Label) != lo.FromPtr(l) {
			continue
		}
		since := now
		if k.Lost != nil {
			since = min(*k.Lost, now)
		}
		tr, ok := clip(k.TimeRange, window)
		if !ok || since.Add(retention.Grace) <= now {
			continue
		}
		for _, left := range telem.SubtractTimeRanges([]telem.TimeRange{tr}, matched) {
			lost = append(lost, retention.Kept{
				Label:     l,
				TimeRange: left,
				Lost:      new(since),
			})
		}
	}
	slices.SortFunc(lost, func(a, b retention.Kept) int {
		return cmp.Or(
			cmp.Compare(*a.Lost, *b.Lost),
			cmp.Compare(a.TimeRange.Start, b.TimeRange.Start),
		)
	})
	return lost
}

// covers reports whether p keeps the data inside rng.
func covers(p retention.Protection, rng ranger.Range) bool {
	return p.Label == nil || slices.Contains(rng.Labels, *p.Label)
}

// clip returns the part of tr inside window, and false when there is none.
func clip(tr, window telem.TimeRange) (telem.TimeRange, bool) {
	tr.Start, tr.End = max(tr.Start, window.Start), min(tr.End, window.End)
	return tr, tr.Start < tr.End
}

// keptBefore returns the time before due that c keeps, and the part of it that only
// lost time keeps.
func keptBefore(
	c retention.Coverage,
	due telem.TimeStamp,
) (kept, lost []telem.TimeRange) {
	var held []telem.TimeRange
	for _, k := range c.Kept {
		tr, ok := clip(k.TimeRange, telem.TimeStampMin.Range(due))
		if !ok {
			continue
		}
		if k.Lost == nil {
			held = append(held, tr)
		} else {
			lost = append(lost, tr)
		}
	}
	kept = telem.MergeTimeRanges(slices.Concat(held, lost))
	return kept, telem.SubtractTimeRanges(telem.MergeTimeRanges(lost), held)
}
