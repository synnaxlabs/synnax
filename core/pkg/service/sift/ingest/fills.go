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
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// maxFills is the most fills of one channel. It bounds the scan of a late commit, which
// waits for it, and the size of each save.
const maxFills = 1000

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
// Fills of one channel neither touch nor overlap. Above 1,000 of them, the two with the
// smallest gap are one fill that also holds the gap.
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
// them. It joins the spans of a channel that touch or overlap, and the nearest two
// above maxFills. It leaves out a data channel where its index has the same span. f.mu
// must be held.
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

// take returns the pending fills, which a later take does not return again. It cuts
// each one at the time that position returns for it, into the part behind and the part
// ahead.
func (f *Fills) take(
	position func(Fill) telem.TimeStamp,
) (behind, ahead []takenFill) {
	f.mu.Lock()
	defer f.mu.Unlock()
	add := func(to []takenFill, key channel.Key, start, end telem.TimeStamp) []takenFill {
		if start >= end {
			return to
		}
		fill := Fill{Channel: key, TimeRange: telem.TimeRange{Start: start, End: end}}
		f.nextID++
		f.taken[f.nextID] = fill
		return append(to, takenFill{Fill: fill, id: f.nextID})
	}
	for _, p := range f.pending {
		pos, tr := position(p), p.TimeRange
		behind = add(behind, p.Channel, tr.Start, min(tr.End, pos))
		ahead = add(ahead, p.Channel, max(tr.Start, pos), tr.End)
	}
	f.pending = nil
	return behind, ahead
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

// maxFillWindow is the longest that a reader sends fills at one checkpoint, so that a
// long fill does not hold back the live samples. It sends the rest at later
// checkpoints.
const maxFillWindow = time.Second

// errFillWindow ends the read of a fill once the time to send fills is over.
var errFillWindow = errors.New("the time to send fills is over")

// queuedFill is a fill that a reader still sends.
type queuedFill struct {
	takenFill
	flow     flow
	channels []channel.Channel
	// next is the time before which the reader sent the fill.
	next telem.TimeStamp
}

// takeFills queues the part of each pending fill behind the position of the reader, and
// returns the part ahead of it. Right after, the caller must read storage from the
// positions on, which sends the part ahead. A live sample can move a position past
// stored data that no read has sent, so nothing else is sure to send it. Storage
// reports a commit after it shows it, so a read can already have sent a part behind.
// Sift then gets the same values twice, and keeps one.
func (r *reader) takeFills() (ahead []takenFill) {
	behind, ahead := r.engine.cfg.Fills.take(func(f Fill) telem.TimeStamp {
		flow, channels := r.engine.fillSource(f.Channel)
		if len(channels) == 0 {
			// The engine left the channel out, so nothing of the fill is behind.
			return 0
		}
		if flow.timed() {
			return r.sent[f.Channel]
		}
		return r.sent[flow.index.Key()]
	})
	for _, t := range behind {
		f, channels := r.engine.fillSource(t.Channel)
		r.fills = append(r.fills, queuedFill{
			takenFill: t,
			flow:      f,
			channels:  channels,
			next:      t.TimeRange.Start,
		})
	}
	return ahead
}

// fillSource returns the flow and the channels that a fill of key sends. It returns no
// channel when the engine left the channel out.
func (e *Engine) fillSource(key channel.Key) (flow, []channel.Channel) {
	for _, f := range e.flows {
		if !f.timed() && f.index.Key() == key {
			return f, f.channels
		}
		for i, ch := range f.channels {
			if ch.Key() == key {
				return f, f.channels[i : i+1]
			}
		}
	}
	return flow{}, nil
}

// sendFills sends the stored samples of the queued fills for up to one checkpoint
// interval and maxFillWindow, but always at least one read of them. It returns, by the
// id of each fill, the time before which the reader sent it since the last sendFills.
// It moves no position.
func (r *reader) sendFills(
	ctx context.Context,
) (map[uint64]telem.TimeStamp, error) {
	end := r.engine.cfg.Clock.Now().Add(
		min(maxFillWindow, r.engine.cfg.CheckpointInterval.Duration()),
	)
	for len(r.fills) > 0 {
		q := &r.fills[0]
		err := r.sendFill(ctx, q, end)
		paused := errors.Is(err, errFillWindow)
		if err != nil && !paused {
			return nil, err
		}
		if paused && q.next < q.TimeRange.End {
			r.filled[q.id] = q.next
			break
		}
		r.filled[q.id] = q.TimeRange.End
		r.fills = r.fills[1:]
		if paused || r.engine.cfg.Clock.Now().After(end) {
			break
		}
	}
	filled := r.filled
	r.filled = make(map[uint64]telem.TimeStamp)
	return filled, nil
}

// sendFill sends the stored samples of q from q.next on, and moves q.next past them. It
// returns errFillWindow after the first read that ends after end.
func (r *reader) sendFill(ctx context.Context, q *queuedFill, end time.Time) error {
	tr := telem.TimeRange{Start: q.next, End: q.TimeRange.End}
	moved := func(next telem.TimeStamp) error {
		q.next = next
		if r.engine.cfg.Clock.Now().After(end) {
			return errFillWindow
		}
		return nil
	}
	if q.flow.timed() {
		from := map[channel.Key]telem.TimeStamp{q.Channel: q.next}
		return r.engine.readTimed(
			ctx,
			q.channels,
			tr,
			func(fr keyed, through telem.TimeStamp) error {
				if err := encodeTimed(
					r.configID,
					q.flow,
					fr.without(q.channels, func(clock channel.Key) bool {
						return clock == 0
					}),
					from,
					through,
					func(b batch) error {
						b.advance(from)
						return r.emitFill(ctx, b)
					},
				); err != nil {
					return err
				}
				return moved(through)
			},
		)
	}
	index := q.flow.index.Key()
	return r.engine.read(ctx, q.flow, q.channels, tr, func(fr framer.Frame) error {
		if err := encode(
			r.configID,
			q.flow,
			newKeyed(fr).without(q.channels, func(clock channel.Key) bool {
				return clock != 0 && clock != index
			}),
			q.next,
			func(b batch) error { return r.emitFill(ctx, b) },
		); err != nil {
			return err
		}
		return moved(timeRange(fr.Get(index).Series).End)
	})
}

// emitFill hands the requests of b to the sender. It moves no position and no time of a
// last value, because the values of a fill can precede values that are still to send.
func (r *reader) emitFill(ctx context.Context, b batch) error {
	if len(b.requests) == 0 {
		return nil
	}
	return r.emit(ctx, batch{requests: b.requests, samples: b.samples})
}

// without returns k without the series of channels whose clock drop reports. A channel
// that moved to another clock holds such series from before the move, and a fill on its
// clock of today does not stand for them.
func (k keyed) without(
	channels []channel.Channel,
	drop func(clock channel.Key) bool,
) keyed {
	rest := maps.Clone(k)
	for _, ch := range channels {
		rest[ch.Key()] = slices.DeleteFunc(
			slices.Clone(k[ch.Key()]),
			func(s telem.Series) bool { return drop(channel.Key(s.Clock)) },
		)
	}
	return rest
}
