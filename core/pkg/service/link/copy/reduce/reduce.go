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

// Reducer reduces frames of samples to points: one for each group of an average, and
// two for each group of extremes. Group k of a stretch of a clock holds its samples
// from k*size up to (k+1)*size, so every channel on a clock has the same groups. A
// Reducer is not safe for concurrent use.
type Reducer struct {
	aggregation telem.Aggregation
	size        uint32
	// open holds, by clock and by channel, the group that the last sample left open.
	open map[channel.Key]map[channel.Key]part
}

// part holds points of one channel: those of one group that a series held a part of, or
// those of whole groups.
type part struct {
	points telem.Series
	// group summarizes the samples of the one group. It is zero for whole groups.
	group telem.Group
}

// New returns a Reducer for groups of size samples. The size must be at least 2, and
// even for extremes.
func New(aggregation telem.Aggregation, size uint32) *Reducer {
	return &Reducer{
		aggregation: aggregation,
		size:        size,
		open:        make(map[channel.Key]map[channel.Key]part),
	}
}

// Add returns the points of the groups that end in fr, which must hold numeric samples
// and their times, and go on where the last frame ended. The times are reduced as the
// samples are: an average has the mean time of its group, and extremes have the first
// and the last. A group whose clock has one sample gives one point. The points of a
// clock are aligned one after another, with a gap where a group is missing.
//
// When the data type of a channel changes inside a group, the group reduces the samples
// of the new type.
func (r *Reducer) Add(fr framer.Frame) framer.Frame {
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
	var out framer.Frame
	for _, clock := range clocks {
		out = out.Extend(r.addClock(clock, held[clock]))
	}
	return out
}

// Open returns the points of the groups that are still open, and keeps the groups.
func (r *Reducer) Open() framer.Frame {
	var out framer.Frame
	for clock, open := range r.open {
		single := open[clock].group.Len() == 1
		for key, p := range open {
			out = out.Append(key, p.place(single))
		}
	}
	return out
}

// addClock is Add for the series of the channels on one clock, itself included.
func (r *Reducer) addClock(
	clock channel.Key,
	series map[channel.Key][]telem.Series,
) framer.Frame {
	open := r.open[clock]
	if open == nil {
		open = make(map[channel.Key]part, len(series))
		r.open[clock] = open
	}
	ended := make(map[channel.Key][]part, len(series))
	for key, all := range series {
		p, held := open[key]
		for _, s := range all {
			var parts []part
			parts, p, held = r.addSeries(p, held, s)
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
	singles := make(set.Set[telem.Alignment])
	for _, p := range ended[clock] {
		if p.group.Len() == 1 {
			singles.Add(p.group.Start())
		}
	}
	var out framer.Frame
	for key, parts := range ended {
		for _, p := range parts {
			single := p.group.Len() > 0 && singles.Contains(p.group.Start())
			out = out.Append(key, p.place(single))
		}
	}
	return out
}

// addSeries adds s to p, the open group of its channel, which counts only when held is
// true. It returns the groups that ended, and the one that is open then.
func (r *Reducer) addSeries(
	p part,
	held bool,
	s telem.Series,
) (ended []part, open part, isOpen bool) {
	points, head, tail := s.ReduceCut(r.aggregation, r.size)
	perGroup := r.aggregation.PointsPerGroup()
	if held && (head == nil || head.Start() != p.group.Start()) {
		ended, held = append(ended, p), false
	}
	if head != nil {
		first := part{group: *head}
		first.points, points = points.SplitAt(perGroup)
		if held && p.points.DataType == s.DataType {
			first.points, _, first.group = p.points.AbsorbNext(
				first.points, p.group, first.group,
			)
		}
		if tail != nil && tail.Start() == head.Start() {
			return ended, first, true
		}
		ended = append(ended, first)
	}
	if tail != nil {
		open.group, isOpen = *tail, true
		points, open.points = points.SplitAt(points.Len() - perGroup)
	}
	if points.Len() > 0 {
		ended = append(ended, part{points: points})
	}
	return ended, open, isOpen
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
