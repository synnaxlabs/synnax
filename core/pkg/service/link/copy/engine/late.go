// Copyright 2026 Synnax Labs, Inc.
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
	"io"
	"maps"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/writer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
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
)

// span is a late span that a lateSender took.
type span struct {
	late.Taken
	// ranges holds the times still to send, in time order. It is nil until load.
	ranges []telem.TimeRange
	// asked is set once the other Core said which times of the span it holds, and held
	// is what it said last.
	asked bool
	held  []telem.TimeRange
}

// lateSender sends the late spans of an Engine, newest part first, while no live frame
// waits.
type lateSender struct {
	*Engine
	frames *queue
	spans  []*span
	// window is the length of the next part.
	window Window
	// committed is the time of the last commit inside a part.
	committed time.Time
}

// run sends late spans until ctx ends or a call fails.
func (s *lateSender) run(ctx context.Context) error {
	for {
		if err := s.frames.wait(ctx, nil); err != nil {
			return err
		}
		s.take()
		if err := s.load(ctx); err != nil {
			return err
		}
		sent, err := s.sendPart(ctx)
		if err != nil {
			return err
		}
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

// take takes the new late spans of the copies. One that holds an older one replaces it.
func (s *lateSender) take() {
	_, taken := s.cfg.Fills.Take(nil)
	taken = slices.DeleteFunc(taken, func(t late.Taken) bool {
		_, copied := s.copies[t.Channel]
		return !copied
	})
	if len(taken) == 0 {
		return
	}
	added := make(map[channel.Key][]telem.TimeRange, len(taken))
	for _, t := range taken {
		added[t.Channel] = append(added[t.Channel], t.TimeRange)
	}
	for _, sp := range s.spans {
		if slices.ContainsFunc(added[sp.Channel], func(tr telem.TimeRange) bool {
			return tr.ContainsRange(sp.TimeRange)
		}) {
			sp.ranges = []telem.TimeRange{}
		}
	}
	s.confirm()
	for _, t := range taken {
		s.spans = append(s.spans, &span{Taken: t})
	}
}

// load reads the times that this Core stores for each new span, without those that
// another span still sends, so that no two spans hold the same time of a channel. The
// Engine makes a span only of samples that this Core stored before, so nothing in it
// comes later.
func (s *lateSender) load(ctx context.Context) error {
	for _, sp := range s.spans {
		if sp.ranges != nil {
			continue
		}
		ranges, err := s.cfg.Channel.TimesWithData(ctx, sp.Channel, sp.TimeRange)
		if err != nil {
			return err
		}
		ranges = within(ranges, sp.TimeRange)
		for _, other := range s.spans {
			if other.Channel == sp.Channel {
				ranges = without(ranges, other.ranges)
			}
		}
		sp.ranges = ranges
	}
	s.confirm()
	return nil
}

// within returns the parts of ranges in tr, and never nil.
func within(ranges []telem.TimeRange, tr telem.TimeRange) []telem.TimeRange {
	parts := []telem.TimeRange{}
	for _, r := range ranges {
		r.Start, r.End = max(r.Start, tr.Start), min(r.End, tr.End)
		if r.Start < r.End {
			parts = append(parts, r)
		}
	}
	return parts
}

// confirm drops the times after the last one still to send of each span.
func (s *lateSender) confirm() {
	through := make(map[uint64]telem.TimeStamp)
	s.spans = slices.DeleteFunc(s.spans, func(sp *span) bool {
		if sp.ranges == nil {
			return false
		}
		if len(sp.ranges) == 0 {
			through[sp.Key] = sp.TimeRange.Start
			return true
		}
		through[sp.Key] = sp.ranges[len(sp.ranges)-1].End
		return false
	})
	s.cfg.Fills.ConfirmFrom(through)
}

// sendPart sends the newest part of the spans. It returns false when there is nothing
// to send, or when the other Core did not take the part.
func (s *lateSender) sendPart(ctx context.Context) (bool, error) {
	var (
		free = s.free()
		end  telem.TimeStamp
	)
	for _, ranges := range free {
		if n := len(ranges); n > 0 {
			end = max(end, ranges[n-1].End)
		}
	}
	if end == 0 {
		return false, nil
	}
	part := telem.TimeRange{Start: max(0, end-telem.TimeStamp(s.window.Span)), End: end}
	// A read shares the samples of the channels with the same times.
	reads := make(map[telem.TimeRange]channel.Keys)
	for i, sp := range s.spans {
		for _, r := range within(free[i], part) {
			reads[r] = append(reads[r], sp.Channel)
		}
	}
	s.parts.Lock()
	defer s.parts.Unlock()
	start := time.Now()
	whole, err := s.write(ctx, part, reads)
	if errors.Is(err, cesium.ErrWriteConflict) {
		err = s.ask(ctx, part)
		if errors.Is(err, errDeleting) {
			return false, nil
		}
		return true, err
	}
	if errors.Is(err, control.ErrHeld) {
		// A writer that ended can hold its time until it closed there.
		s.update(func(st *State) { st.Err = err })
		return false, nil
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

// free returns the times still to send of each span that the live writer does not hold,
// and notes the others as waiting.
func (s *lateSender) free() [][]telem.TimeRange {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting = make(map[channel.Key]telem.TimeStamp)
	free := make([][]telem.TimeRange, len(s.spans))
	for i, sp := range s.spans {
		held := telem.TimeStampMax
		if h, ok := s.holds[sp.Channel]; ok {
			held = h.From
		}
		free[i] = within(sp.ranges, telem.TimeRange{End: held})
		if n := len(sp.ranges); n > 0 && sp.ranges[n-1].End > held {
			end := sp.ranges[n-1].End
			s.waiting[sp.Channel] = max(s.waiting[sp.Channel], end)
		}
	}
	return free
}

// write writes the samples of reads, which lie in part, with one writer, and takes what
// the other Core stored out of the spans. It returns false when that is not all.
func (s *lateSender) write(
	ctx context.Context,
	part telem.TimeRange,
	reads map[telem.TimeRange]channel.Keys,
) (whole bool, err error) {
	from := make(map[channel.Key]telem.TimeStamp)
	for _, keys := range reads {
		for _, key := range keys {
			from[key] = part.Start
		}
	}
	keys := channel.Keys(slices.Sorted(maps.Keys(from)))
	groups, err := s.cfg.Framer.ClockGroups(ctx, keys, part)
	if err != nil {
		return false, err
	}
	whole = true
	cfg := s.writerConfig(framer.WriterModePersistOnly, groups)
	// The time before a sample that does not follow the last one holds no samples. The
	// writer leaves no sample out as older than one that it wrote: the reads of a
	// channel do not overlap, and go out in time order.
	cfg.OnSkip = func([]late.Fill) {}
	cfg.OnStore = s.onStore
	cfg.OnHold = func(channel.Keys, writer.Hold) {}
	cfg.OnRefuse = func(res writer.Response, _ []late.Fill) {
		whole = false
		// The spans stay as they are, so there is nothing to add.
		s.onRefuse(res, nil)
	}
	w, err := writer.Open(ctx, cfg, from)
	if err != nil {
		return false, err
	}
	defer func() {
		if errors.Is(err, errDeleting) {
			whole, err = false, nil
		}
		err = errors.Combine(errors.Skip(err, io.EOF), w.Close())
		if errors.Is(err, storage.ErrDiskFull) {
			// The live samples still stream there, so the attempt goes on.
			s.onRefuse(writer.Response{Unsaved: true}, nil)
			whole, err = false, nil
		}
	}()
	for _, tr := range slices.SortedFunc(
		maps.Keys(reads),
		func(a, b telem.TimeRange) int { return cmp.Compare(a.Start, b.Start) },
	) {
		if err := s.read(ctx, w, reads[tr], tr); err != nil {
			return false, err
		}
	}
	return whole, nil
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
		s.update(func(st *State) { st.Err = nil })
	}
}

// errDeleting ends a part early when a delete waits.
var errDeleting = errors.New("a delete waits for the part to end")

// read writes the samples of keys in tr with w.
func (s *lateSender) read(
	ctx context.Context,
	w *writer.Writer,
	keys channel.Keys,
	tr telem.TimeRange,
) (err error) {
	it, err := s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: keys, Bounds: tr, ChunkSize: chunkSize,
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	for ok := it.SeekFirst(); ok && it.Next(framer.IteratorAutoSpan); {
		if err := s.frames.wait(ctx, s.deleting); err != nil {
			return err
		}
		if err := w.Write(ctx, it.Value()); err != nil {
			return err
		}
		if err := s.maybeCommit(w); err != nil {
			return err
		}
	}
	return it.Error()
}

// maybeCommit commits w once a commit is due, and takes the answers so far.
func (s *lateSender) maybeCommit(w *writer.Writer) error {
	if err := w.TakeAnswers(); err != nil {
		return err
	}
	if time.Since(s.committed) < s.cfg.CommitInterval.Duration() {
		return nil
	}
	s.committed = time.Now()
	return w.Commit()
}

// ask takes out of each span in part the times for which the other Core holds samples.
// It returns ErrRefused when the other Core holds the same times of each of them as the
// last time it said so. Samples can land there between an answer and the next part,
// such as those of a commit whose answer a cut lost. It returns errDeleting, and
// changes nothing, when a delete waits for the part.
func (s *lateSender) ask(ctx context.Context, part telem.TimeRange) error {
	spans := lo.Filter(s.spans, func(sp *span, _ int) bool {
		return len(within(sp.ranges, part)) > 0
	})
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
		return err
	}
	changed := false
	for i, sp := range spans {
		held := answers[i]
		changed = changed || !sp.asked || !slices.Equal(held, sp.held)
		sp.ranges, sp.asked, sp.held = without(sp.ranges, held), true, held
	}
	if !changed {
		return ErrRefused
	}
	s.confirm()
	return nil
}

// without returns the parts of ranges outside held. Both are in time order.
func without(ranges, held []telem.TimeRange) []telem.TimeRange {
	parts := []telem.TimeRange{}
	for _, r := range ranges {
		start := r.Start
		for _, h := range held {
			if h.End <= start || h.Start >= r.End {
				continue
			}
			if h.Start > start {
				parts = append(parts, telem.TimeRange{Start: start, End: h.Start})
			}
			start = h.End
		}
		if start < r.End {
			parts = append(parts, telem.TimeRange{Start: start, End: r.End})
		}
	}
	return parts
}
