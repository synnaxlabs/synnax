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
	"github.com/synnaxlabs/x/telem"
)

// batchBuffer is how many batches a reader holds for its sender. A stop sends them all.
const batchBuffer = 8

// checkpoint is what a sender saves once Sift confirms every batch before it.
type checkpoint struct {
	// idle is the last time the reader had handed over every live sample it received.
	idle telem.TimeStamp
	// always reports the checkpoint though nothing changed.
	always bool
	// filled holds, by the key of each fill, the time before which all of it is sent.
	filled map[uint64]telem.TimeStamp
	// back holds the id of each move back that comes before the checkpoint.
	back map[channel.Key]uint64
}

// reader reads samples for one attempt and hands them to the sender of the attempt. It
// tracks the positions it handed over, which the sender confirms later. A reader is not
// safe for concurrent use.
type reader struct {
	engine   *Engine
	out      chan<- batch
	configID string
	// sent holds the position of each channel after the last batch.
	sent Positions
	// ends holds the end of the last live samples of each channel.
	ends map[channel.Key]liveEnd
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
	// back is the back of the next checkpoint.
	back map[channel.Key]uint64
}

// liveEnd is the alignment after a sample of a channel, on its clock.
type liveEnd struct {
	clock     uint32
	alignment telem.Alignment
	// unsent is set when the reader did not send the last live samples of the channel,
	// so no later sample continues them.
	unsent bool
}

// newReader returns a reader that starts from p, with the ingestion config id.
func newReader(e *Engine, p *progress, id string, out chan<- batch) *reader {
	e.cfg.Fills.Restart()
	return &reader{
		engine:   e,
		out:      out,
		configID: id,
		sent:     maps.Clone(p.confirmed),
		ends:     make(map[channel.Key]liveEnd),
		last:     time.Now(),
		filled:   make(map[uint64]telem.TimeStamp),
		back:     make(map[channel.Key]uint64),
	}
}

// run runs read and closes out when it ends.
func (r *reader) run(
	ctx context.Context,
	read func(context.Context, *reader) error,
) error {
	defer close(r.out)
	return read(ctx, r)
}

// upload sends the stored samples of every flow, from the position of each channel to
// the end of tr, and moves each position there.
func (r *reader) upload(ctx context.Context, tr telem.TimeRange) error {
	for _, f := range r.engine.flows {
		if err := r.sendStored(ctx, f, tr.End); err != nil {
			return err
		}
		b := batch{
			channels: f.channels,
			last:     slices.Repeat([]telem.TimeStamp{tr.End}, len(f.channels)),
		}
		if err := r.emit(ctx, b); err != nil {
			return err
		}
		b.advance(r.sent)
	}
	return r.checkpoint(ctx, true)
}

// sendStored sends the stored samples of f from the position of each channel to end.
// Only channels at the same position share a read, so an idle channel never makes the
// reader read the others again.
func (r *reader) sendStored(
	ctx context.Context,
	f flow,
	end telem.TimeStamp,
) error {
	groups := make(map[telem.TimeStamp][]channel.Channel)
	for _, ch := range f.channels {
		if pos := r.sent[ch.Key()]; pos < end {
			groups[pos] = append(groups[pos], ch)
		}
	}
	for _, pos := range slices.Sorted(maps.Keys(groups)) {
		if err := r.engine.read(
			ctx,
			groups[pos],
			telem.TimeRange{Start: pos, End: end},
			func(fr keyed, through telem.TimeStamp) error {
				if err := r.send(ctx, f, fr, through); err != nil {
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

// send sends the samples in fr before through of the channels of f, each from its
// position, and moves the positions past them.
func (r *reader) send(
	ctx context.Context,
	f flow,
	fr keyed,
	through telem.TimeStamp,
) error {
	return encode(r.configID, f, fr, r.sent, through, func(b batch) error {
		if err := r.emit(ctx, b); err != nil {
			return err
		}
		b.advance(r.sent)
		return nil
	})
}

// stream catches up from storage until a pass is short, then reads live samples until
// ctx ends.
func (r *reader) stream(ctx context.Context, l *live) error {
	if err := l.ready(ctx); err != nil {
		return err
	}
	if err := r.catchUpUntilShort(ctx); err != nil {
		return err
	}
	frames := l.forward()
	defer l.drop()
	if err := r.catchUp(ctx); err != nil {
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
			if err := r.catchUp(ctx); err != nil {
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
func (r *reader) catchUpUntilShort(ctx context.Context) error {
	for {
		start := time.Now()
		if err := r.catchUp(ctx); err != nil {
			return err
		}
		if time.Since(start) < handoffWindow {
			return nil
		}
	}
}

// catchUp sends the stored samples of every flow from the positions of its channels,
// and queues the fills that precede those positions for the next checkpoint.
func (r *reader) catchUp(ctx context.Context) error {
	if err := r.moveBack(ctx); err != nil {
		return err
	}
	ahead := r.takeFills()
	for _, f := range r.engine.flows {
		if err := r.sendStored(ctx, f, telem.TimeStampMax); err != nil {
			return err
		}
	}
	// Only now is every sample ahead of the positions sent. Until then, a failed
	// attempt must find the fills again.
	for _, t := range ahead {
		r.filled[t.Key] = t.TimeRange.End
	}
	return nil
}

// sendFrame sends a live frame on every flow, then asks for a checkpoint when one is
// due.
func (r *reader) sendFrame(ctx context.Context, fr framer.Frame) error {
	k, err := r.engine.keyed(ctx, fr)
	if err != nil {
		return err
	}
	for _, f := range r.engine.flows {
		if err := r.sendLive(ctx, f, k); err != nil {
			return err
		}
	}
	return r.maybeCheckpoint(ctx)
}

// emit hands b to the sender. It hands over nothing once ctx ends.
func (r *reader) emit(ctx context.Context, b batch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.live = r.live
	select {
	case r.out <- b:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *reader) maybeCheckpoint(ctx context.Context) error {
	if time.Since(r.last) < r.engine.cfg.CheckpointInterval.Duration() {
		return nil
	}
	return r.checkpoint(ctx, false)
}

// checkpoint sends the queued fills, then asks the sender to wait for Sift to confirm
// every batch so far. Unless always is set, the sender reports nothing when nothing
// changed.
func (r *reader) checkpoint(ctx context.Context, always bool) error {
	r.last = time.Now()
	filled, err := r.sendFills(ctx)
	if err != nil {
		return err
	}
	back := r.back
	r.back = make(map[channel.Key]uint64)
	return r.emit(ctx, batch{checkpoint: &checkpoint{
		filled: filled,
		back:   back,
		idle:   r.idle,
		always: always,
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

// sendLive sends the samples in a live frame of the channels of f. For a channel whose
// live samples it cannot send, it sends what storage holds, and a later read from
// storage sends the rest.
func (r *reader) sendLive(ctx context.Context, f flow, fr keyed) error {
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
			r.ends[key] = liveEnd{unsent: true}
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
	return r.send(ctx, f, ready, telem.TimeStampMax)
}

// fillGap sends the stored samples between the position of ch and its samples in the
// live frame fr, when these do not continue its last live samples. It returns false
// when the frame does not hold the stamps of the samples, or when storage does not hold
// the samples before them yet.
func (r *reader) fillGap(
	ctx context.Context,
	f flow,
	ch channel.Channel,
	fr keyed,
) (bool, error) {
	var (
		key    = ch.Key()
		unsent = r.ends[key].unsent
		gap    telem.TimeStamp
		// after is the start of the last series that follows a gap.
		after liveEnd
	)
	for _, s := range fr[key] {
		if s.Len() == 0 {
			continue
		}
		stamps, ok := fr.covering(s)
		if !ok {
			return false, nil
		}
		end, ok := r.ends[key]
		sameDomain := ok && !end.unsent && s.Clock == end.clock &&
			s.Alignment.DomainIndex() == end.alignment.DomainIndex()
		if !sameDomain || s.Alignment.SampleIndex() > end.alignment.SampleIndex() {
			first, _ := stampAt(stamps, s.Alignment)
			gap = max(gap, first)
			after = liveEnd{clock: s.Clock, alignment: s.Alignment}
		}
		if next := s.AlignmentBounds().Upper; !sameDomain || next > end.alignment {
			r.ends[key] = liveEnd{clock: s.Clock, alignment: next}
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

// sendStoredTo sends the stored samples of ch, a channel of f, from its position to
// end.
func (r *reader) sendStoredTo(
	ctx context.Context,
	f flow,
	ch channel.Channel,
	end telem.TimeStamp,
) error {
	return r.engine.read(
		ctx,
		[]channel.Channel{ch},
		telem.TimeRange{Start: r.sent[ch.Key()], End: end},
		func(stored keyed, through telem.TimeStamp) error {
			return r.send(ctx, f, stored, through)
		},
	)
}
