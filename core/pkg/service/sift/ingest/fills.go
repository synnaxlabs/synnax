// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest

import (
	"cmp"
	"maps"
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Fill is a span of stored data that Sift has not confirmed and that no position
// covers.
type Fill struct {
	// Channel is the channel of the data. An index stands for every channel on it.
	Channel channel.Key
	// TimeRange holds every sample of the fill.
	TimeRange telem.TimeRange
}

// takenFill is a fill that a reader took to send. Its id tells it from a later fill of
// the same span.
type takenFill struct {
	Fill
	id uint64
}

// Fills holds the fills that a stream owes Sift. It outlives an Engine, so that a
// stream also sends the data that arrived late while it was stopped. Fills is safe for
// concurrent use, and holds its lock only for work in memory.
type Fills struct {
	mu sync.Mutex
	// started is false until Start. Data stored before then is no part of the stream.
	started bool
	// start is the time before which the stream sends nothing.
	start telem.TimeStamp
	// indexes maps each data channel of the stream to its index, or to 0.
	indexes map[channel.Key]channel.Key
	// keys holds each key of indexes and each index.
	keys set.Set[channel.Key]
	// pending holds the fills that no reader took.
	pending []Fill
	// taken holds the fills that a reader took and Sift has not confirmed, by id.
	taken  map[uint64]Fill
	nextID uint64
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

// Track sets the data channels of the stream, each with its index, or 0 when it has
// none. It drops the fills of every other channel.
func (f *Fills) Track(indexes map[channel.Key]channel.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.indexes = maps.Clone(indexes)
	f.keys = make(set.Set[channel.Key], len(indexes))
	for key, index := range indexes {
		f.keys.Add(key)
		if index != 0 {
			f.keys.Add(index)
		}
	}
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

// All returns every fill that Sift has not confirmed, by channel and then by time.
// Fills of one channel neither touch nor overlap.
func (f *Fills) All() []Fill {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.all()
}

// all is All. f.mu must be held.
func (f *Fills) all() []Fill {
	fills := slices.Clone(f.pending)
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
// them. It joins the spans of a channel that touch or overlap, and leaves out a data
// channel where its index has the same span. f.mu must be held.
func (f *Fills) insert(fills []Fill, fill Fill) ([]Fill, bool) {
	fill.TimeRange.Start = max(fill.TimeRange.Start, f.start)
	if fill.TimeRange.Start >= fill.TimeRange.End {
		return fills, false
	}
	for _, other := range fills {
		if f.covers(other, fill) {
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
	fills = slices.DeleteFunc(fills, func(other Fill) bool {
		return f.covers(fill, other)
	})
	return append(fills, fill), true
}

// covers reports whether a send of outer also sends inner. f.mu must be held.
func (f *Fills) covers(outer, inner Fill) bool {
	return (outer.Channel == inner.Channel ||
		outer.Channel == f.indexes[inner.Channel]) &&
		outer.TimeRange.Start <= inner.TimeRange.Start &&
		outer.TimeRange.End >= inner.TimeRange.End
}

// restart makes every fill that Sift has not confirmed pending again. A confirm of a
// fill taken before restart does nothing.
func (f *Fills) restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending = f.all()
	clear(f.taken)
}

// take returns the pending fills, which a later take does not return again.
func (f *Fills) take() []takenFill {
	f.mu.Lock()
	defer f.mu.Unlock()
	taken := make([]takenFill, len(f.pending))
	for i, p := range f.pending {
		f.nextID++
		taken[i] = takenFill{Fill: p, id: f.nextID}
		f.taken[f.nextID] = p
	}
	f.pending = nil
	return taken
}

// confirm drops the part before through of each fill in through, by id.
func (f *Fills) confirm(through map[uint64]telem.TimeStamp) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, ts := range through {
		t, ok := f.taken[id]
		if !ok {
			continue
		}
		if t.TimeRange.Start = max(t.TimeRange.Start, ts); ts >= t.TimeRange.End {
			delete(f.taken, id)
			continue
		}
		f.taken[id] = t
	}
}
