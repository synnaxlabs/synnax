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
	// sizes holds the size between each two bounds that follow each other. The first is
	// the size before the first bound, and the last the size from the last bound on.
	sizes []telem.Size
	// counted holds whether count takes each size of sizes.
	counted []bool
	// parts is scratch space of the length of sizes.
	parts []uint64
}

// NewTimeSplit returns a TimeSplit at the bounds of counted and of others, which counts
// the sizes in counted.
func NewTimeSplit(counted, others []telem.TimeRange) *TimeSplit {
	s := &TimeSplit{}
	for _, tr := range slices.Concat(counted, others) {
		s.bounds = append(s.bounds, tr.Start, tr.End)
	}
	slices.Sort(s.bounds)
	s.bounds = slices.Compact(s.bounds)
	n := len(s.bounds) + 1
	s.sizes, s.counted = make([]telem.Size, n), make([]bool, n)
	s.parts = make([]uint64, n)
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
	parts := s.parts[lo : hi+1]
	clear(parts)
	var total uint64
	for _, p := range pointers.All() {
		total += uint64(p.Length)
		at, last, done := s.after(p.First), s.after(p.Last), uint64(0)
		for ; at < last; at++ {
			before := bytesBefore(p, s.bounds[at])
			parts[at-lo] += before - done
			done = before
		}
		parts[last-lo] += uint64(p.Length) - done
	}
	if total == 0 {
		return 0
	}
	// Each part is the difference of two running sums, so the parts add up to size.
	var (
		counted, done telem.Size
		sum           uint64
	)
	for i, n := range parts {
		sum += n
		scaled := telem.Size(Scale(uint64(size), sum, total))
		counted += s.count(lo+i, scaled-done)
		done = scaled
	}
	return counted
}

// count adds size to size i, and returns size when i is in a counted time range, and
// zero otherwise.
func (s *TimeSplit) count(i int, size telem.Size) telem.Size {
	s.sizes[i] += size
	if !s.counted[i] {
		return 0
	}
	return size
}

// LeftEnd returns the offset after the last sample of pointers outside the counted time
// ranges, or zero when they hold each sample.
func (s *TimeSplit) LeftEnd(pointers state.Pointers) int64 {
	for i := pointers.Len() - 1; i >= 0; i-- {
		p := pointers.At(i)
		last := s.after(p.Last)
		if !s.counted[last] {
			return int64(p.Offset) + int64(p.Length)
		}
		for at := last - 1; at >= s.after(p.First); at-- {
			if !s.counted[at] {
				return int64(p.Offset) + int64(bytesBefore(p, s.bounds[at]))
			}
		}
	}
	return 0
}

// In returns the counted size in tr, one of the time ranges of s.
func (s *TimeSplit) In(tr telem.TimeRange) telem.Size {
	var size telem.Size
	for i, end := s.after(tr.Start), s.after(tr.End); i < end; i++ {
		if s.counted[i] {
			size += s.sizes[i]
		}
	}
	return size
}

// bytesBefore returns how many bytes of p come before t, a stamp after its first one
// and not after its last, for samples of one size at a constant rate.
func bytesBefore(p state.Pointer, t telem.TimeStamp) uint64 {
	// The unsigned differences hold a span that a TimeSpan cannot.
	before, span := uint64(t)-uint64(p.First), uint64(p.Last)-uint64(p.First)
	high, low := bits.Mul64(uint64(p.Samples-1), before)
	n, rest := bits.Div64(high, low, span)
	if rest > 0 {
		n++
	}
	return Scale(uint64(p.Length), n, uint64(p.Samples))
}

// Scale returns n * part / whole, rounded down, for a part of at most whole.
func Scale(n, part, whole uint64) uint64 {
	high, low := bits.Mul64(n, part)
	scaled, _ := bits.Div64(high, low, whole)
	return scaled
}
