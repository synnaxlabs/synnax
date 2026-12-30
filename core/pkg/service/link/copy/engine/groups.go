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
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/writer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sync/errgroup"
)

// findAtOnce is the most channels of one search for the starts of groups. The search
// takes the square of it.
const findAtOnce = 128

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
	before, err := s.scan(ctx)
	if err != nil {
		return err
	}
	for key, tr := range before {
		s.owe([]late.Fill{{Channel: key, TimeRange: tr}})
		s.heads[key].sent = tr.End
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

// step does the next thing that waits, and returns false when nothing does.
func (s *groupSender) step(ctx, wCtx context.Context) (bool, error) {
	if err := s.settle(); err != nil {
		return false, err
	}
	if d, ok := s.cfg.Deletes.first(s.keys); ok {
		err := s.deleteThere(ctx, d)
		if !errors.Is(err, control.ErrHeld) {
			return true, err
		}
		// The delete waits for the writer there, and the values do not.
		s.update(func(st *State) { st.Err = err })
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

// scan returns, for each channel, the time of the samples after its head whose groups
// go out: those of the groups that another one follows, and of the last one of a quiet
// channel.
func (s *groupSender) scan(
	ctx context.Context,
) (map[channel.Key]telem.TimeRange, error) {
	var (
		now    = time.Now()
		groups = make(map[channel.Key]telem.TimeRange)
		more   channel.Keys
		first  = make(map[channel.Key]telem.TimeStamp)
	)
	for _, key := range s.keys {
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

// start is the first sample of a group.
type start struct {
	at telem.TimeStamp
	// after is how long the group before it took, or zero when the read did not show
	// that.
	after telem.TimeSpan
}

// findStarts returns the last start of each of keys in tr, or the first one when last
// is false. The result does not hold a channel with none.
func (s *groupSender) findStarts(
	ctx context.Context, keys channel.Keys, tr telem.TimeRange, last bool,
) (map[channel.Key]start, error) {
	found := make(map[channel.Key]start, len(keys))
	if tr.Start >= tr.End {
		return found, nil
	}
	for _, keys := range lo.Chunk(keys, findAtOnce) {
		for some := true; some && len(keys) > 0; {
			// A channel can have none for long, and the search must not read the others
			// on for it.
			var err error
			if some, err = s.findSome(ctx, keys, tr, last, found); err != nil {
				return nil, err
			}
			keys = lo.Reject(keys, func(key channel.Key, _ int) bool {
				return lo.HasKey(found, key)
			})
		}
	}
	return found, nil
}

// findSome adds what findStarts returns to found for some of keys, and returns false
// when there is no start of any.
func (s *groupSender) findSome(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
	last bool,
	found map[channel.Key]start,
) (some bool, err error) {
	it, err := s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      keys,
		Bounds:    tr,
		ChunkSize: 2 * int64(s.size),
		Reduction: telem.Reduction{Variant: telem.StrideReduction{Factor: s.size}},
	})
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	seek, next := it.SeekFirst, it.Next
	if last {
		seek, next = it.SeekLast, it.Prev
	}
	for ok := seek(); ok && !some && next(framer.IteratorAutoSpan); {
		fr := it.Value()
		for _, key := range keys {
			for _, d := range fr.Get(key).Series {
				stamps, ok := fr.Get(channel.Key(d.Clock)).Within(d.AlignmentBounds())
				if !ok || d.Len() == 0 {
					continue
				}
				st := start{at: stamps.ValueAt[telem.TimeStamp](0)}
				if n := int(d.Len()); last {
					st.at = stamps.ValueAt[telem.TimeStamp](n - 1)
					if n > 1 {
						st.after = telem.TimeSpan(
							st.at - stamps.ValueAt[telem.TimeStamp](n-2),
						)
					}
				}
				if f, ok := found[key]; !ok || (st.at > f.at) == last {
					found[key], some = st, true
				}
			}
		}
	}
	return some, it.Error()
}

// sendNew sends the values of the groups that ended since the last scan, and those of
// the last groups of channels that are quiet.
func (s *groupSender) sendNew(ctx, wCtx context.Context) error {
	defer func() { s.scanned = time.Now() }()
	if (s.writer == nil || len(s.writer.Unanswered()) == 0) &&
		len(s.cfg.Fills.All()) == 0 {
		// The attempt worked since the last scan, and the other Core has every value.
		s.update(func(st *State) { st.Err = nil })
	}
	found, err := s.scan(ctx)
	if err != nil || len(found) == 0 {
		return err
	}
	groups, err := s.fromPartStarts(ctx, found)
	if err != nil {
		return err
	}
	batches, err := s.batches(ctx, groups)
	if err != nil {
		return err
	}
	err = s.clear(ctx, lo.FilterMap(batches, func(b batch, _ int) (batch, bool) {
		b.keys = lo.Filter(b.keys, func(key channel.Key, _ int) bool {
			return s.heads[key].unsure
		})
		return b, len(b.keys) > 0
	}))
	if errors.Is(err, control.ErrHeld) {
		// The next search tries again, and late spans go on until then.
		s.update(func(st *State) { st.Err = err })
		return nil
	}
	if err != nil {
		return err
	}
	if err = s.writeNew(ctx, wCtx, batches); err != nil {
		return err
	}
	for key, tr := range found {
		h := s.heads[key]
		h.sent, h.unsure = tr.End, tr.End == h.stored
	}
	return nil
}

// fromPartStarts returns the times in found, each from the start of the part of a group
// that the other Core can hold a value of. It owes a time that it cannot send as new
// values, and drops it from found.
func (s *groupSender) fromPartStarts(
	ctx context.Context, found map[channel.Key]telem.TimeRange,
) (map[channel.Key][]telem.TimeRange, error) {
	unsure := make(map[telem.TimeStamp]channel.Keys)
	groups := make(map[channel.Key][]telem.TimeRange, len(found))
	for key, tr := range found {
		groups[key] = []telem.TimeRange{tr}
		if s.heads[key].unsure {
			unsure[tr.Start] = append(unsure[tr.Start], key)
		}
	}
	for first, keys := range unsure {
		starts, err := s.partStarts(ctx, keys, first+1)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			tr := max(starts[key], s.cfg.Start).Range(found[key].End)
			held, err := s.cfg.Channel.TimesWithData(ctx, key, tr.Start.Range(first+1))
			if err != nil {
				return nil, err
			}
			if len(held) == 1 {
				groups[key] = []telem.TimeRange{tr}
				continue
			}
			// The copy can keep a value from a hole in the group, and a live writer
			// cannot write around it.
			s.owe([]late.Fill{{Channel: key, TimeRange: found[key]}})
			h := s.heads[key]
			h.sent, h.unsure = tr.End, tr.End == h.stored
			delete(groups, key)
			delete(found, key)
		}
	}
	return groups, nil
}

// batch is a part of the time of some channels which all have samples for the same
// times in it, so one read gives whole groups with the same times for each.
type batch struct {
	keys channel.Keys
	// held holds the parts with samples, in time order. There is at least one.
	held []telem.TimeRange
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
// this Core has no samples, as it cannot make them again. The writer closes first when
// it holds one of the times.
func (s *groupSender) clear(ctx context.Context, batches []batch) error {
	for _, b := range batches {
		if lo.SomeBy(b.keys, func(key channel.Key) bool {
			wrote, ok := s.wrote[key]
			return ok && wrote < b.held[len(b.held)-1].End
		}) {
			if err := s.close(); err != nil {
				return err
			}
			break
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
	cfg.OnStore = func([]late.Fill) { s.update(func(st *State) { st.Err = nil }) }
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
	batches, err := s.batches(ctx, groups)
	if err != nil {
		return false, err
	}
	var whole bool
	if err = s.clear(ctx, batches); err == nil {
		whole, err = s.makeAgain(ctx, batches)
	}
	if errors.Is(err, cesium.ErrWriteConflict) {
		if batches, err = s.apart(ctx, batches); err == nil {
			whole, err = s.makeAgain(ctx, batches)
		}
	}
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

// apart deletes the values in batches from the copies again, and returns the parts of
// batches for whose time the copies still hold values. Those are of samples that this
// Core has no more, such as after its cleanup rules, so the copies keep them, and what
// came late in their time stays out.
func (s *groupSender) apart(ctx context.Context, batches []batch) ([]batch, error) {
	if err := s.clear(ctx, batches); err != nil {
		return nil, err
	}
	var (
		mu     sync.Mutex
		groups = make(map[channel.Key][]telem.TimeRange)
	)
	asks, askCtx := errgroup.WithContext(ctx)
	asks.SetLimit(MaxAsks)
	for _, b := range batches {
		all := b.held[0].Union(b.held[len(b.held)-1])
		for _, key := range b.keys {
			asks.Go(func() error {
				there, err := s.cfg.Remote.TimesWithData(askCtx, s.copies[key].Key, all)
				if err != nil {
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				groups[key] = append(
					groups[key], without([]telem.TimeRange{all}, there)...,
				)
				return nil
			})
		}
	}
	if err := asks.Wait(); err != nil {
		return nil, err
	}
	return s.batches(ctx, groups)
}

// touched returns, for each channel, the times of the groups that the late spans touch
// in part, up to its head. It drops the spans after the heads, whose samples go out as
// new ones.
func (s *groupSender) touched(
	ctx context.Context,
	part telem.TimeRange,
) (map[channel.Key][]telem.TimeRange, error) {
	// late is what part holds of the late samples from first on.
	type late struct {
		telem.TimeRange
		first telem.TimeStamp
	}
	reads := make(map[late]channel.Keys)
	for _, sp := range s.spans {
		sent := s.heads[sp.Channel].sent
		for _, r := range sp.ranges {
			l := late{TimeRange: r, first: r.Start}
			l.Start, l.End = max(r.Start, part.Start), min(r.End, part.End, sent)
			if l.Start < l.End {
				reads[l] = append(reads[l], sp.Channel)
			}
		}
		sp.ranges = within(sp.ranges, telem.TimeRange{End: sent})
	}
	s.confirm()
	touched := make(map[channel.Key][]telem.TimeRange)
	for l, keys := range reads {
		starts, ends, err := s.around(ctx, keys, l.TimeRange)
		if err != nil {
			return nil, err
		}
		if l.first < l.Start {
			// The first late sample can divide the group before it too. A part that
			// takes that sample along must hold that group, since no other part will.
			whole := lo.Filter(keys, func(key channel.Key, _ int) bool {
				return starts[key] <= l.first
			})
			before, err := s.partStarts(ctx, whole, l.first)
			if err != nil {
				return nil, err
			}
			for _, key := range whole {
				starts[key] = max(before[key], s.cfg.Start)
			}
		}
		for _, key := range keys {
			touched[key] = append(touched[key], starts[key].Range(ends[key]))
		}
	}
	for key, groups := range touched {
		touched[key] = join(groups)
	}
	return touched, nil
}

// partStarts returns the time of the first sample of the part of a group that the last
// sample of each of keys before end is in. The result does not hold a channel with no
// sample there.
func (s *groupSender) partStarts(
	ctx context.Context, keys channel.Keys, end telem.TimeStamp,
) (map[channel.Key]telem.TimeStamp, error) {
	starts := make(map[channel.Key]telem.TimeStamp, len(keys))
	for _, keys := range lo.Chunk(keys, findAtOnce) {
		for len(keys) > 0 {
			// As in findStarts, the search does not read a channel on for the others.
			known, err := s.somePartStarts(ctx, keys, end, starts)
			if err != nil {
				return nil, err
			}
			if len(known) == 0 {
				break
			}
			keys = lo.Without(keys, known...)
		}
	}
	return starts, nil
}

// somePartStarts adds what partStarts returns to starts, and returns the channels for
// which that is final. It returns none when that is so for all.
func (s *groupSender) somePartStarts(
	ctx context.Context,
	keys channel.Keys,
	end telem.TimeStamp,
	starts map[channel.Key]telem.TimeStamp,
) (known channel.Keys, err error) {
	it, err := s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: keys, Bounds: telem.TimeRange{End: end}, ChunkSize: int64(s.size),
	})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	groups := make(map[channel.Key]telem.Alignment, len(keys))
	for ok := it.SeekLast(); ok && len(known) == 0 &&
		it.Prev(framer.IteratorAutoSpan); {
		fr := it.Value()
		for _, key := range keys {
			for _, d := range slices.Backward(fr.Get(key).Series) {
				if d.Len() == 0 {
					continue
				}
				bounds := d.AlignmentBounds()
				in := telem.GroupStart(bounds.Upper-1, s.size)
				if group, ok := groups[key]; ok && group != in {
					known = append(known, key)
					break
				}
				groups[key] = in
				first := max(in, bounds.Lower)
				stamps, ok := fr.Get(channel.Key(d.Clock)).Within(bounds)
				if !ok {
					return nil, errors.New("some samples came without their times")
				}
				starts[key] = stamps.ValueAt[telem.TimeStamp](int(first - bounds.Lower))
				if first == in {
					known = append(known, key)
					break
				}
			}
		}
	}
	return known, it.Error()
}

// around returns, for each of keys, the start of the part of a group that the last
// sample before tr is in, and the first start of a group from the end of tr on. Where
// there is none, these are the start of the copy and the head of the channel. Samples
// in tr can divide the first group, also when they begin a group of their own.
func (s *groupSender) around(
	ctx context.Context, keys channel.Keys, tr telem.TimeRange,
) (starts, ends map[channel.Key]telem.TimeStamp, err error) {
	before, err := s.partStarts(ctx, keys, tr.Start)
	if err != nil {
		return nil, nil, err
	}
	after, err := s.findStarts(
		ctx, keys, telem.TimeRange{Start: tr.End, End: telem.TimeStampMax}, false,
	)
	if err != nil {
		return nil, nil, err
	}
	starts = make(map[channel.Key]telem.TimeStamp, len(keys))
	ends = make(map[channel.Key]telem.TimeStamp, len(keys))
	for _, key := range keys {
		starts[key] = max(before[key], s.cfg.Start)
		ends[key] = s.heads[key].sent
		if a, ok := after[key]; ok {
			ends[key] = min(ends[key], a.at)
		}
	}
	return starts, ends, nil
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

// makeAgain writes the values of batches, which the copies do not hold. It returns
// false when the other Core did not store all of them.
func (s *groupSender) makeAgain(
	ctx context.Context,
	batches []batch,
) (whole bool, err error) {
	if len(batches) == 0 {
		return true, nil
	}
	var (
		all  = batches[0].held[0]
		keys channel.Keys
	)
	for _, b := range batches {
		all = all.Union(b.held[0]).Union(b.held[len(b.held)-1])
		keys = append(keys, b.keys...)
	}
	keys = lo.Uniq(keys)
	clocks, err := s.cfg.Framer.ClockGroups(ctx, keys, all)
	if err != nil {
		return false, err
	}
	whole = true
	w, err := s.open(ctx, framer.WriterModePersistOnly, keys, clocks,
		func(res writer.Response, _ []late.Fill) {
			whole = false
			// The spans stay as they are, so there is nothing to add.
			s.onRefuse(res, nil)
		},
	)
	if err != nil {
		return false, err
	}
	defer func() {
		err = errors.Combine(errors.Skip(err, io.EOF), w.Close())
		if errors.Is(err, storage.ErrDiskFull) {
			// The new values still stream there, so the attempt goes on.
			s.onRefuse(writer.Response{Unsaved: true}, nil)
			whole, err = false, nil
		}
	}()
	committed := time.Now()
	for _, b := range batches {
		if err = s.values(ctx, b, func(points framer.Frame) error {
			if err := w.Write(ctx, points); err != nil {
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
	}
	return whole, nil
}

// deleteThere makes d, a delete here, on the other Core. The groups that d cut then get
// the values of what is left of them, and of what came in the time of d since.
func (s *groupSender) deleteThere(ctx context.Context, d Delete) error {
	// A writer there keeps its newest values from a delete.
	if err := s.close(); err != nil {
		return err
	}
	if err := s.cfg.Remote.DeleteTimeRange(
		ctx, s.there(d.Channels), d.TimeRange,
	); err != nil {
		return err
	}
	starts, ends, err := s.around(ctx, d.Channels, d.TimeRange)
	if err != nil {
		return err
	}
	for _, key := range d.Channels {
		if tr := starts[key].Range(ends[key]); tr.Start < tr.End {
			s.owe([]late.Fill{{Channel: key, TimeRange: tr}})
		}
		if h := s.heads[key]; s.back(key, h.sent) < h.sent {
			h.sent, h.unsure = s.back(key, h.sent), true
		}
	}
	// The deletes must not lose an end that the positions do not hold yet.
	if err := s.settle(); err != nil {
		return err
	}
	s.cfg.Deletes.made(d)
	return nil
}
