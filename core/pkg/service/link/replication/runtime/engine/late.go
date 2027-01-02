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
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sync/errgroup"
)

const (
	// MaxAsks is how many questions to the other Core wait at a time. Each takes a
	// round trip.
	MaxAsks = 16
	// lateWait is the wait when there is nothing to send, or when the other Core did
	// not take a part.
	lateWait = 500 * time.Millisecond
	// chunkSize is the most samples of each channel in one frame.
	chunkSize = 1000
	// plainLate names the sender of the late spans of plain copies.
	plainLate = "late"
)

// lateSender sends the late spans of the copies of every sample, newest part first,
// while no live frame waits.
type lateSender struct {
	*Engine
	*plain
	owed
	frames *queue
	// whole holds the copies of every sample.
	whole map[channel.Key]writer.Copy
	// replaced holds the channels of Copy.Replaced.
	replaced set.Set[channel.Key]
	// window is the length of the next part.
	window Window
}

func newLateSender(e *Engine, frames *queue, p *plain) *lateSender {
	return &lateSender{
		Engine: e,
		plain:  p,
		owed:   e.owed(),
		frames: frames,
		window: Window{Span: telem.Second, Min: telem.Millisecond},
		whole: lo.PickBy(p.copies, func(_ channel.Key, c writer.Copy) bool {
			return c.Slot == 0
		}),
		replaced: set.New(lo.Filter(p.keys, func(key channel.Key, _ int) bool {
			return p.all[key].Replaced
		})...),
	}
}

// run sends late spans until ctx ends or a call fails.
func (s *lateSender) run(ctx context.Context) error {
	for {
		if err := s.frames.wait(ctx, nil); err != nil {
			return err
		}
		s.add(s.takeLate(lo.Keys(s.whole)))
		if err := s.load(ctx); err != nil {
			return err
		}
		sent, err := s.sendPart(ctx)
		// A writer that ended can hold its time until it closed there.
		if err != nil && !errors.Is(err, control.ErrHeld) {
			return err
		}
		s.waits(plainLate, err)
		if sent {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lateWait):
		}
	}
}

// replaces reports whether the copy of the channel with key loses what it holds at the
// times that the sender sends.
func (s *lateSender) replaces(key channel.Key) bool {
	return s.replaced.Contains(key) && s.cfg.Asked.Contains(key)
}

// sendPart sends the newest part of the spans. It returns false when there is nothing
// to send, or when the other Core did not take the part.
func (s *lateSender) sendPart(ctx context.Context) (bool, error) {
	free, part := s.newest(s.limits(s.spans), s.window.Span)
	if part.End == 0 {
		return false, nil
	}
	// A read shares the samples of the channels with the same times.
	reads := make(map[telem.TimeRange]channel.Keys)
	for i, sp := range s.spans {
		for _, r := range within(free[i], part) {
			reads[r] = append(reads[r], sp.Channel)
		}
	}
	s.parts.RLock()
	defer s.parts.RUnlock()
	start := time.Now()
	if unknown := s.unknown(free, part); len(unknown) > 0 {
		return s.ask(ctx, unknown)
	}
	read := func(write func(framer.Frame) error) error {
		return s.read(ctx, reads, write)
	}
	if s.loses(reads) {
		// What the copies lose must not leave this Core before it is there again.
		frames, err := s.hold(read)
		if errors.Is(err, errTooLarge) {
			s.window.halve()
			return true, nil
		}
		if err != nil {
			return false, errors.Skip(err, errDeleting)
		}
		if err = s.makeRoom(ctx, reads); err != nil {
			return false, err
		}
		read = func(write func(framer.Frame) error) error {
			return each(frames, write)
		}
	}
	whole, err := s.writePart(
		ctx, lo.Uniq(slices.Concat(lo.Values(reads)...)), part, read,
	)
	if errors.Is(err, cesium.ErrWriteConflict) {
		return s.ask(ctx, lo.Filter(s.spans, func(sp *span, _ int) bool {
			return len(within(sp.ranges, part)) > 0
		}))
	}
	if err != nil {
		return false, err
	}
	if !whole {
		// Lose little time when the other Core still refuses the next part.
		s.window.Reset()
		s.confirm()
		return false, nil
	}
	for i, sp := range s.spans {
		if sp.ranges != nil {
			sp.ranges = without(sp.ranges, within(free[i], part))
		}
	}
	s.confirm()
	s.window.Took(time.Since(start))
	return true, nil
}

// unknown returns the spans with free times in part for which the other Core must first
// say what it holds.
func (s *lateSender) unknown(free [][]telem.TimeRange, part telem.TimeRange) []*span {
	return lo.Filter(s.spans, func(sp *span, i int) bool {
		sends := within(free[i], part)
		return !sp.asked && len(sends) > 0 &&
			(s.replaces(sp.Channel) || s.cfg.AskFirst.overlaps(sp.Channel, sends))
	})
}

// writePart writes the frames that read gives to the copies of keys, and lets live
// frames go first. It returns false when the other Core did not take all of them.
func (s *lateSender) writePart(
	ctx context.Context,
	keys channel.Keys,
	part telem.TimeRange,
	read func(func(framer.Frame) error) error,
) (bool, error) {
	return s.writeLate(
		ctx, s.copies, keys, part, s.onStore,
		func(w *lateWriter) error {
			return read(func(fr framer.Frame) error {
				// The copies can have lost what fr holds, and this Core too.
				if err := s.frames.giveWay(ctx, s.deleting); err != nil {
					return err
				}
				return w.Write(ctx, fr)
			})
		},
	)
}

// hold returns the frames that read gives. They fit in memory, else it returns
// errTooLarge.
func (s *lateSender) hold(
	read func(func(framer.Frame) error) error,
) (frames []framer.Frame, err error) {
	left := mostOf(s.window)
	err = read(atMost(&left, func(fr framer.Frame) error {
		frames = append(frames, fr)
		return nil
	}))
	return frames, err
}

// loses reports whether a copy loses samples at the times of reads.
func (s *lateSender) loses(reads map[telem.TimeRange]channel.Keys) bool {
	return lo.SomeBy(s.spans, func(sp *span) bool {
		return s.replaces(sp.Channel) && lo.SomeBy(lo.Keys(reads), func(
			r telem.TimeRange,
		) bool {
			return slices.Contains(reads[r], sp.Channel) && len(within(sp.held, r)) > 0
		})
	})
}

// onStore takes fills, which the other Core stores, out of the spans.
func (s *lateSender) onStore(fills []late.Fill) {
	stored := make(map[channel.Key]telem.TimeRange, len(fills))
	for _, f := range fills {
		stored[f.Channel] = f.TimeRange
	}
	for _, sp := range s.spans {
		if tr, ok := stored[sp.Channel]; ok && sp.ranges != nil {
			sp.ranges = without(sp.ranges, []telem.TimeRange{tr})
		}
	}
	if len(fills) > 0 {
		s.works()
	}
}

// read gives the samples of reads to to, in time order.
func (s *lateSender) read(
	ctx context.Context,
	reads map[telem.TimeRange]channel.Keys,
	to func(framer.Frame) error,
) error {
	for _, tr := range slices.SortedFunc(
		maps.Keys(reads),
		func(a, b telem.TimeRange) int { return cmp.Compare(a.Start, b.Start) },
	) {
		if err := s.readStored(ctx, reads[tr], tr, func(fr framer.Frame) error {
			if err := s.frames.wait(ctx, s.deleting); err != nil {
				return err
			}
			return to(fr)
		}); err != nil {
			return err
		}
	}
	return nil
}

// makeRoom deletes what the replaced copies hold at the times of reads. What left this
// Core since it loaded the spans stays there. The spans still owe the times until the
// other Core stored them.
func (s *lateSender) makeRoom(
	ctx context.Context,
	reads map[telem.TimeRange]channel.Keys,
) error {
	replaced := lo.Filter(s.spans, func(sp *span, _ int) bool {
		return s.replaces(sp.Channel)
	})
	if len(replaced) == 0 {
		return nil
	}
	// Channels with the same times there share a delete.
	deletes := make(map[telem.TimeRange]channel.Keys)
	for r, keys := range reads {
		for _, sp := range replaced {
			if !slices.Contains(keys, sp.Channel) {
				continue
			}
			held := within(sp.held, r)
			if len(held) == 0 {
				continue
			}
			here, err := s.cfg.Channel.TimesWithData(ctx, sp.Channel, r)
			if err != nil {
				return err
			}
			for _, tr := range overlap(held, here) {
				if !slices.Contains(deletes[tr], sp.Channel) {
					deletes[tr] = append(deletes[tr], sp.Channel)
				}
			}
		}
	}
	if err := s.deleteAll(ctx, lo.MapValues(deletes, func(
		keys channel.Keys, _ telem.TimeRange,
	) channel.Keys {
		return lo.Map(keys, func(key channel.Key, _ int) channel.Key {
			return s.copies[key].Key
		})
	})); err != nil {
		return err
	}
	for tr, keys := range deletes {
		for _, sp := range s.spans {
			if slices.Contains(keys, sp.Channel) {
				sp.held = without(sp.held, []telem.TimeRange{tr})
			}
		}
	}
	return nil
}

// ask asks the other Core for which times of spans it holds samples, and takes those
// out of the spans of the copies that it does not replace. It returns false, and
// changes nothing, when a delete waits for the part. It returns ErrRefused when the
// other Core holds the same times of each span as the sender knew. Samples can land
// there between an answer and the next part, such as those of a commit whose answer a
// cut lost.
func (s *lateSender) ask(ctx context.Context, spans []*span) (bool, error) {
	answers := make([][]telem.TimeRange, len(spans))
	asks, askCtx := errgroup.WithContext(ctx)
	asks.SetLimit(MaxAsks)
	deleting := s.deleting
	for i, sp := range spans {
		asks.Go(func() (err error) {
			select {
			case <-deleting:
				return errDeleting
			default:
			}
			answers[i], err = s.cfg.Remote.TimesWithData(
				askCtx, s.copies[sp.Channel].Key, sp.TimeRange,
			)
			return err
		})
	}
	if err := asks.Wait(); err != nil {
		return false, errors.Skip(err, errDeleting)
	}
	changed := false
	for i, sp := range spans {
		held := answers[i]
		changed = changed || !sp.asked || !slices.Equal(held, sp.held)
		sp.asked, sp.held = true, held
		s.cfg.AskFirst.drop(sp.Channel, sp.ranges)
		if !s.replaces(sp.Channel) {
			sp.ranges = without(sp.ranges, held)
		}
	}
	if !changed {
		return true, ErrRefused
	}
	s.confirm()
	return true, nil
}
