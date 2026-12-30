// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package reduce makes the samples of a copy that holds an average, or a minimum and a
// maximum, of each group of samples here.
package reduce

import (
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Supports reports whether groups of samples of type dt have the values of aggregation.
func Supports(aggregation telem.Aggregation, dt telem.DataType) bool {
	return telem.Reducible(dt) &&
		(aggregation != telem.AggregationAverage || dt != telem.BooleanT)
}

// Reducer reduces frames of samples to points: one for each group of an average, and
// two for each group of extremes. Group k of a stretch of a clock holds its samples
// from k*size up to (k+1)*size. A Reducer is not safe for concurrent use.
type Reducer struct {
	aggregation telem.Aggregation
	size        uint32
	// open holds the last group of each channel while more of its samples can come.
	open map[channel.Key]part
	// ended holds the groups that a part of ended in the last frame.
	ended set.Set[place]
	// cuts holds, for each clock, the first samples of the later parts of its groups in
	// the last frame, and that of the part still open.
	cuts map[uint32][]telem.Alignment
}

// place is a group of a clock, by the alignment that its first sample has.
type place struct {
	clock uint32
	group telem.Alignment
}

// part is a group, or what one stretch of a clock holds of it after samples of another
// stretch divided it.
type part struct {
	points telem.Series
	group  telem.Group
	// first is the alignment of the first sample.
	first telem.Alignment
}

// cutPlaces is above the place of every point that is not of a later part of a group.
const cutPlaces = 1 << 31

// New returns a Reducer for groups of size samples. The size must be at least 2, and
// even for extremes.
func New(aggregation telem.Aggregation, size uint32) *Reducer {
	return &Reducer{
		aggregation: aggregation,
		size:        size,
		open:        make(map[channel.Key]part),
		ended:       make(set.Set[place]),
		cuts:        make(map[uint32][]telem.Alignment),
	}
}

// Add returns the points of the groups that end in fr, which goes on where the last
// frame ended. It must hold the times of its samples, and the same samples of each
// channel on a clock.
//
// An average has the time of the first sample of its group, and extremes have those of
// the first and the last, so each point has the time of a sample. Extremes of one
// sample are one point. Samples of another stretch of the clock inside the time of a
// group divide it, and each part gives points of its own.
//
// The points of a clock are aligned one after another, with a gap where a group is
// missing, and no two parts of a group have the same place in a frame. A point of a
// clock can come twice. Add leaves out samples of a type that has no such values, and
// when the type changes inside a group, those of the old type.
func (r *Reducer) Add(fr framer.Frame) (points framer.Frame) {
	clear(r.ended)
	for clock, cuts := range r.cuts {
		p, isOpen := r.open[channel.Key(clock)]
		if !isOpen || p.first != cuts[len(cuts)-1] {
			delete(r.cuts, clock)
		}
	}
	// The place of a value comes from its clock, so the clocks go first.
	r.addSome(fr, true, &points)
	r.addSome(fr, false, &points)
	return points
}

// addSome adds the clocks of fr, or its other channels.
func (r *Reducer) addSome(fr framer.Frame, clocks bool, points *framer.Frame) {
	// left holds each clock that a channel moved away from, with the start of the last
	// group of the channel on it.
	left := make(map[channel.Key]telem.Alignment)
	for key, s := range fr.Entries() {
		if s.Len() == 0 || (key == channel.Key(s.Clock)) != clocks {
			continue
		}
		p, isOpen := r.open[key]
		if isOpen && p.points.Clock != s.Clock {
			left[channel.Key(p.points.Clock)] = p.group.Start()
		}
		if !Supports(r.aggregation, s.DataType) {
			delete(r.open, key)
			if isOpen && (p.points.Clock != s.Clock ||
				p.group.Start() != telem.GroupStart(s.Alignment, r.size)) {
				*points = points.Append(key, r.end(p))
			}
			continue
		}
		for _, ended := range r.add(key, s) {
			*points = points.Append(key, ended)
		}
	}
	for clock, start := range left {
		// The point that ended needs its time now. The group of the clock stays open,
		// because another channel can go on in it.
		if p, ok := r.open[clock]; ok && p.group.Start() == start {
			*points = points.Append(clock, r.end(p))
		}
	}
}

// End returns the points of the groups that are still open, and forgets them.
func (r *Reducer) End() (points framer.Frame) {
	for key, p := range r.open {
		points = points.Append(key, r.end(p))
	}
	clear(r.open)
	return points
}

// add returns the points of the groups of the channel with key that end in s.
func (r *Reducer) add(key channel.Key, s telem.Series) (ended []telem.Series) {
	aggregation := r.aggregation
	if key == channel.Key(s.Clock) && aggregation == telem.AggregationAverage {
		aggregation = telem.AggregationDecimate
	}
	perGroup, first := aggregation.PointsPerGroup(), s.Alignment
	points, head, tail := s.ReduceCut(aggregation, r.size)
	p, isOpen := r.open[key]
	delete(r.open, key)
	goesOn := isOpen && head != nil && head.Start() == p.group.Start()
	if isOpen && !goesOn {
		ended = append(ended, r.end(p))
	}
	if goesOn && p.points.DataType == s.DataType {
		var whole telem.Group
		points, _, whole = points.AbsorbPrev(p.points, p.group, *head)
		head, first = &whole, p.first
	}
	if !goesOn && head != nil && key == channel.Key(s.Clock) &&
		r.ended.Contains(place{clock: s.Clock, group: head.Start()}) {
		r.cuts[s.Clock] = append(r.cuts[s.Clock], first)
	}
	if tail != nil {
		last := part{group: *tail, first: tail.Start()}
		if head != nil && head.Start() == tail.Start() {
			last.group, last.first, head = *head, first, nil
		}
		points, last.points = points.SplitAt(points.Len() - perGroup)
		r.open[key] = last
	}
	if head != nil {
		whole := part{group: *head, first: first}
		whole.points, points = points.SplitAt(perGroup)
		if head.Len() == 1 {
			// The second of two equal points follows on to the next group.
			_, whole.points = whole.points.SplitAt(perGroup - 1)
		}
		ended = append(ended, r.end(whole))
	}
	if points.Len() > 0 {
		ended = append(ended, align(
			points, points.Alignment.SampleIndex()/points.Multiple(),
		))
	}
	return ended
}

// end returns the points of p when no more of its samples come.
func (r *Reducer) end(p part) telem.Series {
	points, start := p.points, p.group.Start()
	if p.group.Len() == 1 {
		points, _ = points.SplitAt(1)
	}
	r.ended.Add(place{clock: points.Clock, group: start})
	at := points.Alignment.SampleIndex() / points.Multiple()
	for _, first := range r.cuts[points.Clock] {
		if start <= first && first <= p.first {
			at = cutPlaces | first.SampleIndex()
		}
	}
	return align(points, at)
}

// align returns points aligned one after another from at on.
func align(points telem.Series, at uint32) telem.Series {
	points.Alignment = telem.NewAlignment(points.Alignment.DomainIndex(), at)
	points.AlignmentMultiple = 1
	return points
}
