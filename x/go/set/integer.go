// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package set

import (
	"slices"
	"sort"
)

// integer is any integer type. It repeats types.Integer, which set cannot import
// because types depends on set.
type integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64
}

// intRange is a set that includes every integer from start to last, both inclusive.
// last is inclusive so that a range can hold the largest value of T.
type intRange[T integer] struct {
	// start is the first integer in intRange.
	start T
	// last is the last integer in intRange.
	last T
}

func (r intRange[T]) size() T { return r.last - r.start + 1 }

// follows reports whether b == a+1, without overflow when a is the largest value of T.
func follows[T integer](a, b T) bool { return b > a && b-a == 1 }

// Integer is a set of integers that is memory-optimized to limit the space required for
// consecutive number of integers.
type Integer[T integer] []intRange[T]

// eachRun calls f with each run of consecutive ascending integers in nums.
func eachRun[T integer](nums []T, f func(intRange[T])) {
	if len(nums) == 0 {
		return
	}
	r := intRange[T]{start: nums[0], last: nums[0]}
	for _, n := range nums[1:] {
		if follows(r.last, n) {
			r.last = n
			continue
		}
		f(r)
		r = intRange[T]{start: n, last: n}
	}
	f(r)
}

// Insert inserts the integers nums into the set s.
func (s *Integer[T]) Insert(nums ...T) { eachRun(nums, s.insert) }

// Remove removes all integers in nums from s. Integers in nums that s does not hold are
// ignored.
func (s *Integer[T]) Remove(nums ...T) { eachRun(nums, s.remove) }

// Size returns the total unique numbers in Integer s.
func (s Integer[T]) Size() T {
	counter := T(0)
	for _, r := range s {
		counter += r.size()
	}
	return counter
}

// Contains return true if num is in s and false otherwise.
func (s Integer[T]) Contains(num T) bool {
	i := sort.Search(len(s), func(i int) bool { return s[i].last >= num })
	return i < len(s) && s[i].start <= num
}

func (s *Integer[T]) insert(r intRange[T]) {
	c := *s
	// c[lo:hi] are the ranges that overlap r or touch it, which merge with r.
	lo := sort.Search(len(c), func(i int) bool {
		return c[i].last >= r.start || follows(c[i].last, r.start)
	})
	hi := sort.Search(len(c), func(i int) bool {
		return c[i].start > r.last && !follows(r.last, c[i].start)
	})
	if lo < hi {
		r.start = min(r.start, c[lo].start)
		r.last = max(r.last, c[hi-1].last)
	}
	*s = slices.Replace(c, lo, hi, r)
}

func (s *Integer[T]) remove(r intRange[T]) {
	c := *s
	// c[lo:hi] are the ranges that overlap r.
	lo := sort.Search(len(c), func(i int) bool { return c[i].last >= r.start })
	hi := sort.Search(len(c), func(i int) bool { return c[i].start > r.last })
	if lo >= hi {
		return
	}
	rest := make([]intRange[T], 0, 2)
	if c[lo].start < r.start {
		rest = append(rest, intRange[T]{start: c[lo].start, last: r.start - 1})
	}
	if c[hi-1].last > r.last {
		rest = append(rest, intRange[T]{start: r.last + 1, last: c[hi-1].last})
	}
	*s = slices.Replace(c, lo, hi, rest...)
}
