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
	"cmp"
	"iter"
	"maps"
	"math"
	"slices"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// load sets c to the durable state s of a head, with the kills that the head keeps, and
// publishes the visible state of each key. It returns an error that wraps ErrRefused
// when a value of s breaks a rule, or log.ErrUnknown for a segment format version that
// this binary does not read.
func (c *core) load(s *Snapshot) error {
	if s.Limits.Alignments > uint64(telem.LeadingDomain) {
		return refuse(
			"head has alignment number limit %d, above %d",
			s.Limits.Alignments,
			telem.LeadingDomain,
		)
	}
	c.sequence, c.limits, c.reserved = s.Sequence, s.Limits, s.Limits
	for _, k := range s.Kills {
		if k.All {
			c.dropKills = append(c.dropKills, k)
		} else {
			// A snapshot leaves out a key with no segment and no part, but not its
			// kills.
			c.channel(k.Key).kill(k)
		}
	}
	for _, ch := range s.Channels {
		cs := c.channel(ch.Key)
		cs.partedLast = ch.PartedLast
		if ch.Oldest != 0 {
			cs.oldest, cs.newest, cs.parts = ch.Oldest, ch.Newest, c.headParts()
			cs.partedSize = ch.PartedSize
		}
		for p := range ch.All() {
			seg := *p
			if err := c.checkSegment(ch.Key, seg); err != nil {
				return err
			}
			st := storedEntry(ch.Key, seg)
			c.addSegment(st)
			cs.segs = append(cs.segs, st)
			c.testCandidate(st)
		}
		cs.respan()
		if err := checkApart(ch); err != nil {
			return err
		}
	}
	for _, cs := range c.channels {
		cs.split()
		cs.publish()
	}
	c.intents.Add(s.Intents...)
	return nil
}

// storedEntry returns the entry of seg, a durable segment of key, with seg as both of
// its views. Each view copies the pointers at its first add, so seg keeps them.
func storedEntry(key uint32, seg Segment) *segEntry {
	seg.Pointers = seg.Pointers.clip()
	sp := spanOf(seg.Pointers)
	return &segEntry{key: key, vis: seg, visSpan: sp, dur: durable{
		created:  true,
		sealed:   seg.Sealed,
		length:   seg.Length,
		tailCRC:  seg.TailCRC,
		pointers: seg.Pointers,
		span:     sp,
	}}
}

func (c *core) checkSegment(key uint32, seg Segment) error {
	switch {
	case seg.ID == 0 || seg.ID >= c.limits.Segments:
		return refuse("head names segment %d, not from 1 to below the limit %d", seg.ID,
			c.limits.Segments)
	case c.segments[seg.ID] != nil:
		return refuse("head names segment %d twice", seg.ID)
	case seg.Sealed && seg.Pointers.Len() == 0:
		return refuse("head names segment %d, sealed with no pointer", seg.ID)
	case seg.Checked && (seg.Version != 0 || !seg.Sealed):
		return refuse("head names segment %d of version %d with the check flag, which "+
			"only a sealed version 0 segment has", seg.ID, seg.Version)
	case !c.versions.Contains(seg.Version):
		return errors.Wrapf(log.ErrUnknown, "segment %d has format version %d", seg.ID,
			seg.Version)
	case seg.Version == 0 && (!seg.Sealed || seg.File == 0):
		return refuse("segment %d of version 0 is not a sealed old file", seg.ID)
	case seg.Version != 0 && seg.File != 0:
		return refuse("segment %d of version %d names old file %d", seg.ID,
			seg.Version, seg.File)
	case (seg.Kept || seg.Version == progressionVersion) &&
		(!seg.Sealed || seg.Clock != key):
		return refuse("head names segment %d, kept or of version %d but no sealed "+
			"clock segment", seg.ID, progressionVersion)
	case seg.Kept && seg.Version == progressionVersion:
		return refuse("head names segment %d, kept and of version %d", seg.ID,
			progressionVersion)
	}
	for _, p := range seg.Pointers.All() {
		a := p.Alignment
		if err := checkShape(seg.ID, key, p); err != nil {
			return err
		}
		if a.DomainIndex() == 0 || uint64(a.DomainIndex()) >= c.limits.Alignments ||
			uint64(a.SampleIndex())+uint64(p.Samples)-1 > math.MaxUint32 {
			return refuse("segment %d has a pointer with alignment %d of %d samples",
				seg.ID, uint64(a), p.Samples)
		}
	}
	return checkOffsets(seg.ID, seg.Pointers, offsetLimit(seg.Version, seg.Length))
}

// checkOffsets checks that ptrs, the pointers of segment id, rise in stream order with
// no overlap and end at or before length.
func checkOffsets(id uint64, ptrs Pointers, length uint32) error {
	var end uint32
	for _, p := range ptrs.All() {
		switch {
		case p.Offset < end:
			return refuse(
				"segment %d has a pointer at %d, before the end %d of the one "+
					"before",
				id,
				p.Offset,
				end,
			)
		case uint64(p.Offset)+uint64(p.Length) > uint64(length):
			return refuse("segment %d has a pointer past its length %d", id, length)
		}
		end = p.Offset + p.Length
	}
	return nil
}

// checkApart checks that the pointers of ch lie apart in time, across its segments.
func checkApart(ch *Channel) error {
	var all []Pointer
	for seg := range ch.All() {
		for _, p := range seg.Pointers.All() {
			all = append(all, p)
		}
	}
	slices.SortFunc(
		all,
		func(a, b Pointer) int { return cmp.Compare(a.First, b.First) },
	)
	for i := 1; i < len(all); i++ {
		if all[i].First <= all[i-1].Last {
			return refuse(
				"key %d has pointers that overlap at %d",
				ch.Key,
				all[i].First,
			)
		}
	}
	return nil
}

// endReplay makes the visible view of every segment its durable view, and publishes
// each key.
func (c *core) endReplay() {
	for _, s := range c.segments {
		s.vis.Sealed, s.vis.Length, s.vis.TailCRC = s.dur.sealed, s.dur.length,
			s.dur.tailCRC
		s.vis.Pointers, s.visSpan = s.dur.pointers.clip(), s.dur.span
	}
	for _, ch := range c.channels {
		ch.split()
		ch.respan()
		ch.publish()
	}
}

// unsealed returns the segments that a durable Create made and no durable record
// sealed, as State.Unsealed does.
func (c *core) unsealed() iter.Seq2[uint32, Segment] {
	var ids []uint64
	for id, s := range c.segments {
		if s.dur.created && !s.dur.sealed {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return func(yield func(uint32, Segment) bool) {
		for _, id := range ids {
			s := c.segments[id]
			seg := s.vis
			seg.Sealed, seg.Length, seg.TailCRC = false, s.dur.length, s.dur.tailCRC
			seg.Pointers = Pointers{}
			if !yield(s.key, seg) {
				return
			}
		}
	}
}

func (c *core) switchHead(generation uint64) *Snapshot {
	head := c.snapshot()
	c.generation = generation
	return head
}

// durable returns s as the durable view holds it.
func (s *segEntry) durable() Segment {
	d := s.vis
	d.Sealed, d.Length, d.TailCRC = s.dur.sealed, s.dur.length, s.dur.tailCRC
	d.Pointers = s.dur.pointers
	return d
}

// snapshot returns the durable state. A segment that a durable Create made is in it,
// with its durable length and pointers. A key that only parts hold is in it with no
// segment, for its last stamp in parts.
func (c *core) snapshot() *Snapshot {
	s := &Snapshot{Sequence: c.sequence, Limits: c.limits, Parted: c.parted}
	keys := make([]uint32, 0, len(c.channels))
	for k := range c.channels {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		entry := c.channels[k]
		var segs []Segment
		for _, seg := range entry.segs {
			if !seg.dur.created {
				continue
			}
			d := seg.vis
			d.Sealed, d.Length, d.TailCRC = seg.dur.sealed, seg.dur.length,
				seg.dur.tailCRC
			d.Pointers = seg.dur.pointers
			segs = append(segs, d)
		}
		if len(segs) > 0 || entry.oldest != 0 {
			ch := NewChannel(k, segs...)
			ch.PartedLast = entry.partedLast
			s.Channels = append(s.Channels, ch)
		}
	}
	s.Intents = c.intents.Slice()
	slices.Sort(s.Intents)
	if len(s.Intents) == 0 {
		s.Intents = nil
	}
	for _, k := range keys {
		s.Kills = append(s.Kills, c.channels[k].kills...)
	}
	s.Kills = append(s.Kills, c.dropKills...)
	if len(c.candidates) > 0 {
		s.Candidates = slices.Sorted(maps.Keys(c.candidates))
	}
	return s
}
