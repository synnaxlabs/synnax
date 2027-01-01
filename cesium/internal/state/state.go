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

// Holds reports whether a sample of p is at the alignment a.
func (p Pointer) Holds(a telem.Alignment) bool {
	return a.DomainIndex() == p.Alignment.DomainIndex() &&
		a.SampleIndex() >= p.Alignment.SampleIndex() &&
		a.SampleIndex()-p.Alignment.SampleIndex() < p.Samples
}

// StartAfter returns the start of the time range of p when prev is the pointer before
// it in time order: the stamp after prev when p goes on with the samples of prev, and
// First otherwise.
func (p Pointer) StartAfter(prev Pointer) telem.TimeStamp {
	if prev.Alignment.AddSamples(prev.Samples) == p.Alignment {
		return prev.Last + 1
	}
	return p.First
}

// Segment is a file of samples of one key, with one data type, one unit, and one
// clock.
type Segment struct {
	// ID is the identity of the segment, from 1.
	ID uint64
	// Clock is the key of the clock that times the samples.
	Clock uint32
	// Version is the format version of the segment.
	Version uint16
	// File is the number N of the old data file <N>.domain that a version 0 segment
	// reads, and zero for every other version.
	File uint16
	// DataType is the data type code of the samples.
	DataType uint8
	// Unit is the key of the unit of the samples, or 0 for no unit. The state compares
	// units and never reads their meaning.
	Unit uint16
	// Sealed is true when the segment never grows again.
	Sealed bool
	// Checked is true for a version 0 segment that has its check file, so that each of
	// its reads is checked.
	Checked bool
	// Length is the committed length in stream bytes, and TailCRC the running checksum
	// of the unfinished last block there.
	Length, TailCRC uint32
	// Pointers are the committed ranges, in stream order.
	Pointers Pointers
	// Part is the identity of a part that holds the record of the sealed segment as it
	// is, or 0. A reader may read the pointers of the segment from that part.
	Part uint64
	// Kept is true for a sealed raw segment that a try did not encode in few enough
	// bytes. It is then no candidate of encoding.
	Kept bool
}

// variable reports whether s holds samples of a variable type.
func (s *Segment) variable() bool {
	return telem.DataTypeCode(s.DataType).DataType().IsVariable()
}

// Channel is the state of one key. A Channel that the state publishes never changes.
// Read its segments with All, and its pointers in time order with At.
type Channel struct {
	Key uint32
	// Cuts counts the changes since the state opened that took visible samples out of
	// the key: its Tombstones and the take backs of its samples. Only a Channel that
	// the state publishes carries it.
	Cuts uint64
	// Oldest and Newest are the identities of the oldest and newest part of Parts that
	// hold live records of the key, or 0 when no part does. A part that no switch since
	// the open could read can widen the range.
	Oldest, Newest uint64
	// PartedSize is the size of the samples of those records, and of each record that a
	// kill ends in a part that no switch could read. A segment of the key with a Part
	// counts here.
	PartedSize telem.Size
	// PartedLast is a stamp that no sample of those records comes after, or
	// telem.TimeStampMin when no part holds a live record of the key.
	PartedLast telem.TimeStamp
	// Parts holds the parts of the head that Oldest and Newest name, in rising order of
	// identity. Published Channels share it, and the caller must not change it.
	Parts []Part
	// Kills are the kills of segments of the key that no head holds as dead marks yet.
	// The caller must not change them.
	Kills []Kill
	// sealed holds the sealed segments and open the others, each in rising order of
	// identity. Published Channels share sealed.
	sealed, open []Segment
	// order names each pointer of the segments in time order. Published Channels share
	// it.
	order []ref
	// clocks holds the clocks that the segments name, in rising order. Published
	// Channels share it.
	clocks []uint32
	// variable is true when a segment holds samples of a variable type.
	variable bool
	last     telem.TimeStamp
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
	c := &Channel{
		Key:        key,
		PartedLast: telem.TimeStampMin,
		last:       telem.TimeStampMin,
	}
	var sealed, pointers int
	for _, seg := range segs {
		if seg.Sealed {
			sealed++
		}
		pointers += seg.Pointers.Len()
	}
	c.sealed = slices.Grow(c.sealed, sealed)
	c.order = slices.Grow(c.order, pointers)
	for _, seg := range segs {
		if seg.Sealed {
			c.sealed = append(c.sealed, seg)
		} else {
			c.open = append(c.open, seg)
		}
		c.order = appendRefs(c.order, &seg, 0)
		c.last = max(c.last, spanOf(seg.Pointers).last)
		c.clocks = addClock(c.clocks, seg.Clock)
		c.variable = c.variable || seg.variable()
	}
	sortRefs(c.order)
	return c
}

// Size returns the size of the samples that readers see in c.
func (c *Channel) Size() telem.Size {
	size := c.PartedSize
	for seg := range c.All() {
		if seg.Part == 0 {
			size += seg.Pointers.Size()
		}
	}
	return size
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

// Variable reports whether a segment of c holds samples of a variable type. A channel
// that changed its type can also hold segments of a fixed type.
func (c *Channel) Variable() bool { return c.variable }

// Last returns a stamp that no sample of c comes after, or telem.TimeStampMin when c
// holds no sample: the later of PartedLast and the last stamp of the pointers of c.
func (c *Channel) Last() telem.TimeStamp { return c.last }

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

// Sealed returns the sealed segments of c in rising order of identity. The caller must
// not change them.
func (c *Channel) Sealed() []Segment { return c.sealed }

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
	// Start is the start of the time range of Pointer, as Pointer.StartAfter gives it.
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
	r := Range{Segment: seg, Pointer: p, Start: p.First}
	if i > 0 {
		_, prev := c.pointer(i - 1)
		r.Start = p.StartAfter(prev)
	}
	return r, true
}

// follows reports whether p continues the stretch of prev.
func (p Pointer) follows(prev Pointer) bool { return prev.next() == p.Alignment }

// next returns the alignment of the sample after the last sample of p. A pointer at
// that alignment goes on with p, and its time range starts at the stamp after p.
func (p Pointer) next() telem.Alignment { return p.Alignment.AddSamples(p.Samples) }

// joins reports whether p, a pointer of the segment of prev, comes after prev in time
// with no sample gone between them: its bytes start where those of prev end, and so do
// its samples, unless they start a stretch. The bytes alone do not tell, since a
// rewrite closes the space of deleted samples.
func (p Pointer) joins(prev Pointer) bool {
	return p.Offset == prev.Offset+prev.Length && p.First > prev.Last &&
		(p.follows(prev) || p.Alignment.SampleIndex() == 0)
}

// SearchGE returns the position in time order of the first pointer of c whose Last is
// at or after t, or the number of pointers of c when there is none.
func (c *Channel) SearchGE(t telem.TimeStamp) int {
	i := c.After(t)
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
	i := c.After(t)
	if r, ok := c.At(i); ok && r.Start <= t {
		return i
	}
	return i - 1
}

// After returns the position in time order of the first pointer of c whose First is
// after t, or the number of pointers of c when there is none.
func (c *Channel) After(t telem.TimeStamp) int {
	return after(c.order, t)
}

func after(order []ref, t telem.TimeStamp) int {
	i, found := slices.BinarySearchFunc(order, t, byFirst)
	if found {
		i++
	}
	return i
}

// MayHold reports whether part, the identity of a part, can hold a live record of the
// key of c. It is false for a nil c.
func (c *Channel) MayHold(part uint64) bool {
	return c != nil && c.Oldest != 0 && c.Oldest <= part && part <= c.Newest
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

// Kill marks dead the record of a segment of Key, or of every segment of Key when All
// is set, in each part that the switch of Generation or an older one wrote. The state
// adds a kill when a cut, a Replace, or a Drop changes a sealed segment that a part may
// hold.
type Kill struct {
	Key     uint32
	All     bool
	Segment uint64
	// Generation is the generation of the log that holds the record of the change.
	Generation uint64
}

// PartRange names the oldest and newest part that hold live records of Key, and the
// size of the samples of those records. A record is live until a dead mark of the head
// kills it. A part that the switch could not read can widen the range.
type PartRange struct {
	Key            uint32
	Oldest, Newest uint64
	Size           telem.Size
}

// Part is a part that a head names, with the dead marks of its records in that head.
type Part struct {
	// ID is the identity of the part.
	ID uint64
	// Dead is the bitmap of the dead records of the part, or nil when none is.
	Dead []byte
}

// Limits are the values below which the database gives out identities and numbers.
type Limits struct {
	// Segments is the segment identity limit.
	Segments uint64
	// Alignments is the alignment number limit.
	Alignments uint64
	// Parts is the identity limit of part records, which the checkpoint owner gives
	// out.
	Parts uint64
}

// Snapshot is the durable state after the log entry of Sequence.
type Snapshot struct {
	// Sequence is the sequence of the last log entry that the state covers.
	Sequence uint64
	Limits   Limits
	// Channels are in rising order of key. The Channel of a key that only parts hold
	// has no segment.
	Channels []*Channel
	// Intents are the keys of the live delete intents, in rising order.
	Intents []uint32
	// Kills lists the deletes that no head holds as dead marks yet.
	Kills []Kill
	// Parted is the generation of the head whose Parted the state last applied, or 0.
	// Only the state sets it, and no head holds it.
	Parted uint64
	// Candidates are the segments that pass the candidate test of a rewrite, in rising
	// order. The head holds each one.
	Candidates []uint64
}
