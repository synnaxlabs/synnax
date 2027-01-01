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
	"maps"
	"slices"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Skipped is a record that ReplayEach did not apply, or a Commit that it applied in
// part.
type Skipped struct {
	// Record is the record.
	Record log.Record
	// Reason wraps ErrRefused and names the first rule that the record breaks. It is
	// nil for a stale record.
	Reason error
	// Pieces are the stream bytes of the slots of a Commit that ReplayEach left out, in
	// the open segments. The Reason of each is nil for a stale Commit.
	Pieces []Unplaced
}

// ReplayEach applies the records of the durable entry of sequence in replay mode, as
// Replay does, but each record alone: it skips a record that breaks a rule, applies the
// rest, and returns the skipped records in order. Tombstones of one key in a row that
// break no rule together apply together. It also skips each record of records that
// stale holds.
//
// Of a Commit that breaks a rule, it applies each slot that breaks none, as Rebuild
// does with the pieces of a lost commit, and no slot when the slot of the clock or the
// whole Commit breaks a rule. A slot that it leaves out adds no pointer, but moves its
// open segment to its length and tail checksum, so the next Commit of the segment takes
// no byte of it. No other skipped record changes the state.
//
// It returns an error that wraps ErrRefused when sequence does not follow the last
// entry, and log.ErrUnknown for a record that this binary does not apply.
func (s *State) ReplayEach(
	sequence uint64,
	records []log.Record,
	stale ...log.Record,
) ([]Skipped, error) {
	defer s.pushDead()
	defer s.core.count.end()
	return s.core.applyEach(sequence, records, stale)
}

func (c *core) applyEach(
	sequence uint64,
	records, stale []log.Record,
) ([]Skipped, error) {
	if sequence != c.sequence+1 {
		return nil, refuse("entry %d follows entry %d", sequence, c.sequence)
	}
	var skipped []Skipped
	for i := 0; i < len(records); i++ {
		ts := tombstonesOf(records[i:])
		if len(ts) > 1 && c.tombstones(ts) == nil {
			i += len(ts) - 1
			continue
		}
		var err error
		r := records[i]
		if !slices.Contains(stale, r) {
			if err = c.record(r); err == nil {
				continue
			}
			if !errors.Is(err, ErrRefused) {
				return nil, errors.Wrapf(err, "entry %d", sequence)
			}
		}
		sk := Skipped{Record: r, Reason: err}
		if cm, ok := r.(*log.Commit); ok {
			sk.Pieces = c.commitSlots(cm, err == nil)
		}
		skipped = append(skipped, sk)
	}
	c.sequence = sequence
	return skipped, nil
}

// commitSlots applies each slot of r, a commit that breaks a rule or is stale, that
// breaks no rule, and returns the bytes of the others. It applies none when r is stale,
// or when checkWhole fails.
func (c *core) commitSlots(r *log.Commit, stale bool) []Unplaced {
	clear(c.keys)
	var (
		clock *segEntry
		whole error
		out   []Unplaced
	)
	if !stale {
		clock, whole = c.checkWhole(r)
	}
	for _, slot := range r.Slots {
		err := whole
		if !stale && err == nil {
			var s *segEntry
			if s, err = c.checkSlot(r, slot, clock); err == nil {
				if clock == nil {
					clock = s
				}
				c.keys.Add(s.key)
				c.growSlot(r, slot)
				continue
			}
		}
		if pc, ok := c.pass(slot); ok {
			out = append(out, Unplaced{Piece: pc, Reason: err})
		}
	}
	return out
}

// checkWhole checks the rules of r that leave out each of its slots: those of the whole
// commit, and those of its slot in a segment of the clock, when it has one. It returns
// that segment, or nil.
func (c *core) checkWhole(r *log.Commit) (*segEntry, error) {
	if err := c.checkCommit(r); err != nil {
		return nil, err
	}
	var clock *segEntry
	for i, slot := range r.Slots {
		if err := checkOrder(r, i); err != nil {
			return nil, err
		}
		s := c.segments[slot.Segment]
		if clock != nil || s == nil || s.key != s.vis.Clock {
			continue
		}
		if _, err := c.checkSlot(r, slot, nil); err != nil {
			return nil, err
		}
		clock = s
	}
	return clock, nil
}

// pass moves the segment of slot, which adds no pointer, to the length and the tail
// checksum of slot, and returns the bytes that it passes. It returns false when the
// segment is not open or slot does not raise its length.
func (c *core) pass(slot log.Slot) (Piece, bool) {
	s := c.segments[slot.Segment]
	if s == nil || !s.dur.created || s.dur.sealed || slot.Length <= s.dur.length {
		return Piece{}, false
	}
	pc := Piece{
		Segment: slot.Segment,
		Offset:  s.dur.length,
		Length:  slot.Length - s.dur.length,
	}
	s.dur.length, s.dur.tailCRC = slot.Length, slot.TailCRC
	return pc, true
}

// ReplaySegments returns the durable segments of key as replay has left them, in
// replay mode, for a repair to read.
func (s *State) ReplaySegments(key uint32) []Segment {
	ch := s.core.channels[key]
	if ch == nil {
		return nil
	}
	var segs []Segment
	for _, seg := range ch.segs {
		if seg.dur.created {
			segs = append(segs, seg.durable())
		}
	}
	return segs
}

// ReplaySegment returns the durable segment of identity id as replay has left it, in
// replay mode, with its key, and false when the state holds no such segment.
func (s *State) ReplaySegment(id uint64) (uint32, Segment, bool) {
	seg := s.core.segments[id]
	if seg == nil || !seg.dur.created {
		return 0, Segment{}, false
	}
	return seg.key, seg.durable(), true
}

// PutBack puts each live record that the parts of the head hold back in the state, with
// its part, for a repair, which reads and changes every segment of the root. records
// holds the records of each key, in any order, each with its Part. Call it before the
// first record in replay mode: Replay then reads no part. It returns an error that
// wraps ErrRefused for a record that breaks a rule of a head, or log.ErrUnknown for a
// segment format version that this binary does not read.
func (s *State) PutBack(records map[uint32][]Segment) error {
	for _, key := range slices.Sorted(maps.Keys(records)) {
		for _, seg := range records[key] {
			if err := s.core.checkSegment(key, seg); err != nil {
				return err
			}
		}
		s.core.putBack(s.core.channel(key), records[key])
		if err := checkApart(NewChannel(key, s.ReplaySegments(key)...)); err != nil {
			return err
		}
	}
	s.whole = true
	return nil
}

// ReplaySnapshot returns the durable state as replay has left it, in replay mode, for a
// repair to read and to write as its head.
func (s *State) ReplaySnapshot() *Snapshot { return s.core.snapshot() }

// Remove takes segment out of the state in replay mode, with no Dead, for a repair that
// finds no file of the segment or that sets its file aside. It returns an error that
// wraps ErrRefused when key holds no such segment.
func (s *State) Remove(key uint32, segment uint64) error {
	seg := s.core.segments[segment]
	if seg == nil || seg.key != key {
		return refuse("key %d holds no segment %d", key, segment)
	}
	ch := s.core.channels[key]
	s.core.takeOut(ch, seg)
	ch.remove(seg)
	s.core.removeSegment(seg)
	ch.publish()
	return nil
}

// SetPointers gives segment the pointers ps in replay mode, each of which is a part of
// one of its pointers, in stream order, for a repair that no longer finds the stamps of
// its other samples. The segment keeps its length. It returns an error that wraps
// ErrRefused when the state holds no such segment.
func (s *State) SetPointers(segment uint64, ps []Pointer) error {
	seg := s.core.segments[segment]
	if seg == nil {
		return refuse("no key holds segment %d", segment)
	}
	ch := s.core.channels[seg.key]
	s.core.takeOut(ch, seg)
	seg.dur.pointers = ownedPointers(slices.Clone(ps))
	seg.dur.span = spanOf(seg.dur.pointers)
	ch.respan()
	return nil
}

// takeOut takes the record of s, a segment of ch that changes or leaves the state, out
// of the part that holds it, if one does.
func (c *core) takeOut(ch *keyEntry, s *segEntry) {
	if s.vis.Part == 0 {
		return
	}
	ch.tag(s, 0)
	ch.kill(Kill{Key: s.key, Segment: s.vis.ID, Generation: c.generation})
}

// LostCommit is a commit whose record a bad frame of the log lost, and which a repair
// found again in the stream bytes of its segments.
type LostCommit struct {
	// Samples is the number of samples of the commit in each segment.
	Samples uint32
	// Alignment is the alignment of the first sample when a later record names it, or
	// zero for a fresh alignment. No writer gets domain zero.
	Alignment telem.Alignment
	// First and Last are the stamps of the first and the last sample.
	First, Last telem.TimeStamp
	// Pieces hold where the samples lie in each segment: one piece in a segment of the
	// clock, and one in a segment of each key that the clock times.
	Pieces []Piece
}

// Piece is where the samples of a lost commit lie in the stream bytes of one segment.
type Piece struct {
	// Segment is the identity of the segment.
	Segment uint64
	// Offset and Length are the stream bytes of the samples.
	Offset, Length uint32
}

// Rebuild is the state that a repair rebuilds in place of the entries of a bad frame of
// the log.
type Rebuild struct {
	// Sequence is the last entry of the bad frame.
	Sequence uint64
	// Limits are the least limits after the rebuild. The state raises each of its
	// limits that is lower.
	Limits Limits
	// Creates make the segments that the repair placed and the state lacks.
	Creates []log.Create
	// Commits are the lost commits, in order. Each takes its alignment, or the next
	// fresh one when it names none.
	Commits []LostCommit
	// Ends give each segment with bytes in the gap its length and the checksum of its
	// unfinished last block at the end of those bytes.
	Ends []log.Slot
}

// Unplaced is a piece of a commit that Rebuild or ReplayEach left out of the state.
type Unplaced struct {
	Piece
	// Reason wraps ErrRefused and names the rule that the piece breaks.
	Reason error
}

// Rebuild applies r in replay mode, in place of the entries after the last applied
// entry up to r.Sequence. It raises the limits, makes the segments of r, adds each
// piece of a lost commit as a durable pointer at the alignment of the commit, or at a
// fresh one when it names none, and sets the length of each segment that r ends. It
// leaves out and returns each piece that breaks a rule of a commit, and every piece of
// a commit whose clock piece it leaves out. It returns an error that wraps ErrRefused
// for a create or an end that breaks a rule, and log.ErrUnknown for a segment format
// version that this binary does not read.
func (s *State) Rebuild(r Rebuild) ([]Unplaced, error) {
	defer s.pushDead()
	defer s.core.count.end()
	return s.core.rebuild(r)
}

func (c *core) rebuild(r Rebuild) ([]Unplaced, error) {
	n := uint64(len(r.Commits))
	switch {
	case r.Sequence < c.sequence:
		return nil, refuse("rebuild through entry %d, before entry %d", r.Sequence,
			c.sequence)
	case max(r.Limits.Alignments, c.limits.Alignments)+n > uint64(telem.LeadingDomain):
		return nil, refuse("rebuild of %d commits above the alignment number limit %d",
			n, telem.LeadingDomain)
	}
	c.raise(r.Limits)
	for i := range r.Creates {
		if err := c.create(&r.Creates[i]); err != nil {
			return nil, err
		}
	}
	gap := gapOf{from: map[uint64]uint32{}, ends: map[uint64]uint32{}}
	for _, e := range r.Ends {
		gap.ends[e.Segment] = e.Length
	}
	var unplaced []Unplaced
	for _, lc := range r.Commits {
		a := lc.Alignment
		if a == 0 {
			a = telem.NewAlignment(uint32(c.limits.Alignments), 0)
			c.raise(Limits{Alignments: c.limits.Alignments + 1})
		}
		unplaced = append(unplaced, c.place(lc, a, gap)...)
	}
	for _, e := range r.Ends {
		if err := c.end(e); err != nil {
			return nil, err
		}
	}
	c.sequence = r.Sequence
	return unplaced, nil
}

// raise raises each limit of c that is below l.
func (c *core) raise(l Limits) {
	c.limits.Segments = max(c.limits.Segments, l.Segments)
	c.limits.Alignments = max(c.limits.Alignments, l.Alignments)
	c.reserved.Segments = max(c.reserved.Segments, c.limits.Segments)
	c.reserved.Alignments = max(c.reserved.Alignments, c.limits.Alignments)
}

// gapOf holds, for each segment with bytes in the gap of a rebuild, where its next
// piece may start and where its bytes end.
type gapOf struct{ from, ends map[uint64]uint32 }

// place adds the pieces of lc as durable pointers at alignment a, and returns the
// pieces that it leaves out: each that breaks a rule, or all of them when the clock
// piece does.
func (c *core) place(lc LostCommit, a telem.Alignment, gap gapOf) []Unplaced {
	clear(c.keys)
	clock, err := c.clockPiece(lc)
	if err == nil {
		err = c.checkPiece(lc, lc.Pieces[clock], c.segments[lc.Pieces[clock].Segment],
			a, gap)
	}
	if err != nil {
		out := make([]Unplaced, len(lc.Pieces))
		for i, pc := range lc.Pieces {
			out[i] = Unplaced{Piece: pc, Reason: err}
		}
		return out
	}
	clockSeg := c.segments[lc.Pieces[clock].Segment]
	var unplaced []Unplaced
	for i, pc := range lc.Pieces {
		if i != clock {
			if err = c.checkPiece(lc, pc, clockSeg, a, gap); err != nil {
				unplaced = append(unplaced, Unplaced{Piece: pc, Reason: err})
				continue
			}
		}
		s := c.segments[pc.Segment]
		c.keys.Add(s.key)
		p := lc.pointer(pc, a)
		s.dur.pointers, s.dur.span = s.dur.pointers.add(p), s.dur.span.cover(p)
		ch := c.channels[s.key]
		ch.durSpan = ch.durSpan.cover(p)
		gap.from[pc.Segment] = pc.Offset + pc.Length
	}
	return unplaced
}

func (lc LostCommit) pointer(pc Piece, a telem.Alignment) Pointer {
	return Pointer{
		First:     lc.First,
		Last:      lc.Last,
		Alignment: a,
		Offset:    pc.Offset,
		Length:    pc.Length,
		Samples:   lc.Samples,
	}
}

// clockPiece returns the index of the one piece of lc whose segment is of the clock
// that times it.
func (c *core) clockPiece(lc LostCommit) (int, error) {
	clock := -1
	for i, pc := range lc.Pieces {
		s := c.segments[pc.Segment]
		if s == nil || s.key != s.vis.Clock {
			continue
		}
		if clock >= 0 {
			return 0, refuse("lost commit holds pieces of clock segments %d and %d",
				lc.Pieces[clock].Segment, pc.Segment)
		}
		clock = i
	}
	if clock < 0 {
		return 0, refuse("lost commit holds no piece of a clock segment")
	}
	return clock, nil
}

// checkPiece checks piece pc of lc, whose clock piece is in segment clock, against the
// rules of a commit at alignment a: its segment is open and on the clock, its key has
// no other piece in lc, it lies between the end of what its segment holds and the end
// of the gap, and its pointer has a valid shape and shares no stamp with another
// pointer of its key.
func (c *core) checkPiece(
	lc LostCommit,
	pc Piece,
	clock *segEntry,
	a telem.Alignment,
	gap gapOf,
) error {
	s := c.segments[pc.Segment]
	switch {
	case s == nil || !s.dur.created:
		return refuse("piece of segment %d, which no create made", pc.Segment)
	case s.dur.sealed:
		return refuse("piece of segment %d, which is sealed", pc.Segment)
	case s.vis.Clock != clock.vis.Clock:
		return refuse("piece of segment %d of clock %d in a commit of clock %d",
			pc.Segment, s.vis.Clock, clock.vis.Clock)
	case c.keys.Contains(s.key):
		return refuse("lost commit holds two pieces of key %d", s.key)
	}
	from, ok := gap.from[pc.Segment]
	if !ok {
		from = s.dur.length
	}
	end, ok := gap.ends[pc.Segment]
	switch {
	case pc.Offset < from:
		return refuse("piece of segment %d starts at %d, before %d", pc.Segment,
			pc.Offset, from)
	case !ok || uint64(pc.Offset)+uint64(pc.Length) > uint64(end):
		return refuse("piece of segment %d ends past the end of its gap", pc.Segment)
	}
	if err := checkShape(pc.Segment, s.key, lc.pointer(pc, a)); err != nil {
		return err
	}
	if o, ok := c.channels[s.key].overlaps(lc.First, lc.Last, true, nil); ok {
		return refuse(
			"piece of key %d from %d to %d overlaps its pointer from %d to %d",
			s.key,
			lc.First,
			lc.Last,
			o.First,
			o.Last,
		)
	}
	return nil
}

// end gives segment e.Segment, which is open, its length and tail checksum at the end
// of the gap of a rebuild.
func (c *core) end(e log.Slot) error {
	s := c.segments[e.Segment]
	switch {
	case s == nil || !s.dur.created:
		return refuse("end of segment %d, which no create made", e.Segment)
	case s.dur.sealed:
		return refuse("end of segment %d, which is sealed", e.Segment)
	case e.Length < s.dur.length:
		return refuse("end of segment %d at %d, below its length %d", e.Segment,
			e.Length, s.dur.length)
	}
	s.dur.length, s.dur.tailCRC = e.Length, e.TailCRC
	return nil
}
