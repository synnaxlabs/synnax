// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package state holds what a Cesium database holds: the segments of each key, their
// committed pointers, the claims of writers, the delete intents, and the limits of the
// counters. One owner goroutine changes it, and applies or refuses each log record. It
// does no I/O.
package state

import (
	"cmp"
	"iter"
	"slices"

	"github.com/synnaxlabs/x/telem"
)

// Pointer is a committed byte range of a segment.
type Pointer struct {
	// First and Last are the stamps of the first and last samples.
	First, Last telem.TimeStamp
	// Alignment is the alignment of the first sample.
	Alignment telem.Alignment
	// Offset and Length are the stream offset and the byte length of the range.
	Offset, Length uint32
	// Samples is the number of samples in the range.
	Samples uint32
}

// Segment is a file of samples of one key, with one data type and one clock.
type Segment struct {
	// ID is the identity of the segment, from 1.
	ID uint64
	// Clock is the key of the clock that times the samples.
	Clock uint32
	// Version is the format version of the segment.
	Version uint16
	// DataType is the data type code of the samples.
	DataType uint8
	// Sealed is true when the segment never grows again.
	Sealed bool
	// Length is the committed length in stream bytes, and TailCRC the running checksum
	// of the unfinished last block there.
	Length, TailCRC uint32
	// Pointers are the committed ranges, in stream order.
	Pointers Pointers
	// Part is the identity of a part that holds the record of the sealed segment as it
	// is, or 0. A reader may read the pointers of the segment from that part.
	Part uint64
	// Kept is true for a clock segment whose stamps a try did not encode as
	// progressions in half of its live bytes. It is then no candidate of encoding.
	Kept bool
}

// Channel is the state of one key. A Channel that the state publishes never changes.
// Read its segments with All, and its pointers in time order with At.
type Channel struct {
	Key uint32
	// Cuts counts the changes since the state opened that took visible samples out of
	// the key: its Tombstones and the take backs of its samples. Only a Channel that
	// the state publishes carries it.
	Cuts uint64
	// sealed holds the sealed segments and open the others, each in rising order of
	// identity. Published Channels share sealed.
	sealed, open []Segment
	// order names each pointer of the segments in time order. Published Channels share
	// it.
	order []ref
	// clocks holds the clocks that the segments name, in rising order. Published
	// Channels share it.
	clocks []uint32
}

// ref names pointer ptr of segment seg, whose First is first.
type ref struct {
	first telem.TimeStamp
	seg   uint64
	ptr   uint32
}

func byFirst(r ref, t telem.TimeStamp) int { return cmp.Compare(r.first, t) }

// appendRefs appends a ref to each pointer of seg from index from to order.
func appendRefs(order []ref, seg *Segment, from int) []ref {
	for i := from; i < seg.Pointers.Len(); i++ {
		order = append(
			order,
			ref{first: seg.Pointers.At(i).First, seg: seg.ID, ptr: uint32(i)},
		)
	}
	return order
}

func sortRefs(order []ref) {
	slices.SortFunc(order, func(a, b ref) int { return cmp.Compare(a.first, b.first) })
}

// NewChannel returns the Channel of key with segs, which are in rising order of
// identity.
func NewChannel(key uint32, segs ...Segment) *Channel {
	c := &Channel{Key: key}
	for _, seg := range segs {
		if seg.Sealed {
			c.sealed = append(c.sealed, seg)
		} else {
			c.open = append(c.open, seg)
		}
		c.order = appendRefs(c.order, &seg, 0)
		c.clocks = addClock(c.clocks, seg.Clock)
	}
	sortRefs(c.order)
	return c
}

// addClock returns clocks with clock, in rising order. It returns clocks itself when
// clocks holds clock, and a new array otherwise.
func addClock(clocks []uint32, clock uint32) []uint32 {
	i, ok := slices.BinarySearch(clocks, clock)
	if ok {
		return clocks
	}
	return slices.Concat(clocks[:i], []uint32{clock}, clocks[i:])
}

// NewestClock returns the clock of the last visible sample. Without samples, it uses
// the newest open segment, if any.
func (c *Channel) NewestClock() (uint32, bool) {
	if c == nil {
		return 0, false
	}
	if n := len(c.order); n > 0 {
		return c.segment(c.order[n-1].seg).Clock, true
	}
	if n := len(c.open); n > 0 {
		return c.open[n-1].Clock, true
	}
	return 0, false
}

// Clocks returns the clocks that the segments of c name, in rising order. The caller
// must not change them.
func (c *Channel) Clocks() []uint32 { return c.clocks }

// All returns the segments of c in rising order of identity. The caller must not change
// them.
func (c *Channel) All() iter.Seq[*Segment] {
	return func(yield func(*Segment) bool) {
		i, j := 0, 0
		for i < len(c.sealed) || j < len(c.open) {
			var seg *Segment
			if j == len(c.open) ||
				(i < len(c.sealed) && c.sealed[i].ID < c.open[j].ID) {
				seg, i = &c.sealed[i], i+1
			} else {
				seg, j = &c.open[j], j+1
			}
			if !yield(seg) {
				return
			}
		}
	}
}

// Len returns how many segments c holds.
func (c *Channel) Len() int { return len(c.sealed) + len(c.open) }

// OpenSegment returns the open segment of c with identity id, and false when c has
// none.
func (c *Channel) OpenSegment(id uint64) (Segment, bool) {
	i, ok := slices.BinarySearchFunc(
		c.open,
		id,
		func(s Segment, id uint64) int { return cmp.Compare(s.ID, id) },
	)
	if !ok {
		return Segment{}, false
	}
	return c.open[i], true
}

// Range is a pointer of a Channel in time order, with the segment that holds it.
type Range struct {
	// Segment holds Pointer. The caller must not change it.
	Segment *Segment
	Pointer Pointer
	// Index is the position of Pointer in the pointers of Segment.
	Index int
	// Start is the start of the time range of Pointer: the stamp after the pointer
	// before it when Pointer goes on with that pointer's samples, and First otherwise.
	Start telem.TimeStamp
}

// TimeRange returns the time range of r, or the zero range when r holds no pointer.
func (r Range) TimeRange() telem.TimeRange {
	if r.Pointer.Samples == 0 {
		return telem.TimeRange{}
	}
	return telem.TimeRange{Start: r.Start, End: r.Pointer.Last + 1}
}

// At returns the pointer at position i of c in time order, and false when c holds no
// pointer there.
func (c *Channel) At(i int) (Range, bool) {
	if i < 0 || i >= len(c.order) {
		return Range{}, false
	}
	seg, p := c.pointer(i)
	r := Range{Segment: seg, Pointer: p, Index: int(c.order[i].ptr), Start: p.First}
	if i > 0 {
		if _, prev := c.pointer(i - 1); prev.next() == p.Alignment {
			r.Start = prev.Last + 1
		}
	}
	return r, true
}

// next returns the alignment of the sample after the last sample of p. A pointer at
// that alignment goes on with p, and its time range starts at the stamp after p.
func (p Pointer) next() telem.Alignment { return p.Alignment.AddSamples(p.Samples) }

// SearchGE returns the position in time order of the first pointer of c whose Last is
// at or after t, or the number of pointers of c when there is none.
func (c *Channel) SearchGE(t telem.TimeStamp) int {
	i := after(c.order, t)
	if i > 0 {
		if _, p := c.pointer(i - 1); p.Last >= t {
			return i - 1
		}
	}
	return i
}

// SearchLE returns the position in time order of the last pointer of c whose time range
// starts at or before t, or -1 when there is none.
func (c *Channel) SearchLE(t telem.TimeStamp) int {
	i := after(c.order, t)
	if r, ok := c.At(i); ok && r.Start <= t {
		return i
	}
	return i - 1
}

// after returns the position in order, which is in time order, of the first pointer
// whose First is after t.
func after(order []ref, t telem.TimeStamp) int {
	i, found := slices.BinarySearchFunc(order, t, byFirst)
	if found {
		i++
	}
	return i
}

// pointer returns the segment and the pointer at position i of the order of c.
func (c *Channel) pointer(i int) (*Segment, Pointer) {
	r := c.order[i]
	seg := c.segment(r.seg)
	return seg, seg.Pointers.At(int(r.ptr))
}

// segment returns the segment of c with identity id, which c holds.
func (c *Channel) segment(id uint64) *Segment {
	for i := range c.open {
		if c.open[i].ID == id {
			return &c.open[i]
		}
	}
	i, _ := slices.BinarySearchFunc(
		c.sealed,
		id,
		func(s Segment, id uint64) int { return cmp.Compare(s.ID, id) },
	)
	return &c.sealed[i]
}

// Limits are the values below which the database gives out identities and numbers.
type Limits struct {
	// Segments is the segment identity limit.
	Segments uint64
	// Alignments is the alignment number limit.
	Alignments uint64
	// Parts is the identity limit of part records. This package gives out no part yet.
	Parts uint64
}

// Snapshot is the durable state after the log entry of Sequence.
type Snapshot struct {
	// Sequence is the sequence of the last log entry that the state covers.
	Sequence uint64
	Limits   Limits
	// Channels are in rising order of key.
	Channels []*Channel
	// Intents are the keys of the live delete intents, in rising order.
	Intents []uint32
	// Candidates are the segments that pass the candidate test of a rewrite, in rising
	// order. The head holds each one.
	Candidates []uint64
}
