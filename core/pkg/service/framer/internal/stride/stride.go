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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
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
	clocks map[uint32]*clock
}

// New returns a Sampler that keeps every factor-th sample.
func New(factor uint32) *Sampler {
	return &Sampler{factor: factor, clocks: make(map[uint32]*clock)}
}

// Reset starts every count again.
func (s *Sampler) Reset() { clear(s.clocks) }

// Sample returns a frame of the kept samples of fr, which it does not change.
func (s *Sampler) Sample(fr framer.Frame) framer.Frame {
	for _, c := range s.clocks {
		c.forget()
	}
	out := frame.Alloc(fr.Count())
	for key, series := range fr.Entries() {
		// The time of a clock can be under the key of the clock.
		clock := channel.Key(series.Clock)
		if compiler.IsOwnClock(key) {
			clock = key
		}
		if !compiler.IsOwnClock(clock) {
			out = out.Append(key, series.Downsample(s.factor))
			continue
		}
		out = s.appendCounted(out, key, uint32(clock), series)
	}
	return out
}

// appendCounted appends the kept samples of series, which is on the given own clock, to
// out under key. A series that spans runs of the clock with counts that do not follow
// each other gives a series for each run.
func (s *Sampler) appendCounted(
	out framer.Frame,
	key channel.Key,
	own uint32,
	series telem.Series,
) framer.Frame {
	if series.Len() == 0 {
		return out.Append(key, series)
	}
	c, ok := s.clocks[own]
	if !ok {
		c = &clock{domains: make(map[uint32][]*run)}
		s.clocks[own] = c
	}
	factor := int64(s.factor)
	for {
		n := series.Len()
		at, covered := c.at(telem.AlignmentBounds{
			Lower: series.Alignment,
			// The end of a domain is past the last sample index.
			Upper: series.Alignment + telem.Alignment(n),
		})
		head, rest := series, telem.Series{}
		if covered < n {
			head, rest = series.SplitAt(covered)
		}
		// Downsample goes by alignment, so it gets the count as one.
		alignment := head.Alignment
		head.Alignment = telem.Alignment((at%factor + factor) % factor)
		counted := head.Downsample(s.factor)
		counted.Alignment = alignment + counted.Alignment - head.Alignment
		if out = out.Append(key, counted); covered >= n {
			return out
		}
		series = rest
	}
}

// run is a stretch of samples whose alignments step by 1.
type run struct {
	bounds telem.AlignmentBounds
	// count is the count of the first sample.
	count     int64
	forgotten bool
}

// end returns the count of the sample after the last one.
func (r *run) end() int64 { return r.count + int64(r.bounds.Upper-r.bounds.Lower) }

// clock is the count of the samples on one clock.
type clock struct {
	// total is the count of the next new sample.
	total int64
	// domains holds the runs in each domain in the order of their alignments.
	domains map[uint32][]*run
	// order holds the runs in the order they came.
	order []*run
}

// at returns the count of the sample at the start of b, and how many samples from the
// start of b on have the counts that follow it. A series that overlaps a run belongs to
// the run, and so does one that continues it, unless samples of other runs were counted
// after the run. Then the series starts a run. A series that goes on into the next run
// belongs to it from the start of that run on.
func (c *clock) at(b telem.AlignmentBounds) (count, covered int64) {
	domain := b.Lower.DomainIndex()
	runs := c.domains[domain]
	i, _ := slices.BinarySearchFunc(
		runs,
		b.Lower,
		func(r *run, lower telem.Alignment) int {
			if r.bounds.Upper <= lower {
				return -1
			}
			return 1
		},
	)
	if i > 0 && runs[i-1].bounds.Upper == b.Lower && runs[i-1].end() == c.total &&
		(i == len(runs) || runs[i].bounds.Lower > b.Lower) {
		i--
	}
	if i == len(runs) || runs[i].bounds.Lower > b.Upper {
		r := &run{bounds: b, count: c.total}
		c.total += int64(b.Upper - b.Lower)
		c.domains[domain] = slices.Insert(runs, i, r)
		c.order = append(c.order, r)
		return r.count, int64(b.Upper - b.Lower)
	}
	r := runs[i]
	if b.Lower < r.bounds.Lower {
		r.count -= int64(r.bounds.Lower - b.Lower)
		r.bounds.Lower = b.Lower
	}
	upper := b.Upper
	if i+1 < len(runs) {
		upper = min(upper, runs[i+1].bounds.Lower)
	}
	r.bounds.Upper = max(r.bounds.Upper, upper)
	c.total = max(c.total, r.end())
	return r.count + int64(b.Lower-r.bounds.Lower), int64(upper - b.Lower)
}

// forget drops the oldest runs past the remembered ones.
func (c *clock) forget() {
	n := len(c.order) - remembered
	if n <= 0 {
		return
	}
	touched := make(set.Set[uint32])
	for _, r := range c.order[:n] {
		r.forgotten = true
		touched.Add(r.bounds.Lower.DomainIndex())
	}
	for domain := range touched {
		runs := slices.DeleteFunc(
			c.domains[domain],
			func(r *run) bool { return r.forgotten },
		)
		if c.domains[domain] = runs; len(runs) == 0 {
			delete(c.domains, domain)
		}
	}
	c.order = slices.Delete(c.order, 0, n)
}
