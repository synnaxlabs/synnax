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
	"slices"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

// segState is the state of one segment. vis is what readers see, and dur is what a
// durable log record covers. Visible data that is not durable is always a suffix of
// vis.
type segState struct {
	key uint32
	vis Segment
	dur durable
	// holder is the writer that holds the open segment, or nil.
	holder *Writer
}

// durable is the part of a segment that the log covers.
type durable struct {
	created bool
	sealed  bool
	length  uint32
	tailCRC uint32
	// pointers belong to the owner, which changes the last one in place. A sealed
	// segment whose visible data is all durable shares vis.Pointers.
	pointers []Pointer
}

// chanState is the state of one key: its segments, in rising order of identity, and the
// visible Channel that readers load.
type chanState struct {
	key    uint32
	segs   []*segState
	claims []*claim
	pub    atomic.Pointer[Channel]
	// oldest and newest are the part range of the key, in the parts of the head of
	// generation.
	oldest, newest, generation uint64
	// kills are the kills of segments of the key that no head holds yet. An append
	// may share the array of a published Channel, so a change other than an append
	// takes a new slice.
	kills []Kill
	// parts holds the range and kills of c for the Channels that c publishes.
	parts *Parts
	// pending holds the segments of c with visible commits that are not durable yet.
	pending []*segState
	count   *pubCount
	// cuts is the Cuts of the next Channel that the owner publishes.
	cuts uint64
}

// partsGeneration returns the generation of the head whose parts the range of c names,
// or 0 when c has no range.
func (c *chanState) partsGeneration() uint64 {
	if c.oldest == 0 {
		return 0
	}
	return c.generation
}

// repart sets the parts of c from its range and kills.
func (c *chanState) repart() {
	c.parts = nil
	if c.oldest != 0 {
		c.parts = &Parts{
			Oldest:     c.oldest,
			Newest:     c.newest,
			Generation: c.generation,
			Kills:      c.kills,
		}
	}
}

// pubCount counts the publishes of the owner, for a reader that loads more than one
// Channel: it is odd while a request of the owner publishes, and grows by two with each
// request that publishes. Only the owner writes it.
type pubCount struct {
	n    atomic.Uint64
	open bool
}

// begin makes the count odd before the first publish of a request.
func (p *pubCount) begin() {
	if !p.open {
		p.open = true
		p.n.Add(1)
	}
}

// end makes the count even again at the end of a request that published.
func (p *pubCount) end() {
	if p.open {
		p.open = false
		p.n.Add(1)
	}
}

// insert adds s to c in order of identity.
func (c *chanState) insert(s *segState) {
	i, _ := slices.BinarySearchFunc(c.segs, s.vis.ID, func(o *segState, id uint64) int {
		switch {
		case o.vis.ID < id:
			return -1
		case o.vis.ID > id:
			return 1
		}
		return 0
	})
	c.segs = slices.Insert(c.segs, i, s)
}

// remove takes the segment with identity id out of c.
func (c *chanState) remove(id uint64) {
	c.segs = slices.DeleteFunc(c.segs, func(s *segState) bool { return s.vis.ID == id })
}

// checkViews panics when the pointers of c, in the visible view or the durable one, are
// not apart in time, or not in stream order inside a segment, or when a durable view
// runs past the visible one. It runs only in a build with invariants.
func (c *chanState) checkViews() {
	if !invariants.Enabled {
		return
	}
	vis, dur := &Channel{Key: c.key}, &Channel{Key: c.key}
	for _, s := range c.segs {
		if s.dur.length > s.vis.Length || len(s.dur.pointers) > len(s.vis.Pointers) {
			panic(errors.Newf("state: durable view of segment %d runs past its "+
				"visible view", s.vis.ID))
		}
		vis.Segments = append(vis.Segments, s.vis)
		dur.Segments = append(
			dur.Segments,
			Segment{ID: s.vis.ID, Pointers: s.dur.pointers},
		)
		for _, ptrs := range [][]Pointer{s.vis.Pointers, s.dur.pointers} {
			for i := 1; i < len(ptrs); i++ {
				if ptrs[i].Offset < ptrs[i-1].Offset+ptrs[i-1].Length {
					panic(errors.Newf("state: pointers of segment %d are out of "+
						"stream order", s.vis.ID))
				}
			}
		}
	}
	for _, ch := range []*Channel{vis, dur} {
		if err := checkApart(ch); err != nil {
			panic(err)
		}
	}
}

// cut counts a change that took visible samples out of c, and publishes c.
func (c *chanState) cut() {
	c.cuts++
	c.publish()
}

// samples returns the samples of ptrs.
func samples(ptrs []Pointer) uint64 {
	var n uint64
	for _, p := range ptrs {
		n += uint64(p.Samples)
	}
	return n
}

// publish stores a new visible Channel of c for readers.
func (c *chanState) publish() {
	ch := &Channel{
		Key:      c.key,
		Cuts:     c.cuts,
		Segments: make([]Segment, 0, len(c.segs)),
		Parts:    c.parts,
	}
	for _, s := range c.segs {
		ch.Segments = append(ch.Segments, s.vis)
	}
	c.count.begin()
	c.pub.Store(ch)
}

// overlapsDurable returns the first durable pointer of c that shares a stamp with
// [first, last], and false when there is none. A segment that a part holds counts
// through its record in records.
func (c *chanState) overlapsDurable(
	first, last telem.TimeStamp,
	records ...[]Segment,
) (Pointer, bool) {
	for _, s := range c.segs {
		if s.vis.Part != 0 {
			continue
		}
		if p, ok := overlap(s.dur.pointers, first, last); ok {
			return p, true
		}
	}
	for _, segs := range records {
		for _, s := range segs {
			if p, ok := overlap(s.Pointers, first, last); ok {
				return p, true
			}
		}
	}
	return Pointer{}, false
}

// grow returns the pointer that a commit of samples at alignment from first to last
// over the stream range [from, to) leaves last in ptrs, and true when it extends the
// last pointer, which it does when the alignment and the range follow it.
func grow(
	ptrs []Pointer,
	alignment telem.Alignment,
	first, last telem.TimeStamp,
	from, to, samples uint32,
) (Pointer, bool) {
	if n := len(ptrs); n > 0 {
		p := ptrs[n-1]
		if p.Alignment.AddSamples(p.Samples) == alignment && p.Offset+p.Length == from {
			p.Last = last
			p.Length += to - from
			p.Samples += samples
			return p, true
		}
	}
	return Pointer{
		First:     first,
		Last:      last,
		Alignment: alignment,
		Offset:    from,
		Length:    to - from,
		Samples:   samples,
	}, false
}

// checkGrow checks the pointer that a commit leaves last in the pointers ptrs of
// segment id of key, which end at from: its stamps go on after the stretch that it
// extends, and its shape passes checkShape.
func checkGrow(
	id uint64,
	key uint32,
	ptrs []Pointer,
	c *log.Commit,
	from, to uint32,
) error {
	first := telem.TimeStamp(c.First)
	p, extended := grow(ptrs, telem.Alignment(c.Alignment), first,
		telem.TimeStamp(c.Last), from, to, c.Samples)
	if extended && first <= ptrs[len(ptrs)-1].Last {
		return refuse("commit of key %d at %d goes back inside its stretch, which "+
			"reaches %d", key, first, ptrs[len(ptrs)-1].Last)
	}
	return checkShape(id, key, p)
}

// checkShape checks that pointer p of segment id of key holds at least one byte for
// each sample, and stamps that do not go back.
func checkShape(id uint64, key uint32, p Pointer) error {
	if p.Samples == 0 || p.Length < p.Samples || p.First > p.Last ||
		(p.Samples == 1 && p.First != p.Last) {
		return refuse("segment %d of key %d has a pointer of %d samples in %d bytes "+
			"from %d to %d", id, key, p.Samples, p.Length, p.First, p.Last)
	}
	return nil
}

// extend returns ptrs with the pointer p that grow returned, which replaces the last
// pointer when extended is true. It changes the last pointer in place only when inPlace
// is true.
func extend(ptrs []Pointer, p Pointer, extended, inPlace bool) []Pointer {
	if extended {
		if !inPlace {
			ptrs = slices.Clone(ptrs)
		}
		ptrs[len(ptrs)-1] = p
		return ptrs
	}
	if !inPlace {
		return append(slices.Clip(ptrs), p)
	}
	return append(ptrs, p)
}
