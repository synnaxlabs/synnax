// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package late keeps the stored data that reached a channel after a stream of its live
// samples went past, until the stream sends it. A stream sends its live samples in the
// order of time, so data written behind its position needs a list of its own.
package late

import (
	"cmp"
	"maps"
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// maxFills is the most fills of one channel. It bounds the scan of a late commit, which
// waits for it, and the size of each save.
const maxFills = 1000

// Taken is a fill that a reader took to send.
type Taken struct {
	Fill
	// Key tells the fill from a later one of the same span.
	Key uint64
}

// Fills holds the fills that a stream owes its destination. It outlives a reader of the
// stream, so that the stream also sends the data that arrived late while it was
// stopped. Fills is safe for concurrent use, and holds its lock only for work in
// memory.
type Fills struct {
	mu sync.Mutex
	// started is false until Start. Data stored before then is no part of the stream.
	started bool
	// start is the time before which the stream sends nothing.
	start telem.TimeStamp
	// keys holds the data channels of the stream.
	keys set.Set[channel.Key]
	// pending holds the fills that no reader took.
	pending []Fill
	// taken holds the fills that a reader took and did not confirm, by key.
	taken   map[uint64]Fill
	nextKey uint64
}

// NewFills returns the Fills of a stream that has not started.
func NewFills() *Fills { return &Fills{taken: make(map[uint64]Fill)} }

// Start sets the time before which the stream sends nothing, and replaces every fill
// with owed.
func (f *Fills) Start(start telem.TimeStamp, owed ...Fill) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started, f.start = true, start
	f.pending = nil
	clear(f.taken)
	for _, o := range owed {
		f.pending, _ = f.insert(f.pending, o)
	}
}

// Started reports whether Start was called.
func (f *Fills) Started() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started
}

// Track sets the data channels of the stream. It drops the fills of every other
// channel.
func (f *Fills) Track(keys channel.Keys) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = set.New(keys...)
	f.pending = slices.DeleteFunc(f.pending, func(p Fill) bool {
		return !f.keys.Contains(p.Channel)
	})
	maps.DeleteFunc(f.taken, func(_ uint64, t Fill) bool {
		return !f.keys.Contains(t.Channel)
	})
}

// Add adds the part of fill from the start of the stream on, and reports whether that
// changed what the stream owes. It ignores a channel that is not tracked, and every
// fill before Start.
func (f *Fills) Add(fill Fill) (changed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.started || !f.keys.Contains(fill.Channel) {
		return false
	}
	f.pending, changed = f.insert(f.pending, fill)
	return changed
}

// All returns every fill that is not confirmed, by channel and then by time. Fills of
// one channel neither touch nor overlap. Above 1,000 of them, the two with the smallest
// gap are one fill that also holds the gap.
func (f *Fills) All() []Fill {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.all()
}

// all is All. f.mu must be held.
func (f *Fills) all() []Fill {
	// An empty list is stored as one, never as null.
	fills := append([]Fill{}, f.pending...)
	for _, t := range f.taken {
		fills, _ = f.insert(fills, t)
	}
	slices.SortFunc(fills, func(a, b Fill) int {
		return cmp.Or(
			cmp.Compare(a.Channel, b.Channel),
			cmp.Compare(a.TimeRange.Start, b.TimeRange.Start),
		)
	})
	return fills
}

// insert returns fills with the part of fill from f.start on, and whether that changed
// them. It joins the spans of a channel that touch or overlap, and the nearest two
// above maxFills. f.mu must be held.
func (f *Fills) insert(fills []Fill, fill Fill) ([]Fill, bool) {
	fill.TimeRange.Start = max(fill.TimeRange.Start, f.start)
	if fill.TimeRange.Start >= fill.TimeRange.End {
		return fills, false
	}
	for _, other := range fills {
		if other.Channel == fill.Channel &&
			other.TimeRange.ContainsRange(fill.TimeRange) {
			return fills, false
		}
	}
	fills = slices.DeleteFunc(fills, func(other Fill) bool {
		if other.Channel != fill.Channel ||
			other.TimeRange.Start > fill.TimeRange.End ||
			fill.TimeRange.Start > other.TimeRange.End {
			return false
		}
		fill.TimeRange = fill.TimeRange.Union(other.TimeRange)
		return true
	})
	fills = append(fills, fill)
	if joined, ok := joinNearest(fills, fill.Channel); ok {
		// The joined span replaces both of its parts.
		fills, _ = f.insert(fills, joined)
	}
	return fills, true
}

// joinNearest returns one fill over the two fills of the channel with key that have the
// smallest gap, and false when the channel has at most maxFills. The fills of the
// channel must neither touch nor overlap.
func joinNearest(fills []Fill, key channel.Key) (Fill, bool) {
	if len(fills) <= maxFills {
		return Fill{}, false
	}
	spans := make([]telem.TimeRange, 0, len(fills))
	for _, fill := range fills {
		if fill.Channel == key {
			spans = append(spans, fill.TimeRange)
		}
	}
	if len(spans) <= maxFills {
		return Fill{}, false
	}
	slices.SortFunc(spans, func(a, b telem.TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	first := 0
	for i := range len(spans) - 1 {
		if spans[i+1].Start-spans[i].End < spans[first+1].Start-spans[first].End {
			first = i
		}
	}
	return Fill{Channel: key, TimeRange: spans[first].Union(spans[first+1])}, true
}

// Restart makes every fill that is not confirmed pending again. A Confirm of a fill
// taken before Restart does nothing.
func (f *Fills) Restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending = f.all()
	clear(f.taken)
}

// Take returns the pending fills, which a later Take does not return again. It cuts
// each one at the position of its channel, into the part behind and the part ahead. All
// of the fill of a channel with no position is ahead.
func (f *Fills) Take(
	positions map[channel.Key]telem.TimeStamp,
) (behind, ahead []Taken) {
	f.mu.Lock()
	defer f.mu.Unlock()
	add := func(to []Taken, key channel.Key, start, end telem.TimeStamp) []Taken {
		if start >= end {
			return to
		}
		fill := Fill{Channel: key, TimeRange: telem.TimeRange{Start: start, End: end}}
		f.nextKey++
		f.taken[f.nextKey] = fill
		return append(to, Taken{Fill: fill, Key: f.nextKey})
	}
	for _, p := range f.pending {
		pos, tr := positions[p.Channel], p.TimeRange
		behind = add(behind, p.Channel, tr.Start, min(tr.End, pos))
		ahead = add(ahead, p.Channel, max(tr.Start, pos), tr.End)
	}
	f.pending = nil
	return behind, ahead
}

// Confirm drops the part before through of each fill in through, by key.
func (f *Fills) Confirm(through map[uint64]telem.TimeStamp) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, ts := range through {
		t, ok := f.taken[key]
		if !ok {
			continue
		}
		if t.TimeRange.Start = max(t.TimeRange.Start, ts); ts >= t.TimeRange.End {
			delete(f.taken, key)
			continue
		}
		f.taken[key] = t
	}
}

// ConfirmFrom drops the part from the time in from on of each fill in from, by key.
func (f *Fills) ConfirmFrom(from map[uint64]telem.TimeStamp) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, ts := range from {
		t, ok := f.taken[key]
		if !ok {
			continue
		}
		if t.TimeRange.End = min(t.TimeRange.End, ts); ts <= t.TimeRange.Start {
			delete(f.taken, key)
			continue
		}
		f.taken[key] = t
	}
}
