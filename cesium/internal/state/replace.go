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
	"math"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

const (
	// progressionVersion is the format version of a sealed clock segment that holds its
	// stamps as progressions. Its pointers keep the offsets of raw stamps, so they end
	// past its length, and no rewrite takes it.
	progressionVersion uint16 = 2
	// packedVersion is the format version of a sealed segment that holds its samples in
	// packed blocks. Its pointers keep the offsets of the raw samples, as those of
	// version 2 do.
	packedVersion uint16 = 5
)

// testCandidate adds s to the candidates of a rewrite when its durable view is sealed,
// no part holds its record, it has the version of new segments of its data type or
// packed blocks, the entry of its Replace fits in the entry limit, and it has a
// candidacy. It takes s out of them when not. It reads only durable records and the
// parts of the last head, so replay and the owner name the same candidates.
func (c *core) testCandidate(s *segEntry) {
	cand := candidacy{}
	if s.dur.sealed {
		cand = c.candidacyOf(s, s.dur.pointers, s.dur.length)
	}
	c.candidates.put(s.vis.ID, cand)
}

// candidacyOf returns the candidacy of s once it is sealed at length with pointers.
func (c *core) candidacyOf(s *segEntry, pointers Pointers, length uint32) candidacy {
	if s.vis.Part != 0 || !c.rewrites(&s.vis, pointers.Len()) {
		return candidacy{}
	}
	cand := candidacy{
		live:     int64(pointers.Size()),
		pointers: pointers.Len(),
	}
	cand.encodable = !s.vis.Kept && c.encodable(s.key, &s.vis, cand.live)
	cand.reclaimable = c.reclaims(&s.vis, cand.live, pointers.End(), int64(length))
	if !cand.encodable && !cand.reclaimable {
		return candidacy{}
	}
	return cand
}

// encodable reports whether a rewrite can encode seg, a segment of key with live bytes
// of raw samples: a clock, or a segment of a type that packed blocks take.
func (c *core) encodable(key uint32, seg *Segment, live int64) bool {
	return c.block > 0 && !encoded(seg.Version) && live >= 2*c.block &&
		(key == seg.Clock || c.packable != nil && c.packable(seg.DataType))
}

// oldCandidacy returns the candidacy of seg, a segment of key, as a version 0 segment
// that has its checks, and none for any other segment. Its copy always goes in, since
// the old file holds the rest of its space until each segment in it is copied. It is in
// no list of candidates, which a head holds in memory.
func (c *core) oldCandidacy(key uint32, seg *Segment) candidacy {
	if !c.takesOld || c.threshold == 0 || seg.Version != 0 || !seg.Checked ||
		seg.Pointers.Len() > c.pointers {
		return candidacy{}
	}
	return candidacy{
		encodable:   c.encodable(key, seg, int64(seg.Pointers.Size())),
		reclaimable: true,
	}
}

// OldCandidate returns seg, the durable record of a segment of key, as a candidate of a
// rewrite, and false when it is no version 0 segment that a Replace takes.
func (s *State) OldCandidate(key uint32, seg Segment) (Candidate, bool) {
	cand := s.core.oldCandidacy(key, &seg)
	return Candidate{
		Key:         key,
		Segment:     seg,
		Encodable:   cand.encodable,
		Reclaimable: cand.reclaimable,
	}, cand != (candidacy{})
}

// rewrites reports whether a rewrite takes seg once it holds pointers pointers.
func (c *core) rewrites(seg *Segment, pointers int) bool {
	return c.threshold > 0 && pointers <= c.pointers &&
		(seg.Version == c.version(seg.DataType) || seg.Version == packedVersion)
}

// reclaims reports whether a rewrite of the live bytes of seg, whose last one ends at
// offset end, frees enough of its length. The space that each sample of a packed
// segment takes is not known. So its rewrite frees enough when the dead share of the
// bytes before end is over the threshold, or when the live bytes would free enough even
// where packing saves nothing.
func (c *core) reclaims(seg *Segment, live, end, length int64) bool {
	enough := func(freed, of int64) bool {
		return float64(freed) > float64(c.threshold)*float64(of)
	}
	if seg.Version == packedVersion {
		return enough(end-live, end) || enough(length-c.packedLimit(live), length)
	}
	return enough(length-c.padded(live), length)
}

// RewrittenLength returns the stream length of the file of seg once live bytes of its
// samples are left, the last of which ends at offset end: the length of its copy when a
// rewrite then takes it, and its own length otherwise. It reads seg as sealed, with its
// record in no part. For a packed segment, the length of the copy is an estimate: the
// same share of the length as the live bytes are of those up to the last sample that
// seg has now, and at most what live takes where packing saves nothing.
func (s *State) RewrittenLength(seg *Segment, live, end int64) int64 {
	length := int64(seg.Length)
	switch {
	case !s.core.rewrites(seg, seg.Pointers.Len()) ||
		!s.core.reclaims(seg, live, end, length):
		return length
	case seg.Version == packedVersion:
		return min(
			length,
			s.core.packedLimit(live),
			s.core.padded(int64(
				float64(length)*float64(live)/float64(seg.Pointers.End()),
			)),
		)
	default:
		return s.core.padded(live)
	}
}

// shrinks reports whether a Seal of s, an open segment, at its committed length frees
// space: no visible pointer uses it, or a rewrite then reclaims a part of it.
func (c *core) shrinks(s *segEntry) bool {
	return s.vis.Length > 0 && (s.vis.Pointers.Len() == 0 ||
		c.candidacyOf(s, s.vis.Pointers, s.vis.Length).reclaimable)
}

// padded returns n stream bytes padded to whole blocks.
func (c *core) padded(n int64) int64 {
	if c.block == 0 {
		return n
	}
	return (n + c.block - 1) / c.block * c.block
}

// packedLimit returns the most stream bytes that n bytes of samples take in packed
// blocks.
func (c *core) packedLimit(n int64) int64 {
	if c.packedSize == nil {
		return c.padded(n)
	}
	return c.packedSize(n)
}

// keep marks the segment of r, so that no try encodes it again. It applies r whether or
// not the segment is a candidate of encoding, as replace does.
func (c *core) keep(r *log.Kept) error {
	s := c.segments[r.Segment]
	switch {
	case s == nil || !s.dur.sealed:
		return refuse("kept of segment %d, which is not sealed", r.Segment)
	case encoded(s.vis.Version) || s.vis.Kept:
		return refuse(
			"kept of segment %d, which is no raw segment without a Kept mark",
			r.Segment,
		)
	case s.vis.Part != 0:
		return refuse("kept of segment %d, which part %d holds", r.Segment, s.vis.Part)
	}
	s.vis.Kept = true
	c.testCandidate(s)
	ch := c.channels[s.key]
	ch.split()
	ch.publish()
	return nil
}

// encoded reports whether a segment of version holds its samples encoded. Its pointers
// keep the offsets of the raw samples.
func encoded(version uint16) bool {
	return version == progressionVersion || version == packedVersion
}

// offsetLimit returns the offset at or before which each pointer of a segment of
// version ends. Only the offset type bounds the pointers of an encoded segment.
func offsetLimit(version uint16, length uint32) uint32 {
	if encoded(version) {
		return math.MaxUint32
	}
	return length
}

// replace takes the old segment of r out of the state, and seals in its place the new
// segment that a Create earlier in the entry made, with the pointers of r. The copy
// keeps the time range, the alignment, the samples, and the length of each pointer. It
// applies r whether or not the old segment is a candidate: the candidates depend on the
// config of the open, and a durable Replace stands under any config.
func (c *core) replace(r *log.Replace) error {
	if c.gone.Contains(r.Old) {
		return c.replaceGone(r)
	}
	if err := c.checkReplace(r); err != nil {
		return err
	}
	old, s := c.segments[r.Old], c.segments[r.New]
	sealed, err := sealedOf(r, s, pointersOf(r))
	if err != nil {
		return err
	}
	c.sealCopy(s, r, sealed)
	old.dur.pointers, old.dur.span = Pointers{}, noSpan()
	ch := c.channels[s.key]
	// A part may hold the record of the old segment.
	ch.tag(old, 0)
	ch.kill(Kill{Key: s.key, Segment: r.Old, Generation: c.generation})
	// Published Channels share the views of the key, so the swap goes in new arrays.
	ch.split()
	c.bury(old)
	return nil
}

// Gone marks the file of segment gone, in replay mode, for a repair. A later Replace of
// segment then takes it out of the state with no Dead, if the state holds it, and gives
// the copy the pointers of the Replace under the rules of the pointers of a Commit
// alone: they rise in stream order inside its length, and none shares a stamp with
// another pointer of the copy, or with a pointer of another segment of the key other
// than a segment that Gone marked. When the state does not hold segment, a part that
// does not read can, so the Replace ends its record there.
func (s *State) Gone(segment uint64) { s.core.gone.Add(segment) }

// replaceGone applies r, whose old segment has no file. No rule ties the copy to a
// segment that Gone marked, which cannot stay: the repair takes it out.
func (c *core) replaceGone(r *log.Replace) error {
	old, s := c.segments[r.Old], c.segments[r.New]
	switch {
	case s == nil || !s.dur.created || s.dur.length != 0 || s.holder != nil:
		return refuse(
			"replace of segment %d by %d, which is not a new segment",
			r.Old,
			r.New,
		)
	case old != nil && old.key != s.key:
		return refuse("replace of segment %d by %d, which differs in key", r.Old, r.New)
	case len(r.Pointers) == 0:
		return refuse("replace of segment %d by %d, which has no pointer", r.Old, r.New)
	}
	ptrs, ch := pointersOf(r), c.channels[s.key]
	sealed, err := sealedOf(r, s, ptrs)
	if err != nil {
		return err
	}
	for i, p := range ptrs {
		if err := checkShape(r.New, s.key, p); err != nil {
			return err
		}
		q, ok := ownedPointers(ptrs[:i]).Reaching(p.First, p.Last)
		for j := 0; !ok && j < len(ch.segs); j++ {
			if o := ch.segs[j]; !c.gone.Contains(o.vis.ID) {
				q, ok = overlapping(o.dur.pointers, o.dur.span, p.First, p.Last)
			}
		}
		if ok {
			return refuse(
				"replace of segment %d by %d, whose pointer from %d to %d overlaps a "+
					"pointer of key %d from %d to %d",
				r.Old,
				r.New,
				p.First,
				p.Last,
				s.key,
				q.First,
				q.Last,
			)
		}
	}
	c.sealCopy(s, r, sealed)
	if old != nil {
		c.takeOut(ch, old)
		ch.remove(old)
		c.removeSegment(old)
	} else {
		ch.kill(Kill{Key: s.key, Segment: r.Old, Generation: c.generation})
	}
	ch.respan()
	ch.split()
	ch.publish()
	return nil
}

// pointersOf returns the pointers of r.
func pointersOf(r *log.Replace) []Pointer {
	ptrs := make([]Pointer, len(r.Pointers))
	for i, p := range r.Pointers {
		ptrs[i] = Pointer{
			First:     telem.TimeStamp(p.First),
			Last:      telem.TimeStamp(p.Last),
			Alignment: telem.Alignment(p.Alignment),
			Offset:    p.Offset,
			Length:    p.Length,
			Samples:   p.Samples,
		}
	}
	return ptrs
}

// sealedOf returns ptrs, the pointers of r, as s, its new segment, holds them once
// sealed. It returns an error that wraps ErrRefused when they overlap, fall out of
// stream order, or end past the length of r.
func sealedOf(r *log.Replace, s *segEntry, ptrs []Pointer) (Pointers, error) {
	sealed := ownedPointers(ptrs).clip()
	limit := offsetLimit(s.vis.Version, r.Length)
	if err := checkOffsets(r.New, sealed, limit); err != nil {
		return Pointers{}, errors.Wrapf(err, "replace of segment %d", r.Old)
	}
	return sealed, nil
}

// sealCopy seals s, the new segment of r, with the length and the tail checksum of r
// and the pointers sealed, and tests it as a candidate.
func (c *core) sealCopy(s *segEntry, r *log.Replace, sealed Pointers) {
	sp := spanOf(sealed)
	s.dur.sealed, s.dur.length, s.dur.tailCRC = true, r.Length, r.TailCRC
	s.dur.pointers, s.dur.span = sealed, sp
	s.vis.Sealed, s.vis.Length, s.vis.TailCRC = true, r.Length, r.TailCRC
	s.vis.Pointers, s.visSpan = sealed, sp
	if old := c.segments[r.Old]; old != nil && old.vis.Version == s.vis.Version {
		s.vis.Kept = old.vis.Kept
	}
	c.testCandidate(s)
}

// checkReplace returns an error that wraps ErrRefused when r breaks a rule: its old
// segment is sealed, its new segment is a new one of the same key, clock, type, and
// version, and its pointers copy those of the old segment. A new segment of version 2
// may replace a raw clock segment with no Kept mark, one of version 5 a raw or packed
// segment of a fixed-density type with no Kept mark, and one of any version a version 0
// segment.
func (c *core) checkReplace(r *log.Replace) error {
	old, s := c.segments[r.Old], c.segments[r.New]
	switch {
	case old == nil || !old.dur.sealed:
		return refuse("replace of segment %d, which is not sealed", r.Old)
	case s == nil || !s.dur.created || s.dur.length != 0 || s.holder != nil:
		return refuse(
			"replace of segment %d by %d, which is not a new segment",
			r.Old,
			r.New,
		)
	case s.key != old.key || s.vis.Clock != old.vis.Clock ||
		s.vis.DataType != old.vis.DataType ||
		(s.vis.Version != old.vis.Version && !encoded(s.vis.Version) &&
			old.vis.Version != 0):
		return refuse(
			"replace of segment %d by %d, which differs in key, clock, type, or "+
				"version",
			r.Old,
			r.New,
		)
	case s.vis.Version == progressionVersion &&
		(old.key != old.vis.Clock || encoded(old.vis.Version) || old.vis.Kept):
		return refuse(
			"replace of segment %d by the progressions of %d, which need a raw "+
				"clock segment without a Kept mark",
			r.Old,
			r.New,
		)
	case s.vis.Version == packedVersion &&
		(old.vis.Version == progressionVersion || old.vis.Kept || old.vis.variable()):
		return refuse(
			"replace of segment %d by the packed blocks of %d, which need a raw or "+
				"packed segment of a fixed-density type without a Kept mark",
			r.Old,
			r.New,
		)
	case !copied(old.dur.pointers, r.Pointers):
		return refuse(
			"replace of segment %d, whose pointers differ from the copy",
			r.Old,
		)
	}
	return nil
}

// createdKey returns the key of segment, which a Create of records makes, and false
// when none does. The entry of a Replace holds the Create of its new segment.
func createdKey(records []log.Record, segment uint64) (uint32, bool) {
	for _, r := range records {
		if made, ok := r.(*log.Create); ok && made.Segment == segment {
			return made.Key, true
		}
	}
	return 0, false
}

// putBackReplaced puts back from p the record of the old segment of r, a Replace of
// key, as putBackSegment does.
func (c *core) putBackReplaced(key uint32, r *log.Replace, p *preloads) {
	if len(r.Pointers) > 0 {
		c.putBackSegment(key, r.Old, telem.TimeStamp(r.Pointers[0].First), p)
	}
}

// copied reports whether ptrs, the durable pointers of a segment, and dst, the pointers
// of its copy, name the same ranges at any offsets.
func copied(ptrs Pointers, dst []log.Pointer) bool {
	if ptrs.Len() != len(dst) {
		return false
	}
	for i, p := range ptrs.All() {
		q := dst[i]
		if int64(p.First) != q.First || int64(p.Last) != q.Last ||
			uint64(p.Alignment) != q.Alignment || p.Length != q.Length ||
			p.Samples != q.Samples {
			return false
		}
	}
	return true
}
