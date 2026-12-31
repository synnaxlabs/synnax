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

// Fill is a span of stored data that a stream still owes its destination and that no
// position covers.
type Fill struct {
	// Channel is the data channel of the fill.
	Channel channel.Key
	// TimeRange holds every sample of the fill.
	TimeRange telem.TimeRange
}

// Taken is a fill that a reader took to send.
type Taken struct {
	Fill
	// Key tells the fill from a later one of the same span.
	Key uint64
}

// moveBack is a time that the position of a channel must go back to.
type moveBack struct {
	to  telem.TimeStamp
	key uint64
	// taken is set once a reader moved its position back.
	taken bool
}

// Fills holds the fills that a stream owes its destination, and the positions that must
// go back. It outlives a reader of the stream, so that the stream also sends the data
// that arrived late while it was stopped. Fills is safe for concurrent use, and holds
// its lock only for work in memory.
type Fills struct {
	mu sync.Mutex
	// started is false until Start or SetStart. Data stored before then is no part of
	// the stream.
	started bool
	// start is the time before which the stream sends nothing.
	start telem.TimeStamp
	// most is the most fills of all channels together, or zero for no such limit.
	most int
	// keys holds the data channels of the stream.
	keys set.Set[channel.Key]
	// pending holds the spans of the fills that no reader took, in time order. Those of
	// one channel neither touch nor overlap.
	pending map[channel.Key][]telem.TimeRange
	// taken holds the fills that a reader took and did not confirm, by key.
	taken map[uint64]Fill
	// back holds each move back that is not confirmed.
	back    map[channel.Key]moveBack
	nextKey uint64
}

// NewFills returns the Fills of a stream that has not started. It holds at most most
// fills, but at least one for each channel. Zero sets no limit on all of them together.
func NewFills(most int) *Fills {
	return &Fills{
		most:    most,
		pending: make(map[channel.Key][]telem.TimeRange),
		taken:   make(map[uint64]Fill),
		back:    make(map[channel.Key]moveBack),
	}
}

// Start sets the time before which the stream sends nothing, and replaces every fill
// with owed. It drops each move back.
func (f *Fills) Start(start telem.TimeStamp, owed ...Fill) {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.back)
	f.begin(start, owed)
}

// SetStart sets the time before which the stream sends nothing, and keeps the part of
// each fill from then on. It makes each of them pending again, as Restart does. No move
// back goes past start.
func (f *Fills) SetStart(start telem.TimeStamp) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.begin(start, toFills(f.all()))
	f.restartBack()
}

// begin starts the stream at start with the fills owed. f.mu must be held.
func (f *Fills) begin(start telem.TimeStamp, owed []Fill) {
	f.started, f.start = true, start
	clear(f.pending)
	clear(f.taken)
	for _, o := range owed {
		f.insert(f.pending, o)
	}
}

// Started reports whether Start or SetStart was called.
func (f *Fills) Started() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started
}

// Track sets the data channels of the stream, which share the limit of NewFills. It
// drops the fills and the move back of every other channel.
func (f *Fills) Track(keys channel.Keys) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = set.New(keys...)
	maps.DeleteFunc(f.pending, func(key channel.Key, _ []telem.TimeRange) bool {
		return !f.keys.Contains(key)
	})
	for key, spans := range f.pending {
		f.pending[key] = f.join(spans)
	}
	maps.DeleteFunc(f.taken, func(_ uint64, t Fill) bool {
		return !f.keys.Contains(t.Channel)
	})
	maps.DeleteFunc(f.back, func(key channel.Key, _ moveBack) bool {
		return !f.keys.Contains(key)
	})
}

// MoveBack makes the stream send again the samples of the channel with key from end on,
// and none from before its start. Call it when a delete or a loss leaves end as the end
// of what storage holds: storage does not report a sample from there on as late. It
// returns false, and does nothing, for a channel that is not tracked and before Start.
func (f *Fills) MoveBack(key channel.Key, end telem.TimeStamp) (noted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.started || !f.keys.Contains(key) {
		return false
	}
	to := max(end, f.start)
	if b, ok := f.back[key]; ok {
		to = min(to, b.to)
	}
	f.nextKey++
	f.back[key] = moveBack{to: to, key: f.nextKey}
	return true
}

// Lower returns positions with each channel moved back that is not confirmed since.
// Progress saved without it would skip samples after a restart.
func (f *Fills) Lower(
	positions map[channel.Key]telem.TimeStamp,
) map[channel.Key]telem.TimeStamp {
	f.mu.Lock()
	defer f.mu.Unlock()
	lowered := maps.Clone(positions)
	for key, b := range f.back {
		if pos, ok := lowered[key]; ok {
			lowered[key] = min(pos, b.to)
		}
	}
	return lowered
}

// TakeBack returns the positions that must go back, which a later TakeBack does not
// return again, and what ConfirmBack takes once the destination confirmed them.
func (f *Fills) TakeBack() (
	to map[channel.Key]telem.TimeStamp,
	taken map[channel.Key]uint64,
) {
	f.mu.Lock()
	defer f.mu.Unlock()
	to = make(map[channel.Key]telem.TimeStamp)
	taken = make(map[channel.Key]uint64)
	for key, b := range f.back {
		if b.taken {
			continue
		}
		to[key], taken[key] = b.to, b.key
		b.taken = true
		f.back[key] = b
	}
	return to, taken
}

// ConfirmBack drops each move back of a TakeBack that no later MoveBack replaced.
func (f *Fills) ConfirmBack(taken map[channel.Key]uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for channelKey, key := range taken {
		if f.back[channelKey].key == key {
			delete(f.back, channelKey)
		}
	}
}

// Add adds the part of fill from the start of the stream on, and reports whether that
// changed what the stream owes. It ignores a channel that is not tracked, and every
// fill before Start.
func (f *Fills) Add(fill Fill) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.started || !f.keys.Contains(fill.Channel) {
		return false
	}
	return f.insert(f.pending, fill)
}

// All returns every fill that is not confirmed, by channel and then by time. Fills of
// one channel neither touch nor overlap. Above 1,000 of them, or its share of the limit
// of NewFills, the two with the smallest gap are one fill that also holds the gap.
func (f *Fills) All() []Fill {
	f.mu.Lock()
	defer f.mu.Unlock()
	return toFills(f.all())
}

// all returns the spans of every fill that is not confirmed. f.mu must be held.
func (f *Fills) all() map[channel.Key][]telem.TimeRange {
	spans := make(map[channel.Key][]telem.TimeRange, len(f.pending))
	for key, pending := range f.pending {
		spans[key] = slices.Clone(pending)
	}
	for _, t := range f.taken {
		f.insert(spans, t)
	}
	return spans
}

// toFills returns a fill for each span, by channel and then by time, and never nil: an
// empty list is stored as one, never as null.
func toFills(spans map[channel.Key][]telem.TimeRange) []Fill {
	fills := make([]Fill, 0, len(spans))
	for _, key := range slices.Sorted(maps.Keys(spans)) {
		for _, tr := range spans[key] {
			fills = append(fills, Fill{Channel: key, TimeRange: tr})
		}
	}
	return fills
}

// insert adds the part of fill from f.start on to spans, and reports whether that
// changed them. f.mu must be held.
func (f *Fills) insert(spans map[channel.Key][]telem.TimeRange, fill Fill) bool {
	tr, held := fill.TimeRange, spans[fill.Channel]
	tr.Start = max(tr.Start, f.start)
	if tr.Start >= tr.End || slices.ContainsFunc(
		held,
		func(other telem.TimeRange) bool { return other.ContainsRange(tr) },
	) {
		return false
	}
	held = slices.DeleteFunc(held, func(other telem.TimeRange) bool {
		if other.Start > tr.End || tr.Start > other.End {
			return false
		}
		tr = tr.Union(other)
		return true
	})
	held = append(held, tr)
	slices.SortFunc(held, func(a, b telem.TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	spans[fill.Channel] = f.join(held)
	return true
}

// join joins the nearest spans of a channel while it has more than its share of the
// limit. spans must be in time order. f.mu must be held.
func (f *Fills) join(spans []telem.TimeRange) []telem.TimeRange {
	limit := maxFills
	if f.most > 0 {
		limit = min(limit, max(1, f.most/max(1, len(f.keys))))
	}
	for len(spans) > limit {
		spans = joinNearest(spans)
	}
	return spans
}

// joinNearest joins the two of spans that have the smallest gap. The spans must be in
// time order, and more than one.
func joinNearest(spans []telem.TimeRange) []telem.TimeRange {
	first := 0
	for i := range len(spans) - 1 {
		if spans[i+1].Start-spans[i].End < spans[first+1].Start-spans[first].End {
			first = i
		}
	}
	spans[first].End = spans[first+1].End
	return slices.Delete(spans, first+1, first+2)
}

// Restart makes every fill and move back that is not confirmed pending again. A Confirm
// of a fill taken before Restart does nothing.
func (f *Fills) Restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending = f.all()
	clear(f.taken)
	f.restartBack()
}

// restartBack makes each move back pending again, but none past f.start. f.mu must be
// held.
func (f *Fills) restartBack() {
	for key, b := range f.back {
		b.to, b.taken = max(b.to, f.start), false
		f.back[key] = b
	}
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
	for _, p := range toFills(f.pending) {
		pos, tr := positions[p.Channel], p.TimeRange
		behind = add(behind, p.Channel, tr.Start, min(tr.End, pos))
		ahead = add(ahead, p.Channel, max(tr.Start, pos), tr.End)
	}
	clear(f.pending)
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
