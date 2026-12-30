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
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/x/telem"
)

// Reducer reduces frames of samples to points: one for each group of an average, and
// two for each group of extremes. Group k of a stretch of a clock holds its samples
// from k*size up to (k+1)*size, so every channel on a clock has the same groups. A
// Reducer is not safe for concurrent use.
type Reducer struct {
	aggregation telem.Aggregation
	size        uint32
	// alone is true when the frames hold one channel, whose samples are then those of
	// its clock.
	alone bool
	// open holds, by clock and by channel, the group that the last sample left open.
	open map[channel.Key]map[channel.Key]part
}

// part holds points of one channel: those of one group that a series held a part of, or
// those of whole groups.
type part struct {
	points telem.Series
	// group summarizes the samples of the one group. It is zero for whole groups.
	group telem.Group
	// times goes from the first to the last sample of the one group. It is zero for
	// those of a clock, and when the Reducer works on one channel.
	times telem.TimeRange
}

// New returns a Reducer for groups of size samples of a number of channels. The size
// must be at least 2, and even for extremes.
func New(aggregation telem.Aggregation, size uint32, channels int) *Reducer {
	return &Reducer{
		aggregation: aggregation,
		size:        size,
		alone:       channels == 1,
		open:        make(map[channel.Key]map[channel.Key]part),
	}
}

// Add returns the points of the groups that end in fr, which must hold numeric samples
// and their times, and go on where the last frame ended. An average has the time of the
// first sample of its group, and extremes have those of the first and the last, so each
// point has the time of a sample. A group whose clock has one sample gives one point.
// The points of a clock are aligned one after another, with a gap where a group is
// missing.
//
// A channel can lack samples of a group that its clock has. The times of the group are
// then not those of the channel, so Add leaves its points out, and returns the time of
// its samples in apart. A Reducer of that channel alone gives the points.
//
// When the data type of a channel changes inside a group, the group reduces the samples
// of the new type.
func (r *Reducer) Add(fr framer.Frame) (points framer.Frame, apart []late.Fill) {
	var (
		clocks []channel.Key
		held   = make(map[channel.Key]map[channel.Key][]telem.Series)
	)
	for key, s := range fr.Entries() {
		if s.Len() == 0 {
			continue
		}
		clock := channel.Key(s.Clock)
		if held[clock] == nil {
			held[clock] = make(map[channel.Key][]telem.Series)
			clocks = append(clocks, clock)
		}
		held[clock][key] = append(held[clock][key], s)
	}
	for _, clock := range clocks {
		fr, fills := r.end(clock, r.addClock(clock, held[clock]))
		points, apart = points.Extend(fr), append(apart, fills...)
	}
	return points, apart
}

// IsOpen reports whether a group waits for more samples.
func (r *Reducer) IsOpen() bool {
	for _, open := range r.open {
		if len(open) > 0 {
			return true
		}
	}
	return false
}

// End returns what Add does for the groups that are still open, and forgets them.
func (r *Reducer) End() (points framer.Frame, apart []late.Fill) {
	for clock, open := range r.open {
		ended := make(map[channel.Key][]part, len(open))
		for key, p := range open {
			ended[key] = []part{p}
		}
		fr, fills := r.end(clock, ended)
		points, apart = points.Extend(fr), append(apart, fills...)
	}
	clear(r.open)
	return points, apart
}

// end returns what Add does for the ended groups of the channels on one clock.
func (r *Reducer) end(
	clock channel.Key,
	ended map[channel.Key][]part,
) (points framer.Frame, apart []late.Fill) {
	lengths := make(map[telem.Alignment]int64)
	for _, p := range ended[clock] {
		if n := p.group.Len(); n > 0 {
			lengths[p.group.Start()] = n
		}
	}
	for key, parts := range ended {
		for _, p := range parts {
			n, cut := lengths[p.group.Start()]
			if !cut {
				n = int64(r.size)
			}
			if !r.alone && p.group.Len() > 0 && p.group.Len() != n {
				apart = append(apart, late.Fill{Channel: key, TimeRange: p.times})
				continue
			}
			points = points.Append(key, p.place(p.group.Len() > 0 && n == 1))
		}
	}
	return points, apart
}

// addClock adds the series of the channels on one clock, itself included, and returns
// the groups that ended.
func (r *Reducer) addClock(
	clock channel.Key,
	series map[channel.Key][]telem.Series,
) map[channel.Key][]part {
	open := r.open[clock]
	if open == nil {
		open = make(map[channel.Key]part, len(series))
		r.open[clock] = open
	}
	ended := make(map[channel.Key][]part, len(series))
	for key, all := range series {
		p, held := open[key]
		aggregation := r.aggregation
		if key == clock && aggregation == telem.AggregationAverage {
			aggregation = telem.AggregationDecimate
		}
		var stamps []telem.Series
		if key != clock && !r.alone {
			stamps = series[clock]
		}
		for _, s := range all {
			var parts []part
			parts, p, held = r.addSeries(aggregation, stamps, p, held, s)
			ended[key] = append(ended[key], parts...)
		}
		if held {
			open[key] = p
		} else {
			delete(open, key)
		}
	}
	// A channel can stop before its clock does. Only the clock says that a group goes
	// on.
	last, goesOn := open[clock]
	for key, p := range open {
		if !goesOn || p.group.Start() != last.group.Start() {
			ended[key] = append(ended[key], p)
			delete(open, key)
		}
	}
	return ended
}

// addSeries adds s to p, the open group of its channel, which counts only when held is
// true. It returns the groups that ended, and the one that is open then. stamps holds
// the times of the samples of s, and is empty when nothing needs them.
func (r *Reducer) addSeries(
	aggregation telem.Aggregation,
	stamps []telem.Series,
	p part,
	held bool,
	s telem.Series,
) (ended []part, open part, isOpen bool) {
	points, head, tail := s.ReduceCut(aggregation, r.size)
	perGroup, bounds := aggregation.PointsPerGroup(), s.AlignmentBounds()
	if held && (head == nil || head.Start() != p.group.Start()) {
		ended, held = append(ended, p), false
	}
	if head != nil {
		first := part{group: *head, times: timesOf(
			stamps, bounds.Lower, min(bounds.Upper, head.Start().AddSamples(r.size)),
		)}
		first.points, points = points.SplitAt(perGroup)
		if held && p.points.DataType == s.DataType {
			first.points, _, first.group = p.points.AbsorbNext(
				first.points, p.group, first.group,
			)
			first.times.Start = p.times.Start
		}
		if tail != nil && tail.Start() == head.Start() {
			return ended, first, true
		}
		ended = append(ended, first)
	}
	if tail != nil {
		open.group, isOpen = *tail, true
		open.times = timesOf(stamps, tail.Start(), bounds.Upper)
		points, open.points = points.SplitAt(points.Len() - perGroup)
	}
	if points.Len() > 0 {
		ended = append(ended, part{points: points})
	}
	return ended, open, isOpen
}

// timesOf returns the time from sample from up to sample to of a series, which stamps
// holds the times of. It is zero when stamps is empty.
func timesOf(stamps []telem.Series, from, to telem.Alignment) (tr telem.TimeRange) {
	for _, s := range stamps {
		held := s.AlignmentBounds()
		if held.Contains(from) {
			tr.Start = s.ValueAt[telem.TimeStamp](int(from - held.Lower))
		}
		if held.Contains(to - 1) {
			tr.End = s.ValueAt[telem.TimeStamp](int(to-1-held.Lower)) + 1
		}
	}
	return tr
}

// place returns the points of p, aligned one after another in place of the samples that
// they stand for. When single is true, it returns the first point only.
func (p part) place(single bool) telem.Series {
	s := p.points
	if single {
		s, _ = s.SplitAt(1)
	}
	s.Alignment = telem.NewAlignment(
		s.Alignment.DomainIndex(), s.Alignment.SampleIndex()/s.Multiple(),
	)
	s.AlignmentMultiple = 1
	return s
}
