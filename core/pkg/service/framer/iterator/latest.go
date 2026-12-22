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
	"slices"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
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
			own = append(own, o)
		}
		p.own = own
	}
	for _, o := range p.own {
		o.clearErr()
		o.bounds, o.positioned, o.onSample = p.bounds, true, p.onSample
		o.cursor, o.prevStart = p.cursor, p.prevStart
		o.pass, o.pending, o.apart, o.floors = pass{}, framer.Frame{}, true, nil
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

// readFloors reads the first stamp of each input. A calculation has no output before
// each of its inputs has a value. An input whose first stamp it cannot read sets no
// floor, since the newest samples can still come.
func (p *pacer) readFloors(ctx context.Context) error {
	if p.floors != nil {
		return nil
	}
	var (
		floors = make([]telem.TimeStamp, len(p.modules))
		firsts = make(map[channel.Key]telem.TimeStamp, len(p.channels))
	)
	p.floor = telem.TimeStampMax
	for i := range p.modules {
		m := &p.modules[i]
		floors[i] = telem.TimeStampMin
		for _, key := range m.inputs {
			if j := slices.IndexFunc(p.modules[:i], func(o pacedModule) bool {
				return o.Channel.Key() == key
			}); j >= 0 {
				floors[i] = max(floors[i], floors[j])
				continue
			}
			ch, ok := p.channels[key]
			if !ok {
				continue
			}
			first, ok := firsts[key]
			if !ok {
				var err error
				if first, err = calculation.FirstStamp(ctx, p.framer, ch); err != nil {
					if ctx.Err() != nil {
						return err
					}
					first = telem.TimeStampMin
				}
				firsts[key] = first
			}
			floors[i] = max(floors[i], first)
		}
		if p.keep.Contains(m.Channel.Key()) {
			p.floor = min(p.floor, floors[i])
		}
	}
	p.floors = floors
	return nil
}

// latest collects the output of the passes of a Prev of AutoSpan.
type latest struct {
	keep set.Set[channel.Key]
	// fill is the number of samples to read back for. Under limited, latest gives no
	// more than that of one calculation, but samples with one stamp stay together.
	fill    int64
	limited bool
	// start is the stamp of the first sample that latest gives once it has cut older
	// ones, or TimeStampMin.
	start telem.TimeStamp
	// count is the largest number of samples in the last cut of a calculation.
	count int64
	// pass holds the output of the current pass, which is older than out.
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
	// A cut comes only after 2 * fill new samples, so the cuts cost no more than the
	// output.
	if l.limited && l.added >= 2*l.fill {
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
	if l.start > telem.TimeStampMin {
		_, fr = split(fr, l.start)
	}
	if l.count = l.most(fr); !l.limited || l.count <= l.fill {
		return fr
	}
	var stamps []telem.TimeStamp
	for i, key := range fr.RawKeys() {
		if !l.keep.Contains(key) || fr.ShouldExcludeRaw(i) {
			continue
		}
		if t, ok := fr.Time(i); ok {
			stamps = append(stamps, t.Unmarshal[telem.TimeStamp]()...)
		}
	}
	n := len(stamps) - int(l.fill)
	if n <= 0 {
		return fr
	}
	slices.Sort(stamps)
	l.start = stamps[n]
	_, fr = split(fr, l.start)
	l.count = l.most(fr)
	return fr
}

// prevAuto reads back over the chunks of the primary inputs until it has output, and
// with a chunk size, until the calculation has given that many samples. An operation
// that runs from the start of a pass gives one value for each series that it takes, so
// it gets the first chunk with output. The read stops at the floor. After the first
// pass the clocks read wide chunks, and each pass takes twice the chunks of the one
// before it, so a long stretch with no output costs no more for each sample than a read
// of all of it. An error after the first pass ends the read back, and is late when the
// read has output.
func (p *pacer) prevAuto(
	ctx context.Context,
	send func(framer.Frame) error,
) (bool, error) {
	if err := p.readFloors(ctx); err != nil {
		return false, err
	}
	var (
		l      = &latest{keep: p.keep, fill: 1, start: telem.TimeStampMin}
		cursor = p.prevStart
		low    = p.prevStart
		sent   bool
	)
	if p.apart && !slices.ContainsFunc(p.modules, runs) {
		l.fill, l.limited = p.fill, true
	}
	defer p.narrow()
	for chunks := 1; l.count < l.fill; chunks *= 2 {
		if low <= p.floor || low <= p.bounds.Start {
			break
		}
		tr, found, err := p.leadChunks(
			ctx,
			telem.TimeRange{Start: p.bounds.Start, End: low},
			false,
			chunks,
		)
		if err != nil && chunks > 1 && ctx.Err() == nil {
			p.late = err
			break
		}
		if err != nil {
			return false, err
		}
		if !found {
			low = p.bounds.Start
			break
		}
		if p.onSample {
			tr.End = low
		} else {
			cursor = tr.End
		}
		if _, err = p.readPass(ctx, tr, l.add); err != nil {
			if chunks > 1 && ctx.Err() == nil {
				p.pass, p.late = pass{}, err
				break
			}
			return false, err
		}
		l.endPass()
		low, p.onSample = tr.Start, true
		if err = p.widen(ctx); err != nil {
			return false, err
		}
	}
	if low <= p.floor {
		low = p.bounds.Start
	}
	p.cursor, p.prevStart = cursor, max(low, l.start)
	if err := p.emit(l.out, &sent, send); err != nil || sent {
		return sent, err
	}
	return false, p.late
}

// runs returns true when an operation of m takes each sample since the start of the
// pass.
func runs(m pacedModule) bool {
	return slices.ContainsFunc(
		m.Calculation.Operations,
		func(op calculation.Operation) bool {
			_, derivative := op.Variant.(calculation.DerivativeOperation)
			return !derivative && window(op) == 0
		},
	)
}

// withStamps returns the samples of fr of the requested calculations, with each of
// their stamps once. It leaves out the stamps that the stored read sent for the same
// request.
func (p *pacer) withStamps(fr framer.Frame) framer.Frame {
	var (
		out    framer.Frame
		stamps = make(map[channel.Key][]telem.Series)
		clocks channel.Keys
	)
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) || !p.keep.Contains(key) {
			continue
		}
		s := fr.RawSeriesAt(i)
		clock := channel.Key(s.Clock)
		t, ok := fr.Time(i)
		if !ok || t.Len() != s.Len() || p.untimed.Contains(key) {
			out = out.Append(key, s)
			continue
		}
		rest := []telem.Series{s}
		for _, held := range p.storedStamps.Get(clock).Series {
			var parts []telem.Series
			for _, s := range rest {
				before, in, after := around(s, t, held.AlignmentBounds())
				if in.Len() > 0 {
					out = out.Append(key, in)
				}
				parts = appendFilled(parts, before, after)
			}
			rest = parts
		}
		for _, s := range rest {
			out = out.Append(key, s)
			_, own, _ := around(t, t, s.AlignmentBounds())
			if _, ok := stamps[clock]; !ok {
				clocks = append(clocks, clock)
			}
			stamps[clock] = union(stamps[clock], own)
		}
	}
	for _, clock := range clocks {
		for _, t := range stamps[clock] {
			out = out.Append(clock, t)
		}
	}
	return out
}

// appendFilled appends the series of more that hold samples to series.
func appendFilled(series []telem.Series, more ...telem.Series) []telem.Series {
	for _, s := range more {
		if s.Len() > 0 {
			series = append(series, s)
		}
	}
	return series
}

// around returns the samples of s whose alignments are before, in, and after bounds. t
// holds the stamps of a series that s is a part of.
func around(
	s, t telem.Series,
	bounds telem.AlignmentBounds,
) (before, in, after telem.Series) {
	position := func(a telem.Alignment) int {
		if a <= s.Alignment {
			return 0
		}
		return int(min(uint64(a-s.Alignment), uint64(s.Len())))
	}
	from, to := position(bounds.Lower), position(bounds.Upper)
	offset := int(s.Alignment - t.Alignment)
	part := func(s telem.Series, pos int) (head, tail telem.Series) {
		switch {
		case pos <= 0:
			head, tail = s, s
			head.Data = nil
			return head, tail
		case pos >= int(s.Len()):
			head, tail = s, s
			tail.Data = nil
			return head, tail
		}
		return cut(s, pos, t.ValueAt[telem.TimeStamp](offset+pos))
	}
	in, after = part(s, to)
	before, in = part(in, from)
	return before, in, after
}

// union returns held, disjoint series of the stamps of one clock, with the stamps of t.
func union(held []telem.Series, t telem.Series) []telem.Series {
	out := make([]telem.Series, 0, len(held)+1)
	for _, h := range held {
		a, b := h.AlignmentBounds(), t.AlignmentBounds()
		if a.Upper <= b.Lower || b.Upper <= a.Lower {
			out = append(out, h)
			continue
		}
		if b.Lower < a.Lower {
			h, t = t, h
		}
		_, _, after := around(t, t, h.AlignmentBounds())
		if after.Len() > 0 {
			h.Data = slices.Concat(h.Data, after.Data)
			h.TimeRange.End = after.TimeRange.End
		}
		t = h
	}
	return append(out, t)
}
