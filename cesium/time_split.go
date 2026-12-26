// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"cmp"
	"math/bits"
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
)

// timeSplit splits the sizes of segments among time ranges by the bytes of their
// pointers. It splits a pointer that a bound cuts by time.
type timeSplit struct {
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

// newTimeSplit returns a timeSplit at the bounds of counted and of others, which counts
// the sizes in counted.
func newTimeSplit(counted, others []telem.TimeRange) *timeSplit {
	s := &timeSplit{}
	for _, tr := range slices.Concat(counted, others) {
		s.bounds = append(s.bounds, tr.Start, tr.End)
	}
	slices.Sort(s.bounds)
	s.bounds = slices.Compact(s.bounds)
	n := len(s.bounds) + 1
	s.sizes, s.counted = make([]telem.Size, n), make([]bool, n)
	s.parts = make([]uint64, n)
	for _, tr := range counted {
		for i := s.after(tr.Start); i < s.after(tr.End); i++ {
			s.counted[i] = true
		}
	}
	return s
}

// after returns the number of bounds at or before t.
func (s *timeSplit) after(t telem.TimeStamp) int {
	i, ok := slices.BinarySearch(s.bounds, t)
	if ok {
		i++
	}
	return i
}

// add splits size, the size of the samples of pointers, and returns the part of it in
// the counted time ranges.
func (s *timeSplit) add(pointers state.Pointers, size telem.Size) telem.Size {
	if pointers.Len() == 0 {
		return 0
	}
	span := spanOf(pointers)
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
		scaled := telem.Size(scale(uint64(size), sum, total))
		counted += s.count(lo+i, scaled-done)
		done = scaled
	}
	return counted
}

// count adds size to size i, and returns size when i is in a counted time range, and
// zero otherwise.
func (s *timeSplit) count(i int, size telem.Size) telem.Size {
	s.sizes[i] += size
	if !s.counted[i] {
		return 0
	}
	return size
}

// in returns the counted size in tr, one of the time ranges of s.
func (s *timeSplit) in(tr telem.TimeRange) telem.Size {
	var size telem.Size
	for i := s.after(tr.Start); i < s.after(tr.End); i++ {
		if s.counted[i] {
			size += s.sizes[i]
		}
	}
	return size
}

// spanOf returns the time range from the first to the last sample of pointers, which
// are not empty.
func spanOf(pointers state.Pointers) telem.TimeRange {
	first, last := telem.TimeStampMax, telem.TimeStampMin
	for _, p := range pointers.All() {
		first, last = min(first, p.First), max(last, p.Last)
	}
	return telem.TimeRange{Start: first, End: last + 1}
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
	return scale(uint64(p.Length), n, uint64(p.Samples))
}

// scale returns n * part / whole, rounded down, for a part of at most whole.
func scale(n, part, whole uint64) uint64 {
	high, low := bits.Mul64(n, part)
	scaled, _ := bits.Div64(high, low, whole)
	return scaled
}

// without returns the parts of trs that no range of used holds. It sorts used.
func without(trs, used []telem.TimeRange) []telem.TimeRange {
	slices.SortFunc(used, func(a, b telem.TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	var left []telem.TimeRange
	for _, tr := range trs {
		at := tr.Start
		for _, u := range used {
			if u.Start >= tr.End {
				break
			}
			if u.Start > at {
				left = append(left, telem.TimeRange{Start: at, End: u.Start})
			}
			at = max(at, u.End)
		}
		if at < tr.End {
			left = append(left, telem.TimeRange{Start: at, End: tr.End})
		}
	}
	return left
}
