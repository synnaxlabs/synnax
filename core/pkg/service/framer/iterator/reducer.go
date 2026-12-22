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
	"math"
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
// busiest index the channel depends on, so reads of a channel reduce the same way with
// or without calculated channels in the request. The outputs on a clock of a
// calculation count the samples of several clocks, so their group size is the sum of
// the sizes for those.
type groupSizer struct {
	framer *framer.Service
	limit  telem.LimitReduction
	// indexes maps each output channel to the index channels its group size follows.
	indexes map[channel.Key][]channel.Key
}

// groupSizes holds the group sizes of a reduced read.
type groupSizes struct {
	// channels holds the size of each output channel, and of each clock that times a
	// channel with no index.
	channels map[channel.Key]uint32
	// decimated holds the size that storage picks for each clock when it decimates.
	decimated map[channel.Key]uint32
}

// resolve returns the group sizes for reads over bounds.
func (g *groupSizer) resolve(
	ctx context.Context,
	bounds telem.TimeRange,
) (groupSizes, error) {
	decimated, err := g.decimate(ctx, bounds)
	if err != nil {
		return groupSizes{}, err
	}
	sizes := make(map[channel.Key]uint32, len(g.indexes))
	for key, indexes := range g.indexes {
		var size uint32
		for _, idx := range indexes {
			size = max(size, decimated[idx])
		}
		sizes[key] = g.limit.Aggregation.GroupSize(size)
	}
	// The read of a channel with no index holds the stamps of its clocks, which no
	// output names.
	for key, size := range decimated {
		if _, ok := g.indexes[key]; !ok {
			sizes[key] = g.limit.Aggregation.GroupSize(size)
		}
	}
	return groupSizes{channels: sizes, decimated: decimated}, nil
}

// decimate returns the group size storage picks for each index channel when it
// decimates the channel over bounds under the point limit. Every series of the read
// carries that size as its alignment multiple.
func (g *groupSizer) decimate(
	ctx context.Context,
	bounds telem.TimeRange,
) (sizes map[channel.Key]uint32, err error) {
	keys := make(set.Set[channel.Key])
	for _, indexes := range g.indexes {
		keys.Add(indexes...)
	}
	sizes = make(map[channel.Key]uint32, len(keys))
	if len(keys) == 0 {
		return sizes, nil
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
			sizes = nil
		}
	}()
	if iter.SeekFirst() && iter.Next(telem.TimeSpanMax) {
		for key, s := range iter.Value().Entries() {
			sizes[key] = max(sizes[key], s.Multiple())
		}
	}
	if err = iter.Error(); err != nil {
		return nil, err
	}
	return sizes, nil
}

// reducer reduces the series of each response with the group size of its channel. The
// last reduced series of each channel waits for the next response, and takes the
// points of a group cut between the two responses. A read split into chunks therefore
// reduces the same as one read. The reducer sends the waiting series before any
// response that is not data.
type reducer struct {
	confluence.AbstractUnarySink[paced]
	confluence.AbstractUnarySource[Response]
	aggregation telem.Aggregation
	// timeKeys holds what the alignments on the clocks of calculations count.
	timeKeys *calculator.TimeKeys
	// groupSizes holds the group sizes. The request path replaces them before it
	// forwards a request with new bounds, so every response to that request sees the
	// new sizes.
	groupSizes atomic.Pointer[groupSizes]
	// waiting holds the last reduced series of each channel.
	waiting map[channel.Key]waitingSeries
}

// waitingSeries is a reduced series that waits for the series after it.
type waitingSeries struct {
	series telem.Series
	// tail summarizes the last group of the series when the series holds only part of
	// it.
	tail *telem.Group
	// tailStart is the stamp of the first sample of tail, for a series on the clock of
	// a calculation.
	tailStart telem.TimeStamp
	// own is true for a series on the clock of a calculation.
	own bool
	// shift is the place of the first sample of the stretch in a group that starts at
	// a multiple of the group size, for a series on the clock of a calculation.
	shift uint32
	// end is the alignment past the last sample that the series stands for.
	end telem.Alignment
}

// waitOf returns the wait of samples of key on clock that start at the alignment first
// and reduce in groups of size, without its reduced series and its end. It also reports
// whether they are the next samples of the stretch that prev ends with. prev is nil
// when no series waits.
func waitOf(
	key, clock channel.Key,
	first telem.Alignment,
	size uint32,
	prev *waitingSeries,
) (w waitingSeries, continues bool) {
	w.own = compiler.IsOwnClock(key) || compiler.IsOwnClock(clock)
	continues = prev != nil &&
		first.DomainIndex() == prev.end.DomainIndex() && first >= prev.end
	switch {
	case !w.own:
	case continues:
		w.shift = prev.shift
	default:
		// The groups of a stretch start at its first sample.
		w.shift = first.SampleIndex() % size
	}
	return w, continues
}

// appendLast appends the series of w to out when no series continues it. The clock of a
// calculation can leave a stretch in the middle of a group and come back to it later,
// so there the points of that group are a series of their own, and take no alignment
// past the last sample.
func (r *reducer) appendLast(
	out framer.Frame,
	key channel.Key,
	w waitingSeries,
) framer.Frame {
	s := w.series
	if !w.own || w.tail == nil {
		return out.Append(key, s)
	}
	size := int(r.aggregation.PointsPerGroup()) * int(s.DataType.Density())
	if whole := len(s.Data) - size; whole > 0 {
		before := s
		before.Data = s.Data[:whole:whole]
		before.TimeRange.End = w.tailStart
		out = out.Append(key, before)
		s.Data, s.TimeRange.Start = s.Data[whole:], w.tailStart
		s.Alignment = w.tail.Start()
	}
	samples := uint32(w.end - s.Alignment)
	if s.Len() > int64(samples) {
		// The two points of a group of one sample are equal.
		s.Data = s.Data[:int64(samples)*int64(s.DataType.Density())]
	}
	s.AlignmentMultiple = min(s.Multiple(), samples/uint32(s.Len()))
	return out.Append(key, s)
}

func newReducer(
	agg telem.Aggregation,
	sizes groupSizes,
	timeKeys *calculator.TimeKeys,
) *reducer {
	r := &reducer{
		aggregation: agg,
		timeKeys:    timeKeys,
		waiting:     make(map[channel.Key]waitingSeries),
	}
	r.groupSizes.Store(&sizes)
	return r
}

// sizeAt returns the group size of the outputs in domain on clock, the clock of a
// calculation.
func (r *reducer) sizeAt(clock, domain uint32) uint32 {
	decimated := r.groupSizes.Load().decimated
	size := r.timeKeys.Sum(clock, domain, func(clock uint32) uint64 {
		return uint64(decimated[channel.Key(clock)])
	})
	return r.aggregation.GroupSize(uint32(min(size, math.MaxUint32)))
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
		fr         = res.Frame
		alignments = res.alignments
		sizes      = r.groupSizes.Load().channels
		out        = frame.Alloc(fr.Count())
		times      []telem.Series
	)
	if alignments != nil {
		times = fr.Times()
	}
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) || slices.Contains(res.hidden, key) {
			continue
		}
		s := fr.RawSeriesAt(i)
		if alignments != nil && alignments[i] != nil {
			out = r.reduceOutputs(out, key, s, times[i], alignments[i])
			continue
		}
		size, ok := sizes[key]
		if !ok {
			return framer.Frame{}, errors.Newf("no group size for channel %v", key)
		}
		if size < 2 || !telem.Reducible(s.DataType) {
			out = r.release(out, key).Append(key, s)
			continue
		}
		// An empty series would end the wait of the series before it.
		if s.Len() > 0 {
			out = r.reduceSeries(out, key, s, telem.Series{}, telem.Alignments{{
				First: s.Alignment,
				Step:  1,
				Count: int(s.Len()),
			}}, size)
		}
	}
	return out, nil
}

// release appends the waiting series of key to out, for a series after it that does not
// reduce.
func (r *reducer) release(out framer.Frame, key channel.Key) framer.Frame {
	if prev, ok := r.waiting[key]; ok {
		out = r.appendLast(out, key, prev)
		delete(r.waiting, key)
	}
	return out
}

// reduceOutputs reduces s, the outputs of a calculation on a clock of its own or their
// stamps, and appends the series of key that no longer wait to out. t holds the stamps
// of the outputs and at their alignments. The outputs of each domain have a group size
// of their own.
func (r *reducer) reduceOutputs(
	out framer.Frame,
	key channel.Key,
	s, t telem.Series,
	at telem.Alignments,
) framer.Frame {
	for len(at) > 0 {
		var (
			domain = at[0].First.DomainIndex()
			// n and count are the stretches and the samples in domain.
			n, count int
		)
		for n < len(at) && at[n].First.DomainIndex() == domain {
			count += at[n].Count
			n++
		}
		part, piece, stamps := at[:n], s, t
		at = at[n:]
		if len(at) > 0 {
			next := t.ValueAt[telem.TimeStamp](count)
			piece, s = split.Cut(s, count, next)
			stamps, t = split.Cut(t, count, next)
			end := stamps.ValueAt[telem.TimeStamp](count-1) + 1
			piece.TimeRange.End, stamps.TimeRange.End = end, end
		}
		size := r.sizeAt(piece.Clock, domain)
		if size >= 2 && telem.Reducible(s.DataType) {
			out = r.reduceSeries(out, key, piece, stamps, part, size)
			continue
		}
		out = r.release(out, key)
		for _, whole := range split.AppendPieces(nil, piece, stamps, part) {
			out = out.Append(key, whole)
		}
	}
	return out
}

// reduceSeries reduces s, which has the stamps t and the alignments of at, in groups of
// size, and appends the series of key that no longer wait to out. It does not use t for
// a series that is on no clock of a calculation and whose alignments follow each other.
func (r *reducer) reduceSeries(
	out framer.Frame,
	key channel.Key,
	s, t telem.Series,
	at telem.Alignments,
	size uint32,
) framer.Frame {
	for {
		var prev *waitingSeries
		if held, ok := r.waiting[key]; ok {
			prev = &held
		}
		var (
			w, continues = waitOf(key, channel.Key(s.Clock), at[0].First, size, prev)
			last         telem.Alignment
			more         bool
		)
		next, count, head, tail := s.ReduceCutAt(r.aggregation, size, w.shift, at)
		if w.own && tail != nil {
			w.tailStart = t.ValueAt[telem.TimeStamp](count - int(tail.Len()))
		}
		last, at = at.Take(count)
		if w.end, more = last+1, len(at) > 0; more {
			_, s = split.Cut(s, count, t.ValueAt[telem.TimeStamp](count))
			next.TimeRange.End = t.ValueAt[telem.TimeStamp](count-1) + 1
			_, t = split.Cut(t, count, s.TimeRange.Start)
		}
		out = r.wait(out, key, next, head, tail, w, continues && prev != nil)
		if !more {
			return out
		}
	}
}

// wait has next, a reduced series of key with the wait w, wait in place of the waiting
// series, which it appends to out unless next becomes a part of it. head and tail are
// those of next, and continues is as in waitOf.
func (r *reducer) wait(
	out framer.Frame,
	key channel.Key,
	next telem.Series,
	head, tail *telem.Group,
	w waitingSeries,
	continues bool,
) framer.Frame {
	prev, waits := r.waiting[key]
	if waits && (continues || !w.own) && prev.tail != nil && head != nil &&
		prev.tail.Start() == head.Start() &&
		prev.series.DataType == next.DataType {
		var merged telem.Group
		prev.series, next, merged = prev.series.AbsorbNext(next, *prev.tail, *head)
		if next.Len() == 0 {
			if tail != nil {
				tail, w.tailStart = &merged, prev.tailStart
			}
			next, waits = prev.series, false
		}
	}
	switch {
	case !waits:
	case continues:
		out = out.Append(key, prev.series)
	default:
		out = r.appendLast(out, key, prev)
	}
	w.series, w.tail = next, tail
	r.waiting[key] = w
	return out
}

// flush returns and clears every waiting series.
func (r *reducer) flush() framer.Frame {
	out := frame.Alloc(len(r.waiting))
	for key, w := range r.waiting {
		out = r.appendLast(out, key, w)
	}
	clear(r.waiting)
	return out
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
		CommandValid,
		CommandError:
		fallthrough
	default:
		return req, true, nil
	}
}
