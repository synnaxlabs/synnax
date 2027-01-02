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
	"io"
	"maps"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// groupSender sends averages or extremes to the copies with one setting. It makes each
// value from the samples that this Core stores of a slot, and keeps no part of a slot
// between two reads. A slot goes out once a sample of a later one came, or once its
// channel is quiet. When samples change here, the sender deletes the values of the
// slots that they touch, and sends those of what is here now. It works on one thing at
// a time, and only while no live frame waits for the line.
type groupSender struct {
	*slotSender
	keys  channel.Keys
	heads map[channel.Key]*head
	// reducer makes the values of new slots. It goes on from one search to the next, so
	// that the values of a clock without a gap are one domain there.
	reducer *reduce.Reducer
	// writer writes the values of new slots. It is nil until there is one.
	writer *writer.Writer
	// wrote holds, for each channel, the time of the first value that writer wrote.
	wrote map[channel.Key]telem.TimeStamp
	// scanned is when the last search for new samples ended, with what it sent. The
	// next one waits from then on, so that late spans also go out on a slow line.
	scanned time.Time
	// waiting holds the channels with a time that a writer there holds. The sender
	// leaves them out until the next search.
	waiting set.Set[channel.Key]
}

// head is how far a groupSender got with a channel.
type head struct {
	// sent is the time before which the copy has the value of each sample here, or gets
	// it with a late span.
	sent telem.TimeStamp
	// unsure is true while sent can lie inside a slot, and while the copy can hold a
	// value from sent on.
	unsure bool
	// stored is the end of what this Core stored at the last scan.
	stored telem.TimeStamp
	// quiet is when the last slot goes out unless more samples come.
	quiet time.Time
}

func newGroupSender(
	e *Engine,
	frames *queue,
	with setting,
	copies map[channel.Key]Copy,
) *groupSender {
	s := &groupSender{
		slotSender: newSlotSender(e, frames, with, copies),
		keys:       slices.Sorted(maps.Keys(copies)),
		heads:      make(map[channel.Key]*head, len(copies)),
		reducer:    reduce.New(with.aggregation, with.slot),
		waiting:    make(set.Set[channel.Key]),
	}
	s.before = s.closeBefore
	return s
}

// run sends values until ctx ends or a call fails.
func (s *groupSender) run(ctx context.Context) (err error) {
	// The writer outlives ctx, so that a stop can store the last values.
	wCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(stopGrace, cancel) })
	defer stop()
	positions := s.State().Positions
	for _, key := range s.keys {
		s.heads[key] = &head{sent: positions[key], unsure: true}
	}
	// The slots from before the start can take days, and new ones must not wait for
	// them.
	if err = s.oweEnded(ctx, s.keys); err != nil {
		return err
	}
	s.scanned = time.Now()
	s.counted()
	defer func() { err = errors.Combine(err, s.close()) }()
	for {
		if err = s.frames.wait(ctx, nil); err != nil {
			return err
		}
		worked, err := s.step(ctx, wCtx)
		if err != nil {
			return err
		}
		if worked {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(lateWait):
		}
	}
}

// oweEnded makes the slots of keys that ended after the heads late spans.
func (s *groupSender) oweEnded(ctx context.Context, keys channel.Keys) error {
	ended, err := s.scan(ctx, keys)
	if err != nil {
		return err
	}
	for key, tr := range ended {
		s.oweNew(key, tr)
	}
	return nil
}

// oweNew makes tr, which begins at the head of the channel with key or after it, a late
// span.
func (s *groupSender) oweNew(key channel.Key, tr telem.TimeRange) {
	s.owe([]late.Fill{{Channel: key, TimeRange: tr}})
	s.heads[key].sent = tr.End
}

// step does the next thing that waits, and returns false when nothing does.
func (s *groupSender) step(ctx, wCtx context.Context) (bool, error) {
	if err := s.settle(); err != nil {
		return false, err
	}
	if d, ok := s.cfg.Deletes.first(func(key channel.Key) bool {
		return lo.HasKey(s.copies, key) && !s.waiting.Contains(key)
	}); ok {
		return true, s.split(d.Channels, func(keys channel.Keys) error {
			return s.deleteThere(ctx, Delete{
				Channels: keys, TimeRange: d.TimeRange, Kept: d.Kept,
			})
		})
	}
	// Late spans can go on for days, and new values must not wait for them.
	if time.Since(s.scanned) >= s.cfg.ScanInterval.Duration() {
		return true, s.sendNew(ctx, wCtx)
	}
	s.add(s.takeLate(s.keys))
	if err := s.load(ctx); err != nil {
		return false, err
	}
	return s.sendLate(ctx)
}

// split is splitHeld that makes the channels that are left alone wait.
func (s *groupSender) split(keys channel.Keys, do func(channel.Keys) error) error {
	return splitHeld(keys, do, func(key channel.Key, err error) {
		s.waiting.Add(key)
		s.waits(s.String(), err)
	})
}

// sendLate sends the newest part of the late spans. It drops the spans after the heads,
// whose samples go out as new ones.
func (s *groupSender) sendLate(ctx context.Context) (bool, error) {
	limits := make(map[channel.Key]telem.TimeStamp, len(s.spans))
	for _, sp := range s.spans {
		if s.waiting.Contains(sp.Channel) {
			continue
		}
		sent := s.heads[sp.Channel].sent
		sp.ranges = within(sp.ranges, telem.TimeRange{End: sent})
		limits[sp.Channel] = sent
	}
	s.confirm()
	return s.sendPart(ctx, limits, s.split)
}

// settle takes the answers of the other Core. Once it answered all, the positions are
// those of the heads.
func (s *groupSender) settle() error {
	if s.writer != nil {
		if s.writer.TakeAnswers() != nil {
			return s.close()
		}
		if len(s.writer.Unanswered()) > 0 {
			return nil
		}
	}
	s.update(func(st *State) {
		for key, h := range s.heads {
			st.Positions[key] = h.sent
		}
	})
	return nil
}

// scan returns, for each of keys, the time of the samples after its head whose slots go
// out: those of the slots before the last one, and of that one when the channel is
// quiet.
func (s *groupSender) scan(
	ctx context.Context, keys channel.Keys,
) (map[channel.Key]telem.TimeRange, error) {
	var (
		now   = time.Now()
		quiet = max(s.cfg.QuietTime, telem.TimeSpan(s.slot)).Duration()
		ended = make(map[channel.Key]telem.TimeRange)
	)
	for _, key := range keys {
		h := s.heads[key]
		held, err := s.cfg.Channel.TimesWithData(
			ctx, key, h.sent.Range(telem.TimeStampMax),
		)
		if err != nil {
			return nil, err
		}
		if len(held) == 0 {
			continue
		}
		first, stored := held[0].Start, held[len(held)-1].End
		if stored == h.stored {
			if !now.Before(h.quiet) {
				ended[key] = first.Range(stored)
			}
			continue
		}
		h.stored, h.quiet = stored, now.Add(quiet)
		if last := s.slot.Start(stored - 1); last > first {
			ended[key] = first.Range(last)
		}
	}
	return ended, nil
}

// endWaits lets the channels that wait go on, and shows what the last scan found.
func (s *groupSender) endWaits() {
	if (s.writer == nil || len(s.writer.Unanswered()) == 0) &&
		len(s.cfg.Fills.All()) == 0 {
		// The attempt worked since the last scan, and the other Core has every value.
		s.works()
	}
	if len(s.waiting) == 0 {
		s.waits(s.String(), nil)
	}
	clear(s.waiting)
}

// oweAll makes found, which does not fit in memory, late spans. They go out in parts
// that fit, and hold the open slots too.
func (s *groupSender) oweAll(found map[channel.Key]telem.TimeRange) {
	s.reducer.End()
	for key, tr := range found {
		s.oweNew(key, tr)
		s.heads[key].unsure = true
	}
}

// oweOld takes what found holds from before Copy.Since out of it and makes that late
// spans, as the copy can hold other samples there. The rest starts where a slot does.
func (s *groupSender) oweOld(found map[channel.Key]telem.TimeRange) {
	for key, tr := range found {
		if since := s.all[key].Since; tr.Start < since {
			s.oweNew(key, tr.Start.Range(min(tr.End, since)))
			tr.Start = since
		}
		if tr.Start >= tr.End {
			delete(found, key)
			continue
		}
		tr.Start = max(s.slot.Start(tr.Start), s.all[key].Since, s.cfg.Start)
		found[key] = tr
	}
}

// sendNew sends the values of the slots that ended since the last scan, and those of
// the last slots of channels that are quiet.
func (s *groupSender) sendNew(ctx, wCtx context.Context) error {
	defer func() { s.scanned = time.Now() }()
	s.endWaits()
	found, err := s.scan(ctx, s.keys)
	if err != nil {
		return err
	}
	s.oweOld(found)
	if len(found) == 0 {
		return nil
	}
	slots := lo.MapValues(
		found,
		func(tr telem.TimeRange, _ channel.Key) []telem.TimeRange {
			return []telem.TimeRange{tr}
		},
	)
	batches, err := s.batches(ctx, slots)
	if err != nil {
		return err
	}
	left := int64(mostHeld)
	if err = s.fill(
		ctx, batches, s.reducer, &left, s.wait(ctx),
	); errors.Is(err, errTooLarge) {
		s.oweAll(found)
		return nil
	} else if err != nil {
		return err
	}
	unsure := lo.Filter(s.keys, func(key channel.Key, _ int) bool {
		return lo.HasKey(found, key) && s.heads[key].unsure
	})
	if err = s.split(unsure, func(keys channel.Keys) error {
		for _, key := range keys {
			if err := s.closeBefore(channel.Keys{key}, found[key].End); err != nil {
				return err
			}
		}
		return s.lose(ctx, lo.PickByKeys(slots, keys))
	}); err != nil {
		return err
	}
	for key := range s.waiting {
		delete(found, key)
		// The next scan must find the slots again.
		s.heads[key].stored = 0
	}
	if err = s.writeNew(ctx, wCtx, withoutKeys(batches, s.waiting)); err != nil {
		return err
	}
	for key, tr := range found {
		h := s.heads[key]
		h.sent, h.unsure = tr.End, tr.End == h.stored
	}
	return nil
}

// closeBefore closes the writer when it wrote a value of keys from before end, as the
// other Core keeps the newest values of a writer from a delete.
func (s *groupSender) closeBefore(keys channel.Keys, end telem.TimeStamp) error {
	if lo.SomeBy(keys, func(key channel.Key) bool {
		wrote, ok := s.wrote[key]
		return ok && wrote < end
	}) {
		return s.close()
	}
	return nil
}

// writeNew writes the values of batches, which are newer than each one that the writer
// wrote, and asks the other Core to store them.
func (s *groupSender) writeNew(
	ctx, wCtx context.Context,
	batches []batch,
) (err error) {
	if len(batches) == 0 {
		return nil
	}
	if s.writer == nil {
		if err = s.open(ctx, wCtx); err != nil {
			return err
		}
	}
	for _, b := range batches {
		for _, key := range b.keys {
			if !lo.HasKey(s.wrote, key) {
				s.wrote[key] = b.held.Start
			}
		}
		if err = each(b.frames, func(points framer.Frame) error {
			if err := s.frames.wait(ctx, nil); err != nil {
				return err
			}
			return s.writer.Write(wCtx, points)
		}); err != nil {
			break
		}
	}
	if err == nil {
		err = s.writer.Commit()
	}
	if errors.Is(err, io.EOF) {
		// The writer there ended, and not every value is in Unanswered.
		w := s.writer
		if err = s.close(); err == nil {
			err = w.Err()
		}
	}
	return err
}

// open opens the writer.
func (s *groupSender) open(ctx, wCtx context.Context) error {
	clocks, err := s.cfg.Framer.LatestClockGroups(ctx, s.keys)
	if err != nil {
		return err
	}
	cfg := s.writerConfig(framer.WriterModePersistStream, s.copies, clocks)
	// The values of a channel go out in time order, so the writer leaves none out. The
	// time before a value that does not follow the last one holds no samples.
	cfg.OnSkip = func([]late.Fill) {}
	cfg.OnHold = func(channel.Keys, writer.Hold) {}
	cfg.OnStore = func([]late.Fill) { s.works() }
	w, err := writer.Open(wCtx, cfg, lo.SliceToMap(
		s.keys,
		func(key channel.Key) (channel.Key, telem.TimeStamp) { return key, 0 },
	))
	if err != nil {
		return err
	}
	s.writer, s.wrote = w, make(map[channel.Key]telem.TimeStamp)
	return nil
}

// close stores the values of the writer, and frees their time on the other Core.
func (s *groupSender) close() error {
	if s.writer == nil {
		return nil
	}
	err := s.writer.Close()
	s.owe(s.writer.Unanswered())
	s.writer, s.wrote = nil, nil
	if err != nil {
		return err
	}
	return s.settle()
}

// deleteThere makes d, a delete here, on the other Core. The slots that d cut then get
// the values of what is left of them, and of what came in the time of d since.
func (s *groupSender) deleteThere(ctx context.Context, d Delete) error {
	crossing, err := s.crossing(ctx, d)
	if err != nil {
		return err
	}
	if len(crossing) > 0 {
		if err := s.loseThere(ctx, crossing, d.TimeRange); err != nil {
			return err
		}
	}
	cut := lo.Filter(d.Channels, func(key channel.Key, _ int) bool {
		sent := s.heads[key].sent
		return s.back(key, sent) < sent
	})
	// The writer writes no value older than its last one.
	if err := s.closeBefore(cut, telem.TimeStampMax); err != nil {
		return err
	}
	for _, key := range cut {
		h := s.heads[key]
		h.sent, h.unsure = s.back(key, h.sent), true
	}
	// Where the delete waited long, the copies have most of what came since.
	if err := s.oweEnded(ctx, cut); err != nil {
		return err
	}
	// The deletes must not lose an end that the positions do not hold yet.
	s.update(func(st *State) {
		for _, key := range cut {
			st.Positions[key] = min(st.Positions[key], s.heads[key].sent)
		}
	})
	s.cfg.Deletes.made(d)
	return nil
}

// loseThere deletes the samples in tr of the copies of keys, and owes the values that
// this changes.
func (s *groupSender) loseThere(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) error {
	if err := s.closeBefore(keys, tr.End); err != nil {
		return err
	}
	there := lo.Map(keys, func(key channel.Key, _ int) channel.Key {
		return s.copies[key].Key
	})
	if err := s.cfg.Remote.DeleteTimeRange(ctx, there, tr); err != nil {
		return err
	}
	for _, key := range keys {
		if cut, ok := s.changed(s.all[key], tr, s.heads[key].sent); ok {
			s.owe([]late.Fill{{Channel: key, TimeRange: cut}})
		}
	}
	return nil
}
