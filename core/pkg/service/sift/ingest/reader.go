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
	"context"
	"maps"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// batchBuffer is how many batches a reader holds for its sender. A stop sends them all.
const batchBuffer = 8

// checkpoint is what a sender saves once Sift confirms every batch before it.
type checkpoint struct {
	// cleared holds the marked channels whose stored values are all sent.
	cleared marks
	// idle is the last time the reader had handed over every live sample it received.
	idle telem.TimeStamp
	// always reports the checkpoint though nothing changed.
	always bool
}

// reader reads samples for one attempt and hands them to the sender of the attempt. It
// tracks the positions it handed over, which the sender confirms later. A reader is not
// safe for concurrent use.
type reader struct {
	engine   *Engine
	out      chan<- batch
	configID string
	// sent holds the position of each index after the last batch.
	sent Positions
	// values holds, for each data channel, the time after its last value.
	values map[channel.Key]telem.TimeStamp
	// ends holds, for each index, the alignment after the last live sample.
	ends map[channel.Key]telem.Alignment
	// marks holds the channels whose stored values the reader must still send, and
	// fresh holds the ones that no batch carried yet.
	marks, fresh marks
	// holds holds, for each marked channel, the alignment after its last live value.
	// The reader keeps the mark until storage reaches it, as a writer can commit long
	// after its frame streams. A zero alignment holds values that streamed before their
	// stamps, until a later value of the channel streams at its stamp: storage places
	// or drops the early values before it stores that one.
	holds map[channel.Key]telem.Alignment
	// dropped holds, for each index, the time after the last stamp of the live frames
	// that the reader did not send. A writer commits after its frame streams, so
	// storage can hold them only after the reader reads it. Until the position of the
	// index reaches it, the reader sends the live frames of the index from storage, and
	// reports no live position.
	dropped Positions
	// live is set once the reader sends live samples.
	live bool
	// idle is the last time a live reader had sent every sample it received.
	idle telem.TimeStamp
	// last is the time of the last checkpoint.
	last time.Time
}

// newReader returns a reader that starts from p, with the ingestion config id.
func newReader(e *Engine, p *progress, id string, out chan<- batch) *reader {
	r := &reader{
		engine:   e,
		out:      out,
		configID: id,
		sent:     maps.Clone(p.confirmed),
		values:   maps.Clone(p.confirmedValues),
		ends:     make(map[channel.Key]telem.Alignment),
		marks:    make(marks),
		fresh:    make(marks),
		holds:    maps.Clone(p.holds),
		dropped:  maps.Clone(p.dropped),
		last:     time.Now(),
	}
	for index, keys := range p.unindexed {
		r.marks[index] = maps.Clone(keys)
	}
	return r
}

// run runs read and closes out when it ends.
func (r *reader) run(
	ctx context.Context,
	read func(context.Context, *reader) error,
) error {
	defer close(r.out)
	return read(ctx, r)
}

// upload reads the stored samples in tr.
func (r *reader) upload(ctx context.Context, tr telem.TimeRange) error {
	for _, f := range r.engine.flows {
		key := f.index.Key()
		if r.sent[key] >= tr.End {
			continue
		}
		if err := r.engine.read(
			ctx,
			f,
			f.channels,
			telem.TimeRange{Start: r.sent[key], End: tr.End},
			func(fr framer.Frame) error {
				if err := r.send(ctx, f, newKeyed(fr)); err != nil {
					return err
				}
				return r.maybeCheckpoint(ctx)
			},
		); err != nil {
			return err
		}
		if err := r.emit(ctx, batch{index: key, next: tr.End}); err != nil {
			return err
		}
		r.sent[key] = tr.End
	}
	return r.checkpoint(ctx, true)
}

// stream catches up from storage until a pass is short, then reads live samples until
// ctx ends.
func (r *reader) stream(ctx context.Context, l *live) (err error) {
	if err := l.ready(ctx); err != nil {
		return err
	}
	var frames <-chan framer.Frame
	defer func() { r.arriveDropped(l.drop(frames)) }()
	if err := r.catchUpUntilShort(ctx, l); err != nil {
		return err
	}
	frames, dropped := l.forward()
	r.arriveDropped(dropped)
	if err := r.catchUp(ctx, l); err != nil {
		return err
	}
	r.live = true
	ticker := time.NewTicker(r.engine.cfg.CheckpointInterval.Duration())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if len(frames) == 0 {
				r.idle = telem.Now()
			}
			if err := r.catchUpStored(ctx, l); err != nil {
				return err
			}
			if err := r.checkpoint(ctx, false); err != nil {
				return err
			}
		case fr, ok := <-frames:
			if !ok {
				return r.fallBehind(ctx, l.err())
			}
			if err := r.sendFrame(ctx, fr); err != nil {
				return err
			}
		}
	}
}

// catchUpUntilShort catches up from storage until a pass takes less than the handoff
// window.
func (r *reader) catchUpUntilShort(ctx context.Context, l *live) error {
	for {
		start := time.Now()
		if err := r.catchUp(ctx, l); err != nil {
			return err
		}
		if time.Since(start) < handoffWindow {
			return nil
		}
	}
}

// catchUp sends the stored samples of every flow from its sent position.
func (r *reader) catchUp(ctx context.Context, l *live) error {
	for _, f := range r.engine.flows {
		if err := r.catchUpFlow(ctx, l, f, telem.TimeStampMax); err != nil {
			return err
		}
	}
	return nil
}

// catchUpStored sends the stored samples of each flow from its position, and forgets
// the dropped frames of each index that it sent past. A writer that only persists
// streams nothing, so only this read sends its samples when no live frame follows.
func (r *reader) catchUpStored(ctx context.Context, l *live) error {
	for _, f := range r.engine.flows {
		if err := r.catchUpFlow(ctx, l, f, telem.TimeStampMax); err != nil {
			return err
		}
		r.closeDropped(f.index.Key())
	}
	return nil
}

// closeDropped forgets the dropped frames of index once the reader sent past them, and
// reports whether it holds none.
func (r *reader) closeDropped(index channel.Key) bool {
	end, ok := r.dropped[index]
	if ok && r.sent[index] >= end {
		delete(r.dropped, index)
		return true
	}
	return !ok
}

// catchUpFlow sends the stored samples of f from its sent position to end.
func (r *reader) catchUpFlow(
	ctx context.Context,
	l *live,
	f flow,
	end telem.TimeStamp,
) error {
	return r.engine.read(
		ctx,
		f,
		f.channels,
		telem.TimeRange{Start: r.sent[f.index.Key()], End: end},
		func(fr framer.Frame) error {
			r.arriveDropped(l.take())
			k := newKeyed(fr)
			// A later value of a marked channel would move the reader past its
			// earlier ones.
			if r.carriesMarked(f, k) {
				if err := r.sendMarked(ctx, f); err != nil {
					return err
				}
			}
			if err := r.send(ctx, f, k); err != nil {
				return err
			}
			return r.maybeCheckpoint(ctx)
		},
	)
}

// sendFrame sends a live frame on every flow, then hands over its marks and a
// checkpoint when one is due.
func (r *reader) sendFrame(ctx context.Context, fr framer.Frame) error {
	// Marking every flow first keeps the marks of a frame that fails to send.
	var (
		k = newKeyed(fr)
		a = make(arrivals)
	)
	a.add(r.engine.flows, k)
	r.arrive(a)
	for _, f := range r.engine.flows {
		if err := r.sendLive(ctx, f, k); err != nil {
			return err
		}
	}
	if len(r.fresh) > 0 {
		if err := r.emit(ctx, batch{}); err != nil {
			return err
		}
	}
	return r.maybeCheckpoint(ctx)
}

// arrive marks the channels of a whose values in a only storage can send, by the
// positions of r, and holds each mark until storage reaches its values.
func (r *reader) arrive(a arrivals) {
	m := a.unsent(r.sent, r.values)
	for index, channels := range a {
		for key, v := range channels {
			if m[index].Contains(key) {
				r.holds[key] = max(r.holds[key], v.end)
			} else if end, held := r.holds[key]; held && end == 0 {
				r.holds[key] = v.end
			}
		}
	}
	r.mark(m)
}

// arriveDropped arrives a, the arrivals of frames that the reader did not send, and
// keeps the end of their stamps past the position of each index, so that the reader
// sends them once storage holds them.
func (r *reader) arriveDropped(a arrivals) {
	r.arrive(a)
	for index, channels := range a {
		for _, v := range channels {
			if !v.unstamped && v.last >= r.sent[index] {
				r.dropped[index] = max(r.dropped[index], v.last+1)
			}
		}
	}
}

// release ends the hold of each channel whose live values storage holds.
func (r *reader) release(ctx context.Context) error {
	for key, end := range r.holds {
		if end == 0 {
			continue
		}
		stored, err := r.engine.storedThrough(ctx, key, end)
		if err != nil {
			return err
		}
		if stored {
			delete(r.holds, key)
		}
	}
	return nil
}

// mark marks the channels in m.
func (r *reader) mark(m marks) {
	for index, keys := range m {
		for key := range keys {
			if r.marks.mark(index, key) {
				r.fresh.mark(index, key)
			}
		}
	}
}

// emit hands b to the sender, with the fresh marks. It hands over nothing once ctx
// ends.
func (r *reader) emit(ctx context.Context, b batch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.live = r.live && len(r.dropped) == 0
	if len(r.fresh) > 0 {
		b.marked = r.fresh
	}
	select {
	case r.out <- b:
	case <-ctx.Done():
		return ctx.Err()
	}
	// The sender owns the marks now.
	if b.marked != nil {
		r.fresh = make(marks)
	}
	return nil
}

// send sends the samples of f in fr from the position of its index, and moves the
// position past them.
func (r *reader) send(ctx context.Context, f flow, fr keyed) error {
	key := f.index.Key()
	return r.encode(ctx, f, fr, r.sent[key], key)
}

// encode sends the samples of f in fr at or after from. It moves the position of index,
// or of no index when index is 0.
func (r *reader) encode(
	ctx context.Context,
	f flow,
	fr keyed,
	from telem.TimeStamp,
	index channel.Key,
) error {
	return encode(r.configID, f, fr, from, func(b batch) error {
		if index == 0 && len(b.requests) == 0 {
			return nil
		}
		b.index = index
		if err := r.emit(ctx, b); err != nil {
			return err
		}
		if index != 0 {
			r.sent[index] = b.next
		}
		b.advance(r.values)
		return nil
	})
}

func (r *reader) maybeCheckpoint(ctx context.Context) error {
	if time.Since(r.last) < r.engine.cfg.CheckpointInterval.Duration() {
		return nil
	}
	return r.checkpoint(ctx, false)
}

// checkpoint sends the stored values of the marked channels, then asks the sender to
// wait for Sift to confirm every batch so far. Unless always is set, the sender reports
// nothing when nothing changed.
func (r *reader) checkpoint(ctx context.Context, always bool) error {
	r.last = time.Now()
	// A release before the reads lets them send the values that it found stored.
	if err := r.release(ctx); err != nil {
		return err
	}
	for _, f := range r.engine.flows {
		if err := r.sendMarked(ctx, f); err != nil {
			return err
		}
	}
	cleared, err := r.unmark(ctx)
	if err != nil {
		return err
	}
	return r.emit(ctx, batch{checkpoint: &checkpoint{
		cleared: cleared,
		idle:    r.idle,
		always:  always,
	}})
}

// fallBehind asks for a checkpoint before it returns err. When err is errBehind, every
// sample sent precedes the first one lost, so the next attempt reads from storage
// without sending any value twice.
func (r *reader) fallBehind(ctx context.Context, err error) error {
	if !errors.Is(err, errBehind) {
		return err
	}
	return errors.Combine(r.checkpoint(ctx, false), err)
}

// sendLive sends the samples of f in a live frame. When the frame does not continue the
// last live samples of f, as after a frame the relay dropped or a write the streamer
// missed while it opened, the frame and each later one wait as dropped frames, and
// sendLive reads storage once at once.
func (r *reader) sendLive(ctx context.Context, f flow, fr keyed) error {
	key := f.index.Key()
	series := fr[key]
	if len(series) == 0 {
		return nil
	}
	var gap, last telem.TimeStamp
	for _, s := range series {
		if s.Len() > 0 {
			last = max(last, s.ValueAt[telem.TimeStamp](-1))
		}
		end, ok := r.ends[key]
		sameDomain := ok && s.Alignment.DomainIndex() == end.DomainIndex()
		if !sameDomain || s.Alignment.SampleIndex() > end.SampleIndex() {
			gap = max(gap, s.ValueAt[telem.TimeStamp](0))
		}
		if next := s.Alignment.AddSamples(uint32(s.Len())); !sameDomain || next > end {
			r.ends[key] = next
		}
	}
	if !r.closeDropped(key) {
		r.dropped[key] = max(r.dropped[key], last+1)
		return nil
	}
	gapped := gap > r.sent[key]
	// A later value of a marked channel would move the reader past its earlier ones.
	if gapped || r.carriesMarked(f, fr) {
		if err := r.sendMarked(ctx, f); err != nil {
			return err
		}
	}
	if !gapped {
		return r.send(ctx, f, fr)
	}
	// Storage stores the frames of an index in the order they stream, so once it holds
	// this frame, it holds each earlier one that it will ever store.
	r.dropped[key] = last + 1
	if err := r.engine.read(
		ctx,
		f,
		f.channels,
		telem.TimeRange{Start: r.sent[key], End: telem.TimeStampMax},
		func(stored framer.Frame) error {
			return r.send(ctx, f, newKeyed(stored))
		},
	); err != nil {
		return err
	}
	r.closeDropped(key)
	return nil
}

// carriesMarked reports whether fr holds a value of a marked channel of f.
func (r *reader) carriesMarked(f flow, fr keyed) bool {
	for key := range r.marks[f.index.Key()] {
		if len(fr[key]) > 0 {
			return true
		}
	}
	return false
}

// sendMarked sends the stored values of each channel of f that arrived without its
// index, from its last value sent to the index position. It sends no other channel, so
// Sift gets no value twice.
func (r *reader) sendMarked(ctx context.Context, f flow) error {
	keys := r.marks[f.index.Key()]
	end := r.sent[f.index.Key()]
	for _, ch := range f.channels {
		start := r.values[ch.Key()]
		if !keys.Contains(ch.Key()) || start >= end {
			continue
		}
		if err := r.engine.read(
			ctx,
			f,
			[]channel.Channel{ch},
			telem.TimeRange{Start: start, End: end},
			func(fr framer.Frame) error {
				return r.encode(ctx, f, newKeyed(fr), start, 0)
			},
		); err != nil {
			return err
		}
	}
	return nil
}

// unmark clears and returns the mark of each channel that has no hold and no stored
// value at or after the position of its index. Call it only after sendMarked.
func (r *reader) unmark(ctx context.Context) (marks, error) {
	cleared := make(marks)
	for index, keys := range r.marks {
		for key := range keys {
			if _, held := r.holds[key]; held {
				continue
			}
			found, err := r.engine.stored(ctx, key, r.sent[index])
			if err != nil {
				return nil, err
			}
			if !found {
				cleared.mark(index, key)
				keys.Remove(key)
			}
		}
	}
	return cleared, nil
}
