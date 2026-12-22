// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package stride keeps every n-th sample of the frames of a read or a stream.
package stride

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// remembered is how many runs of a clock a Sampler keeps from the frames before the
// current one.
const remembered = 1 << 10

// Sampler keeps every n-th sample of each series in a sequence of frames, by the
// sample's alignment. On a clock of a calculation's own, alignments can skip, so it
// counts the samples of the clock there, from the first one on. Series on one clock
// keep the samples of the same alignments, in any order and in any frame. A Sampler is
// not safe for concurrent use.
type Sampler struct {
	factor uint32
	own    set.Set[uint32]
	clocks map[uint32]*clock
}

// New returns a Sampler that keeps every factor-th sample, and counts the samples of
// each clock in own.
func New(factor uint32, own set.Set[uint32]) *Sampler {
	return &Sampler{factor: factor, own: own, clocks: make(map[uint32]*clock)}
}

// SetOwn replaces the clocks whose samples s counts. A clock that stays keeps its
// count.
func (s *Sampler) SetOwn(own set.Set[uint32]) {
	s.own = own
	for key := range s.clocks {
		if !own.Contains(key) {
			delete(s.clocks, key)
		}
	}
}

// Reset starts every count again.
func (s *Sampler) Reset() { clear(s.clocks) }

// Sample returns a frame of the kept samples of fr, which it does not change.
func (s *Sampler) Sample(fr framer.Frame) framer.Frame {
	for _, c := range s.clocks {
		c.forget()
	}
	fr = fr.ShallowCopy()
	for i, channel := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		series := fr.RawSeriesAt(i)
		// The time of a clock can be under the key of the clock.
		key := uint32(channel)
		if !s.own.Contains(key) {
			key = series.Clock
		}
		if s.own.Contains(key) {
			series = s.count(key, series)
		} else {
			series = series.Downsample(s.factor)
		}
		fr.SetRawSeriesAt(i, series)
	}
	return fr
}

// count returns the kept samples of series, which is on the own clock key.
func (s *Sampler) count(key uint32, series telem.Series) telem.Series {
	if series.Len() == 0 {
		return series
	}
	c, ok := s.clocks[key]
	if !ok {
		c = &clock{domains: make(map[uint32][]*run)}
		s.clocks[key] = c
	}
	factor := int64(s.factor)
	at := c.at(telem.AlignmentBounds{
		Lower: series.Alignment,
		// The end of a domain is past the last sample index.
		Upper: series.Alignment + telem.Alignment(series.Len()),
	}) % factor
	// Downsample goes by alignment, so it gets the count as one.
	alignment := series.Alignment
	series.Alignment = telem.Alignment((at + factor) % factor)
	counted := series.Downsample(s.factor)
	counted.Alignment = alignment + counted.Alignment - series.Alignment
	return counted
}

// run is a stretch of samples whose alignments step by 1.
type run struct {
	bounds telem.AlignmentBounds
	// count is the count of the first sample.
	count int64
}

// clock is the count of the samples on one clock.
type clock struct {
	// total is the count of the next new sample.
	total int64
	// domains holds the runs in each domain in the order of their alignments.
	domains map[uint32][]*run
	// order holds the runs in the order they came.
	order []*run
}

// at returns the count of the sample at the start of b. A series that overlaps or
// continues a run belongs to the run.
func (c *clock) at(b telem.AlignmentBounds) int64 {
	domain := b.Lower.DomainIndex()
	runs := c.domains[domain]
	i, _ := slices.BinarySearchFunc(
		runs,
		b.Lower,
		func(r *run, lower telem.Alignment) int {
			if r.bounds.Upper < lower {
				return -1
			}
			return 1
		},
	)
	if i == len(runs) || runs[i].bounds.Lower > b.Upper {
		r := &run{bounds: b, count: c.total}
		c.total += int64(b.Upper - b.Lower)
		c.domains[domain] = slices.Insert(runs, i, r)
		c.order = append(c.order, r)
		return r.count
	}
	r := runs[i]
	if b.Lower < r.bounds.Lower {
		r.count -= int64(r.bounds.Lower - b.Lower)
		r.bounds.Lower = b.Lower
	}
	if b.Upper > r.bounds.Upper {
		r.bounds.Upper = b.Upper
		c.total = max(c.total, r.count+int64(b.Upper-r.bounds.Lower))
	}
	return r.count + int64(b.Lower-r.bounds.Lower)
}

// forget drops the oldest runs past the remembered ones.
func (c *clock) forget() {
	n := len(c.order) - remembered
	if n <= 0 {
		return
	}
	for _, r := range c.order[:n] {
		domain := r.bounds.Lower.DomainIndex()
		runs := c.domains[domain]
		if len(runs) == 1 {
			delete(c.domains, domain)
			continue
		}
		i := slices.Index(runs, r)
		c.domains[domain] = slices.Delete(runs, i, i+1)
	}
	c.order = slices.Delete(c.order, 0, n)
}
