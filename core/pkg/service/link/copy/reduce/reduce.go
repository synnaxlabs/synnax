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
}

// part is what a series holds of one group.
type part struct {
	points telem.Series
	group  telem.Group
}

// New returns a Reducer for groups of size samples. The size must be at least 2, and
// even for extremes.
func New(aggregation telem.Aggregation, size uint32) *Reducer {
	return &Reducer{
		aggregation: aggregation,
		size:        size,
		open:        make(map[channel.Key]part),
	}
}

// Add returns the points of the groups that end in fr, which goes on where the last
// frame ended. It must hold the times of its samples, and the same samples of each
// channel on a clock.
//
// An average has the time of the first sample of its group, and extremes have those of
// the first and the last, so each point has the time of a sample. Extremes of one
// sample are one point. The points of a clock are aligned one after another, with a gap
// where a group is missing, and a point of a clock can come twice. Add leaves out
// samples of a type that has no such values, and when the type changes inside a group,
// those of the old type.
func (r *Reducer) Add(fr framer.Frame) (points framer.Frame) {
	// left holds each clock that a channel moved away from, with the start of the last
	// group of the channel on it.
	left := make(map[channel.Key]telem.Alignment)
	for key, s := range fr.Entries() {
		if s.Len() == 0 || !Supports(r.aggregation, s.DataType) {
			continue
		}
		if p, ok := r.open[key]; ok && p.points.Clock != s.Clock {
			left[channel.Key(p.points.Clock)] = p.group.Start()
		}
		for _, ended := range r.add(key, s) {
			points = points.Append(key, r.place(ended))
		}
	}
	for clock, start := range left {
		// The point that ended needs its time now. The group of the clock stays open,
		// because another channel can go on in it.
		if p, ok := r.open[clock]; ok && p.group.Start() == start {
			points = points.Append(clock, r.place(p.end()))
		}
	}
	return points
}

// End returns the points of the groups that are still open, and forgets them.
func (r *Reducer) End() (points framer.Frame) {
	for key, p := range r.open {
		points = points.Append(key, r.place(p.end()))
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
	perGroup := aggregation.PointsPerGroup()
	points, head, tail := s.ReduceCut(aggregation, r.size)
	p, isOpen := r.open[key]
	delete(r.open, key)
	switch {
	case !isOpen:
	case head == nil || head.Start() != p.group.Start():
		ended = append(ended, p.end())
	case p.points.DataType == s.DataType:
		var whole telem.Group
		points, _, whole = points.AbsorbPrev(p.points, p.group, *head)
		head = &whole
	}
	if tail != nil {
		if head != nil && head.Start() == tail.Start() {
			head, tail = nil, head
		}
		var last telem.Series
		points, last = points.SplitAt(points.Len() - perGroup)
		r.open[key] = part{points: last, group: *tail}
	}
	if head != nil && head.Len() == 1 {
		// The second of two equal points follows on to the next group.
		_, points = points.SplitAt(perGroup - 1)
	}
	if points.Len() > 0 {
		ended = append(ended, points)
	}
	return ended
}

// end returns the points of p when no more of its samples come.
func (p part) end() telem.Series {
	if p.group.Len() == 1 {
		first, _ := p.points.SplitAt(1)
		return first
	}
	return p.points
}

// place returns points aligned one after another in place of the samples that they
// stand for.
func (r *Reducer) place(points telem.Series) telem.Series {
	points.Alignment = telem.NewAlignment(
		points.Alignment.DomainIndex(),
		points.Alignment.SampleIndex()/points.Multiple(),
	)
	points.AlignmentMultiple = 1
	return points
}
