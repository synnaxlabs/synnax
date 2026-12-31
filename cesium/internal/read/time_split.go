// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"iter"
	"math/bits"
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
)

// TimeSplit splits the sizes of segments among time ranges by the bytes of their
// pointers. It splits a pointer that a bound cuts by time.
type TimeSplit struct {
	// bounds holds each bound of the time ranges once, in rising order.
	bounds []telem.TimeStamp
	// counted holds whether a counted time range holds the time between each two bounds
	// that follow each other. The first is the time before the first bound, and the
	// last the time from the last bound on.
	counted []bool
	// sizes holds the size in each time of counted, less the sizes of cuts.
	sizes []telem.Size
	// cuts holds the stretches that a bound cuts. The channels that a writer wrote
	// together share theirs.
	cuts map[stretch]*cut
}

// maxCuts limits the memory of the cuts of a TimeSplit to about 30 MB.
const maxCuts = 1 << 18

// stretch is the samples of a pointer, which lie at a constant rate.
type stretch struct {
	first, last telem.TimeStamp
	samples     uint32
}

// cut is the split of a stretch that a bound cuts.
type cut struct {
	// counted is the number of samples in the counted time ranges, and left the number
	// of samples up to the last one outside those ranges.
	counted, left uint64
	// size is the size in the counted time ranges of all pointers with the stretch.
	size telem.Size
}

// NewTimeSplit returns a TimeSplit at the bounds of counted and of others, which counts
// the sizes in counted.
func NewTimeSplit(counted, others []telem.TimeRange) *TimeSplit {
	s := &TimeSplit{cuts: make(map[stretch]*cut)}
	for _, tr := range slices.Concat(counted, others) {
		s.bounds = append(s.bounds, tr.Start, tr.End)
	}
	slices.Sort(s.bounds)
	s.bounds = slices.Compact(s.bounds)
	n := len(s.bounds) + 1
	s.sizes, s.counted = make([]telem.Size, n), make([]bool, n)
	for _, tr := range counted {
		for i, end := s.after(tr.Start), s.after(tr.End); i < end; i++ {
			s.counted[i] = true
		}
	}
	return s
}

// after returns the number of bounds at or before t.
func (s *TimeSplit) after(t telem.TimeStamp) int {
	i, ok := slices.BinarySearch(s.bounds, t)
	if ok {
		i++
	}
	return i
}

// Add splits size, the size of the samples of pointers, and returns the part of it in
// the counted time ranges.
func (s *TimeSplit) Add(pointers state.Pointers, size telem.Size) telem.Size {
	if pointers.Len() == 0 {
		return 0
	}
	span := pointers.TimeRange()
	lo, hi := s.after(span.Start), s.after(span.End-1)
	if lo == hi {
		return s.count(lo, size)
	}
	total := uint64(pointers.Size())
	if total == 0 {
		return 0
	}
	// Each pointer takes the difference of two running sums, so they add up to size.
	var (
		counted, done telem.Size
		sum           uint64
	)
	for _, p := range pointers.All() {
		sum += uint64(p.Length)
		end := telem.Size(Scale(uint64(size), sum, total))
		counted += s.add(p, end-done)
		done = end
	}
	return counted
}

// add is Add for size, the size of the samples of p.
func (s *TimeSplit) add(p state.Pointer, size telem.Size) telem.Size {
	c, at := s.cutOf(p)
	if c == nil {
		return s.count(at, size)
	}
	size = telem.Size(Scale(uint64(size), c.counted, uint64(p.Samples)))
	c.size += size
	return size
}

// count adds size to time i when it is counted, and returns what it added.
func (s *TimeSplit) count(i int, size telem.Size) telem.Size {
	if !s.counted[i] {
		return 0
	}
	s.sizes[i] += size
	return size
}

// cutOf returns the cut of the stretch of p, or nil and the index of the time that
// holds p when no bound cuts it.
func (s *TimeSplit) cutOf(p state.Pointer) (*cut, int) {
	at := s.after(p.First)
	if at == s.after(p.Last) {
		return nil, at
	}
	k := stretch{first: p.First, last: p.Last, samples: p.Samples}
	if c := s.cuts[k]; c != nil {
		return c, at
	}
	if len(s.cuts) == maxCuts {
		s.settle()
	}
	c, sum := &cut{}, uint64(0)
	for i, n := range s.samplesIn(k) {
		sum += n
		switch {
		case s.counted[i]:
			c.counted += n
		case n > 0:
			c.left = sum
		}
	}
	s.cuts[k] = c
	return c, at
}

// settle moves the sizes of cuts to sizes, and drops the cuts.
func (s *TimeSplit) settle() {
	for k, c := range s.cuts {
		if c.size == 0 {
			continue
		}
		var (
			done telem.Size
			sum  uint64
		)
		for i, n := range s.samplesIn(k) {
			if s.counted[i] {
				sum += n
				end := telem.Size(Scale(uint64(c.size), sum, c.counted))
				s.sizes[i] += end - done
				done = end
			}
		}
	}
	clear(s.cuts)
}

// samplesIn yields the index of each time that k reaches, with the number of the
// samples of k in it.
func (s *TimeSplit) samplesIn(k stretch) iter.Seq2[int, uint64] {
	return func(yield func(int, uint64) bool) {
		at, last, done := s.after(k.first), s.after(k.last), uint64(0)
		for ; at < last; at++ {
			before := k.before(s.bounds[at])
			if !yield(at, before-done) {
				return
			}
			done = before
		}
		yield(last, uint64(k.samples)-done)
	}
}

// LeftEnd returns the offset after the last sample of pointers outside the counted time
// ranges, or zero when they hold each sample.
func (s *TimeSplit) LeftEnd(pointers state.Pointers) int64 {
	for i := pointers.Len() - 1; i >= 0; i-- {
		p := pointers.At(i)
		c, at := s.cutOf(p)
		switch {
		case c == nil && !s.counted[at]:
			return int64(p.Offset) + int64(p.Length)
		case c != nil && c.left > 0:
			return int64(p.Offset) +
				int64(Scale(uint64(p.Length), c.left, uint64(p.Samples)))
		}
	}
	return 0
}

// In returns the counted size in tr, one of the time ranges of s.
func (s *TimeSplit) In(tr telem.TimeRange) telem.Size {
	s.settle()
	var size telem.Size
	for i, end := s.after(tr.Start), s.after(tr.End); i < end; i++ {
		size += s.sizes[i]
	}
	return size
}

// before returns how many samples of k come before t, a stamp after its first one and
// not after its last.
func (k stretch) before(t telem.TimeStamp) uint64 {
	// The unsigned differences hold a span that a TimeSpan cannot.
	before, span := uint64(t)-uint64(k.first), uint64(k.last)-uint64(k.first)
	high, low := bits.Mul64(uint64(k.samples-1), before)
	n, rest := bits.Div64(high, low, span)
	if rest > 0 {
		n++
	}
	return n
}

// Scale returns n * part / whole, rounded down, for a part of at most whole.
func Scale(n, part, whole uint64) uint64 {
	high, low := bits.Mul64(n, part)
	scaled, _ := bits.Div64(high, low, whole)
	return scaled
}
