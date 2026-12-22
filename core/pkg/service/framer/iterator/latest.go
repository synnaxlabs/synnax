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
	"cmp"
	"context"
	"slices"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// part puts each requested calculation at a position of its own, where the read is now.
func (p *pacer) part(ctx context.Context) error {
	if p.own == nil && len(p.keep) > 1 {
		own := make([]*pacer, 0, len(p.keep))
		for i := range p.modules {
			key := p.modules[i].Channel.Key()
			if !p.keep.Contains(key) {
				continue
			}
			cfg := p.cfg
			cfg.keep, cfg.stored, cfg.modules = set.New(key), nil, nil
			for _, j := range p.chain(i) {
				cfg.modules = append(cfg.modules, p.modules[j].Module)
			}
			o, err := openPacer(ctx, cfg)
			if err != nil {
				for _, o := range own {
					err = errors.Join(err, o.close(ctx))
				}
				return err
			}
			o.timeKeys = p.timeKeys
			own = append(own, o)
		}
		p.own = own
	}
	for _, o := range p.own {
		o.bounds, o.positioned, o.onSample = p.bounds, true, p.onSample
		o.cursor, o.prevStart, o.cutAt = p.cursor, p.prevStart, telem.TimeStampMin
		o.pass, o.pending, o.apart, o.floor = pass{}, framer.Frame{}, true, nil
		o.late = nil
	}
	p.apart = true
	return nil
}

// failed returns the error that ended the read, or the late error of the last Prev,
// which then ends it.
func (p *pacer) failed() error {
	if p.err == nil {
		p.err, p.late = p.late, nil
	}
	return p.err
}

// chain returns the positions of module i and of each module that it reads, in graph
// order.
func (p *pacer) chain(i int) []int {
	in := set.New(i)
	for j := i; j >= 0; j-- {
		if in.Contains(j) {
			in.Add(p.modules[j].reads...)
		}
	}
	chain := in.Slice()
	slices.Sort(chain)
	return chain
}

// runOwn runs a Next or a Prev on the pacer of each requested calculation, and sends
// their output as one frame. A late error of one takes no value from the others.
func (p *pacer) runOwn(
	ctx context.Context,
	req Request,
	send func(framer.Frame) error,
) (bool, error) {
	var (
		outs  []framer.Frame
		moved bool
		sent  bool
		late  error
	)
	for _, o := range p.own {
		ok, err := o.run(ctx, req, func(fr framer.Frame) error {
			outs = append(outs, fr)
			return nil
		})
		if err != nil && o.late == nil {
			return false, err
		}
		moved, late = moved || ok, errors.Join(late, err)
	}
	if !moved {
		return false, late
	}
	err := p.emit(frame.Merge(outs), &sent, send)
	return moved, err
}

// readFloor sets floor from the first stamp of each input. A calculation has no output
// before each of its inputs has a value. An input whose first stamp it cannot read sets
// no floor, since the newest samples can still come.
func (p *pacer) readFloor(ctx context.Context) error {
	if p.floor != nil {
		return nil
	}
	var (
		floor = telem.TimeStampMax
		// firsts holds the first stamp of each stored input, and the stamp of each
		// calculated one before which it has no output.
		firsts = make(map[channel.Key]telem.TimeStamp, len(p.channels)+len(p.modules))
	)
	for i := range p.modules {
		m, first := &p.modules[i], telem.TimeStampMin
		for _, key := range m.inputs {
			stamp, ok := firsts[key]
			if !ok {
				ch, stored := p.channels[key]
				if !stored {
					continue
				}
				var err error
				if stamp, err = calculation.FirstStamp(ctx, p.framer, ch); err != nil {
					if ctx.Err() != nil {
						return err
					}
					stamp = telem.TimeStampMin
				}
				firsts[key] = stamp
			}
			first = max(first, stamp)
		}
		firsts[m.Channel.Key()] = first
		if p.keep.Contains(m.Channel.Key()) {
			floor = min(floor, first)
		}
	}
	p.floor = &floor
	return nil
}

// latest collects the output of the passes of a Prev of AutoSpan.
type latest struct {
	keep set.Set[channel.Key]
	// limit is the most samples that latest gives of one calculation, except that
	// samples with one stamp stay together. It is 0 for no limit.
	limit int64
	// end is the stamp from which on the Prev before gave each sample.
	end telem.TimeStamp
	// start is the stamp of the first sample that latest gives once it has cut older
	// ones, or TimeStampMin.
	start telem.TimeStamp
	// count is the largest number of samples of a calculation in the last cut.
	count int64
	// pass holds the output of the current pass, which is older than out, and added how
	// many samples it got since its last cut.
	pass  []framer.Frame
	added int64
	out   framer.Frame
}

// most returns the largest number of samples that fr holds of a calculation.
func (l *latest) most(fr framer.Frame) int64 {
	var most int64
	for key := range l.keep {
		most = max(most, fr.Get(key).Len())
	}
	return most
}

// add adds the output of one step of the current pass.
func (l *latest) add(fr framer.Frame) error {
	l.pass, l.added = append(l.pass, fr), l.added+l.most(fr)
	// A cut comes only after 2 * limit new samples, so the cuts cost no more than the
	// output.
	if l.limit > 0 && l.added/2 >= l.limit {
		l.pass, l.added = append(l.pass[:0], l.cut(frame.Merge(l.pass))), 0
	}
	return nil
}

// endPass adds the output of the current pass to out.
func (l *latest) endPass() {
	l.out = l.cut(frame.Merge(append(l.pass, l.out)))
	l.pass, l.added = nil, 0
}

// cut returns the samples of fr that latest gives, and counts them. A join can give a
// sample that is older than start after a cut.
func (l *latest) cut(fr framer.Frame) framer.Frame {
	if l.end < telem.TimeStampMax {
		fr, _ = split.At(fr, l.end)
	}
	if l.start > telem.TimeStampMin {
		_, fr = split.At(fr, l.start)
	}
	if l.count = l.most(fr); l.limit == 0 || l.count <= l.limit {
		return fr
	}
	var (
		times  = fr.Times()
		stamps []telem.TimeStamp
	)
	for i, key := range fr.RawKeys() {
		if l.keep.Contains(key) {
			stamps = append(stamps, times[i].Unmarshal[telem.TimeStamp]()...)
		}
	}
	n := len(stamps) - int(l.limit)
	if n <= 0 {
		return fr
	}
	slices.Sort(stamps)
	l.start = stamps[n]
	_, fr = split.At(fr, l.start)
	l.count = l.most(fr)
	return fr
}

// prevAuto reads back over the chunks of the primary inputs until it has output, and
// with a chunk size, until the calculation has given that many samples. An operation
// that runs from the start of a pass gives one value for each series that it takes, so
// it gets the first chunk with output. The read stops at the floor. Each pass takes
// twice the chunks of the one before it, so a long stretch with no output opens few
// passes. The read back reads each chunk of the primary inputs twice: to find where the
// pass starts, and in the pass. An error after the first pass ends the read back, and
// is
// late when the read has output.
func (p *pacer) prevAuto(
	ctx context.Context,
	send func(framer.Frame) error,
) (bool, error) {
	if err := p.readFloor(ctx); err != nil {
		return false, err
	}
	var (
		l = &latest{
			keep:  p.keep,
			limit: p.fill,
			end:   p.given(),
			start: telem.TimeStampMin,
		}
		fill   = max(1, p.fill)
		cursor = p.prevStart
		low    = p.prevStart
		sent   bool
	)
	if slices.ContainsFunc(p.modules, runs) {
		fill = 1
	}
	defer p.narrow()
	for chunks := 1; l.count < fill; chunks *= 2 {
		if low <= *p.floor || low <= p.bounds.Start {
			break
		}
		tr, found, err := p.passBack(ctx, low, chunks, l)
		if err != nil {
			if chunks == 1 || ctx.Err() != nil {
				return false, err
			}
			p.pass, p.late = pass{}, err
			break
		}
		if !found {
			low = p.bounds.Start
			break
		}
		if chunks == 1 {
			cursor = tr.End
		}
		low, p.onSample = tr.Start, true
	}
	if low <= *p.floor {
		low = p.bounds.Start
	}
	p.cursor, p.prevStart, p.cutAt = cursor, max(low, l.start), l.start
	if err := p.emit(l.out, &sent, send); err != nil || sent {
		return sent, err
	}
	return false, p.late
}

// given returns the stamp from which on the last Prev gave each output, when it left
// out older ones and the read has not moved since, or TimeStampMax.
func (p *pacer) given() telem.TimeStamp {
	if p.cutAt > telem.TimeStampMin && p.cutAt == p.prevStart {
		return p.cutAt
	}
	return telem.TimeStampMax
}

// passBack runs a pass over the last n chunks of the primary inputs before end, and
// adds its output to l. The clocks read wide chunks when n is above 1. It returns what
// it read, or false when no primary input has a sample before end.
func (p *pacer) passBack(
	ctx context.Context,
	end telem.TimeStamp,
	n int,
	l *latest,
) (telem.TimeRange, bool, error) {
	if n > 1 {
		if err := p.widen(ctx); err != nil {
			return telem.TimeRange{}, false, err
		}
	}
	tr, found, err := p.leadChunks(
		ctx,
		telem.TimeRange{Start: p.bounds.Start, End: end},
		false,
		n,
	)
	if err != nil || !found {
		return telem.TimeRange{}, false, err
	}
	if p.onSample {
		tr.End = end
	}
	if _, err = p.readPass(ctx, tr, l.add); err != nil {
		return telem.TimeRange{}, false, err
	}
	l.endPass()
	return tr, true, nil
}

// runs returns true when an operation of m takes each sample since the start of the
// pass.
func runs(m pacedModule) bool {
	return slices.ContainsFunc(m.Calculation.Operations, calculation.Accumulates)
}

// withStamps returns the samples of fr of the requested calculations, with each of
// their stamps once. It leaves out the stamps that the stored read sent for the same
// request, and cuts each series where those start and end, so one series of stamps
// holds all of its alignments.
func (p *pacer) withStamps(fr framer.Frame) framer.Frame {
	var (
		out    framer.Frame
		stamps = make(map[channel.Key][]telem.Series)
	)
	times := fr.Times()
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) || !p.keep.Contains(key) {
			continue
		}
		s, t := fr.RawSeriesAt(i), times[i]
		clock := channel.Key(s.Clock)
		if t.DataType == "" || t.Len() != s.Len() ||
			p.untimed.Contains(key) && !compiler.IsOwnClock(clock) {
			out = out.Append(key, s)
			continue
		}
		stored := p.storedStamps.Get(clock).Series
		stamped := cutAround(t, t, stored)
		for j, part := range cutAround(s, t, stored) {
			out = out.Append(key, part)
			if !slices.ContainsFunc(stored, func(held telem.Series) bool {
				b := held.AlignmentBounds()
				return b.Lower <= part.Alignment && part.Alignment < b.Upper
			}) {
				stamps[clock] = append(stamps[clock], stamped[j])
			}
		}
	}
	for clock, series := range stamps {
		for _, t := range joined(series) {
			out = out.Append(clock, t)
		}
	}
	return out
}

// cutAround cuts s, whose stamps are t, where the alignments of each series of held
// start and end, and returns the parts in order.
func cutAround(s, t telem.Series, held []telem.Series) []telem.Series {
	var (
		cuts   []int
		parts  []telem.Series
		from   int
		bounds = s.AlignmentBounds()
	)
	for _, h := range held {
		b := h.AlignmentBounds()
		for _, a := range []telem.Alignment{b.Lower, b.Upper} {
			if bounds.Lower < a && a < bounds.Upper {
				cuts = append(cuts, int(a-bounds.Lower))
			}
		}
	}
	slices.Sort(cuts)
	for _, pos := range slices.Compact(cuts) {
		head, tail := split.Cut(s, pos-from, t.ValueAt[telem.TimeStamp](pos))
		parts, s, from = append(parts, head), tail, pos
	}
	return append(parts, s)
}

// joined returns series, which hold stamps of one clock, in the order of their time and
// with each stamp once.
func joined(series []telem.Series) []telem.Series {
	slices.SortFunc(series, func(a, b telem.Series) int {
		return cmp.Compare(a.Alignment, b.Alignment)
	})
	var out []telem.Series
	for _, t := range series {
		if len(out) == 0 || t.Alignment >= out[len(out)-1].AlignmentBounds().Upper {
			out = append(out, t)
			continue
		}
		last := &out[len(out)-1]
		held := int(last.AlignmentBounds().Upper - t.Alignment)
		if held < int(t.Len()) {
			_, tail := split.Cut(t, held, t.ValueAt[telem.TimeStamp](held))
			last.Data = slices.Concat(last.Data, tail.Data)
			last.TimeRange.End = tail.TimeRange.End
		}
	}
	// The domains of the clock of a calculation are hashes, and a write of older
	// samples makes a domain with a higher alignment, so domains do not follow time.
	slices.SortStableFunc(out, func(a, b telem.Series) int {
		return cmp.Compare(a.TimeRange.Start, b.TimeRange.Start)
	})
	return out
}
