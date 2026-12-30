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
	"github.com/synnaxlabs/synnax/pkg/storage"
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

// groupSender sends the values of groups of samples to the copies with one setting,
// from what this Core stored. When samples change here, it makes the groups that they
// touch again: it deletes their values there, and sends the ones of what is here now.
// It works on one thing at a time, and only while no live frame waits for the line.
type groupSender struct {
	*Engine
	setting
	owed
	// copies holds the copies of this sender. Every of each one is 1.
	copies map[channel.Key]writer.Copy
	keys   channel.Keys
	frames *queue
	lanes  []*lane
	// window is the length of the next part of late spans.
	window Window
	// writer writes the values of new groups. It is nil until there is one.
	writer *writer.Writer
	// wrote holds, for each channel, the time of the first value that writer wrote.
	wrote map[channel.Key]telem.TimeStamp
	// scanned is the time of the last search for new samples.
	scanned time.Time
	// alone holds the channels whose samples lacked some that others with the same
	// times had. Their groups are made from a read of the one channel.
	alone set.Set[channel.Key]
}

// lane is a set of channels that this Core reads together: those that shared a clock
// when the attempt began.
type lane struct {
	keys    channel.Keys
	reducer *reduce.Reducer
	// open is the time from which on a new reducer must read: that of the first sample
	// of the last group, or read once that group is full. read is the end of what the
	// reducer read.
	open, read telem.TimeStamp
	// start is the time of the first sample of the last group, and length is how long
	// the group before it took.
	start  telem.TimeStamp
	length telem.TimeSpan
	// ends holds the end of what this Core stored for each channel at the last scan.
	ends map[channel.Key]telem.TimeStamp
	// since is when a scan last found samples.
	since time.Time
	// sent is the end of the groups whose values went to the writer.
	sent telem.TimeStamp
	// ended is true when the value of the last group went out before the group ended.
	ended bool
	// stale is true while the copies can hold a value from open on.
	stale bool
}

// whole returns the time before which every group of l is whole, or has ended early.
func (l *lane) whole() telem.TimeStamp {
	if l.ended {
		return l.read
	}
	return l.open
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
		window:  Window{Span: telem.Second, Min: telem.Millisecond},
		alone:   make(set.Set[channel.Key]),
	}
}

// run sends values until ctx ends or a call fails.
func (s *groupSender) run(ctx context.Context) (err error) {
	// The writer outlives ctx, so that a stop can store the last values.
	wCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(stopGrace, cancel) })
	defer stop()
	groups, err := s.cfg.Framer.LatestClockGroups(ctx, s.keys)
	if err != nil {
		return err
	}
	for _, keys := range groups {
		l := &lane{keys: keys}
		if err = s.begin(ctx, l); err != nil {
			return err
		}
		s.lanes = append(s.lanes, l)
	}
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

// step does the next thing that waits, and returns false when nothing does.
func (s *groupSender) step(ctx, wCtx context.Context) (bool, error) {
	if err := s.settle(); err != nil {
		return false, err
	}
	if d, ok := s.cfg.Deletes.first(s.keys); ok {
		return true, s.deleteThere(ctx, d)
	}
	// Late spans can go on for days, and new values must not wait for them.
	if time.Since(s.scanned) >= s.cfg.ScanInterval.Duration() {
		s.scanned = time.Now()
		return true, s.sendNew(ctx, wCtx)
	}
	s.add(s.takeLate(s.copies))
	if err := s.load(ctx); err != nil {
		return false, err
	}
	return s.sendPart(ctx)
}

// begin makes the last group of l its open one, and the samples from the positions up
// to it late spans.
func (s *groupSender) begin(ctx context.Context, l *lane) error {
	var (
		positions = s.State().Positions
		last      channel.Key
	)
	l.reducer = reduce.New(s.aggregation, s.size, len(l.keys))
	l.ends = make(map[channel.Key]telem.TimeStamp, len(l.keys))
	l.open, l.read, l.sent, l.ended, l.stale = 0, 0, 0, true, true
	l.start, l.length = 0, 0
	for _, key := range l.keys {
		ranges, err := s.cfg.Channel.TimesWithData(
			ctx, key, telem.TimeRange{Start: positions[key], End: telem.TimeStampMax},
		)
		if err != nil {
			return err
		}
		l.ends[key] = positions[key]
		if len(ranges) > 0 {
			l.ends[key], l.ended = ranges[len(ranges)-1].End, false
		}
		if l.ends[key] > l.read {
			last, l.read = key, l.ends[key]
		}
	}
	if l.ended {
		// The other Core has the value of every group.
		l.open = l.read
		return nil
	}
	open, _, err := s.lastStart(ctx, last, l.read)
	if err != nil {
		return err
	}
	l.open, l.read, l.start, l.since = open, open, open, time.Now()
	for _, key := range l.keys {
		if tr := positions[key].Range(min(open, l.ends[key])); tr.Start < tr.End {
			s.owe([]late.Fill{{Channel: key, TimeRange: tr}})
		}
	}
	return nil
}

// lastStart returns the time of the last sample of key before end that begins a group,
// and false when none does.
func (s *groupSender) lastStart(
	ctx context.Context, key channel.Key, end telem.TimeStamp,
) (telem.TimeStamp, bool, error) {
	return s.findStart(ctx, key, telem.TimeRange{End: end}, true)
}

// firstStart returns the time of the first sample of key from start on that begins a
// group, and false when none does.
func (s *groupSender) firstStart(
	ctx context.Context, key channel.Key, start telem.TimeStamp,
) (telem.TimeStamp, bool, error) {
	return s.findStart(
		ctx, key, telem.TimeRange{Start: start, End: telem.TimeStampMax}, false,
	)
}

// findStart returns the time of the first sample of key in tr that begins a group, or
// of the last one, and false when none does.
func (s *groupSender) findStart(
	ctx context.Context, key channel.Key, tr telem.TimeRange, last bool,
) (at telem.TimeStamp, found bool, err error) {
	it, err := s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{key},
		Bounds:    tr,
		ChunkSize: int64(max(s.size, chunkSize)),
		Reduction: telem.Reduction{Variant: telem.StrideReduction{Factor: s.size}},
	})
	if err != nil {
		return 0, false, err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	seek, next := it.SeekFirst, it.Next
	if last {
		seek, next = it.SeekLast, it.Prev
	}
	for ok := seek(); ok && next(framer.IteratorAutoSpan); {
		for _, stamps := range it.Value().TimeOf(key).Series {
			for i := range int(stamps.Len()) {
				ts := stamps.ValueAt[telem.TimeStamp](i)
				if !found || (ts > at) == last {
					at, found = ts, true
				}
			}
		}
		if found {
			break
		}
	}
	return at, found, it.Error()
}

// settle takes the answers of the other Core. Once it answered all, the positions pass
// each group whose value it has.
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
		for _, l := range s.lanes {
			for _, key := range l.keys {
				st.Positions[key] = max(st.Positions[key], min(l.ends[key], l.sent))
			}
		}
	})
	return nil
}

// sendNew sends the values of the groups that ended since the last scan, and those of
// the last groups of channels that are quiet.
func (s *groupSender) sendNew(ctx, wCtx context.Context) error {
	var (
		values framer.Frame
		stale  = make(map[channel.Key][]telem.TimeRange)
	)
	for _, l := range s.lanes {
		if err := s.scan(ctx, l); err != nil {
			return err
		}
		from := l.open
		ended, err := s.advance(ctx, l)
		if err != nil {
			return err
		}
		if ended.Empty() {
			continue
		}
		values = values.Extend(ended)
		if l.stale {
			l.stale = false
			for _, key := range l.keys {
				stale[key] = []telem.TimeRange{{Start: from, End: l.read}}
			}
		}
	}
	if !values.Empty() {
		if err := s.clear(ctx, stale); err != nil {
			return err
		}
		if err := s.write(wCtx, values); err != nil {
			return err
		}
	}
	for _, l := range s.lanes {
		l.sent = l.whole()
	}
	return nil
}

// scan notes what this Core stored for l since the last scan. Samples from before what
// the reducer read become a late span.
func (s *groupSender) scan(ctx context.Context, l *lane) error {
	came := false
	for _, key := range l.keys {
		ranges, err := s.cfg.Channel.TimesWithData(
			ctx, key, telem.TimeRange{Start: l.ends[key], End: telem.TimeStampMax},
		)
		if err != nil {
			return err
		}
		if len(ranges) == 0 {
			continue
		}
		came = true
		end := ranges[len(ranges)-1].End
		if tr := l.ends[key].Range(min(l.read, end)); tr.Start < tr.End {
			s.owe([]late.Fill{{Channel: key, TimeRange: tr}})
		}
		l.ends[key] = end
	}
	if !came {
		return nil
	}
	l.since = time.Now()
	if !l.ended {
		return nil
	}
	// The group whose value went out early goes on.
	if err := s.begin(ctx, l); err != nil {
		return err
	}
	return s.scan(ctx, l)
}

// advance reduces the new samples of l, and returns the values of the groups that
// ended. The last group of a quiet lane ends early.
func (s *groupSender) advance(ctx context.Context, l *lane) (framer.Frame, error) {
	var (
		values framer.Frame
		tr     = l.read.Range(lo.Max(lo.Values(l.ends)))
	)
	if tr.Start >= tr.End {
		quiet := max(s.cfg.QuietTime, l.length).Duration()
		if !l.ended && time.Since(l.since) >= quiet {
			var apart []late.Fill
			values, apart = l.reducer.End()
			l.ended = true
			s.owe(apart)
		}
		return values, nil
	}
	err := s.read(ctx, l.keys, tr, func(fr framer.Frame) error {
		for key, stamps := range fr.Entries() {
			if uint32(key) != stamps.Clock {
				continue
			}
			starts := stamps.Downsample(s.size)
			for i := range int(starts.Len()) {
				start := starts.ValueAt[telem.TimeStamp](i)
				l.length, l.start = telem.TimeSpan(start-l.start), start
			}
		}
		points, apart := l.reducer.Add(fr)
		values = values.Extend(points)
		s.owe(apart)
		return nil
	})
	l.open, l.read = l.start, tr.End
	if !l.reducer.IsOpen() {
		l.open = l.read
	}
	return values, err
}

// read gives the samples of keys in tr to each.
func (s *groupSender) read(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
	each func(framer.Frame) error,
) (err error) {
	it, err := s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: keys, Bounds: tr, ChunkSize: chunkSize,
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	for ok := it.SeekFirst(); ok && it.Next(framer.IteratorAutoSpan); {
		if err := s.frames.wait(ctx, nil); err != nil {
			return err
		}
		if err := each(it.Value()); err != nil {
			return err
		}
	}
	return it.Error()
}

// write writes the values of new groups, and asks the other Core to store them.
func (s *groupSender) write(ctx context.Context, values framer.Frame) error {
	if s.writer == nil {
		w, err := s.open(ctx, framer.WriterModePersistStream, s.keys, telem.TimeRange{})
		if err != nil {
			return err
		}
		s.writer, s.wrote = w, make(map[channel.Key]telem.TimeStamp)
	}
	for key := range values.Keys() {
		if lo.HasKey(s.copies, key) && !lo.HasKey(s.wrote, key) {
			s.wrote[key] = values.TimeOf(key).Series[0].ValueAt[telem.TimeStamp](0)
		}
	}
	err := s.writer.Write(ctx, values)
	if err == nil {
		err = s.writer.Commit()
	}
	if errors.Is(err, io.EOF) {
		// The writer there ended, and not every value of this frame is in Unanswered.
		w := s.writer
		if err = s.close(); err == nil {
			err = w.Err()
		}
	}
	return err
}

// open opens a writer for values of keys. The time groups are those of the samples in
// tr, or of the newest ones when tr is zero.
func (s *groupSender) open(
	ctx context.Context,
	mode framer.WriterMode,
	keys channel.Keys,
	tr telem.TimeRange,
) (*writer.Writer, error) {
	var (
		groups []channel.Keys
		err    error
	)
	if tr.IsZero() {
		groups, err = s.cfg.Framer.LatestClockGroups(ctx, keys)
	} else {
		groups, err = s.cfg.Framer.ClockGroups(ctx, keys, tr)
	}
	if err != nil {
		return nil, err
	}
	cfg := s.writerConfig(mode, s.copies, groups)
	// The values follow each other, so nothing between two of them is left out.
	cfg.OnSkip = func([]late.Fill) {}
	cfg.OnHold = func(channel.Keys, writer.Hold) {}
	cfg.OnStore = func([]late.Fill) { s.update(func(st *State) { st.Err = nil }) }
	from := lo.SliceToMap(keys, func(key channel.Key) (channel.Key, telem.TimeStamp) {
		return key, 0
	})
	return writer.Open(ctx, cfg, from)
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

// clear deletes the values in ranges from the copies, but not those of times for which
// this Core has no samples, as it cannot make them again. The writer closes first when
// it holds one of the times.
func (s *groupSender) clear(
	ctx context.Context,
	ranges map[channel.Key][]telem.TimeRange,
) error {
	byRange := make(map[telem.TimeRange]channel.Keys)
	for key, trs := range ranges {
		for _, tr := range trs {
			held, err := s.cfg.Channel.TimesWithData(ctx, key, tr)
			if err != nil {
				return err
			}
			for _, h := range within(held, tr) {
				byRange[h] = append(byRange[h], s.copies[key].Key)
			}
			if wrote, ok := s.wrote[key]; ok && wrote < tr.End {
				if err := s.close(); err != nil {
					return err
				}
			}
		}
	}
	deletes, ctx := errgroup.WithContext(ctx)
	deletes.SetLimit(MaxAsks)
	for tr, there := range byRange {
		deletes.Go(func() error {
			return s.cfg.Remote.DeleteTimeRange(ctx, there, tr)
		})
	}
	return deletes.Wait()
}

// sendPart makes the groups again that the newest part of the late spans touches. It
// returns false when there is nothing to send, or when the other Core did not take the
// part.
func (s *groupSender) sendPart(ctx context.Context) (bool, error) {
	var end telem.TimeStamp
	for _, sp := range s.spans {
		end = max(end, sp.ranges[len(sp.ranges)-1].End)
	}
	if end == 0 {
		return false, nil
	}
	part := telem.TimeRange{Start: max(0, end-telem.TimeStamp(s.window.Span)), End: end}
	start := time.Now()
	groups, err := s.touched(ctx, part)
	if err != nil || len(groups) == 0 {
		return err == nil, err
	}
	if err = s.clear(ctx, groups); err != nil {
		return false, err
	}
	whole, err := s.makeAgain(ctx, groups)
	if errors.Is(err, control.ErrHeld) {
		// A writer that ended can hold its time until it closed there.
		s.update(func(st *State) { st.Err = err })
		whole, err = false, nil
	}
	if err != nil {
		return false, err
	}
	if !whole {
		s.window.Reset()
		return false, nil
	}
	for _, sp := range s.spans {
		sp.ranges = without(sp.ranges, groups[sp.Channel])
	}
	s.confirm()
	s.window.Took(time.Since(start))
	return true, nil
}

// touched returns, for each channel, the times of the groups that the late spans touch
// in part. A lane begins again when one of them touches its open group.
func (s *groupSender) touched(
	ctx context.Context,
	part telem.TimeRange,
) (map[channel.Key][]telem.TimeRange, error) {
	touched := make(map[channel.Key][]telem.TimeRange)
	for _, l := range s.lanes {
		var again bool
		for _, sp := range s.spans {
			if !slices.Contains(l.keys, sp.Channel) {
				continue
			}
			for _, r := range within(sp.ranges, part) {
				if r.End > l.whole() {
					again = true
					s.lower(sp.Channel, r.Start)
					sp.ranges = without(sp.ranges, []telem.TimeRange{r})
					continue
				}
				groups, err := s.wholeGroups(ctx, l, sp.Channel, r)
				if err != nil {
					return nil, err
				}
				if groups.IsZero() {
					sp.ranges = without(sp.ranges, []telem.TimeRange{r})
					continue
				}
				touched[sp.Channel] = join(append(touched[sp.Channel], groups))
			}
		}
		if again {
			if err := s.begin(ctx, l); err != nil {
				return nil, err
			}
		}
	}
	s.confirm()
	return touched, nil
}

// wholeGroups returns the time from the first to the last sample of the groups that tr
// touches, which are all whole or have ended early. It returns zero when this Core no
// longer has their samples.
func (s *groupSender) wholeGroups(
	ctx context.Context,
	l *lane,
	key channel.Key,
	tr telem.TimeRange,
) (telem.TimeRange, error) {
	start, _, err := s.lastStart(ctx, key, tr.Start+1)
	if err != nil {
		return telem.TimeRange{}, err
	}
	end, found, err := s.firstStart(ctx, key, tr.End)
	if err != nil {
		return telem.TimeRange{}, err
	}
	if !found || end > l.whole() {
		end = l.whole()
	}
	held, err := s.cfg.Channel.TimesWithData(
		ctx, key, telem.TimeRange{Start: start, End: end},
	)
	if err != nil || len(held) == 0 {
		return telem.TimeRange{}, err
	}
	return telem.TimeRange{Start: held[0].Start, End: held[len(held)-1].End}, nil
}

// join returns ranges in time order, with those that touch as one.
func join(ranges []telem.TimeRange) []telem.TimeRange {
	slices.SortFunc(ranges, func(a, b telem.TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	joined := ranges[:1]
	for _, r := range ranges[1:] {
		if last := &joined[len(joined)-1]; r.Start <= last.End {
			last.End = max(last.End, r.End)
		} else {
			joined = append(joined, r)
		}
	}
	return joined
}

// lower moves the position of key back to at most to.
func (s *groupSender) lower(key channel.Key, to telem.TimeStamp) {
	s.update(func(st *State) { st.Positions[key] = min(st.Positions[key], to) })
}

// makeAgain writes the values of the samples in groups, which are whole groups. It
// returns false when the other Core did not store all of them.
func (s *groupSender) makeAgain(
	ctx context.Context,
	groups map[channel.Key][]telem.TimeRange,
) (whole bool, err error) {
	type read struct {
		telem.TimeRange
		// alone is the one channel to read, or zero for all with the same times.
		alone channel.Key
	}
	var (
		reads = make(map[read]channel.Keys)
		all   telem.TimeRange
	)
	for key, trs := range groups {
		for _, tr := range trs {
			r := read{TimeRange: tr}
			if s.alone.Contains(key) {
				r.alone = key
			}
			reads[r] = append(reads[r], key)
			if all.IsZero() {
				all = tr
			}
			all = all.Union(tr)
		}
	}
	w, err := s.open(
		ctx, framer.WriterModePersistOnly, slices.Sorted(maps.Keys(groups)), all,
	)
	if err != nil {
		return false, err
	}
	refused := s.State().Refused
	defer func() {
		err = errors.Combine(errors.Skip(err, io.EOF), w.Close())
		if errors.Is(err, storage.ErrDiskFull) {
			s.onRefuse(writer.Response{Unsaved: true}, nil)
			err = nil
			whole = false
		}
		whole = whole && err == nil && s.State().Refused == refused
	}()
	committed := time.Now()
	write := func(points framer.Frame, apart []late.Fill) error {
		for _, f := range apart {
			s.alone.Add(f.Channel)
		}
		s.owe(apart)
		if points.Empty() {
			return nil
		}
		return w.Write(ctx, points)
	}
	for _, r := range slices.SortedFunc(maps.Keys(reads), func(a, b read) int {
		return cmp.Compare(a.Start, b.Start)
	}) {
		reducer := reduce.New(s.aggregation, s.size, len(reads[r]))
		if err = s.read(ctx, reads[r], r.TimeRange, func(fr framer.Frame) error {
			if err := write(reducer.Add(fr)); err != nil {
				return err
			}
			if err := w.TakeAnswers(); err != nil {
				return err
			}
			if time.Since(committed) < s.cfg.CommitInterval.Duration() {
				return nil
			}
			committed = time.Now()
			return w.Commit()
		}); err != nil {
			return false, err
		}
		if err = write(reducer.End()); err != nil {
			return false, err
		}
	}
	return true, nil
}

// deleteThere makes d, a delete here, on the other Core. The groups that d cut then get
// the values of what is left of them.
func (s *groupSender) deleteThere(ctx context.Context, d Delete) error {
	var again []*lane
	for _, l := range s.lanes {
		for _, key := range lo.Intersect(l.keys, d.Channels) {
			start, _, err := s.lastStart(ctx, key, d.TimeRange.Start)
			if err != nil {
				return err
			}
			if d.TimeRange.End > l.whole() {
				s.lower(key, start)
				if !slices.Contains(again, l) {
					again = append(again, l)
				}
				continue
			}
			end, found, err := s.firstStart(ctx, key, d.TimeRange.End)
			if err != nil {
				return err
			}
			if !found || end > l.whole() {
				end = l.whole()
			}
			s.owe([]late.Fill{{
				Channel: key, TimeRange: telem.TimeRange{Start: start, End: end},
			}})
		}
	}
	if err := s.close(); err != nil {
		return err
	}
	there := lo.Map(d.Channels, func(key channel.Key, _ int) channel.Key {
		return s.copies[key].Key
	})
	if err := s.cfg.Remote.DeleteTimeRange(ctx, there, d.TimeRange); err != nil {
		return err
	}
	for _, l := range again {
		if err := s.begin(ctx, l); err != nil {
			return err
		}
	}
	s.cfg.Deletes.made(d)
	return nil
}
