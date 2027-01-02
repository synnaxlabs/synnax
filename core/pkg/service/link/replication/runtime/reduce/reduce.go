// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package reduce makes the samples of a copy that holds one value, or a minimum and a
// maximum, of each slot of time.
package reduce

import (
	"cmp"
	"math"
	"slices"
	"sort"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// errNoTimes says that a read gave samples without those of their clock.
var errNoTimes = errors.New("some samples came without their times")

// Supports reports whether samples of type dt have the values of aggregation.
func Supports(aggregation telem.Aggregation, dt telem.DataType) bool {
	return telem.Reducible(dt) &&
		(aggregation != telem.AggregationAverage || dt != telem.BooleanT)
}

// Reducer reduces samples to the points of a copy: two for each slot of extremes, and
// one for each slot of any other aggregation. It is not safe for concurrent use.
type Reducer struct {
	aggregation telem.Aggregation
	slot        Slot
	keys        channel.Keys
	channels    map[channel.Key]*state
	clocks      map[uint32]*places
}

// New returns a Reducer of the channels with keys.
func New(aggregation telem.Aggregation, slot Slot, keys channel.Keys) *Reducer {
	return &Reducer{
		aggregation: aggregation,
		slot:        slot,
		keys:        keys,
		channels:    make(map[channel.Key]*state, len(keys)),
		clocks:      make(map[uint32]*places),
	}
}

// state is how far a Reducer got with a channel.
type state struct {
	// next is the alignment that goes on with the last sample on clock.
	clock uint32
	next  telem.Alignment
	// open is the last slot, while more of its samples can come.
	open *part
}

// part is what the samples of a channel in a slot make.
type part struct {
	span
	// slot is the end of the slot.
	end      telem.TimeStamp
	clock    uint32
	dataType telem.DataType
	unit     uint16
	// sum is the summary of the samples. It is nil for the first sample of a slot, and
	// for a data type that has no other value.
	sum *telem.Group
	// head and tail are the first and the last sample when sum is nil.
	head, tail []byte
}

// span names the samples of one slot of a clock that a channel has.
type span struct {
	first, last telem.TimeStamp
	// follows is false when a stretch of the clock begins with the first sample, and
	// whole is false when one begins after it. Other samples can come later in between.
	follows, whole bool
}

// places gives the points of a clock their alignments.
type places struct {
	next telem.Alignment
	// now holds the place of each slot that ended in this frame, and before those of
	// the last one, in which a channel can still end a slot that others ended.
	now, before map[span]place
	// used holds the keys of now in the order of their places.
	used []span
}

// place holds the alignments of the points of the first and the last sample of a slot.
type place struct{ first, last telem.Alignment }

// Add returns the points of the slots that end in fr, which must go on where the last
// frame ended, or begin again with an earlier slot after End. Channels with the same
// samples on a clock get points with the same alignments.
//
// An average has the time of the first sample of its slot, and extremes have those of
// the first and the last, so each point has the time of a sample. Extremes of one
// sample are one point. A sample of a data type that has no such value stands for its
// slot as it is. When the data type or the unit changes inside a slot, the value is
// that of the samples from after the change.
//
// The points of a clock are aligned one after another, with a gap wherever samples can
// still come between two of them: where a stretch of the clock ends here.
func (r *Reducer) Add(fr framer.Frame) (framer.Frame, error) {
	out := r.begin()
	for _, key := range r.keys {
		for _, s := range fr.Get(key).Series {
			if s.Len() == 0 {
				continue
			}
			stamps, ok := fr.Get(channel.Key(s.Clock)).Within(s.AlignmentBounds())
			if !ok {
				return framer.Frame{}, errNoTimes
			}
			r.add(out, key, s, unsafe.CastSlice[byte, telem.TimeStamp](stamps.Data))
		}
	}
	return out.frame(), nil
}

// End returns the points of the slots that are still open, and ends them.
func (r *Reducer) End() framer.Frame {
	out := r.begin()
	for _, key := range r.keys {
		if st, ok := r.channels[key]; ok && st.open != nil {
			out.end(key, st)
		}
	}
	return out.frame()
}

// add adds s, the samples of the channel with key at stamps.
func (r *Reducer) add(
	out *points,
	key channel.Key,
	s telem.Series,
	stamps []telem.TimeStamp,
) {
	st, known := r.channels[key]
	if !known {
		st = &state{}
		r.channels[key] = st
	}
	follows := known && st.clock == s.Clock && st.next == s.Alignment
	if st.open != nil && st.clock != s.Clock {
		out.end(key, st)
	}
	st.clock, st.next = s.Clock, s.AlignmentBounds().Upper
	samples := newSamples(s)
	for from := 0; from < len(stamps); {
		end := r.slot.End(stamps[from])
		to := from + sort.Search(len(stamps)-from, func(i int) bool {
			return stamps[from+i] >= end
		})
		// The last slot before telem.TimeStampMax holds that time too.
		to = max(to, from+1)
		if st.open != nil && st.open.end != end {
			out.end(key, st)
		}
		p := r.newPart(key, s, samples, from, to)
		p.span = span{
			first: stamps[from], last: stamps[to-1], follows: follows, whole: true,
		}
		p.end = end
		if st.open != nil {
			p = st.open.join(p)
		}
		st.open, follows, from = p, true, to
	}
}

// newPart returns the part that the samples of s from from up to to make.
func (r *Reducer) newPart(
	key channel.Key, s telem.Series, samples samples, from, to int,
) *part {
	p := &part{clock: s.Clock, dataType: s.DataType, unit: s.Unit}
	if key == channel.Key(s.Clock) {
		// The times of the points are its values.
		return p
	}
	if r.aggregation != telem.AggregationDecimate &&
		Supports(r.aggregation, s.DataType) {
		in := s
		in.Data = samples.data(from, to)
		p.sum = new(in.Summarize(r.aggregation))
		return p
	}
	p.head = slices.Clone(samples.data(from, from+1))
	if r.aggregation == telem.AggregationMinMax {
		p.tail = slices.Clone(samples.data(to-1, to))
	}
	return p
}

// join returns the part with the samples of p followed by those of next, which are in
// the same slot of the same clock.
func (p *part) join(next *part) *part {
	next.whole = p.whole && next.follows
	next.first, next.follows = p.first, p.follows
	same := p.dataType == next.dataType && p.unit == next.unit &&
		(p.sum == nil) == (next.sum == nil)
	switch {
	case p.sum == nil && p.tail == nil && next.sum == nil:
		// The first sample of a slot stays the first one.
		next.head, next.dataType, next.unit = p.head, p.dataType, p.unit
	case same && p.sum != nil:
		next.sum = new(p.sum.Join(*next.sum))
	case same:
		next.head = p.head
	}
	return next
}

// samples gives the data of parts of a series.
type samples struct {
	telem.Series
	// offsets holds where each sample begins, and where the last one ends, for a data
	// type of variable density.
	offsets []int
}

func newSamples(s telem.Series) samples {
	out := samples{Series: s}
	if !s.DataType.IsVariable() {
		return out
	}
	for at := 0; at < len(s.Data); {
		out.offsets = append(out.offsets, at)
		_, size := telem.UnmarshalVariableSample(s.Data[at:])
		at += size
	}
	out.offsets = append(out.offsets, len(s.Data))
	return out
}

// data returns the data of the samples from from up to to.
func (s samples) data(from, to int) []byte {
	if s.offsets != nil {
		return s.Data[s.offsets[from]:s.offsets[to]]
	}
	density := int(s.DataType.Density())
	return s.Data[from*density : to*density]
}

// points collects what one call of a Reducer returns.
type points struct {
	*Reducer
	// series holds the points of each channel. Those that follow each other on a clock
	// are one series.
	series map[channel.Key][]telem.Series
}

func (r *Reducer) begin() *points {
	for _, c := range r.clocks {
		c.before, c.now, c.used = c.now, make(map[span]place), nil
	}
	return &points{Reducer: r, series: make(map[channel.Key][]telem.Series)}
}

// end adds the points of the open slot of the channel with key, and closes it.
func (p *points) end(key channel.Key, st *state) {
	ended := st.open
	st.open = nil
	c, ok := p.clocks[ended.clock]
	if !ok {
		// The zero alignment would follow on to a writer that wrote nothing yet.
		c = &places{next: telem.NewAlignment(1, 0), now: make(map[span]place)}
		p.clocks[ended.clock] = c
	}
	isPair := p.aggregation == telem.AggregationMinMax && ended.first != ended.last
	at := c.of(ended.span, isPair)
	if key == channel.Key(ended.clock) {
		// The clock gives its points with the times of the others.
		return
	}
	head, tail := ended.head, ended.tail
	if ended.sum != nil {
		data := ended.sum.Points()
		if p.aggregation == telem.AggregationMinMax {
			head, tail = data[:len(data)/2], data[len(data)/2:]
		} else {
			head = data
		}
	}
	p.put(key, ended, at.first, head)
	if isPair {
		p.put(key, ended, at.last, tail)
	}
}

// put adds the point at to the series of the channel with key.
func (p *points) put(key channel.Key, of *part, at telem.Alignment, data []byte) {
	all := p.series[key]
	if n := len(all); n > 0 {
		last := &all[n-1]
		if last.Clock == of.clock && last.AlignmentBounds().Upper == at &&
			last.DataType == of.dataType && last.Unit == of.unit {
			last.Data = append(last.Data, data...)
			return
		}
	}
	p.series[key] = append(all, telem.Series{
		DataType: of.dataType, Unit: of.unit, Clock: of.clock, Alignment: at,
		Data: slices.Clone(data),
	})
}

// of returns the place of the points of s, which follow on to those of the last slot
// unless more samples can come in between.
func (c *places) of(s span, isPair bool) place {
	if at, ok := c.now[s]; ok {
		return at
	}
	at, ok := c.before[s]
	if !ok {
		// A domain ends before the places run out. Nothing follows on to the gap.
		if c.next.SampleIndex() > math.MaxUint32-maxPoints {
			c.next = telem.NewAlignment(c.next.DomainIndex()+1, 0)
		} else if !s.follows {
			c.next++
		}
		at.first, at.last = c.next, c.next
		if isPair {
			if at.last++; !s.whole {
				at.last++
			}
		}
		c.next = at.last + 1
	}
	c.now[s] = at
	c.used = append(c.used, s)
	return at
}

// maxPoints is above the number of places that one slot takes.
const maxPoints = 8

// frame returns the points with their times.
func (p *points) frame() (fr framer.Frame) {
	for clock, c := range p.clocks {
		for _, s := range c.stamps() {
			s.Clock = clock
			fr = fr.Append(channel.Key(clock), s)
		}
	}
	for _, key := range p.keys {
		for _, s := range p.series[key] {
			fr = fr.Append(key, s)
		}
	}
	return fr
}

// stamps returns the times of the points that ended in this frame.
func (c *places) stamps() []telem.Series {
	var (
		all   []telem.Series
		times []telem.TimeStamp
		next  telem.Alignment
	)
	put := func(at telem.Alignment, t telem.TimeStamp) {
		if n := len(all); n == 0 || next != at {
			if n > 0 {
				all[n-1].Data = unsafe.CastSlice[telem.TimeStamp, byte](times)
			}
			times = nil
			all = append(all, telem.Series{DataType: telem.TimestampT, Alignment: at})
		}
		times, next = append(times, t), at+1
	}
	slices.SortFunc(c.used, func(a, b span) int {
		return cmp.Compare(c.now[a].first, c.now[b].first)
	})
	for _, s := range c.used {
		at := c.now[s]
		put(at.first, s.first)
		if at.last != at.first {
			put(at.last, s.last)
		}
	}
	if n := len(all); n > 0 {
		all[n-1].Data = unsafe.CastSlice[telem.TimeStamp, byte](times)
	}
	return all
}
