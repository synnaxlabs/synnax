// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state

import (
	"iter"
	"slices"
	"sort"

	"github.com/synnaxlabs/x/telem"
)

// Pointers are the committed ranges of a segment, in stream order. A Pointers is a
// value that never changes, and copies share the pointers that they hold in common.
type Pointers struct {
	// head holds every pointer but the last. Only add writes into its array, after the
	// end of head, which no copy of head covers. Each array has one appender: the
	// visible view of a segment, or its durable view. A view that takes the pointers
	// of another view clips them, so that its first add copies them.
	head []Pointer
	// last is the last pointer when some is true. An extend changes it and no array.
	last Pointer
	some bool
}

// NewPointers returns the Pointers of ps, in a new array.
func NewPointers(ps ...Pointer) Pointers {
	n := len(ps)
	if n == 0 {
		return Pointers{}
	}
	var head []Pointer
	if n > 1 {
		head = slices.Clone(ps[:n-1])
	}
	return Pointers{head: head, last: ps[n-1], some: true}
}

// Len returns the number of pointers in l.
func (l Pointers) Len() int {
	if !l.some {
		return 0
	}
	return len(l.head) + 1
}

// At returns pointer i of l. It panics when l holds no pointer i.
func (l Pointers) At(i int) Pointer {
	if l.some && i == len(l.head) {
		return l.last
	}
	return l.head[i]
}

// Last returns the last pointer of l, and false when l holds none.
func (l Pointers) Last() (Pointer, bool) { return l.last, l.some }

// TimeRange returns the range from the first to the last sample of l in time, or the
// zero range when l holds no pointer. The stream order of l need not be its time order.
func (l Pointers) TimeRange() telem.TimeRange {
	if !l.some {
		return telem.TimeRange{}
	}
	first, last := l.last.First, l.last.Last
	for _, p := range l.head {
		first, last = min(first, p.First), max(last, p.Last)
	}
	return telem.TimeRange{Start: first, End: last + 1}
}

// All returns each index of l with its pointer, in stream order.
func (l Pointers) All() iter.Seq2[int, Pointer] {
	return func(yield func(int, Pointer) bool) {
		for i, p := range l.head {
			if !yield(i, p) {
				return
			}
		}
		if l.some {
			yield(len(l.head), l.last)
		}
	}
}

// Reaching returns the first pointer of l that shares a stamp with the range from first
// to last, and false when there is none.
func (l Pointers) Reaching(first, last telem.TimeStamp) (Pointer, bool) {
	for _, p := range l.All() {
		if p.First <= last && first <= p.Last {
			return p, true
		}
	}
	return Pointer{}, false
}

// Next returns the first pointer of l in time that ends at or after from, and false
// when there is none. The stream order of l need not be its time order.
func (l Pointers) Next(from telem.TimeStamp) (Pointer, bool) {
	var (
		next  Pointer
		found bool
	)
	for _, p := range l.All() {
		if p.Last >= from && (!found || p.First < next.First) {
			next, found = p, true
		}
	}
	return next, found
}

// Joined returns p, a pointer of l, after the pointers of l that lead to it in time
// with no sample gone between two of them.
func (l Pointers) Joined(p Pointer) []Pointer {
	joined := []Pointer{p}
	i := sort.Search(l.Len(), func(i int) bool { return l.At(i).Offset >= p.Offset })
	for i--; i >= 0 && joined[len(joined)-1].joins(l.At(i)); i-- {
		joined = append(joined, l.At(i))
	}
	slices.Reverse(joined)
	return joined
}

func (l Pointers) equal(other Pointers) bool {
	return l.some == other.some && l.last == other.last &&
		slices.Equal(l.head, other.head)
}

// extend returns l with p in place of its last pointer, which l must hold.
func (l Pointers) extend(p Pointer) Pointers {
	l.last = p
	return l
}

// add returns l with p after its last pointer. It writes into the array of l after the
// end of l, so a copy of l that adds too must come from clip.
func (l Pointers) add(p Pointer) Pointers {
	if l.some {
		l.head = append(l.head, l.last)
	}
	l.last, l.some = p, true
	return l
}

// clip returns l with no room left in its array, so that its first add copies it.
func (l Pointers) clip() Pointers {
	l.head = slices.Clip(l.head)
	return l
}

// ownedPointers returns the Pointers of ps, which it keeps: the caller must not use ps
// after.
func ownedPointers(ps []Pointer) Pointers {
	n := len(ps)
	if n == 0 {
		return Pointers{}
	}
	var head []Pointer
	if n > 1 {
		head = ps[:n-1]
	}
	return Pointers{head: head, last: ps[n-1], some: true}
}

// Size returns the size of the samples of l.
func (l Pointers) Size() telem.Size {
	var size telem.Size
	for _, p := range l.All() {
		size += telem.Size(p.Length)
	}
	return size
}

// End returns the stream offset after the last sample of l, or zero with no pointer.
func (l Pointers) End() int64 {
	if !l.some {
		return 0
	}
	return int64(l.last.Offset) + int64(l.last.Length)
}
