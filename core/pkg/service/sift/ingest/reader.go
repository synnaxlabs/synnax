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
	"slices"
	"time"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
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
	// filled holds, by the id of each fill, the time before which all of it is sent.
	filled map[uint64]telem.TimeStamp
}

// reader reads samples for one attempt and hands them to the sender of the attempt. It
// tracks the positions it handed over, which the sender confirms later. A reader is not
// safe for concurrent use.
type reader struct {
	engine   *Engine
	out      chan<- batch
	configID string
	// sent holds the position of each index and of each channel with no index after the
	// last batch.
	sent Positions
	// values holds, for each data channel, the time after its last value.
	values map[channel.Key]telem.TimeStamp
	// ends holds, for each index, the alignment after the last live sample.
	ends map[channel.Key]telem.Alignment
	// timedEnds holds, for each channel with no index, the end of its last live
	// samples.
	timedEnds map[channel.Key]timedEnd
	// marks holds the channels whose stored values the reader must still send, and
	// fresh holds the ones that no batch carried yet.
	marks, fresh marks
	// holds holds, for each marked channel, the alignment after its last live value.
	// The reader keeps the mark until storage reaches it, as a writer can commit long
	// after its frame streams. A zero alignment holds values that streamed before their
	// stamps, until a later value of the channel streams at its stamp: storage places
	// or drops the early values before it stores that one.
	holds map[channel.Key]telem.Alignment
	// live is set once the reader sends live samples.
	live bool
	// idle is the last time a live reader had sent every sample it received.
	idle telem.TimeStamp
	// last is the time of the last checkpoint.
	last time.Time
	// fills holds the queued fills, in the order the reader took them.
	fills []queuedFill
	// filled is the filled of the next checkpoint.
	filled map[uint64]telem.TimeStamp
}

// timedEnd is the alignment after a sample of a channel with no index, on its clock.
type timedEnd struct {
	clock     uint32
	alignment telem.Alignment
	// unsent is set when the reader did not send the last live samples of the channel,
	// so no later sample continues them.
	unsent bool
}

// newReader returns a reader that starts from p, with the ingestion config id.
func newReader(e *Engine, p *progress, id string, out chan<- batch) *reader {
	r := &reader{
		engine:    e,
		out:       out,
		configID:  id,
		sent:      maps.Clone(p.confirmed),
		values:    maps.Clone(p.confirmedValues),
		ends:      make(map[channel.Key]telem.Alignment),
		timedEnds: make(map[channel.Key]timedEnd),
		marks:     make(marks),
		fresh:     make(marks),
		holds:     maps.Clone(p.holds),
		last:      e.cfg.Clock.Now(),
		filled:    make(map[uint64]telem.TimeStamp),
	}
	for index, keys := range p.unindexed {
		r.marks[index] = maps.Clone(keys)
	}
	e.cfg.Fills.restart()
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
		if f.timed() {
			if err := r.uploadTimed(ctx, f, tr.End); err != nil {
				return err
			}
			continue
		}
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

// uploadTimed sends the stored samples of f, the flow of the channels with no index,
// from the position of each channel to end, and moves each position to end.
func (r *reader) uploadTimed(ctx context.Context, f flow, end telem.TimeStamp) error {
	if err := r.sendStored(ctx, f, end, nil); err != nil {
		return err
	}
	b := batch{
		timed:    true,
		channels: f.channels,
		last:     slices.Repeat([]telem.TimeStamp{end}, len(f.channels)),
	}
	if err := r.emit(ctx, b); err != nil {
		return err
	}
	b.move(r.sent)
	b.advance(r.values)
	return nil
}

// sendStored sends the stored samples of f, the flow of the channels with no index,
// from the position of each channel to end. Only channels at the same position share a
// read, so an idle channel never makes the reader read the others again. It takes the
// arrivals of l, which is nil when no live stream is open, before each checkpoint.
func (r *reader) sendStored(
	ctx context.Context,
	f flow,
	end telem.TimeStamp,
	l *live,
) error {
	groups := make(map[telem.TimeStamp][]channel.Channel)
	for _, ch := range f.channels {
		if pos := r.sent[ch.Key()]; pos < end {
			groups[pos] = append(groups[pos], ch)
		}
	}
	for _, pos := range slices.Sorted(maps.Keys(groups)) {
		if err := r.engine.readTimed(
			ctx,
			groups[pos],
			telem.TimeRange{Start: pos, End: end},
			func(fr keyed, through telem.TimeStamp) error {
				if l != nil {
					r.arrive(l.take())
				}
				if err := r.sendTimed(ctx, f, fr, through); err != nil {
					return err
				}
				return r.maybeCheckpoint(ctx)
			},
		); err != nil {
			return err
		}
	}
	return nil
}

// sendTimed sends the samples in fr before through of the channels of f, the flow of
// the channels with no index, each from its position, and moves the positions past
// them.
func (r *reader) sendTimed(
	ctx context.Context,
	f flow,
	fr keyed,
	through telem.TimeStamp,
) error {
	return encodeTimed(
		r.configID,
		f,
		fr,
		r.sent,
		through,
		func(b batch) error {
			if err := r.emit(ctx, b); err != nil {
				return err
			}
			b.move(r.sent)
			b.advance(r.values)
			return nil
		},
	)
}

// stream catches up from storage until a pass is short, then reads live samples until
// ctx ends.
func (r *reader) stream(ctx context.Context, l *live) (err error) {
	if err := l.ready(ctx); err != nil {
		return err
	}
	var frames <-chan framer.Frame
	defer func() { r.arrive(l.drop(frames)) }()
	if err := r.catchUpUntilShort(ctx, l); err != nil {
		return err
	}
	frames, dropped := l.forward()
	r.arrive(dropped)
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
			// A writer streams a frame before it stores it, so a frame that streamed
			// before the live stream opened can reach storage after every catch-up.
			if err := r.catchUp(ctx, l); err != nil {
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
		start := r.engine.cfg.Clock.Now()
		if err := r.catchUp(ctx, l); err != nil {
			return err
		}
		if r.engine.cfg.Clock.Now().Sub(start) < handoffWindow {
			return nil
		}
	}
}

// catchUp sends the stored samples of every flow from its sent position, and queues the
// fills that precede those positions for the next checkpoint.
func (r *reader) catchUp(ctx context.Context, l *live) error {
	ahead := r.takeFills()
	for _, f := range r.engine.flows {
		if f.timed() {
			if err := r.sendStored(ctx, f, telem.TimeStampMax, l); err != nil {
				return err
			}
			continue
		}
		if err := r.engine.read(
			ctx,
			f,
			f.channels,
			telem.TimeRange{Start: r.sent[f.index.Key()], End: telem.TimeStampMax},
			func(fr framer.Frame) error {
				r.arrive(l.take())
				if err := r.sendRead(ctx, f, newKeyed(fr)); err != nil {
					return err
				}
				return r.maybeCheckpoint(ctx)
			},
		); err != nil {
			return err
		}
	}
	// Only now is every sample ahead of the positions sent. Until then, a failed
	// attempt must find the fills again.
	for _, t := range ahead {
		r.filled[t.id] = t.TimeRange.End
	}
	return nil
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
		send := r.sendLive
		if f.timed() {
			send = r.sendLiveTimed
		}
		if err := send(ctx, f, k); err != nil {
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

// release ends the hold of each channel whose live values storage holds.
func (r *reader) release(ctx context.Context) error {
	for key, end := range r.holds {
		if end == 0 {
			continue
		}
		stored, err := r.engine.storedThrough(ctx, key, 0, end)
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
	b.live = r.live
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
		b.move(r.sent)
		b.advance(r.values)
		return nil
	})
}

func (r *reader) maybeCheckpoint(ctx context.Context) error {
	elapsed := r.engine.cfg.Clock.Now().Sub(r.last)
	if elapsed < r.engine.cfg.CheckpointInterval.Duration() {
		return nil
	}
	return r.checkpoint(ctx, false)
}

// checkpoint sends the stored values of the marked channels and the queued fills, then
// asks the sender to wait for Sift to confirm every batch so far. Unless always is set,
// the sender reports nothing when nothing changed.
func (r *reader) checkpoint(ctx context.Context, always bool) error {
	r.last = r.engine.cfg.Clock.Now()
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
	filled, err := r.sendFills(ctx)
	if err != nil {
		return err
	}
	return r.emit(ctx, batch{checkpoint: &checkpoint{
		cleared: cleared,
		filled:  filled,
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
// missed while it opened, sendLive first sends the stored samples between them.
func (r *reader) sendLive(ctx context.Context, f flow, fr keyed) error {
	key := f.index.Key()
	series := fr[key]
	if len(series) == 0 {
		return nil
	}
	var (
		gap telem.TimeStamp
		// after is the alignment of the last series that follows a gap.
		after telem.Alignment
	)
	for _, s := range series {
		end, ok := r.ends[key]
		sameDomain := ok && s.Alignment.DomainIndex() == end.DomainIndex()
		if !sameDomain || s.Alignment.SampleIndex() > end.SampleIndex() {
			gap = max(gap, s.ValueAt[telem.TimeStamp](0))
			after = max(after, s.Alignment)
		}
		if next := s.Alignment.AddSamples(uint32(s.Len())); !sameDomain || next > end {
			r.ends[key] = next
		}
	}
	gapped := gap > r.sent[key]
	// Storage never holds the samples of a domain from telem.LeadingDomain, so no
	// wait can fill their gap.
	if gapped && after.SampleIndex() > 0 && after.DomainIndex() < telem.LeadingDomain {
		stored, err := r.engine.storedThrough(ctx, key, 0, after)
		if err != nil {
			return err
		}
		// A writer streams a frame before it stores it, so storage can lack the
		// samples of the gap. Sending this frame would move the position past them.
		// The next live frame, or the catch-up at a checkpoint, sends them and this
		// frame once storage holds them.
		if !stored {
			delete(r.ends, key)
			return nil
		}
	}
	// A later value of a marked channel would move the reader past its earlier ones.
	if gapped || r.carriesMarked(f, fr) {
		if err := r.sendMarked(ctx, f); err != nil {
			return err
		}
	}
	if gapped {
		if err := r.engine.read(
			ctx,
			f,
			f.channels,
			telem.TimeRange{Start: r.sent[key], End: gap},
			func(stored framer.Frame) error {
				return r.sendRead(ctx, f, newKeyed(stored))
			},
		); err != nil {
			return err
		}
	}
	return r.send(ctx, f, fr)
}

// sendLiveTimed sends the samples in a live frame of the channels of f, the flow of the
// channels with no index. For a channel whose live samples it cannot send, it sends
// what storage holds, and a later read from storage sends the rest.
func (r *reader) sendLiveTimed(ctx context.Context, f flow, fr keyed) error {
	ready := make(keyed)
	for _, ch := range f.channels {
		key := ch.Key()
		if len(fr[key]) == 0 {
			continue
		}
		ok, err := r.fillGap(ctx, f, ch, fr)
		if err != nil {
			return err
		}
		if !ok {
			// The relay streams each stamp once, so the stamps of these samples can
			// have come in an earlier frame. Send what storage holds by now.
			r.timedEnds[key] = timedEnd{unsent: true}
			if err := r.sendStoredTo(ctx, f, ch, telem.TimeStampMax); err != nil {
				return err
			}
			continue
		}
		ready[key] = fr[key]
		for _, s := range fr[key] {
			clock := channel.Key(s.Clock)
			ready[clock] = fr[clock]
		}
	}
	return r.sendTimed(ctx, f, ready, telem.TimeStampMax)
}

// fillGap sends the stored samples between the position of ch, a channel with no index,
// and its samples in the live frame fr, when these do not continue its last live
// samples. It returns false when the frame does not hold the stamps of the samples, or
// when storage does not hold the samples before them yet.
func (r *reader) fillGap(
	ctx context.Context,
	f flow,
	ch channel.Channel,
	fr keyed,
) (bool, error) {
	var (
		key    = ch.Key()
		unsent = r.timedEnds[key].unsent
		gap    telem.TimeStamp
		// after is the start of the last series that follows a gap.
		after timedEnd
	)
	for _, s := range fr[key] {
		if s.Len() == 0 {
			continue
		}
		stamps, ok := fr.covering(s)
		if !ok {
			return false, nil
		}
		end, ok := r.timedEnds[key]
		sameDomain := ok && !end.unsent && s.Clock == end.clock &&
			s.Alignment.DomainIndex() == end.alignment.DomainIndex()
		if !sameDomain || s.Alignment.SampleIndex() > end.alignment.SampleIndex() {
			first, _ := stampAt([]telem.Series{stamps}, s.Alignment)
			gap = max(gap, first)
			after = timedEnd{clock: s.Clock, alignment: s.Alignment}
		}
		if next := s.AlignmentBounds().Upper; !sameDomain || next > end.alignment {
			r.timedEnds[key] = timedEnd{clock: s.Clock, alignment: next}
		}
	}
	if gap <= r.sent[key] {
		return true, nil
	}
	// A writer commits the samples of a channel in order, so once storage holds the
	// first sample of a domain, it holds each unsent one before it.
	if unsent && after.alignment.SampleIndex() == 0 {
		after.alignment++
	}
	// Storage never holds the samples of a domain from telem.LeadingDomain, so no
	// wait can fill their gap.
	if after.alignment.SampleIndex() > 0 &&
		after.alignment.DomainIndex() < telem.LeadingDomain {
		stored, err := r.engine.storedThrough(ctx, key, after.clock, after.alignment)
		if err != nil || !stored {
			return false, err
		}
	}
	return true, r.sendStoredTo(ctx, f, ch, gap)
}

// sendStoredTo sends the stored samples of ch, a channel of f with no index, from its
// position to end.
func (r *reader) sendStoredTo(
	ctx context.Context,
	f flow,
	ch channel.Channel,
	end telem.TimeStamp,
) error {
	return r.engine.readTimed(
		ctx,
		[]channel.Channel{ch},
		telem.TimeRange{Start: r.sent[ch.Key()], End: end},
		func(stored keyed, through telem.TimeStamp) error {
			return r.sendTimed(ctx, f, stored, through)
		},
	)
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

// carried returns the data channels of f that hold a value in fr.
func carried(f flow, fr keyed) set.Set[channel.Key] {
	keys := set.New[channel.Key]()
	for _, ch := range f.channels {
		if len(fr[ch.Key()]) > 0 {
			keys.Add(ch.Key())
		}
	}
	return keys
}

// sendRead sends the samples of f in a frame read from storage. It first sends the
// earlier stored values of each channel in the frame, which a later value would move
// the reader past. The reader can find a frame in storage before it takes the live
// frame that marks a channel, so every channel of the frame counts.
func (r *reader) sendRead(ctx context.Context, f flow, fr keyed) error {
	if err := r.sendBehind(ctx, f, carried(f, fr)); err != nil {
		return err
	}
	return r.send(ctx, f, fr)
}

// sendMarked sends the stored values of each channel of f that arrived without its
// index, as sendBehind does.
func (r *reader) sendMarked(ctx context.Context, f flow) error {
	return r.sendBehind(ctx, f, r.marks[f.index.Key()])
}

// sendBehind sends the stored values of each channel of f in keys, from its last value
// sent to the index position. Only storage sends the values before the index position,
// so Sift gets a value twice only when a fill sends it too.
func (r *reader) sendBehind(
	ctx context.Context,
	f flow,
	keys set.Set[channel.Key],
) error {
	end := r.sent[f.index.Key()]
	for _, ch := range f.channels {
		tr := telem.TimeRange{Start: r.values[ch.Key()], End: end}
		if !keys.Contains(ch.Key()) || tr.Start >= end {
			continue
		}
		// The read goes over the whole index in tr, also when the channel holds nothing
		// there.
		found, err := r.engine.stored(ctx, ch.Key(), tr)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		if err := r.engine.read(
			ctx,
			f,
			[]channel.Channel{ch},
			tr,
			func(fr framer.Frame) error {
				return r.encode(ctx, f, newKeyed(fr), tr.Start, 0)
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
			found, err := r.engine.stored(
				ctx,
				key,
				telem.TimeRange{Start: r.sent[index], End: telem.TimeStampMax},
			)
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
