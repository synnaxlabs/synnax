// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"context"
	"maps"
	"slices"
	"sync/atomic"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

// groupSizer picks the group size of each channel that an iterator reads raw and
// reduces in the service layer. A channel's group size is the one storage picks for the
// busiest channel it depends on, so reads of a channel reduce the same way with or
// without calculated channels in the request. The outputs on a clock of a
// calculation count the samples of several clocks, so their group size is the one for
// the samples of all of them.
type groupSizer struct {
	framer *framer.Service
	limit  telem.LimitReduction
	// sources maps each channel of the read to the stored channels its group size
	// follows.
	sources map[channel.Key]channel.Keys
}

// groupSizes holds the group sizes of a reduced read.
type groupSizes struct {
	// channels holds the size of each output channel.
	channels map[channel.Key]uint32
	// samples holds the counts that groupSizer.samples returns.
	samples map[channel.Key]int64
}

// resolve returns the group sizes for reads over bounds.
func (g *groupSizer) resolve(
	ctx context.Context,
	bounds telem.TimeRange,
) (groupSizes, error) {
	samples, err := g.samples(ctx, bounds)
	if err != nil {
		return groupSizes{}, err
	}
	sizes := make(map[channel.Key]uint32, len(g.sources))
	for key, sources := range g.sources {
		var most int64
		for _, source := range sources {
			most = max(most, samples[source])
		}
		sizes[key] = telem.GroupSize(most, g.limit.PointLimit, g.limit.Aggregation)
	}
	return groupSizes{channels: sizes, samples: samples}, nil
}

// samples returns the count of samples of each source, and of each clock that times
// one, over bounds. For a source on several clocks, it is the count on the busiest one,
// since storage picks a group size for each clock. For more samples than the point
// limit, it is the most that storage decimates with the same group size. Every series
// of the read carries that size as its alignment multiple.
func (g *groupSizer) samples(
	ctx context.Context,
	bounds telem.TimeRange,
) (samples map[channel.Key]int64, err error) {
	keys := make(set.Set[channel.Key])
	for _, sources := range g.sources {
		keys.Add(sources...)
	}
	samples = make(map[channel.Key]int64, len(keys))
	if len(keys) == 0 {
		return samples, nil
	}
	iter, err := g.framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   keys.Slice(),
		Bounds: bounds,
		Reduction: telem.Reduction{Variant: telem.LimitReduction{
			Aggregation: telem.AggregationDecimate,
			PointLimit:  g.limit.PointLimit,
		}},
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if err = errors.Combine(err, iter.Close()); err != nil {
			samples = nil
		}
	}()
	type part struct {
		key   channel.Key
		clock uint32
	}
	// whole holds the counts from a multiple, which stands for each sample on the
	// clock, also those that storage cannot reduce. counts holds the samples of the
	// others.
	whole, counts := make(map[part]int64), make(map[part]int64, len(keys))
	if iter.SeekFirst() && iter.Next(telem.TimeSpanMax) {
		for key, s := range iter.Value().Entries() {
			p := part{key: key, clock: s.Clock}
			if multiple := s.Multiple(); multiple > 1 {
				whole[p] = int64(multiple) * int64(g.limit.PointLimit)
			} else {
				counts[p] += s.Len()
			}
		}
	}
	if err = iter.Error(); err != nil {
		return nil, err
	}
	maps.Copy(counts, whole)
	for p, count := range counts {
		samples[p.key] = max(samples[p.key], count)
	}
	return samples, nil
}

// reducer reduces the series of each response with the group size of its channel. The
// last reduced series of each channel waits for the next response, and takes the
// points of a group cut between the two responses. A read split into chunks therefore
// reduces the same as one read. The reducer sends the waiting series before any
// response that is not data.
//
// The stamps of a series reduce with it, so channels on one clock can have samples at
// other places of it.
type reducer struct {
	confluence.AbstractUnarySink[paced]
	confluence.AbstractUnarySource[Response]
	aggregation telem.Aggregation
	limit       uint32
	// sources is that of the group sizer. Its keys are the channels of the read.
	sources map[channel.Key]channel.Keys
	// timeKeys holds what the alignments on the clocks of calculations count.
	timeKeys *calculator.TimeKeys
	// groupSizes holds the group sizes. The request path replaces them before it
	// forwards a request with new bounds, so every response to that request sees the
	// new sizes.
	groupSizes atomic.Pointer[groupSizes]
	// waiting holds the last reduced series of each channel.
	waiting map[channel.Key]waitingSeries
	// order holds the keys of waiting in the order in which they began to wait.
	order []channel.Key
}

// samples are samples of a channel to reduce.
type samples struct {
	key            channel.Key
	values, stamps telem.Series
	// timed is true when the read takes the stamps. It takes those of a clock that it
	// names as a channel of its own instead.
	timed bool
	at    telem.Alignments
	// visit is an alignment at which a group starts. Samples with another one are not
	// the next of these. It is the First of the visit of samples on the clock of a
	// calculation, or else the start of the domain.
	visit telem.Alignment
}

// points is a reduced series.
type points struct {
	telem.Series
	// head and tail summarize the first and the last group of the series when it holds
	// only a part of them.
	head, tail *telem.Group
}

// absorb has p take the points of the group that p and next each hold a part of. It
// returns true when next has no other points. Then next becomes the whole series.
func (p *points) absorb(next *points) bool {
	var merged telem.Group
	p.Series, next.Series, merged = p.AbsorbNext(next.Series, *p.tail, *next.head)
	if next.Len() > 0 {
		return false
	}
	if next.tail != nil {
		next.tail = &merged
	}
	next.Series = p.Series
	return true
}

// waitingSeries is a reduced series that waits for the series after it.
type waitingSeries struct {
	values points
	// stamps holds the points of the stamps when timed is true.
	stamps points
	timed  bool
	// tailStart is the stamp of the first sample of the last group, when the series
	// holds only a part of it and own is true.
	tailStart telem.TimeStamp
	// own is true for a series on the clock of a calculation.
	own bool
	// visit is that of the samples.
	visit telem.Alignment
	// end is the alignment past the last sample that the series stands for.
	end telem.Alignment
}

// cutLast returns the points of s before the last group of w, and those of the group. s
// holds the values or the stamps of w, which has only a part of the group.
func (w *waitingSeries) cutLast(
	s telem.Series,
	perGroup int64,
) (before, last telem.Series) {
	density := int64(s.DataType.Density())
	before, last = s, s
	whole := int64(len(s.Data)) - perGroup*density
	before.Data = s.Data[:whole:whole]
	if whole > 0 {
		before.TimeRange.End = w.tailStart
		last.Data, last.TimeRange.Start = s.Data[whole:], w.tailStart
		last.Alignment = w.values.tail.Start()
	}
	count := uint32(w.end - last.Alignment)
	if last.Len() > int64(count) {
		// The two points of a group of one sample are equal.
		last.Data = last.Data[:int64(count)*density]
	}
	last.AlignmentMultiple = min(s.Multiple(), count/uint32(last.Len()))
	return before, last
}

// reducedFrame is a frame of reduced series, each with its stamps.
type reducedFrame struct {
	framer.Frame
	times set.Set[timePart]
}

// timePart names a series of stamps in a frame.
type timePart struct {
	clock  uint32
	bounds telem.AlignmentBounds
}

func newReducedFrame(count int) *reducedFrame {
	return &reducedFrame{Frame: frame.Alloc(count), times: make(set.Set[timePart])}
}

// add adds values, a series of key, and its stamps, which are empty when the read does
// not take them. It leaves out stamps for alignments that f has stamps for already.
func (f *reducedFrame) add(key channel.Key, values, stamps telem.Series) {
	f.Frame = f.Append(key, values)
	part := timePart{clock: values.Clock, bounds: values.AlignmentBounds()}
	if len(stamps.Data) == 0 || f.times.Contains(part) {
		return
	}
	f.times.Add(part)
	f.Frame = f.Append(channel.Key(values.Clock), stamps)
}

// addLast adds the series of key that w holds when no series continues it. The clock of
// a calculation can leave a stretch in the middle of a group and come back to it later,
// so there the points of that group are a series of their own, and take no alignment
// past the last sample.
func (r *reducer) addLast(out *reducedFrame, key channel.Key, w waitingSeries) {
	if !w.own || w.values.tail == nil {
		out.add(key, w.values.Series, w.stamps.Series)
		return
	}
	var (
		perGroup             = r.aggregation.PointsPerGroup()
		before, last         = w.cutLast(w.values.Series, perGroup)
		beforeStamps, stamps telem.Series
	)
	if w.timed {
		beforeStamps, stamps = w.cutLast(w.stamps.Series, perGroup)
	}
	if len(before.Data) > 0 {
		out.add(key, before, beforeStamps)
	}
	out.add(key, last, stamps)
}

func newReducer(
	sizer *groupSizer,
	sizes groupSizes,
	timeKeys *calculator.TimeKeys,
) *reducer {
	r := &reducer{
		aggregation: sizer.limit.Aggregation,
		limit:       sizer.limit.PointLimit,
		sources:     sizer.sources,
		timeKeys:    timeKeys,
		waiting:     make(map[channel.Key]waitingSeries),
	}
	r.groupSizes.Store(&sizes)
	return r
}

// sizeAt returns the group size of the outputs in domain on clock, the clock of a
// calculation.
func (r *reducer) sizeAt(clock, domain uint32) uint32 {
	samples := r.groupSizes.Load().samples
	total := r.timeKeys.Sum(clock, domain, func(clock uint32) uint64 {
		return uint64(samples[channel.Key(clock)])
	})
	return telem.GroupSize(int64(total), r.limit, r.aggregation)
}

func (r *reducer) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(r.Out)
	sCtx.Go(func(ctx context.Context) error {
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case res, ok := <-r.In.Outlet():
				if !ok {
					return nil
				}
				if err := r.process(ctx, res); err != nil {
					return err
				}
			}
		}
	}, o.Signal...)
}

func (r *reducer) process(ctx context.Context, res paced) error {
	if res.Variant == ResponseVariantData {
		fr, err := r.reduce(res)
		if err != nil {
			return err
		}
		if fr.Count() > 0 {
			res.Frame = fr
			return signal.SendUnderContext(ctx, r.Out.Inlet(), res.Response)
		}
		return nil
	}
	if len(r.waiting) > 0 {
		if err := signal.SendUnderContext(ctx, r.Out.Inlet(), Response{
			Variant: ResponseVariantData,
			Command: res.Command,
			SeqNum:  res.SeqNum,
			Frame:   r.flush(),
		}); err != nil {
			return err
		}
	}
	return signal.SendUnderContext(ctx, r.Out.Inlet(), res.Response)
}

// reduce reduces the series of res and returns the series that no longer wait.
func (r *reducer) reduce(res paced) (framer.Frame, error) {
	var (
		fr    = res.Frame
		times = fr.Times()
		sizes = r.groupSizes.Load().channels
		out   = newReducedFrame(fr.Count())
	)
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		var (
			in       = samples{key: key, values: fr.RawSeriesAt(i), stamps: times[i]}
			clock    = channel.Key(in.values.Clock)
			_, named = r.sources[clock]
		)
		if key == clock && !named {
			// The stamps go with the values that they time.
			continue
		}
		in.timed = !named && in.stamps.DataType != "" &&
			!slices.Contains(res.hidden, clock)
		in.stamps.TimeRange = in.values.TimeRange
		if res.alignments != nil && res.alignments[i] != nil {
			in.at = res.alignments[i]
			r.reduceOutputs(out, in, res.visits[i])
			continue
		}
		size, ok := sizes[key]
		if !ok {
			return framer.Frame{}, errors.Newf("no group size for channel %v", key)
		}
		if size < 2 || !telem.Reducible(in.values.DataType) {
			r.release(out, key)
			if !in.timed {
				in.stamps = telem.Series{}
			}
			out.add(key, in.values, in.stamps)
			continue
		}
		// An empty series would end the wait of the series before it.
		if count := in.values.Len(); count > 0 {
			first := in.values.Alignment
			in.at = telem.Alignments{{First: first, Step: 1, Count: int(count)}}
			in.visit = telem.NewAlignment(first.DomainIndex(), 0)
			r.reduceSeries(out, in, size)
		}
	}
	return out.Frame, nil
}

// release adds the waiting series of key to out, for a series after it that does not
// reduce.
func (r *reducer) release(out *reducedFrame, key channel.Key) {
	if prev, ok := r.waiting[key]; ok {
		r.addLast(out, key, prev)
		delete(r.waiting, key)
		r.order = slices.DeleteFunc(r.order, func(k channel.Key) bool {
			return k == key
		})
	}
}

// reduceOutputs reduces in, outputs of a calculation on the clock of one, and adds the
// series of its channel that no longer wait to out. visits holds the visits of the
// samples. The outputs of each domain have a group size of their own.
func (r *reducer) reduceOutputs(
	out *reducedFrame,
	in samples,
	visits []calculator.Visit,
) {
	rest := in
	for i, visit := range visits {
		in, in.visit = rest, visit.First
		stretches := 0
		for count := 0; count < visit.Count; stretches++ {
			count += in.at[stretches].Count
		}
		in.at, rest.at = rest.at[:stretches], rest.at[stretches:]
		if i < len(visits)-1 {
			next := in.stamps.ValueAt[telem.TimeStamp](visit.Count)
			in.values, rest.values = split.Cut(in.values, visit.Count, next)
			in.stamps, rest.stamps = split.Cut(in.stamps, visit.Count, next)
			end := in.stamps.ValueAt[telem.TimeStamp](visit.Count-1) + 1
			in.values.TimeRange.End, in.stamps.TimeRange.End = end, end
		}
		size := r.sizeAt(in.values.Clock, visit.First.DomainIndex())
		if size >= 2 && telem.Reducible(in.values.DataType) {
			r.reduceSeries(out, in, size)
			continue
		}
		r.release(out, in.key)
		var stamps telem.Series
		pieces := split.AppendPieces(nil, in.stamps, in.stamps, in.at)
		for k, s := range split.AppendPieces(nil, in.values, in.stamps, in.at) {
			if in.timed {
				stamps = pieces[k]
			}
			out.add(in.key, s, stamps)
		}
	}
}

// reduceSeries reduces in in groups of size, and adds the series of its channel that no
// longer wait to out. It needs the stamps of in only when in is timed or on the clock
// of a calculation.
func (r *reducer) reduceSeries(out *reducedFrame, in samples, size uint32) {
	for {
		var (
			last  telem.Alignment
			count int
			shift = in.visit.SampleIndex() % size
			first = in.at[0].First
			w     = waitingSeries{
				timed: in.timed,
				own:   compiler.IsOwnClock(channel.Key(in.values.Clock)),
				visit: in.visit,
			}
		)
		w.values.Series, count, w.values.head, w.values.tail = in.values.
			ReduceCutAt(r.aggregation, size, shift, in.at)
		if in.timed {
			w.stamps.Series, _, w.stamps.head, w.stamps.tail = in.stamps.
				ReduceCutAt(r.aggregation, size, shift, in.at)
		}
		if w.own && w.values.tail != nil {
			w.tailStart = in.stamps.
				ValueAt[telem.TimeStamp](count - int(w.values.tail.Len()))
		}
		last, in.at = in.at.Take(count)
		w.end = last + 1
		more := len(in.at) > 0
		if more {
			var (
				next = in.stamps.ValueAt[telem.TimeStamp](count)
				end  = in.stamps.ValueAt[telem.TimeStamp](count-1) + 1
			)
			_, in.values = split.Cut(in.values, count, next)
			_, in.stamps = split.Cut(in.stamps, count, next)
			w.values.TimeRange.End, w.stamps.TimeRange.End = end, end
		}
		r.wait(out, in.key, first, w)
		if !more {
			return
		}
	}
}

// wait has w, a reduced series of key whose first sample is at first, wait in place of
// the waiting series, which it adds to out unless w becomes a part of it.
func (r *reducer) wait(
	out *reducedFrame,
	key channel.Key,
	first telem.Alignment,
	w waitingSeries,
) {
	prev, waits := r.waiting[key]
	if !waits {
		r.order = append(r.order, key)
		r.waiting[key] = w
		return
	}
	var (
		sameClock = prev.values.Clock == w.values.Clock
		// continues is true when w holds the next samples of the stretch of prev.
		continues = sameClock && prev.visit == w.visit && first >= prev.end
	)
	if (continues || (sameClock && !w.own)) && prev.timed == w.timed &&
		prev.values.tail != nil && w.values.head != nil &&
		prev.values.tail.Start() == w.values.head.Start() &&
		prev.values.DataType == w.values.DataType {
		whole := prev.values.absorb(&w.values)
		if w.timed {
			prev.stamps.absorb(&w.stamps)
		}
		if whole {
			w.tailStart = prev.tailStart
			r.waiting[key] = w
			return
		}
	}
	if continues {
		out.add(key, prev.values.Series, prev.stamps.Series)
	} else {
		r.addLast(out, key, prev)
	}
	r.waiting[key] = w
}

// flush returns and clears every waiting series.
func (r *reducer) flush() framer.Frame {
	out := newReducedFrame(len(r.waiting))
	for _, key := range r.order {
		r.addLast(out, key, r.waiting[key])
	}
	clear(r.waiting)
	r.order = r.order[:0]
	return out.Frame
}

// requestPlanner adapts the requests of a reduced read that runs calculations. It
// re-resolves the reducer's group sizes when a request changes the iterator's bounds,
// and turns Next or Prev with AutoSpan into a read of every remaining sample in its
// direction, so the reply holds exact groups.
type requestPlanner struct {
	confluence.LinearTransform[Request, Request]
	sizer   *groupSizer
	reducer *reducer
}

func newRequestPlanner(sizer *groupSizer, r *reducer) *requestPlanner {
	p := &requestPlanner{sizer: sizer, reducer: r}
	p.Transform = p.transform
	return p
}

func (p *requestPlanner) transform(
	ctx context.Context,
	req Request,
) (Request, bool, error) {
	switch req.Command {
	case CommandNext, CommandPrev:
		if req.Span == AutoSpan {
			req.Span = telem.TimeSpanMax
		}
		return req, true, nil
	case CommandSetBounds:
		sizes, err := p.sizer.resolve(ctx, req.Bounds)
		if err != nil {
			return Request{}, false, err
		}
		p.reducer.groupSizes.Store(&sizes)
		return req, true, nil
	case CommandSeekFirst,
		CommandSeekLast,
		CommandSeekLE,
		CommandSeekGE,
		CommandSeekKeyframe,
		CommandValid,
		CommandError:
		fallthrough
	default:
		return req, true, nil
	}
}
