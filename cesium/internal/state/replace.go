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
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// testCandidate adds s to the candidates of a rewrite when its durable view is sealed,
// it has the format version of new segments, its dead share is above the threshold, and
// the entry of its Replace fits in the entry limit. It takes s out of them when not. It
// reads only the durable view, so replay and the owner name the same candidates.
func (c *core) testCandidate(s *segEntry) {
	var live uint64
	for _, p := range s.dur.pointers.All() {
		live += uint64(p.Length)
	}
	length := uint64(s.dur.length)
	if c.threshold > 0 && s.dur.sealed && s.vis.Version == c.version &&
		s.dur.pointers.Len() <= c.pointers &&
		float64(length-live) > float64(c.threshold)*float64(length) {
		c.candidates.Add(s.vis.ID)
		return
	}
	c.candidates.Remove(s.vis.ID)
}

// replace takes the old segment of r out of the state, and seals in its place the new
// segment that a Create earlier in the entry made, with the pointers of r. The copy
// keeps the time range, the alignment, the samples, and the length of each pointer. It
// applies r whether or not the old segment is a candidate: the candidates depend on the
// config of the open, and a durable Replace stands under any config.
func (c *core) replace(r *log.Replace) error {
	if err := c.checkReplace(r); err != nil {
		return err
	}
	old, s := c.segments[r.Old], c.segments[r.New]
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
	sealed := ownedPointers(ptrs).clip()
	if err := checkOffsets(r.New, sealed, r.Length); err != nil {
		return errors.Wrapf(err, "replace of segment %d", r.Old)
	}
	sp := spanOf(sealed)
	s.dur.sealed, s.dur.length, s.dur.tailCRC = true, r.Length, r.TailCRC
	s.dur.pointers, s.dur.span = sealed, sp
	s.vis.Sealed, s.vis.Length, s.vis.TailCRC = true, r.Length, r.TailCRC
	s.vis.Pointers, s.visSpan = sealed, sp
	c.testCandidate(s)
	old.dur.pointers, old.dur.span = Pointers{}, noSpan()
	// Published Channels share the views of the key, so the swap goes in new arrays.
	c.channels[s.key].split()
	c.bury(old)
	return nil
}

// checkReplace returns an error that wraps ErrRefused when r breaks a rule: its old
// segment is sealed, its new segment is a new one of the same key, clock, type, and
// version, and its pointers copy those of the old segment.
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
		s.vis.DataType != old.vis.DataType || s.vis.Version != old.vis.Version:
		return refuse(
			"replace of segment %d by %d, which differs in key, clock, type, or "+
				"version",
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
