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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sync/errgroup"
)

// setting is what a copy holds of the samples here.
type setting struct {
	aggregation telem.Aggregation
	size        uint32
}

// groupSender sends the values of groups of samples to the copies with one setting. It
// makes each value from the samples that this Core stores of the group, and keeps no
// part of a group between two reads. A group goes out once the next one began, or once
// its channel is quiet. When samples change here, the sender deletes the values of the
// groups that they touch, and sends those of what is here now. It works on one thing at
// a time, and only while no live frame waits for the line.
type groupSender struct {
	*Engine
	setting
	owed
	// copies holds the copies of this sender. Every of each one is 1.
	copies map[channel.Key]writer.Copy
	keys   channel.Keys
	frames *queue
	heads  map[channel.Key]*head
	// window is the length of the next part of late spans.
	window Window
	// writer writes the values of new groups. It is nil until there is one.
	writer *writer.Writer
	// wrote holds, for each channel, the time of the first value that writer wrote.
	wrote map[channel.Key]telem.TimeStamp
	// scanned is when the last search for new samples ended, with what it sent. The
	// next one waits from then on, so that late spans also go out on a slow line.
	scanned time.Time
	// waits holds the channels with a time that a writer there holds. The sender leaves
	// them out until the next search.
	waits set.Set[channel.Key]
}

// head is how far a groupSender got with a channel.
type head struct {
	// sent is the time before which the copy has the value of each sample here, or gets
	// it with a late span.
	sent telem.TimeStamp
	// unsure is true while sent can lie inside a group, and while the copy can hold a
	// value from sent on.
	unsure bool
	// stored is the end of what this Core stored at the last scan.
	stored telem.TimeStamp
	// quiet is when the last group goes out unless more samples come.
	quiet time.Time
}

func newGroupSender(
	e *Engine,
	frames *queue,
	with setting,
	copies map[channel.Key]writer.Copy,
) *groupSender {
	return &groupSender{
		Engine:  e,
		setting: with,
		owed:    e.owed(),
		copies:  copies,
		keys:    slices.Sorted(maps.Keys(copies)),
		frames:  frames,
		heads:   make(map[channel.Key]*head, len(copies)),
		window:  Window{Span: telem.Second, Min: telem.Millisecond},
		waits:   make(set.Set[channel.Key]),
	}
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
	// The groups from before the start can take days, and new ones must not wait for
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

// oweEnded makes the groups of keys that ended after the heads late spans.
func (s *groupSender) oweEnded(ctx context.Context, keys channel.Keys) error {
	ended, err := s.scan(ctx, keys)
	if err != nil {
		return err
	}
	for key, tr := range ended {
		s.owe([]late.Fill{{Channel: key, TimeRange: tr}})
		s.heads[key].sent = tr.End
	}
	return nil
}

// step does the next thing that waits, and returns false when nothing does.
func (s *groupSender) step(ctx, wCtx context.Context) (bool, error) {
	if err := s.settle(); err != nil {
		return false, err
	}
	if d, ok := s.cfg.Deletes.first(lo.Reject(
		s.keys,
		func(key channel.Key, _ int) bool { return s.waits.Contains(key) },
	)); ok {
		return true, s.split(d.Channels, func(keys channel.Keys) error {
			return s.deleteThere(ctx, Delete{Channels: keys, TimeRange: d.TimeRange})
		})
	}
	// Late spans can go on for days, and new values must not wait for them.
	if time.Since(s.scanned) >= s.cfg.ScanInterval.Duration() {
		return true, s.sendNew(ctx, wCtx)
	}
	s.add(s.takeLate(s.copies))
	if err := s.load(ctx); err != nil {
		return false, err
	}
	return s.sendPart(ctx)
}

// split calls do with keys, and again with each half of them when a writer there holds
// a time of their copies. A channel that is left alone waits, and the others do not.
func (s *groupSender) split(keys channel.Keys, do func(channel.Keys) error) error {
	err := do(keys)
	if !errors.Is(err, control.ErrHeld) {
		return err
	}
	s.update(func(st *State) { st.Err = err })
	if len(keys) == 1 {
		s.waits.Add(keys[0])
		return nil
	}
	for _, half := range lo.Chunk(keys, (len(keys)+1)/2) {
		if err := s.split(half, do); err != nil {
			return err
		}
	}
	return nil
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

// scan returns, for each of keys, the time of the samples after its head whose groups
// go out: those of the groups that another one follows, and of the last one of a quiet
// channel.
func (s *groupSender) scan(
	ctx context.Context, keys channel.Keys,
) (map[channel.Key]telem.TimeRange, error) {
	var (
		now    = time.Now()
		groups = make(map[channel.Key]telem.TimeRange)
		more   channel.Keys
		first  = make(map[channel.Key]telem.TimeStamp)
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
		first[key] = held[0].Start
		if stored := held[len(held)-1].End; stored != h.stored {
			h.stored, more = stored, append(more, key)
		} else if !now.Before(h.quiet) {
			groups[key] = first[key].Range(stored)
		}
	}
	last, err := s.findStarts(ctx, more, telem.TimeRangeMax, true)
	if err != nil {
		return nil, err
	}
	for _, key := range more {
		h, l := s.heads[key], last[key]
		h.quiet = now.Add(max(s.cfg.QuietTime, l.after).Duration())
		if l.at > first[key] {
			groups[key] = first[key].Range(l.at)
		}
	}
	return groups, nil
}

// sendNew sends the values of the groups that ended since the last scan, and those of
// the last groups of channels that are quiet.
func (s *groupSender) sendNew(ctx, wCtx context.Context) error {
	defer func() { s.scanned = time.Now() }()
	if (s.writer == nil || len(s.writer.Unanswered()) == 0) &&
		len(s.cfg.Fills.All()) == 0 {
		// The attempt worked since the last scan, and the other Core has every value.
		s.works()
	}
	clear(s.waits)
	found, err := s.scan(ctx, s.keys)
	if err != nil || len(found) == 0 {
		return err
	}
	if err = s.fromParts(ctx, found); err != nil {
		return err
	}
	batches, err := s.batches(ctx, lo.MapValues(
		found,
		func(tr telem.TimeRange, _ channel.Key) []telem.TimeRange {
			return []telem.TimeRange{tr}
		},
	))
	if err != nil {
		return err
	}
	unsure := lo.Filter(s.keys, func(key channel.Key, _ int) bool {
		return lo.HasKey(found, key) && s.heads[key].unsure
	})
	if err = s.split(unsure, func(keys channel.Keys) error {
		return s.clear(ctx, only(batches, keys))
	}); err != nil {
		return err
	}
	for key := range s.waits {
		delete(found, key)
		// The next scan must find the groups again.
		s.heads[key].stored = 0
	}
	if err = s.writeNew(ctx, wCtx, only(batches, lo.Keys(found))); err != nil {
		return err
	}
	for key, tr := range found {
		h := s.heads[key]
		h.sent, h.unsure = tr.End, tr.End == h.stored
	}
	return nil
}

// works drops the last error, but not that of a channel that waits.
func (s *groupSender) works() {
	if len(s.waits) == 0 {
		s.update(func(st *State) { st.Err = nil })
	}
}

// fromParts makes each time in found start with the part of a group that the other Core
// can hold a value of.
func (s *groupSender) fromParts(
	ctx context.Context, found map[channel.Key]telem.TimeRange,
) error {
	unsure := make(map[telem.TimeStamp]channel.Keys)
	for key, tr := range found {
		if s.heads[key].unsure {
			unsure[tr.Start] = append(unsure[tr.Start], key)
		}
	}
	for first, keys := range unsure {
		starts, err := s.parts(ctx, keys, first+1)
		if err != nil {
			return err
		}
		for _, key := range keys {
			tr := found[key]
			tr.Start = max(starts[key].from(first), s.cfg.Start)
			found[key] = tr
		}
	}
	return nil
}

// batch is a part of the time of some channels which all have samples for the same
// times in it, so one read gives whole groups with the same times for each.
type batch struct {
	keys channel.Keys
	// held holds the parts with samples, in time order. There is at least one.
	held []telem.TimeRange
}

// only returns the parts of batches for keys.
func only(batches []batch, keys channel.Keys) []batch {
	wanted := set.New(keys...)
	return lo.FilterMap(batches, func(b batch, _ int) (batch, bool) {
		b.keys = lo.Filter(b.keys, func(key channel.Key, _ int) bool {
			return wanted.Contains(key)
		})
		return b, len(b.keys) > 0
	})
}

// batches returns the parts of groups with samples, in time order.
func (s *groupSender) batches(
	ctx context.Context,
	groups map[channel.Key][]telem.TimeRange,
) ([]batch, error) {
	var (
		batches []batch
		// starting holds the indexes of the batches that start at a time.
		starting = make(map[telem.TimeStamp][]int)
	)
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		for _, tr := range groups[key] {
			held, err := s.cfg.Channel.TimesWithData(ctx, key, tr)
			if err != nil {
				return nil, err
			}
			if len(held) == 0 {
				continue
			}
			from := held[0].Start
			at, ok := lo.Find(starting[from], func(i int) bool {
				return slices.Equal(batches[i].held, held)
			})
			if ok {
				batches[at].keys = append(batches[at].keys, key)
				continue
			}
			starting[from] = append(starting[from], len(batches))
			batches = append(batches, batch{keys: channel.Keys{key}, held: held})
		}
	}
	slices.SortStableFunc(batches, func(a, b batch) int {
		return cmp.Compare(a.held[0].Start, b.held[0].Start)
	})
	return batches, nil
}

// clear deletes the values in batches from the copies, but not those of times for which
// this Core has no samples, as it cannot make them again.
func (s *groupSender) clear(ctx context.Context, batches []batch) error {
	for _, b := range batches {
		if err := s.free(b.keys, b.held[len(b.held)-1].End); err != nil {
			return err
		}
	}
	deletes, ctx := errgroup.WithContext(ctx)
	deletes.SetLimit(MaxAsks)
	for _, b := range batches {
		there := s.there(b.keys)
		for _, tr := range b.held {
			deletes.Go(func() error {
				return s.cfg.Remote.DeleteTimeRange(ctx, there, tr)
			})
		}
	}
	return deletes.Wait()
}

// free closes the writer when it wrote a value of keys from before end, as the other
// Core keeps the newest values of a writer from a delete.
func (s *groupSender) free(keys channel.Keys, end telem.TimeStamp) error {
	if lo.SomeBy(keys, func(key channel.Key) bool {
		wrote, ok := s.wrote[key]
		return ok && wrote < end
	}) {
		return s.close()
	}
	return nil
}

// there returns the copies of keys.
func (s *groupSender) there(keys channel.Keys) channel.Keys {
	return lo.Map(keys, func(key channel.Key, _ int) channel.Key {
		return s.copies[key].Key
	})
}

// values gives the values of the groups in b, which are whole or end early, to each.
func (s *groupSender) values(
	ctx context.Context,
	b batch,
	each func(framer.Frame) error,
) (err error) {
	it, err := s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: b.keys,
		Bounds: telem.TimeRange{
			Start: b.held[0].Start, End: b.held[len(b.held)-1].End,
		},
		ChunkSize: chunkSize,
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	reducer := reduce.New(s.aggregation, s.size)
	for ok := it.SeekFirst(); ok && it.Next(framer.IteratorAutoSpan); {
		if err := s.frames.wait(ctx, nil); err != nil {
			return err
		}
		if points := reducer.Add(it.Value()); !points.Empty() {
			if err := each(points); err != nil {
				return err
			}
		}
	}
	if err := it.Error(); err != nil {
		return err
	}
	if points := reducer.End(); !points.Empty() {
		return each(points)
	}
	return nil
}

// writeNew writes the values of batches, which are newer than each one that the writer
// wrote, and asks the other Core to store them.
func (s *groupSender) writeNew(
	ctx, wCtx context.Context,
	batches []batch,
) (err error) {
	if s.writer == nil {
		clocks, err := s.cfg.Framer.LatestClockGroups(ctx, s.keys)
		if err != nil {
			return err
		}
		if s.writer, err = s.open(
			wCtx, framer.WriterModePersistStream, s.keys, clocks, s.onRefuse,
		); err != nil {
			return err
		}
		s.wrote = make(map[channel.Key]telem.TimeStamp)
	}
	for _, b := range batches {
		for _, key := range b.keys {
			if !lo.HasKey(s.wrote, key) {
				s.wrote[key] = b.held[0].Start
			}
		}
		if err = s.values(ctx, b, func(points framer.Frame) error {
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

// open opens a writer for values of keys, which clocks holds with those that share a
// clock.
func (s *groupSender) open(
	ctx context.Context,
	mode framer.WriterMode,
	keys channel.Keys,
	clocks []channel.Keys,
	onRefuse func(writer.Response, []late.Fill),
) (*writer.Writer, error) {
	cfg := s.writerConfig(mode, s.copies, clocks)
	// The values of a channel go out in time order, so the writer leaves none out. The
	// time before a value that does not follow the last one holds no samples.
	cfg.OnSkip = func([]late.Fill) {}
	cfg.OnHold = func(channel.Keys, writer.Hold) {}
	cfg.OnStore = func([]late.Fill) { s.works() }
	cfg.OnRefuse = onRefuse
	return writer.Open(ctx, cfg, lo.SliceToMap(
		keys,
		func(key channel.Key) (channel.Key, telem.TimeStamp) { return key, 0 },
	))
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
