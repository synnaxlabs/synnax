// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package recovery

import (
	"maps"
	"sort"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// staleReason is the reason of a Commit against stored stamps whose alignment no
// pointer of its clock holds, and whose first stamp no pointer of its clock places.
const staleReason = "it names an alignment of its clock that no pointer holds, and " +
	"no pointer of its clock holds its stamps"

// retake returns the records of the entry of sequence after a bad frame, with each
// record that names an alignment that the repair replaced taken again against the
// state: each cut of a Tombstone from its time, and the alignment of a Commit against
// stored stamps from its first stamp. It also returns as stale each such Commit whose
// alignment it cannot take again, also when a block of its clock fails its check, since
// the state takes the alignment of a Commit against stored stamps on trust.
func (rp *repairer) retake(
	records []log.Record,
) (out, stale []log.Record, err error) {
	out = make([]log.Record, 0, len(records))
	for _, rec := range records {
		switch r := rec.(type) {
		case *log.Tombstone:
			t, err := rp.recut(r)
			if err != nil {
				return nil, nil, err
			}
			rec = t
		case *log.Commit:
			c, ok, err := rp.realign(records, r)
			if err != nil && !errors.Is(err, place.ErrCorrupt) {
				return nil, nil, err
			}
			if ok {
				rec = c
			} else {
				stale = append(stale, r)
			}
		}
		out = append(out, rec)
	}
	return out, stale, nil
}

// recut returns t with each cut that lies inside no pointer of its segment taken again
// from the time of its end against the state. It returns t itself when no cut needs
// that, or when a damaged file does not show where a cut lies: the state then refuses
// t, so the samples of its range stay, and the report lists it. A segment that a cut
// needs and whose file is gone leaves the state first, with the data that it times.
func (rp *repairer) recut(t *log.Tombstone) (*log.Tombstone, error) {
	out, changed := *t, false
	for _, side := range []struct {
		cut  **log.Cut
		at   telem.TimeStamp
		left bool
	}{
		{&out.Left, telem.TimeStamp(t.Start), true},
		{&out.Right, telem.TimeStamp(t.End), false},
	} {
		if !rp.stale(*side.cut) {
			continue
		}
		changed, *side.cut = true, nil
		edge, ok := rp.edgeAt(t.Key, side.at)
		if !ok {
			continue
		}
		stamps := rp.stampsOf(edge)
		gone, err := rp.dropGone(t.Key, edge, stamps)
		if err != nil {
			return nil, err
		}
		if gone {
			return rp.recut(t)
		}
		c, err := rp.cutAt(t.Key, edge, stamps, side.at, side.left)
		if errors.Is(err, place.ErrCorrupt) {
			return t, nil
		}
		if err != nil {
			return nil, err
		}
		*side.cut = c
	}
	if !changed {
		return t, nil
	}
	return &out, nil
}

// dropGone takes out of the state each segment whose file is gone and that a cut of
// edge, a pointer of key, reads, and reports whether there was one. It then takes out
// each other segment of the same clock whose file is gone, and the data that no segment
// of the clock left in the state times. A clock segment whose nearest copy holds its
// samples stays, with the data that it times. stamps holds the segments of the clock of
// edge.
func (rp *repairer) dropGone(
	key channel.Key,
	edge state.Ref,
	stamps *stampSource,
) (bool, error) {
	needs := map[uint64]held{edge.Segment.ID: {key: key, seg: edge.Segment}}
	for _, q := range stamps.refs {
		needs[q.Segment.ID] = held{key: stamps.clock, seg: q.Segment}
	}
	if err := rp.keepCopied(needs); err != nil {
		return false, err
	}
	gone, err := rp.dropMissing(needs)
	if err != nil || !gone {
		return false, err
	}
	segs := rp.clockSegments(stamps.clock)
	if err = rp.keepCopied(segs); err != nil {
		return false, err
	}
	if _, err = rp.dropMissing(segs); err != nil {
		return false, err
	}
	// keepCopied took each kept segment out of segs but not out of the state, so read
	// the state again for the stamps of the data that it times.
	return true, rp.dropUntimed(rp.clockSegments(stamps.clock))
}

// clockSegments returns the segments of clock, and of the data that it times, that the
// state holds now, by segment ID.
func (rp *repairer) clockSegments(clock channel.Key) map[uint64]held {
	segs := rp.heldSegments()
	maps.DeleteFunc(segs, func(_ uint64, h held) bool {
		return h.seg.Clock != clock
	})
	return segs
}

// keepCopied deletes from segs each clock segment whose file is gone and whose nearest
// copy holds every sample of its pointers, which a later Replace gives the state. A cut
// then reads its stamps from the copy. Each other segment whose file is gone stays in
// segs, and the repair takes it out with the data that it times.
func (rp *repairer) keepCopied(segs map[uint64]held) error {
	for id, h := range segs {
		if h.key != h.seg.Clock {
			continue
		}
		src, err := rp.sourceOf(h.key, h.seg)
		if err != nil {
			return err
		}
		if src.copied != nil && copyHolds(src.copied, h.seg) {
			delete(segs, id)
		}
	}
	return nil
}

// copyHolds reports whether r copies every sample of each pointer of seg.
func copyHolds(r *log.Replace, seg state.Segment) bool {
	for _, p := range seg.Pointers.All() {
		var n uint32
		for _, q := range r.Pointers {
			n += holdsOf(state.Pointer{
				Alignment: telem.Alignment(q.Alignment),
				Samples:   q.Samples,
			}, p.Alignment, p.Samples)
		}
		if n < p.Samples {
			return false
		}
	}
	return true
}

// stale reports whether cut lies inside no pointer of its segment in the state, by its
// alignment and its offset. The samples on the two sides of a cut can lie in two
// pointers: one that the repair made, and the Commit after it. The range of the delete
// then needs no cut there. With a bad part, a cut of a segment that the state never
// held is stale too, since that part can hold the record of the segment.
func (rp *repairer) stale(cut *log.Cut) bool {
	if cut == nil {
		return false
	}
	_, seg, ok := rp.state.ReplaySegment(cut.Segment)
	if !ok {
		_, dead := rp.dead[cut.Segment]
		return len(rp.rep.BadParts) > 0 && !dead
	}
	for _, p := range seg.Pointers.All() {
		if p.HoldsCut(cut) {
			return false
		}
	}
	return true
}

// edgeAt returns the pointer of key in the state that holds at past its first sample,
// and false when none does.
func (rp *repairer) edgeAt(key channel.Key, at telem.TimeStamp) (state.Ref, bool) {
	for _, seg := range rp.state.ReplaySegments(key) {
		for _, p := range seg.Pointers.All() {
			if p.First < at && p.Last >= at {
				return state.Ref{Segment: seg, Pointer: p}, true
			}
		}
	}
	return state.Ref{}, false
}

// cutAt returns the cut of edge, a pointer of key, at the first sample whose stamp is
// at or after at, as the engine cuts it: a left cut, or a right cut. stamps reads the
// stamps of edge.
func (rp *repairer) cutAt(
	key channel.Key,
	edge state.Ref,
	stamps *stampSource,
	at telem.TimeStamp,
	left bool,
) (*log.Cut, error) {
	k, err := stamps.search(at)
	if err != nil {
		return nil, err
	}
	i := k
	if left {
		i = k - 1
	}
	stamp, err := stamps.at(i)
	if err != nil {
		return nil, err
	}
	offset, err := rp.offsetOf(key, edge.Segment, edge.Pointer, uint32(k))
	if err != nil {
		return nil, err
	}
	return &log.Cut{
		Segment:   edge.Segment.ID,
		Offset:    uint32(offset),
		Alignment: uint64(edge.Pointer.Alignment.AddSamples(uint32(k))),
		Stamp:     int64(stamp),
	}, nil
}

// realign returns c with its alignment taken again from its first stamp when c is a
// Commit against stored stamps whose alignment no pointer of its clock in the state
// holds, or c itself when it needs no new alignment. It returns false when the clock
// holds no stamp, or only a part of the stamps, of the samples of c, unless a later
// part holds segments of the clock, with the alignments that the records name. It
// also returns false for a Commit of no alignment that the clock holds which names an
// unknown segment: that segment can be the one of its clock. records is the entry of
// c, whose Creates name the clocks of new segments.
func (rp *repairer) realign(
	records []log.Record,
	c *log.Commit,
) (*log.Commit, bool, error) {
	clock, stored, unknown := rp.clockOfCommit(records, c)
	if !stored {
		return c, true, nil
	}
	later := rp.r.headless.later(clock)
	held := rp.heldSamples(clock, telem.Alignment(c.Alignment), c.Samples)
	if held > 0 || unknown {
		return c, held == c.Samples || later, nil
	}
	first, last := telem.TimeStamp(c.First), telem.TimeStamp(c.Last)
	part, ok, err := rp.rebuiltPart(clock, c.Samples, first, last, true, true)
	if err != nil {
		return c, false, err
	}
	if !ok {
		return c, later, nil
	}
	out := *c
	out.Alignment = uint64(part.Alignment)
	return &out, true, nil
}

// rebuiltPart returns the alignment and the stamps of n samples of clock whose stamps
// lie in [from, to], in a pointer of clock in the state that the repair made, when that
// pointer holds exactly n stamps there. The first is at from when atFrom is true, and
// the last at to when atTo is true. It returns false when no such pointer holds them.
// Only a pointer that the repair made can hold stamps at other alignments than those
// that the log names, since each other pointer keeps its alignment.
func (rp *repairer) rebuiltPart(
	clock channel.Key,
	n uint32,
	from, to telem.TimeStamp,
	atFrom, atTo bool,
) (state.Pointer, bool, error) {
	for _, seg := range rp.state.ReplaySegments(clock) {
		for _, q := range seg.Pointers.All() {
			if uint64(q.Alignment.DomainIndex()) < rp.fresh || q.First > to ||
				q.Last < from {
				continue
			}
			ref := state.Ref{Segment: seg, Pointer: q}
			part, ok, err := rp.partIn(clock, ref, n, from, to, atFrom, atTo)
			if err != nil || ok {
				return part, ok, err
			}
		}
	}
	return state.Pointer{}, false, nil
}

// partIn returns the part of rebuiltPart in the pointer of ref of clock, or false when
// the pointer holds no such part.
func (rp *repairer) partIn(
	clock channel.Key,
	ref state.Ref,
	n uint32,
	from, to telem.TimeStamp,
	atFrom, atTo bool,
) (state.Pointer, bool, error) {
	stamps := &stampSource{
		rp:    rp,
		rd:    segment.NewReader(nil),
		clock: clock,
		refs:  []state.Ref{ref},
		from:  ref.Pointer.Alignment.SampleIndex(),
		n:     int(ref.Pointer.Samples),
	}
	k, err := stamps.search(from)
	if err != nil {
		return state.Pointer{}, false, err
	}
	end := k + int(n) - 1
	if end >= stamps.n {
		return state.Pointer{}, false, nil
	}
	at, err := stamps.at(k)
	if err != nil {
		return state.Pointer{}, false, err
	}
	last, err := stamps.at(end)
	if err != nil {
		return state.Pointer{}, false, err
	}
	after := to + 1
	if end+1 < stamps.n {
		if after, err = stamps.at(end + 1); err != nil {
			return state.Pointer{}, false, err
		}
	}
	if (atFrom && at != from) || (atTo && last != to) || last > to || after <= to {
		return state.Pointer{}, false, nil
	}
	return state.Pointer{
		First:     at,
		Last:      last,
		Alignment: ref.Pointer.Alignment.AddSamples(uint32(k)),
		Samples:   n,
	}, true, nil
}

// heldSamples returns how many of the n samples from alignment a the pointers of clock
// in the state hold.
func (rp *repairer) heldSamples(clock channel.Key, a telem.Alignment, n uint32) uint32 {
	var held uint32
	for _, seg := range rp.state.ReplaySegments(clock) {
		for _, p := range seg.Pointers.All() {
			held += holdsOf(p, a, n)
		}
	}
	return held
}

// holdsOf returns how many of the n samples from alignment a p holds.
func holdsOf(p state.Pointer, a telem.Alignment, n uint32) uint32 {
	if a.DomainIndex() != p.Alignment.DomainIndex() {
		return 0
	}
	from, start := uint64(a.SampleIndex()), uint64(p.Alignment.SampleIndex())
	lo, hi := max(from, start), min(from+uint64(n), start+uint64(p.Samples))
	if hi <= lo {
		return 0
	}
	return uint32(hi - lo)
}

// clockOfCommit returns the clock of the segments of c, whether c is a Commit against
// stored stamps, and whether it names a segment that neither the state holds nor a
// Create of records makes. A Commit against stored stamps names a known segment, and
// none of its clock.
func (rp *repairer) clockOfCommit(
	records []log.Record,
	c *log.Commit,
) (clock channel.Key, stored, unknown bool) {
	for _, s := range c.Slots {
		key, segClock, ok := rp.keyAndClock(records, s.Segment)
		switch {
		case !ok:
			unknown = true
		case key == segClock:
			return key, false, false
		default:
			clock, stored = segClock, true
		}
	}
	return clock, stored, unknown
}

// keyAndClock returns the key and the clock of segment, which the state holds or a
// Create of records makes, and false when neither.
func (rp *repairer) keyAndClock(
	records []log.Record,
	segment uint64,
) (channel.Key, channel.Key, bool) {
	if key, seg, ok := rp.state.ReplaySegment(segment); ok {
		return key, seg.Clock, true
	}
	for _, rec := range records {
		if c, ok := rec.(*log.Create); ok && c.Segment == segment {
			return c.Key, c.Clock, true
		}
	}
	return 0, 0, false
}

// stampsOf returns the reader of the stamps of the samples of edge, which the pointers
// of the clock of edge in the state hold.
func (rp *repairer) stampsOf(edge state.Ref) *stampSource {
	from := edge.Pointer.Alignment.SampleIndex()
	r := &stampSource{
		rp:    rp,
		rd:    segment.NewReader(nil),
		clock: edge.Segment.Clock,
		from:  from,
		n:     int(edge.Pointer.Samples),
	}
	for _, seg := range rp.state.ReplaySegments(edge.Segment.Clock) {
		for _, q := range seg.Pointers.All() {
			start := q.Alignment.SampleIndex()
			if q.Alignment.DomainIndex() == edge.Pointer.Alignment.DomainIndex() &&
				start < from+edge.Pointer.Samples && start+q.Samples > from {
				r.refs = append(r.refs, state.Ref{Segment: seg, Pointer: q})
			}
		}
	}
	return r
}

// stampDensity is the number of bytes of each stamp of a clock.
const stampDensity = int64(telem.Bit64)

// stampSource reads the stamps of n samples of a clock from the sample of index from
// in a domain, which the pointers refs of the clock hold, in checked blocks.
type stampSource struct {
	rp    *repairer
	rd    *segment.Reader
	clock channel.Key
	refs  []state.Ref
	from  uint32
	n     int
}

// search returns the index of the first stamp at or after at, or n when none is.
func (r *stampSource) search(at telem.TimeStamp) (int, error) {
	var err error
	k := sort.Search(r.n, func(i int) bool {
		if err != nil {
			return true
		}
		var stamp telem.TimeStamp
		stamp, err = r.at(i)
		return err != nil || stamp >= at
	})
	return k, err
}

// at returns the stamp of sample i.
func (r *stampSource) at(i int) (telem.TimeStamp, error) {
	if i < 0 || i >= r.n {
		return 0, errors.Newf("stamp %d of %d samples of clock %d", i, r.n, r.clock)
	}
	index := r.from + uint32(i)
	for _, q := range r.refs {
		start := q.Pointer.Alignment.SampleIndex()
		if index < start || index >= start+q.Pointer.Samples {
			continue
		}
		src, err := r.rp.sourceOf(r.clock, q.Segment)
		if err != nil {
			return 0, err
		}
		a := telem.NewAlignment(q.Pointer.Alignment.DomainIndex(), index)
		off, ok := src.offset(q.Pointer, a, stampDensity)
		if !ok {
			break
		}
		com, err := r.rp.readCommitted(r.clock, src.seg)
		if err != nil {
			return 0, err
		}
		f, err := r.rp.openSegment(r.clock, src.seg.ID, src.seg.File)
		if err != nil {
			return 0, err
		}
		stamp, err := com.Stamp(r.rd, f, off, 0)
		return telem.TimeStamp(stamp), errors.Join(err, f.Close())
	}
	return 0, errors.Newf("clock %d holds no stamp of sample %d", r.clock, index)
}
