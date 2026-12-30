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
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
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
	// Channel is the data channel of the fill.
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

// moveBack is a time that the position of a channel must go back to.
type moveBack struct {
	to telem.TimeStamp
	id uint64
	// taken is set once a reader moved its position back.
	taken bool
}

// Fills holds the fills that a stream owes Sift, and the positions that must go back.
// It outlives an Engine, so that a stream also sends the data that arrived late while
// it was stopped. Fills is safe for concurrent use, and holds its lock only for work in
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
	// taken holds the fills that a reader took and Sift has not confirmed, by id.
	taken map[uint64]Fill
	// back holds each move back that Sift has not confirmed.
	back   map[channel.Key]moveBack
	nextID uint64
}

// NewFills returns the Fills of a stream that has not started.
func NewFills() *Fills {
	return &Fills{
		taken: make(map[uint64]Fill),
		back:  make(map[channel.Key]moveBack),
	}
}

// Start sets the time before which the stream sends nothing, and replaces every fill
// with owed. It drops each move back.
func (f *Fills) Start(start telem.TimeStamp, owed ...Fill) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started, f.start = true, start
	f.pending = nil
	clear(f.taken)
	clear(f.back)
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

// Track sets the data channels of the stream. It drops the fills and the move back of
// every other channel.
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
	f.nextID++
	f.back[key] = moveBack{to: to, id: f.nextID}
	return true
}

// Lower returns positions with each channel moved back that Sift has not confirmed
// since. Progress saved without it would skip samples after a restart.
func (f *Fills) Lower(positions Positions) Positions {
	f.mu.Lock()
	defer f.mu.Unlock()
	back := make(Positions, len(f.back))
	for key, b := range f.back {
		back[key] = b.to
	}
	lowered := maps.Clone(positions)
	back.lower(lowered)
	return lowered
}

// takeBack returns the positions that must go back, which a later takeBack does not
// return again, and the id of each one.
func (f *Fills) takeBack() (to Positions, ids map[channel.Key]uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	to, ids = make(Positions), make(map[channel.Key]uint64)
	for key, b := range f.back {
		if b.taken {
			continue
		}
		to[key], ids[key] = b.to, b.id
		b.taken = true
		f.back[key] = b
	}
	return to, ids
}

// confirmBack drops each move back in ids that no later one replaced.
func (f *Fills) confirmBack(ids map[channel.Key]uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, id := range ids {
		if f.back[key].id == id {
			delete(f.back, key)
		}
	}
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

// restart makes every fill and move back that Sift has not confirmed pending again. A
// confirm of a fill taken before restart does nothing.
func (f *Fills) restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending = f.all()
	clear(f.taken)
	for key, b := range f.back {
		b.taken = false
		f.back[key] = b
	}
}

// take returns the pending fills, which a later take does not return again. It cuts
// each one at the position of its channel, into the part behind and the part ahead. All
// of the fill of a channel with no position is ahead.
func (f *Fills) take(positions Positions) (behind, ahead []takenFill) {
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
		pos, tr := positions[p.Channel], p.TimeRange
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
	flow    flow
	channel channel.Channel
	// next is the time before which the reader sent the fill.
	next telem.TimeStamp
}

// moveBack moves back the positions that a delete or a loss made wrong, and those of
// the
// sender.
func (r *reader) moveBack(ctx context.Context) error {
	back, ids := r.engine.cfg.Fills.takeBack()
	if len(back) == 0 {
		return nil
	}
	back.lower(r.sent)
	for key := range back {
		// A sample can be stored before the next live one, which then must not
		// continue the last one. An unsent end already stops that, and fillGap still
		// needs it.
		if !r.ends[key].unsent {
			delete(r.ends, key)
		}
	}
	maps.Copy(r.back, ids)
	return r.emit(ctx, batch{back: back})
}

// takeFills queues the part of each pending fill behind the position of the reader, and
// returns the part ahead of it. Right after, the caller must read storage from the
// positions on, which sends the part ahead. A live sample can move a position past
// stored data that no read has sent, so nothing else is sure to send it. Storage
// reports a commit after it shows it, so a read can already have sent a part behind.
// Sift then gets the same values twice, and keeps one.
func (r *reader) takeFills() (ahead []takenFill) {
	behind, ahead := r.engine.cfg.Fills.take(r.sent)
	for _, t := range behind {
		f, ch := r.engine.source(t.Channel)
		r.fills = append(r.fills, queuedFill{
			takenFill: t,
			flow:      f,
			channel:   ch,
			next:      t.TimeRange.Start,
		})
	}
	return ahead
}

// source returns the channel with key and its flow. The engine must send the channel.
func (e *Engine) source(key channel.Key) (flow, channel.Channel) {
	for _, f := range e.flows {
		for _, ch := range f.channels {
			if ch.Key() == key {
				return f, ch
			}
		}
	}
	panic(fmt.Sprintf("the engine does not send channel %d", key))
}

// sendFills sends the stored samples of the queued fills for up to one checkpoint
// interval and maxFillWindow, but always at least one read of them. It returns, by the
// id of each fill, the time before which the reader sent it since the last sendFills.
// It moves no position.
func (r *reader) sendFills(
	ctx context.Context,
) (map[uint64]telem.TimeStamp, error) {
	end := time.Now().Add(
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
		if paused || time.Now().After(end) {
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
	from := Positions{q.Channel: q.next}
	return r.engine.read(
		ctx,
		[]channel.Channel{q.channel},
		telem.TimeRange{Start: q.next, End: q.TimeRange.End},
		func(fr keyed, through telem.TimeStamp) error {
			if err := encode(
				r.configID,
				q.flow,
				fr,
				from,
				through,
				func(b batch) error {
					b.advance(from)
					return r.emitFill(ctx, b)
				},
			); err != nil {
				return err
			}
			q.next = through
			if time.Now().After(end) {
				return errFillWindow
			}
			return nil
		},
	)
}

// emitFill hands the requests of b to the sender. It moves no position, because the
// values of a fill can precede values that are still to send.
func (r *reader) emitFill(ctx context.Context, b batch) error {
	if len(b.requests) == 0 {
		return nil
	}
	return r.emit(ctx, batch{requests: b.requests, samples: b.samples})
}
