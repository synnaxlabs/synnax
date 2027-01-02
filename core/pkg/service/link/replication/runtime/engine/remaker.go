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
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/slot"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sync/errgroup"
)

// setting is what a copy holds of the samples here.
type setting struct {
	aggregation telem.Aggregation
	slot        slot.Slot
}

func (s setting) String() string {
	return fmt.Sprintf("%s of each %s", s.aggregation, telem.TimeSpan(s.slot))
}

// remaker sends the values of the slots that late samples touch to the copies with one
// setting. It always makes a value from every sample that this Core stores of the slot.
type remaker struct {
	*Engine
	setting
	owed
	all map[channel.Key]Copy
	// copies holds all as copies of every sample, as the sender has only the samples
	// that they get.
	copies map[channel.Key]writer.Copy
	frames *queue
	// window is the length of the next part of late spans.
	window Window
	// before, when it is not nil, frees the times of some copies before an end.
	before func(channel.Keys, telem.TimeStamp) error
	// deleting ends a part early once it closes. It can be nil.
	deleting <-chan struct{}
}

func newRemaker(
	e *Engine,
	frames *queue,
	with setting,
	copies map[channel.Key]Copy,
) *remaker {
	return &remaker{
		Engine:  e,
		setting: with,
		owed:    e.owed(),
		all:     copies,
		copies: lo.MapValues(
			writersOf(copies),
			func(c writer.Copy, _ channel.Key) writer.Copy {
				c.Slot = 0
				return c
			},
		),
		frames: frames,
		window: Window{Span: telem.Second, Min: telem.Millisecond},
	}
}

// changed returns the times whose values on c change when its samples in tr do, before
// end. It returns false when there are none.
func (e *Engine) changed(
	c Copy, tr telem.TimeRange, end telem.TimeStamp,
) (telem.TimeRange, bool) {
	if tr.Start >= c.Since {
		tr.Start = c.Slot.Start(tr.Start)
	}
	if tr.End > c.Since {
		tr.End = c.Slot.RoundUp(tr.End)
	}
	tr.Start, tr.End = max(tr.Start, e.cfg.Start), min(tr.End, end)
	return tr, tr.Start < tr.End
}

// part is what a part of the late spans changes on a copy.
type part struct {
	// again holds the slots from Copy.Since on, which lose what the copy holds.
	again []telem.TimeRange
	// empty holds the slots from before then of which the copy holds nothing.
	empty []telem.TimeRange
	// asIs holds the times from before then of which the copy gets the samples.
	asIs []telem.TimeRange
	// sent holds all times that the part covers.
	sent []telem.TimeRange
}

// add adds the late samples in tr, which are before limit. there is what the copy holds
// of the slots before Copy.Since.
func (p *part) add(
	e *Engine,
	c Copy,
	tr telem.TimeRange,
	limit telem.TimeStamp,
	there []telem.TimeRange,
) {
	if tr.End > c.Since {
		if r, ok := e.changed(
			c, max(tr.Start, c.Since).Range(tr.End), limit,
		); ok {
			p.again, p.sent = append(p.again, r), append(p.sent, r)
		}
	}
	tr.End = min(tr.End, c.Since)
	if tr.Start >= tr.End {
		return
	}
	occupied := join(lo.Map(there, func(r telem.TimeRange, _ int) telem.TimeRange {
		return c.Slot.Around(r)
	}))
	for _, r := range without([]telem.TimeRange{c.Slot.Around(tr)}, occupied) {
		r.Start, r.End = max(r.Start, e.cfg.Start), min(r.End, limit)
		if r.Start < r.End {
			p.empty, p.sent = append(p.empty, r), append(p.sent, r)
		}
	}
	p.sent = append(p.sent, tr)
	p.asIs = append(
		p.asIs, without(within(occupied, tr), there)...,
	)
}

// sendPart makes the slots again that the newest part of the late spans touches, before
// the limit of each channel. split gives its argument all channels, or some at a time,
// and can leave out a channel. sendPart returns false when there is nothing to send, or
// when the other Core did not take the part.
func (m *remaker) sendPart(
	ctx context.Context,
	limits map[channel.Key]telem.TimeStamp,
	split func(channel.Keys, func(channel.Keys) error) error,
) (bool, error) {
	free, newest := m.newest(limits, m.window.Span)
	if newest.End == 0 {
		return false, nil
	}
	start := time.Now()
	if err := m.ask(ctx, lo.Filter(m.spans, func(sp *span, i int) bool {
		since := min(newest.End, m.all[sp.Channel].Since)
		return !sp.asked && len(within(free[i], newest.Start.Range(since))) > 0
	})); err != nil {
		return false, err
	}
	parts := m.partsOf(free, newest, limits)
	sent, whole := make(map[channel.Key][]telem.TimeRange, len(parts)), true
	err := split(lo.Keys(parts), func(keys channel.Keys) error {
		stored, err := m.remake(ctx, lo.PickByKeys(parts, keys))
		if err != nil {
			return err
		}
		if stored {
			for _, key := range keys {
				sent[key] = parts[key].sent
			}
		}
		whole = whole && stored
		return nil
	})
	for _, sp := range m.spans {
		sp.ranges = without(sp.ranges, sent[sp.Channel])
	}
	m.confirm()
	if errors.Is(err, errTooLarge) {
		m.window.halve()
		return true, nil
	}
	if err != nil {
		return false, errors.Skip(err, errDeleting)
	}
	if !whole {
		m.window.Reset()
		return false, nil
	}
	m.window.Took(time.Since(start))
	return true, nil
}

// partsOf returns what the late samples in newest change on each copy. free holds the
// times of each span that can go.
func (m *remaker) partsOf(
	free [][]telem.TimeRange,
	newest telem.TimeRange,
	limits map[channel.Key]telem.TimeStamp,
) map[channel.Key]*part {
	parts := make(map[channel.Key]*part)
	for i, sp := range m.spans {
		for _, tr := range within(free[i], newest) {
			if parts[sp.Channel] == nil {
				parts[sp.Channel] = &part{}
			}
			parts[sp.Channel].add(
				m.Engine, m.all[sp.Channel], tr, limits[sp.Channel], sp.held,
			)
		}
	}
	for _, p := range parts {
		p.again, p.empty = join(p.again), join(p.empty)
		p.asIs, p.sent = join(p.asIs), join(p.sent)
	}
	return parts
}

// ask asks the other Core for which times it holds samples in the slots that spans
// touch.
func (m *remaker) ask(ctx context.Context, spans []*span) error {
	asks, askCtx := errgroup.WithContext(ctx)
	asks.SetLimit(MaxAsks)
	for _, sp := range spans {
		asks.Go(func() (err error) {
			sp.held, err = m.cfg.Remote.TimesWithData(
				askCtx, m.copies[sp.Channel].Key, m.slot.Around(sp.TimeRange),
			)
			return err
		})
	}
	if err := asks.Wait(); err != nil {
		return err
	}
	for _, sp := range spans {
		sp.asked = true
	}
	return nil
}

// wait returns once no live frame waits.
func (m *remaker) wait(ctx context.Context) func() error {
	return func() error { return m.frames.wait(ctx, m.deleting) }
}

// remake sends what parts say. It returns false when the other Core did not store all.
func (m *remaker) remake(
	ctx context.Context, parts map[channel.Key]*part,
) (whole bool, err error) {
	slots, err := m.batches(ctx, lo.MapValues(parts, func(
		p *part, _ channel.Key,
	) []telem.TimeRange {
		return join(slices.Concat(p.again, p.empty))
	}))
	if err != nil {
		return false, err
	}
	asIs, err := m.batches(ctx, lo.MapValues(parts, func(
		p *part, _ channel.Key,
	) []telem.TimeRange {
		return p.asIs
	}))
	if err != nil {
		return false, err
	}
	left := mostOf(m.window)
	if err = m.fill(
		ctx, slots, reduce.New(m.aggregation, m.slot), &left, m.wait(ctx),
	); err != nil {
		return false, err
	}
	if err = m.fill(ctx, asIs, nil, &left, m.wait(ctx)); err != nil {
		return false, err
	}
	for _, b := range slices.Concat(slots, asIs) {
		if err = m.free(b.keys, b.held.End); err != nil {
			return false, err
		}
	}
	if err = m.lose(ctx, lo.MapValues(parts, func(
		p *part, _ channel.Key,
	) []telem.TimeRange {
		return p.again
	})); err != nil {
		return false, err
	}
	if whole, err = m.write(ctx, slots); err != nil || !whole {
		return whole, err
	}
	return m.write(ctx, asIs)
}

// free frees the time before end of the copies of keys.
func (m *remaker) free(keys channel.Keys, end telem.TimeStamp) error {
	if m.before == nil {
		return nil
	}
	return m.before(keys, end)
}

// lose deletes what the copies hold in slots, but only at the times of samples that
// this Core still has. The copies keep what this Core cannot send again. The caller
// must hold the values of slots in memory already.
func (m *remaker) lose(
	ctx context.Context, slots map[channel.Key][]telem.TimeRange,
) error {
	// Channels with the same times share a delete.
	deletes := make(map[telem.TimeRange]channel.Keys)
	for key, ranges := range slots {
		for _, tr := range ranges {
			held, err := m.cfg.Channel.TimesWithData(ctx, key, tr)
			if err != nil {
				return err
			}
			for _, r := range within(held, tr) {
				deletes[r] = append(deletes[r], m.copies[key].Key)
			}
		}
	}
	return m.deleteAll(ctx, deletes)
}

// deleteAll deletes the samples of the channels there with the keys of each time.
func (e *Engine) deleteAll(
	ctx context.Context, deletes map[telem.TimeRange]channel.Keys,
) error {
	calls, ctx := errgroup.WithContext(ctx)
	calls.SetLimit(MaxAsks)
	for tr, there := range deletes {
		calls.Go(func() error {
			return e.cfg.Remote.DeleteTimeRange(ctx, there, tr)
		})
	}
	return calls.Wait()
}

// write writes batches, in the time of which the copies hold nothing but what this Core
// has no more. What comes at such a time stays out. It returns false when the other
// Core did not store all.
func (m *remaker) write(ctx context.Context, batches []batch) (bool, error) {
	whole, err := m.tryWrite(ctx, batches)
	if !errors.Is(err, cesium.ErrWriteConflict) {
		return whole, err
	}
	// The other Core keeps such samples, as after cleanup rules here.
	spans := make(map[channel.Key]*span)
	for _, b := range batches {
		for _, key := range b.keys {
			if spans[key] == nil {
				spans[key] = &span{Channel: key, TimeRange: b.held}
			}
			spans[key].TimeRange = spans[key].TimeRange.Union(b.held)
		}
	}
	if err = m.ask(ctx, lo.Values(spans)); err != nil {
		return false, err
	}
	if batches, err = outside(batches, lo.MapValues(spans, func(
		sp *span, _ channel.Key,
	) []telem.TimeRange {
		return sp.held
	})); err != nil {
		return false, err
	}
	return m.tryWrite(ctx, batches)
}

func (m *remaker) tryWrite(ctx context.Context, batches []batch) (bool, error) {
	if len(batches) == 0 {
		return true, nil
	}
	var (
		all  = batches[0].held
		keys channel.Keys
	)
	for _, b := range batches {
		all, keys = all.Union(b.held), append(keys, b.keys...)
	}
	return m.writeLate(ctx, m.copies, lo.Uniq(keys), all,
		func([]late.Fill) { m.works() },
		func(w *lateWriter) error {
			for _, b := range batches {
				// The copies can hold values between those of two batches.
				w.Break()
				if err := each(b.frames, func(fr framer.Frame) error {
					if err := m.wait(ctx)(); err != nil {
						return err
					}
					return w.Write(ctx, fr)
				}); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// splitHeld calls do with keys, and again with each half of them when a writer there
// holds a time of their copies. It gives each channel that is left alone to leave, and
// goes on with the others.
func splitHeld(
	keys channel.Keys, do func(channel.Keys) error, leave func(channel.Key, error),
) error {
	err := do(keys)
	if !errors.Is(err, control.ErrHeld) {
		return err
	}
	if len(keys) == 1 {
		leave(keys[0], err)
		return nil
	}
	for _, half := range lo.Chunk(keys, (len(keys)+1)/2) {
		if err := splitHeld(half, do, leave); err != nil {
			return err
		}
	}
	return nil
}

// thinSender sends the late spans of the copies with the first sample of each slot,
// whose new ones the live sender sends.
type thinSender struct {
	*remaker
	plain *plain
	// waiting holds the channels with a time that a writer there holds. The sender
	// leaves them out until it sent the spans of the others.
	waiting set.Set[channel.Key]
}

// run sends late spans until ctx ends or a call fails.
func (s *thinSender) run(ctx context.Context) error {
	for {
		if err := s.frames.wait(ctx, nil); err != nil {
			return err
		}
		s.add(s.takeLate(lo.Keys(s.all)))
		if err := s.load(ctx); err != nil {
			return err
		}
		sent, err := s.send(ctx)
		if err != nil {
			return err
		}
		if sent {
			continue
		}
		if len(s.waiting) == 0 {
			s.waits("late "+s.String(), nil)
		}
		clear(s.waiting)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lateWait):
		}
	}
}

// send sends the newest part of the spans, and keeps deletes out of that time.
func (s *thinSender) send(ctx context.Context) (bool, error) {
	s.plain.parts.RLock()
	defer s.plain.parts.RUnlock()
	s.deleting = s.plain.deleting
	return s.sendPart(
		ctx, lo.OmitByKeys(s.plain.limits(s.spans), lo.Keys(s.waiting)), s.split,
	)
}

func (s *thinSender) split(keys channel.Keys, do func(channel.Keys) error) error {
	return splitHeld(keys, do, func(key channel.Key, err error) {
		s.waiting.Add(key)
		s.waits("late "+s.String(), err)
	})
}
