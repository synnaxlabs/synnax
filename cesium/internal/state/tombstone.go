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
	"context"
	"fmt"
	"iter"
	"maps"
	"slices"
	"sort"
	"sync"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// checkTombstones checks ts, Tombstones of one key in an entry, against the durable
// view: the key is live, the ranges fall, no live pointer of another key on the key's
// clock keeps a sample at an alignment that ts take out of the clock, and each cut
// names a live pointer that its range reaches, inside it. A pointer that holds an end
// of a range by time must be the one that the cut of that end names. A cut stamp lies
// between the first and the last stamp of its pointer, or above the last one where no
// piece that the entry raises so reaches another piece of the key. Each Tombstone meets
// the pointers that the ones before it leave. before maps each key to its Tombstones
// ahead of ts in the entry, which the clock check applies first.
func (c *core) checkTombstones(
	ts []*log.Tombstone,
	before map[uint32][]*log.Tombstone,
) error {
	key := ts[0].Key
	ch := c.channels[key]
	if ch == nil {
		return refuse("tombstone of key %d, which holds no segment", key)
	}
	if err := checkRanges(ts); err != nil {
		return err
	}
	if err := c.checkClock(ts, before); err != nil {
		return err
	}
	found := ch.cutPieces(ts)
	reaches := sync.OnceValue(func() bool { return ch.raiseReaches(ts) })
	for i, t := range ts {
		f := found[i]
		if err := checkCut(t, "left", t.Left, f.leftEnd, f.left, reaches); err != nil {
			return err
		}
		if err := checkCut(
			t,
			"right",
			t.Right,
			f.rightEnd,
			f.right,
			reaches,
		); err != nil {
			return err
		}
		if l, r := t.Left, t.Right; l != nil && r != nil && f.left == f.right &&
			(l.Offset > r.Offset || l.Alignment > r.Alignment) {
			return refuse("tombstone of key %d cuts its right end before its left end",
				key)
		}
	}
	return nil
}

// checkRanges checks that no range of ts, Tombstones of one key, is empty, and that the
// ranges fall: none starts after the one before it, or ends past the first stamp that
// the one before it keeps on its right side. Ranges that fall can overlap. Both rules
// hold for the cuts of a clock that fell back only when each range starts at or before
// the last stamp that the state stores for each pointer it cuts, not the one that the
// ranges before it leave.
func checkRanges(ts []*log.Tombstone) error {
	for i, t := range ts {
		start, end := telem.TimeStamp(t.Start), telem.TimeStamp(t.End)
		if t.Start >= t.End {
			return refuse(
				"tombstone of key %d from %d to %d is empty",
				t.Key,
				start,
				end,
			)
		}
		if i == 0 {
			continue
		}
		if after := ts[i-1]; !fallsAfter(t, after) {
			return refuse(
				"tombstone of key %d from %d to %d comes after one that starts at %d "+
					"and keeps the samples from %d on",
				t.Key,
				start,
				end,
				telem.TimeStamp(after.Start),
				keptFrom(after),
			)
		}
	}
	return nil
}

// Falling returns how many of ts, the Tombstones of one key in the order of an entry,
// have ranges that fall from the first one: each starts at or before the start of the
// one before it, and ends at or before the first stamp that the one before it keeps on
// its right side. The state refuses an entry whose Tombstones of a key do not all fall.
func Falling(ts []*log.Tombstone) int {
	for i := 1; i < len(ts); i++ {
		if !fallsAfter(ts[i], ts[i-1]) {
			return i
		}
	}
	return len(ts)
}

// fallsAfter reports whether the range of t falls after the one of after.
func fallsAfter(t, after *log.Tombstone) bool {
	return t.Start <= after.Start && telem.TimeStamp(t.End) <= keptFrom(after)
}

// keptFrom returns the first stamp that t keeps on its right side: that of its right
// cut, or else the end of its range.
func keptFrom(t *log.Tombstone) telem.TimeStamp {
	if t.Right != nil {
		return telem.TimeStamp(min(t.End, t.Right.Stamp))
	}
	return telem.TimeStamp(t.End)
}

// ClockError refuses a Tombstone of a clock range in which a segment of another key
// keeps a sample. It wraps ErrRefused.
type ClockError struct {
	// Clock is the key of the clock.
	Clock uint32
	// Key is the key that keeps a sample in the range of the clock.
	Key         uint32
	start, end  int64
	first, last telem.TimeStamp
}

// Error implements error.
func (e ClockError) Error() string {
	return fmt.Sprintf(
		"tombstone of clock %d from %d to %d, which key %d uses from %d to %d: %v",
		e.Clock, e.start, e.end, e.Key, e.first, e.last, ErrRefused,
	)
}

// Unwrap returns ErrRefused.
func (ClockError) Unwrap() error { return ErrRefused }

// checkClock returns a ClockError when a segment of another key that names the key of
// ts as its clock keeps a sample at an alignment that ts take out of the clock, once
// the Tombstones of its key in before apply.
func (c *core) checkClock(
	ts []*log.Tombstone,
	before map[uint32][]*log.Tombstone,
) error {
	clock := ts[0].Key
	gone := removed(c.channels[clock], ts)
	for s := range c.clocks[clock] {
		if s.key == clock || !s.dur.created {
			continue
		}
		ptrs := s.dur.pointers
		if b := before[s.key]; len(b) > 0 {
			ptrs = cut(s.vis.ID, ptrs, b)
		}
		for _, p := range ptrs.All() {
			if i, ok := hit(p, gone); ok {
				return ClockError{
					Clock: clock,
					Key:   s.key,
					start: gone[i].t.Start,
					end:   gone[i].t.End,
					first: p.First,
					last:  p.Last,
				}
			}
		}
	}
	return nil
}

// piece is what the Tombstones of an entry so far leave of a durable pointer of seg.
type piece struct {
	seg *segEntry
	p   Pointer
}

// cutPieces holds the pieces at the ends of a Tombstone.
type cutPieces struct {
	// leftEnd and rightEnd hold the start and the end of the range by time.
	leftEnd, rightEnd piece
	// left and right are the ones that the cuts name.
	left, right piece
}

// cutPieces returns the pieces of the durable pointers of c at the ends of each of ts.
func (c *keyEntry) cutPieces(ts []*log.Tombstone) []cutPieces {
	found := make([]cutPieces, len(ts))
	for _, s := range c.segs {
		for _, p := range s.dur.pointers.All() {
			takeOut(s.vis.ID, p, ts, func(i int, p Pointer, left, right bool) {
				f, at := &found[i], piece{seg: s, p: p}
				if p.First < telem.TimeStamp(ts[i].Start) {
					f.leftEnd = at
				}
				if p.Last >= telem.TimeStamp(ts[i].End) {
					f.rightEnd = at
				}
				if left {
					f.left = at
				}
				if right {
					f.right = at
				}
			})
		}
	}
	return found
}

// HoldsCut reports whether cut lies inside p: past its first sample by alignment, and
// inside its bytes by offset.
func (p Pointer) HoldsCut(cut *log.Cut) bool {
	a := telem.Alignment(cut.Alignment)
	return a.DomainIndex() == p.Alignment.DomainIndex() &&
		a.SampleIndex() > p.Alignment.SampleIndex() && a.SampleIndex() <= p.end() &&
		cut.Offset > p.Offset && cut.Offset < p.Offset+p.Length
}

// checkCut checks that cut, the cut of side of t, names at, a piece that the range
// reaches and that holds the alignment of cut, and lies inside it. end is the piece
// that holds that end of the range by time, which cut must name. reaches reports
// whether a piece that the entry raises reaches another piece of the key.
func checkCut(
	t *log.Tombstone,
	side string,
	cut *log.Cut,
	end, at piece,
	reaches func() bool,
) error {
	key := t.Key
	switch {
	case cut == nil && end.seg == nil:
		return nil
	case cut == nil:
		return refuse(
			"tombstone of key %d has no %s cut, but segment %d holds that end",
			key,
			side,
			end.seg.vis.ID,
		)
	case at.seg == nil || (end.seg != nil && end != at):
		return refuse("tombstone of key %d has a stale %s cut in segment %d", key, side,
			cut.Segment)
	}
	p := at.p
	stamp := telem.TimeStamp(cut.Stamp)
	err := FallError{
		Key:       key,
		side:      side,
		offset:    cut.Offset,
		alignment: telem.Alignment(cut.Alignment),
		first:     p.First,
		last:      p.Last,
	}
	if !p.HoldsCut(cut) || stamp < p.First {
		return refuse("%s", err.text())
	}
	if stamp > p.Last && reaches() {
		return err
	}
	return nil
}

// FallError refuses a cut whose stamp lies above the last stamp of its pointer, where
// the raise of that stamp makes the pointer reach another one. The stamps of a
// converted clock with no check can fall below an earlier one there. It wraps
// ErrRefused.
type FallError struct {
	// Key is the key of the Tombstone of the cut.
	Key         uint32
	side        string
	offset      uint32
	alignment   telem.Alignment
	first, last telem.TimeStamp
}

func (e FallError) text() string {
	return fmt.Sprintf(
		"tombstone of key %d has a %s cut at offset %d and alignment %d outside its "+
			"pointer from %d to %d",
		e.Key, e.side, e.offset, uint64(e.alignment), e.first, e.last,
	)
}

// Error implements error.
func (e FallError) Error() string { return fmt.Sprintf("%s: %v", e.text(), ErrRefused) }

// Unwrap returns ErrRefused.
func (FallError) Unwrap() error { return ErrRefused }

// raiseReaches reports whether a raised piece that ts leave of a durable pointer of c
// reaches another piece. A piece is raised when its last stamp lies above the one of
// its pointer, or when its last cut raised its last stamp above the one of the piece
// that it cut. The last stamp of a pointer is the one of its last sample, which lies
// below an earlier one where a converted clock fell back, so a cut can raise it.
func (c *keyEntry) raiseReaches(ts []*log.Tombstone) bool {
	type extent struct {
		first, last telem.TimeStamp
		raised      bool
	}
	var out []extent
	for _, s := range c.segs {
		for _, p := range s.dur.pointers.All() {
			// below is the last stamp of the piece that the last left cut names.
			below := p.Last
			visit := func(i int, q Pointer, left, right bool) {
				if left {
					below = q.Last
				}
				if right {
					r := rightOf(q, ts[i].Right)
					raised := r.Last > p.Last || r.First > q.Last
					out = append(out, extent{r.First, r.Last, raised})
				}
			}
			if rest, ok := takeOut(s.vis.ID, p, ts, visit); ok {
				raised := rest.Last > min(p.Last, below)
				out = append(out, extent{rest.First, rest.Last, raised})
			}
		}
	}
	slices.SortFunc(out, func(a, b extent) int { return cmp.Compare(a.first, b.first) })
	// end is the extent that reaches furthest of the ones before e.
	var end extent
	for i, e := range out {
		if i > 0 && e.first <= end.last && (e.raised || end.raised) {
			return true
		}
		if i == 0 || e.last > end.last {
			end = e
		}
	}
	return false
}

// names reports whether cut names p, a pointer of segment seg: whether the sample at
// its alignment lies in p.
func names(cut *log.Cut, seg uint64, p Pointer) bool {
	if cut == nil || cut.Segment != seg {
		return false
	}
	a, first := telem.Alignment(cut.Alignment), p.Alignment.SampleIndex()
	return a.DomainIndex() == p.Alignment.DomainIndex() && a.SampleIndex() >= first &&
		a.SampleIndex() < first+p.Samples
}

// takeOut takes the ranges of ts, Tombstones of one key whose ranges fall, out of p, a
// pointer of segment seg. It calls visit with the index of each one that reaches p, the
// piece of p that the ones before it leave, and whether its cuts name that piece. It
// returns the piece before the last of them, or false when none is left.
func takeOut(
	seg uint64,
	p Pointer,
	ts []*log.Tombstone,
	visit func(i int, p Pointer, left, right bool),
) (Pointer, bool) {
	i := sort.Search(len(ts), func(i int) bool {
		return telem.TimeStamp(ts[i].Start) <= p.Last
	})
	for ; i < len(ts) && telem.TimeStamp(ts[i].End) > p.First; i++ {
		t := ts[i]
		if telem.TimeStamp(t.Start) > p.Last {
			continue
		}
		left := names(t.Left, seg, p)
		visit(i, p, left, names(t.Right, seg, p))
		if !left {
			return Pointer{}, false
		}
		p = leftOf(p, t.Left)
	}
	return p, true
}

// goneSpan is the samples from alignment lo up to hi, which t takes out.
type goneSpan struct {
	lo, hi telem.Alignment
	t      *log.Tombstone
}

// removed returns the samples of ch, the channel of the key of ts, that ts take out, in
// rising order.
func removed(ch *keyEntry, ts []*log.Tombstone) []goneSpan {
	var out []goneSpan
	for _, s := range ch.segs {
		for _, p := range s.dur.pointers.All() {
			takeOut(s.vis.ID, p, ts, func(i int, p Pointer, left, right bool) {
				sp := goneSpan{
					lo: p.Alignment,
					hi: p.next(),
					t:  ts[i],
				}
				if left {
					sp.lo = telem.Alignment(sp.t.Left.Alignment)
				}
				if right {
					sp.hi = telem.Alignment(sp.t.Right.Alignment)
				}
				out = append(out, sp)
			})
		}
	}
	slices.SortFunc(out, func(a, b goneSpan) int { return cmp.Compare(a.lo, b.lo) })
	return out
}

// hit returns the first of gone, in rising order, that takes out a sample of p, and
// false when none does.
func hit(p Pointer, gone []goneSpan) (int, bool) {
	i := sort.Search(len(gone), func(i int) bool { return gone[i].hi > p.Alignment })
	return i, i < len(gone) && gone[i].lo < p.next()
}

// tombstones applies ts, Tombstones of one key in an entry, to both views, which a
// durable Tombstone changes at once, and buries each sealed segment that no live
// pointer is left in. The visible samples that no durable record covers stay, grown on
// the cut durable view as their records will grow it.
func (c *core) tombstones(ts []*log.Tombstone) error {
	if err := c.checkTombstones(ts, nil); err != nil {
		return err
	}
	ch := c.channels[ts[0].Key]
	gone := false
	for _, s := range ch.segs {
		dur := cut(s.vis.ID, s.dur.pointers, ts)
		vis := cut(s.vis.ID, s.vis.Pointers, ts)
		if s.vis.Length > s.dur.length {
			var err error
			if vis, err = s.growPending(dur); err != nil {
				return err
			}
		}
		if samples(vis) < samples(s.vis.Pointers) {
			gone = true
			ch.tag(s, 0)
		}
		if s.dur.sealed && samples(dur) < samples(s.dur.pointers) {
			// A part may hold the record before the cut.
			ch.kill(Kill{Key: ch.next.Key, Segment: s.vis.ID, Generation: c.generation})
		}
		s.vis.Pointers, s.visSpan = vis, spanOf(vis)
		s.dur.pointers, s.dur.span = dur, spanOf(dur)
	}
	for _, t := range ts {
		if telem.TimeStamp(t.End) > ch.next.PartedLast {
			// The range holds every sample of a part at or after its start.
			before := max(telem.TimeStamp(t.Start), telem.TimeStampMin+1) - 1
			ch.next.PartedLast = min(ch.next.PartedLast, before)
		}
	}
	// Published Channels share the sealed views, so the cut views go in new arrays.
	ch.split()
	ch.respan()
	for _, s := range slices.Clone(ch.segs) {
		c.testCandidate(s)
		c.bury(s)
	}
	if gone {
		ch.publishCut()
	} else {
		ch.publish()
	}
	return nil
}

// growPending returns dur, the durable pointers of s with Tombstones applied, with the
// visible samples of s that no durable record covers grown on. A sample that extended a
// durable pointer extends the cut pointer only when it follows it, as a replay of its
// record does. BeginDelete refuses a range that reaches these samples. It returns an
// error when s lacks the first stamp of the commit after its durable view.
func (s *segEntry) growPending(dur Pointers) (Pointers, error) {
	vis := dur.clip()
	n := s.dur.pointers.Len()
	if n > 0 && s.vis.Pointers.At(n-1).Samples > s.dur.pointers.At(n-1).Samples {
		d, v := s.dur.pointers.At(n-1), s.vis.Pointers.At(n-1)
		a := d.next()
		i := slices.IndexFunc(s.commits, func(c commitStart) bool {
			return c.alignment == a
		})
		if i < 0 {
			return Pointers{}, errors.Newf("state: segment %d holds no first stamp of "+
				"its commit at alignment %v", s.vis.ID, a)
		}
		p, extended := grow(vis, a, s.commits[i].first, v.Last, d.Offset+d.Length,
			v.Offset+v.Length, v.Samples-d.Samples)
		vis = extend(vis, p, extended)
	}
	for i := n; i < s.vis.Pointers.Len(); i++ {
		vis = vis.add(s.vis.Pointers.At(i))
	}
	return vis, nil
}

// cut returns ptrs, the pointers of segment seg, with the samples of the ranges of ts
// taken out, in a new array. ts are Tombstones of one key whose ranges fall. A pointer
// that a cut names keeps its samples on the far side of the cut. Where the clock of the
// pointer fell back, its last stamp can lie below the stamp of a cut, and the piece
// then ends at the stamp of the cut.
func cut(seg uint64, ptrs Pointers, ts []*log.Tombstone) Pointers {
	out := make([]Pointer, 0, ptrs.Len()+1)
	keepRight := func(i int, p Pointer, _, right bool) {
		if right {
			out = append(out, rightOf(p, ts[i].Right))
		}
	}
	for _, p := range ptrs.All() {
		n := len(out)
		if rest, ok := takeOut(seg, p, ts, keepRight); ok {
			out = append(out, rest)
		}
		// The pieces of p come last first.
		slices.Reverse(out[n:])
	}
	return ownedPointers(out)
}

// leftOf returns what a left cut l inside p keeps of p.
func leftOf(p Pointer, l *log.Cut) Pointer {
	return Pointer{
		First:     p.First,
		Last:      telem.TimeStamp(l.Stamp),
		Alignment: p.Alignment,
		Offset:    p.Offset,
		Length:    l.Offset - p.Offset,
		Samples: telem.Alignment(l.Alignment).
			SampleIndex() -
			p.Alignment.SampleIndex(),
	}
}

// rightOf returns what a right cut r inside p keeps of p.
func rightOf(p Pointer, r *log.Cut) Pointer {
	a := telem.Alignment(r.Alignment)
	return Pointer{
		First:     telem.TimeStamp(r.Stamp),
		Last:      max(p.Last, telem.TimeStamp(r.Stamp)),
		Alignment: a,
		Offset:    r.Offset,
		Length:    p.Offset + p.Length - r.Offset,
		Samples:   p.Samples - (a.SampleIndex() - p.Alignment.SampleIndex()),
	}
}

// tombstonesOf returns the Tombstones of one key that records starts with.
func tombstonesOf(records []log.Record) []*log.Tombstone {
	var ts []*log.Tombstone
	for _, r := range records {
		t, ok := r.(*log.Tombstone)
		if !ok || (len(ts) > 0 && t.Key != ts[0].Key) {
			break
		}
		ts = append(ts, t)
	}
	return ts
}

// Ref is a durable pointer and its segment.
type Ref struct {
	// Segment is the segment of the pointer, as readers see it.
	Segment Segment
	// Pointer is the durable pointer.
	Pointer Pointer
}

// Edge is the durable pointer that holds an end of a deleted range, with the durable
// pointers of its clock that hold the stamps of its samples.
type Edge struct {
	Ref
	// Stamps holds the pointers of the clock of Segment whose samples overlap those of
	// Pointer, in rising order of their first sample.
	Stamps []Ref
}

// Ends holds the durable pointers at the ends of the deleted range of one key.
type Ends struct {
	// Key is the channel key whose deleted range the ends bound.
	Key uint32
	// Left and Right are the durable pointers that hold the start and the end of the
	// range, or nil when no pointer holds that end.
	Left, Right *Edge
	// Next is the pointer that holds the first sample after the range that readers see:
	// Right, the durable part of a pointer that goes on past the range, or the pointer
	// that starts there with no sample gone before it. That sample need not be durable.
	// Next is nil when no pointer holds one. It has Stamps when it starts in the range.
	Next *Edge
}

// ends returns the ends of the range from start to end in c, and false when no durable
// pointer of c lies in the range. With pre, the records of pre stand for the segments
// that a part holds.
func (c *keyEntry) ends(start, end telem.TimeStamp, pre *Preload) (Ends, bool) {
	e, found := Ends{Key: c.next.Key}, false
	for seg, ptrs := range c.stored(pre) {
		found = e.add(seg, ptrs, start, end) || found
	}
	if e.Right != nil {
		e.Next = e.Right
	}
	return e, found
}

// add sets the ends of e to the pointers of seg, whose durable pointers are ptrs, for
// the range from start to end, and reports whether one of ptrs lies in the range.
func (e *Ends) add(seg Segment, ptrs Pointers, start, end telem.TimeStamp) bool {
	found := false
	var last Pointer
	for _, p := range ptrs.All() {
		if p.First >= end || p.Last < start {
			continue
		}
		found, last = true, p
		if p.First < start {
			e.Left = &Edge{Segment: seg, Pointer: p}
		}
		if p.Last >= end {
			e.Right = &Edge{Segment: seg, Pointer: p}
		}
	}
	next, ok := seg.Pointers.Next(end)
	if !found || !ok {
		return found
	}
	if next.Offset == last.Offset {
		next = last
	} else if !next.joins(last) {
		return true
	}
	if e.Next == nil || next.First < e.Next.Pointer.First {
		e.Next = &Edge{Segment: seg, Pointer: next}
	}
	return true
}

// unsaved yields the span of the samples that the durable view of c does not hold, and
// the writer that holds their segment or nil, by visible pointer, for each pointer that
// ends at or after start. A writer moves its claim to its new stretch before the old
// one is durable, so its claim does not cover them.
func (c *keyEntry) unsaved(start telem.TimeStamp) iter.Seq2[*Writer, span] {
	return func(yield func(*Writer, span) bool) {
		for _, seg := range c.segs {
			dur := seg.dur.pointers
			for i, p := range seg.vis.Pointers.All() {
				sp := span{first: p.First, last: p.Last}
				if i < dur.Len() {
					sp.first = dur.At(i).Last + 1
				}
				if sp.first <= sp.last && sp.last >= start && !yield(seg.holder, sp) {
					return
				}
			}
		}
	}
}

// tip returns the last stamp of the pointer of c that the writer of cl can go on with:
// the one that it stored last since it got cl, or else the last one that was there
// before. It returns telem.TimeStampMin when it finds none. The records of pre stand
// for the segments that a part holds.
func (c *keyEntry) tip(cl *claim, pre *Preload) telem.TimeStamp {
	start := max(cl.start, cl.since)
	if p, ok := cl.w.lastOf(c.next.Key); ok && p.Last >= start {
		return p.Last
	}
	tip := telem.TimeStampMin
	for seg := range c.stored(pre) {
		for _, p := range seg.Pointers.All() {
			if p.First < start {
				tip = max(tip, p.Last)
			}
		}
	}
	return tip
}

// keepLive returns the end of the range that a delete of c from start to end can take
// while live writers record c: at most the newest durable sample that one of them can
// go on with, and before every sample that is not durable. It returns start when the
// delete can take nothing. newer is the first stamp in the range after the samples of a
// live writer that lie in it, or telem.TimeStampMax when there is none.
func (c *keyEntry) keepLive(
	pre *Preload,
	start, end telem.TimeStamp,
) (kept, newer telem.TimeStamp) {
	kept, newer = end, telem.TimeStampMax
	records := false
	for _, cl := range c.claims {
		if !cl.live() || cl.pinned || !cl.reaches(start, end-1) {
			continue
		}
		tip := c.tip(cl, pre)
		if tip < start {
			continue
		}
		records, kept = true, min(kept, tip)
		for seg := range c.stored(pre) {
			for _, p := range seg.Pointers.All() {
				if p.First > tip && p.First < end {
					newer = min(newer, p.First)
				}
			}
		}
	}
	first := telem.TimeStampMax
	for _, sp := range c.unsaved(start) {
		if records || sp.first < end {
			first = min(first, sp.first)
		}
	}
	if first == telem.TimeStampMax {
		return kept, newer
	}
	saved := start
	for _, ptrs := range c.stored(pre) {
		for _, p := range ptrs.All() {
			if p.Last < first {
				saved = max(saved, p.Last)
			}
		}
	}
	return min(kept, saved), newer
}

// addStamps sets the Stamps of e, when e is not nil. It takes the records of the clock
// in parts over the whole pointer of e, which can pass the deleted range, from pre. It
// sets pre.missing when pre lacks them.
func (s *State) addStamps(pre *preloads, e *Edge) {
	if e == nil {
		return
	}
	p := e.Pointer
	clock := s.core.channels[e.Segment.Clock]
	records, ok := pre.of(clock, p.First, p.Last)
	if !ok {
		return
	}
	from := p.Alignment.SampleIndex()
	to := from + p.Samples
	for seg, ptrs := range clock.stored(records) {
		for _, q := range ptrs.All() {
			first := q.Alignment.SampleIndex()
			if q.Alignment.DomainIndex() == p.Alignment.DomainIndex() &&
				first < to && first+q.Samples > from {
				e.Stamps = append(e.Stamps, Ref{Segment: seg, Pointer: q})
			}
		}
	}
	slices.SortFunc(e.Stamps, func(a, b Ref) int {
		return cmp.Compare(a.Pointer.Alignment, b.Pointer.Alignment)
	})
}

// Delete is a delete of a time range of keys that the state holds a claim for. Its
// calls block until the owner runs them. A Delete is not safe for concurrent use.
type Delete struct {
	s    *State
	done chan error
	c    *claim
	// pre holds the preloads of the begin in progress.
	pre preloads
	// claimed holds the entry of each key that a claim of the delete holds. Each claim
	// of the delete shares the released channel of c.
	claimed []*keyEntry
	// logged is the first record of the entry of the delete, which the owner matches to
	// the entry once the log takes or refuses it.
	logged log.Record
	// keys and clocks are those of the begin, and start and end bound its range. ends
	// holds the end of each key whose range ends before end.
	keys       set.Set[uint32]
	clocks     []uint32
	start, end telem.TimeStamp
	ends       map[uint32]telem.TimeStamp
	// whole is set for a delete of BeginIntents, whose entry gives a delete intent to
	// each of intents, the keys in the order of the begin.
	whole   bool
	intents []uint32
	// Ends holds the ends of the range of each key with a durable pointer whose span
	// overlaps the range, in the order of the keys of BeginDelete.
	Ends []Ends
	// Free holds the free parts of the clocks of BeginDelete, with those of one
	// clock together and in falling order of time.
	Free []Free
	// EndedClocks holds the clocks whose delete intent the entry of the delete holds.
	EndedClocks []uint32
}

// Free is a part of the range of a delete in the stamps of one of its clocks that no
// key outside the delete uses, with the durable pointers of the clock at its ends.
type Free struct {
	Ends
	// Start and End bound the part.
	Start, End telem.TimeStamp
}

type beginDeleteRequest struct {
	d *Delete
	// own is the writer that runs the delete, whose claims do not refuse it, or nil.
	own        *Writer
	keys       []uint32
	clocks     []uint32
	drops      uint64
	start, end telem.TimeStamp
	// ends holds the end of the range of each key that ends before end.
	ends map[uint32]telem.TimeStamp
	// released is that of the delete claim that the begin waits for, or nil when the
	// begin claimed its keys.
	released <-chan struct{}
}

func (r *beginDeleteRequest) fail(err error) { r.d.done <- err }

func (r *beginDeleteRequest) run(s *State) {
	keys := r.keys
	if r.d.whole {
		keys = nil
	} else if err := s.core.checkDropped(keys, r.drops); err != nil {
		r.d.done <- err
		return
	}
	last := r.end - 1
	r.d.ends = maps.Clone(r.ends)
	entries := make([]*keyEntry, 0, len(keys))
	pres := make([]*Preload, 0, len(keys))
	users := partUsers{}
	for _, key := range keys {
		ch := s.core.channels[key]
		if ch == nil {
			continue
		}
		if r.refuse(key, ch) {
			return
		}
		pl, loaded := r.d.pre.of(ch, r.start, last)
		if loaded && r.keepsLive() {
			if err := r.d.keepLive(ch, pl, r.start); err != nil {
				r.d.done <- err
				return
			}
		}
		entries, pres = append(entries, ch), append(pres, pl)
		s.core.addUsers(users, &r.d.pre, ch, r.start, last)
	}
	if r.keepsLive() {
		entries, pres = r.leave(s, entries, pres, users)
	}
	clocks, pres := r.clockEntries(s, pres, users, last)
	if r.released = r.waitFor(s, entries, clocks, users); r.released != nil {
		r.d.done <- nil
		return
	}
	var (
		ends []Ends
		free []Free
	)
	if !r.d.pre.missing && !r.d.whole {
		ends, free = r.bounds(s, entries, clocks, pres, users, last)
	}
	if r.d.pre.missing {
		r.d.done <- errMissing
		return
	}
	r.claim(s, entries, clocks, pres, users, ends, free)
	r.d.done <- nil
}

// claim claims the keys of the delete in entries and the stamps of clocks that it
// frees, puts back the preloads pres and the records of users, and sets the ends and
// claims of the delete.
func (r *beginDeleteRequest) claim(
	s *State,
	entries, clocks []*keyEntry,
	pres []*Preload,
	users partUsers,
	ends []Ends,
	free []Free,
) {
	for i, ch := range entries {
		ch.claims = append(ch.claims, r.d.claimOf(ch.next.Key))
		if pres[i] != nil {
			s.core.putBack(ch, pres[i].Segments)
		}
	}
	for i, ch := range clocks {
		if pl := pres[len(entries)+i]; pl != nil {
			s.core.putBack(ch, pl.Segments)
		}
	}
	for _, byKey := range users {
		for key, records := range byKey {
			s.core.putBack(s.core.channels[key], records)
		}
	}
	for _, f := range free {
		ch := s.core.channels[f.Key]
		if !r.d.holds(ch) {
			entries = append(entries, ch)
		}
		ch.claims = append(ch.claims, &claim{
			start:    f.Start,
			end:      f.End - 1,
			bounded:  true,
			released: r.d.c.released,
		})
	}
	r.d.Ends, r.d.Free, r.d.claimed = ends, free, entries
}

// keepsLive reports whether the delete goes around the live writers of its keys. A
// repair of a writer and the cuts of a check take their exact range, since a shorter
// one leaves damaged samples.
func (r *beginDeleteRequest) keepsLive() bool {
	return r.own == nil && !r.d.c.cuts && !r.d.whole
}

// refuse answers the begin and returns true when the claim of another writer or delete,
// or samples of another writer that are not durable, block the delete of key, whose
// entry is ch. A claim that cuts makes the begin wait for its release. A delete that
// keepsLive skips the claims and the samples of live writers.
func (r *beginDeleteRequest) refuse(key uint32, ch *keyEntry) bool {
	own := r.d.claimOf(key)
	tr := telem.TimeRange{Start: r.start, End: r.d.EndOf(key)}
	for _, cl := range ch.claims {
		if cl.w != nil && cl.w == r.own {
			continue
		}
		if !cl.blocks(own) || r.keepsLive() && cl.live() {
			continue
		}
		if cl.cuts {
			r.released = cl.released
			r.d.done <- nil
			return true
		}
		r.d.done <- errors.Wrapf(
			cl.held(key, tr, false),
			"delete of key %d from %d to %d reaches the claim of %s from %d",
			key,
			tr.Start,
			tr.End,
			cl.owner(),
			cl.start,
		)
		return true
	}
	for w, sp := range ch.unsaved(tr.Start) {
		if sp.first >= tr.End || r.keepsLive() && (w == nil || !w.cfg.Bounded) {
			continue
		}
		r.d.done <- errors.Wrapf(
			heldBy(w, key, claimed(sp.first, sp.last), tr, false),
			"delete of key %d from %d to %d reaches samples of another writer that "+
				"are not durable, from %d",
			key,
			tr.Start,
			tr.End,
			sp.first,
		)
		return true
	}
	return false
}

// leave ends the range of each key of entries that is a clock where the stamps start
// that the delete leaves in use, and drops each key with nothing left to delete from
// entries and from pres, its preload.
func (r *beginDeleteRequest) leave(
	s *State,
	entries []*keyEntry,
	pres []*Preload,
	users partUsers,
) ([]*keyEntry, []*Preload) {
	// A key can time the old samples of another and have a clock of its own, so an
	// earlier end of one can move that of the next.
	for moved := true; moved; {
		moved = false
		for _, ch := range entries {
			if end := r.stampsFrom(s, ch, users); end < r.d.EndOf(ch.next.Key) {
				r.d.endAt(ch.next.Key, end)
				moved = true
			}
		}
	}
	var (
		left  = make([]*keyEntry, 0, len(entries))
		loads = make([]*Preload, 0, len(pres))
	)
	for i, ch := range entries {
		if r.d.EndOf(ch.next.Key) > r.start {
			left, loads = append(left, ch), append(loads, pres[i])
		}
	}
	return left, loads
}

// stampsFrom returns the first stamp of the clock ch, from the start of the delete on,
// that a live writer needs: one that writesFrom names, or that of a sample which the
// delete leaves in a key whose range ends early.
func (r *beginDeleteRequest) stampsFrom(
	s *State,
	ch *keyEntry,
	users partUsers,
) telem.TimeStamp {
	from := ch.writesFrom()
	for key, ptrs := range s.usersOf(ch, users) {
		end, early := r.d.ends[key]
		if !early {
			continue
		}
		if p, ok := ptrs.Next(end); ok {
			from = min(from, max(p.First, end))
		}
	}
	return max(from, r.start)
}

// clockEntries returns the entries of the clocks of the delete that it must check up
// to last, with their preloads appended to pres and their users added to users.
func (r *beginDeleteRequest) clockEntries(
	s *State,
	pres []*Preload,
	users partUsers,
	last telem.TimeStamp,
) ([]*keyEntry, []*Preload) {
	var clocks []*keyEntry
	for _, clock := range r.clocks {
		ch := s.core.channels[clock]
		if ch == nil || s.core.intents.Contains(clock) || r.d.keys.Contains(clock) ||
			!r.d.whole && len(r.keys) > 0 &&
				!s.usesClock(r.d.keys, pres, clock, r.start, last) {
			continue
		}
		pl, _ := r.d.pre.of(ch, r.start, last)
		clocks, pres = append(clocks, ch), append(pres, pl)
		s.core.addUsers(users, &r.d.pre, ch, r.start, last)
		if r.d.whole {
			// The check of the log step then finds the records that it needs.
			s.clockUsed(ch, &r.d.pre, r.d.c.released, r.d.keeps)
		}
	}
	return clocks, pres
}

// waitFor returns the release that the begin must wait for before it claims entries
// and clocks: that of a commit in flight, of a user of a clock, or of a check or
// replay that touches a key of the delete. It returns nil when nothing blocks it.
func (r *beginDeleteRequest) waitFor(
	s *State,
	entries, clocks []*keyEntry,
	users partUsers,
) <-chan struct{} {
	if released := inFlight(slices.Concat(entries, clocks)); released != nil {
		return released
	}
	for _, ch := range clocks {
		if released := s.usersInFlight(ch, users); released != nil {
			return released
		}
	}
	all := slices.Concat(r.keys, r.clocks)
	if s.chk != nil && slices.ContainsFunc(all, s.chk.touches) {
		return s.chk.released
	}
	if s.rep != nil && slices.ContainsFunc(all, s.rep.touches) {
		return s.rep.released
	}
	return nil
}

// bounds returns the ends of the delete in entries and the stamps of clocks that it
// frees up to last, and adds the stamps at their edges to the preload of the delete.
func (r *beginDeleteRequest) bounds(
	s *State,
	entries, clocks []*keyEntry,
	pres []*Preload,
	users partUsers,
	last telem.TimeStamp,
) ([]Ends, []Free) {
	var (
		ends []Ends
		free []Free
	)
	for i, ch := range entries {
		end := r.d.EndOf(ch.next.Key)
		if e, ok := ch.ends(r.start, end, pres[i]); ok {
			s.addStamps(&r.d.pre, e.Left)
			s.addStamps(&r.d.pre, e.Right)
			if e.Next != e.Right && e.Next.Pointer.First < end {
				s.addStamps(&r.d.pre, e.Next)
			}
			ends = append(ends, e)
		}
	}
	for i, ch := range clocks {
		parts := s.freeParts(ch, r.d, users, pres[len(entries)+i], r.start, last)
		for _, sp := range slices.Backward(parts) {
			e, ok := ch.ends(sp.first, sp.last+1, pres[len(entries)+i])
			if !ok {
				continue
			}
			s.addStamps(&r.d.pre, e.Left)
			s.addStamps(&r.d.pre, e.Right)
			free = append(free, Free{Ends: e, Start: sp.first, End: sp.last + 1})
		}
	}
	return ends, free
}

// usesClock reports whether a segment of one of keys on clock, in memory or in the
// preloads pres, holds a pointer that reaches the stamps from start to last. pres can
// also hold the preloads of clocks, whose records name clock only as their own.
func (s *State) usesClock(
	keys set.Set[uint32],
	pres []*Preload,
	clock uint32,
	start, last telem.TimeStamp,
) bool {
	reaches := func(ptrs Pointers) bool {
		for _, p := range ptrs.All() {
			if p.First <= last && p.Last >= start {
				return true
			}
		}
		return false
	}
	for seg := range s.core.clocks[clock] {
		if keys.Contains(seg.key) &&
			(reaches(seg.vis.Pointers) || reaches(seg.dur.pointers)) {
			return true
		}
	}
	for _, pl := range pres {
		if pl == nil {
			continue
		}
		for _, seg := range pl.Segments {
			if seg.Clock == clock && reaches(seg.Pointers) {
				return true
			}
		}
	}
	return false
}

// writesFrom returns the first stamp of the clock c that a live writer can still store
// samples against without storing the stamp too, or telem.TimeStampMax when there is
// none. A writer that pins the clock can commit against each stamp from its pin on. A
// writer of the clock can commit the samples that it withheld from its last commit.
func (c *keyEntry) writesFrom() telem.TimeStamp {
	from := telem.TimeStampMax
	for _, cl := range c.claims {
		switch {
		case !cl.live() || cl.idle:
		case cl.pinned:
			from = min(from, cl.start)
		case cl.w.cfg.Clock == c.next.Key:
			from = min(from, cl.w.withheldFrom())
		}
	}
	return from
}

// usersOf yields each key other than ch with a segment on clock ch, once with each view
// of each such segment in memory, and with each such record of users.
func (s *State) usersOf(
	ch *keyEntry,
	users partUsers,
) iter.Seq2[uint32, Pointers] {
	return func(yield func(uint32, Pointers) bool) {
		for seg := range s.core.clocks[ch.next.Key] {
			if seg.key != ch.next.Key && (!yield(seg.key, seg.vis.Pointers) ||
				!yield(seg.key, seg.dur.pointers)) {
				return
			}
		}
		for key, records := range users[ch.next.Key] {
			for _, seg := range records {
				if !yield(key, seg.Pointers) {
					return
				}
			}
		}
	}
}

// freeParts returns, in rising order, the spans from start to last of the stamps of
// clock ch that nothing uses once d applies. A pointer of a key outside d in memory or
// in users, the records in parts of the begin, uses its stamps, and one of a key of d
// uses those from the end of its range on. A bounded claim of ch uses the stamps that
// it reaches, and a pin every one from its start on. A live writer of ch uses the
// stamps that keepLive leaves, and every one from writesFrom on. The records of pre
// stand for the segments of ch that a part holds.
func (s *State) freeParts(
	ch *keyEntry,
	d *Delete,
	users partUsers,
	pre *Preload,
	start, last telem.TimeStamp,
) []span {
	kept, _ := ch.keepLive(pre, start, last+1)
	used := []span{{first: min(kept, ch.writesFrom()), last: telem.TimeStampMax}}
	for _, cl := range ch.claims {
		if cl.w == nil || cl.idle ||
			cl.live() && (cl.pinned || ch.tip(cl, pre) >= start) {
			continue
		}
		sp := span{first: cl.start, last: cl.end}
		if cl.pinned {
			sp.last = telem.TimeStampMax
		}
		used = append(used, sp)
	}
	for key, ptrs := range s.usersOf(ch, users) {
		from := telem.TimeStampMin
		if d.keys.Contains(key) {
			from = d.EndOf(key)
		}
		for _, p := range ptrs.All() {
			if p.Last >= from {
				used = append(used, span{first: max(p.First, from), last: p.Last})
			}
		}
	}
	return outside(span{first: start, last: last}, used)
}

// outside returns, in rising order, the spans of in that no span of used holds.
func outside(in span, used []span) []span {
	slices.SortFunc(used, func(a, b span) int { return cmp.Compare(a.first, b.first) })
	var out []span
	at := in.first
	for _, u := range used {
		if u.last < at {
			continue
		}
		if u.first > in.last {
			break
		}
		if u.first > at {
			out = append(out, span{first: at, last: u.first - 1})
		}
		if u.last >= in.last {
			return out
		}
		at = u.last + 1
	}
	return append(out, span{first: at, last: in.last})
}

// BeginDelete claims the time range from start to end of each of keys for a delete, in
// one step, and returns the durable pointers at the ends of the range of each key, from
// which the caller builds the cuts of the Tombstones. keys holds no key twice. Until
// the delete ends, a commit and a writer open that reach the range of a claimed key
// wait, so the durable view of the range does not change. It returns a claim.HeldError
// of the key, and claims nothing, when the claim of a bounded writer or another delete
// reaches the range of one of keys, or when the range of one of keys holds visible
// samples of a bounded writer that are not durable. Otherwise, while another delete of
// one of keys is in flight, it claims nothing and waits for that delete to end, then
// checks again on the durable view that the delete leaves. It waits the same way for
// the claim of a BeginCuts that reaches the range, and for a Check or a Replace in
// flight of a segment whose key or clock is one of keys. A key that the state does not
// hold gets no claim. drops is the value of Drops when the caller read the channels of
// keys: BeginDelete returns an error that wraps channel.ErrNotFound, and claims
// nothing, when a later Drop took one of keys before the claim, on the first check or
// on a check after a wait.
//
// The claim of a writer that is not bounded never refuses the delete. The range of a
// key that such a writer records ends at the newest durable sample of the recording, or
// at the newest durable one before the first visible sample that is not durable. The
// range of a clock ends at the first stamp that a live writer can use or that a sample
// left on it uses. EndOf returns the end of each key, and a key with nothing left to
// delete gets no claim and no pointers. When the range also holds stored samples of a
// recorded key that are newer than its recording, BeginDelete claims nothing and
// returns a channel.Error that wraps validate.ErrValidation.
//
// BeginDelete also takes the free parts of clocks in the range: the stamps of each
// clock that a key of keys uses there and that no key outside keys uses. It returns
// them in Free. A delete that names no key takes the stamps of each clock in the range
// that no key uses. A writer claim of a clock never refuses the delete. The stamps that
// the claim of a bounded writer or of a writer against stored stamps reaches are not
// free, and those of a clock that a live writer records are free only up to where the
// range of the clock would end as one of keys. Each free part takes a claim of the
// delete, which writers wait for as they wait for the claim of a key. A clock that keys
// holds or that the state does not hold gets no part.
func (s *State) BeginDelete(
	keys []uint32,
	drops uint64,
	start, end telem.TimeStamp,
	clocks ...uint32,
) (*Delete, error) {
	return s.BeginDeleteTo(keys, nil, drops, start, end, clocks...)
}

// BeginDeleteTo is BeginDelete with an end of its own, after start and before end, for
// the range of each of keys that ends holds. The claim and the Tombstone of such a key
// end there, and the stamps of its samples from there on are not free.
func (s *State) BeginDeleteTo(
	keys []uint32,
	ends map[uint32]telem.TimeStamp,
	drops uint64,
	start, end telem.TimeStamp,
	clocks ...uint32,
) (*Delete, error) {
	return s.beginDelete(beginDeleteRequest{
		keys:   keys,
		ends:   ends,
		clocks: clocks,
		drops:  drops,
		start:  start,
		end:    end,
	}, false, false)
}

// BeginIntents begins a delete of all of the data of keys through their delete
// intents, with each of clocks that no key outside keys uses once those intents apply.
// It waits for a delete in flight on one of clocks, or on a key with a segment on one,
// and loads the users of each of clocks in parts. It claims nothing, so it refuses no
// writer and keeps no writer waiting. LogIntents then logs the entry. keys holds no key
// twice.
func (s *State) BeginIntents(keys, clocks []uint32) (*Delete, error) {
	return s.beginDelete(beginDeleteRequest{
		keys:   keys,
		clocks: clocks,
		start:  telem.TimeStampMin,
		end:    telem.TimeStampMax,
	}, false, true)
}

// BeginDelete is State.BeginDelete for a delete that w runs, such as the repair of a
// torn tail at a takeover: a claim of w does not refuse it. It takes its exact range,
// so the claim of any other writer in it refuses it.
func (w *Writer) BeginDelete(
	keys []uint32,
	drops uint64,
	start, end telem.TimeStamp,
) (*Delete, error) {
	return w.s.beginDelete(beginDeleteRequest{
		own:   w,
		keys:  keys,
		drops: drops,
		start: start,
		end:   end,
	}, false, false)
}

// BeginCuts claims the time range from start to end of each of keys as BeginDelete
// does, for the cuts of samples that no read can place. The cuts take their exact
// range, so the claim of any writer in it refuses them. No caller asked for them, so
// they refuse nobody: a BeginDelete, a writer open, and a commit that reach the claim
// wait until the delete ends. A writer that writes against the stored stamps of one of
// keys can commit against each stamp after its start. So BeginCuts returns a
// claim.HeldError while such a writer is open from before end, and the open of one
// waits for the delete.
func (s *State) BeginCuts(
	keys []uint32,
	drops uint64,
	start, end telem.TimeStamp,
) (*Delete, error) {
	return s.beginDelete(beginDeleteRequest{
		keys:  keys,
		drops: drops,
		start: start,
		end:   end,
	}, true, false)
}

// beginDelete begins the delete that r describes, whose d and released it sets.
func (s *State) beginDelete(
	r beginDeleteRequest,
	cuts, whole bool,
) (*Delete, error) {
	d := &Delete{
		s:    s,
		done: make(chan error, 1),
		c: &claim{
			start:    r.start,
			end:      r.end - 1,
			bounded:  true,
			cuts:     cuts,
			released: make(chan struct{}),
		},
		keys:   set.New(r.keys...),
		clocks: r.clocks,
		start:  r.start,
		end:    r.end,
		whole:  whole,
	}
	if whole {
		d.intents = r.keys
	}
	r.d = d
	if err := s.retry(context.Background(), func() (<-chan struct{}, error) {
		r.released = nil
		err := s.preloaded(&d.pre, func() error {
			if err := s.enqueue(&r); err != nil {
				return err
			}
			return wait(s, d.done)
		})
		return r.released, err
	}); err != nil {
		return nil, err
	}
	return d, nil
}

type logDeleteRequest struct {
	d  *Delete
	ts []*log.Tombstone
}

func (r *logDeleteRequest) fail(err error) { r.d.done <- err }

func (r *logDeleteRequest) run(s *State) {
	ended, err := r.endedClocks(s)
	if err != nil {
		r.d.done <- err
		return
	}
	if r.d.pre.missing {
		r.d.done <- errMissing
		return
	}
	ts := slices.DeleteFunc(slices.Clone(r.ts), func(t *log.Tombstone) bool {
		return slices.ContainsFunc(ended, func(ch *keyEntry) bool {
			return ch.next.Key == t.Key
		})
	})
	err = s.checkDelete(r.d, ts)
	if err != nil || len(ts)+len(ended)+len(r.d.intents) == 0 {
		s.endDelete(r.d, err)
		return
	}
	var e log.Entry
	for _, key := range r.d.intents {
		intent := &log.Intent{Key: key}
		e.Add(intent)
		if r.d.logged == nil {
			r.d.logged = intent
		}
	}
	for _, t := range ts {
		e.Add(t)
	}
	if len(ts) > 0 {
		first := *ts[0]
		r.d.logged = &first
	}
	for _, ch := range ended {
		intent := &log.Intent{Key: ch.next.Key}
		e.Add(intent)
		if r.d.logged == nil {
			r.d.logged = intent
		}
		r.d.claimAll(ch)
		r.d.EndedClocks = append(r.d.EndedClocks, ch.next.Key)
	}
	s.deletes = append(s.deletes, r.d)
	s.cfg.Append(&e)
}

// endedClocks returns the entries of the clocks of the delete that no key uses after
// it. In a delete of whole channels, it returns errBusy when a commit to a clock or to
// a user of one is in flight.
func (r *logDeleteRequest) endedClocks(s *State) ([]*keyEntry, error) {
	var ended []*keyEntry
	for _, clock := range r.d.clocks {
		ch := s.core.channels[clock]
		if ch == nil || s.core.intents.Contains(clock) || r.d.keys.Contains(clock) {
			continue
		}
		if r.d.whole {
			users := partUsers{}
			s.core.addUsers(users, &r.d.pre, ch, r.d.start, r.d.end-1)
			if inFlight([]*keyEntry{ch}) != nil || s.usersInFlight(ch, users) != nil {
				return nil, errBusy
			}
		}
		if !s.clockUsed(ch, &r.d.pre, r.d.c.released, r.d.keeps) {
			ended = append(ended, ch)
		}
	}
	return ended, nil
}

// keeps reports whether key keeps a sample of ptrs, pointers on a clock of d, after
// the entry of d: whether key is not one of d, or holds a sample outside its range. A
// key with a delete intent keeps none.
func (d *Delete) keeps(key uint32, ptrs Pointers) bool {
	if ptrs.Len() == 0 || d.s.core.intents.Contains(key) {
		return false
	}
	if !d.keys.Contains(key) {
		return true
	}
	end := d.EndOf(key)
	for _, p := range ptrs.All() {
		if p.First < d.start || p.Last >= end {
			return true
		}
	}
	return false
}

// clockUsed reports whether clock ch stays in use: a writer claims it, a claim of a
// delete other than the one of released holds it, or keeps reports a sample that a
// segment on it in memory, or a live record on it in the parts of the last head, keeps.
// It sets pre.missing when pre lacks the records in parts.
func (s *State) clockUsed(
	ch *keyEntry,
	pre *preloads,
	released chan struct{},
	keeps func(key uint32, ptrs Pointers) bool,
) bool {
	for _, cl := range ch.claims {
		if cl.w != nil || cl.released != released {
			return true
		}
	}
	for seg := range s.core.clocks[ch.next.Key] {
		if seg.key != ch.next.Key && keeps(seg.key, seg.vis.Pointers) {
			return true
		}
	}
	users := partUsers{}
	s.core.addUsers(users, pre, ch, telem.TimeStampMin, telem.TimeStampMax)
	for key, records := range users[ch.next.Key] {
		for _, seg := range records {
			if keeps(key, seg.Pointers) {
				return true
			}
		}
	}
	return false
}

// usersInFlight returns the released channel of a delete that claims a key with a
// segment on clock ch, or with a record on it in users, or nil. Once that delete ends,
// a check of the users of ch can find the end of ch.
func (s *State) usersInFlight(
	ch *keyEntry,
	users partUsers,
) <-chan struct{} {
	var entries []*keyEntry
	for seg := range s.core.clocks[ch.next.Key] {
		if seg.key != ch.next.Key {
			entries = append(entries, s.core.channels[seg.key])
		}
	}
	for key := range users[ch.next.Key] {
		if user := s.core.channels[key]; user != nil {
			entries = append(entries, user)
		}
	}
	return inFlight(entries)
}

// claimAll gives ch one claim of d over all time, in place of the claims of d on it.
func (d *Delete) claimAll(ch *keyEntry) {
	if d.holds(ch) {
		ch.claims = slices.DeleteFunc(ch.claims, d.owns)
	} else {
		d.claimed = append(d.claimed, ch)
	}
	ch.claims = append(ch.claims, &claim{
		start:    telem.TimeStampMin,
		end:      telem.TimeStampMax,
		bounded:  true,
		released: d.c.released,
	})
}

// EndOf returns the end of the range of d for key, which need not be one of its keys.
func (d *Delete) EndOf(key uint32) telem.TimeStamp {
	if end, ok := d.ends[key]; ok {
		return end
	}
	return d.end
}

// endAt ends the range of d for key at end when it runs past end.
func (d *Delete) endAt(key uint32, end telem.TimeStamp) {
	if end >= d.EndOf(key) {
		return
	}
	if d.ends == nil {
		d.ends = map[uint32]telem.TimeStamp{}
	}
	d.ends[key] = end
}

// keepLive ends the range of d, which starts at start, for the key of ch where
// keyEntry.keepLive says. It returns an error that wraps validate.ErrValidation when
// the range covers both samples of a live writer and newer ones.
func (d *Delete) keepLive(ch *keyEntry, pre *Preload, start telem.TimeStamp) error {
	end := d.EndOf(ch.next.Key)
	kept, newer := ch.keepLive(pre, start, end)
	if newer != telem.TimeStampMax {
		return channel.Wrap(ch.next.Key, errors.Wrapf(
			validate.ErrValidation,
			"cannot delete %v in one call while a writer records the channel, because "+
				"the channel also holds newer data from %v. Delete the time before "+
				"%v, then the time from there on",
			telem.TimeRange{Start: start, End: end},
			newer,
			newer,
		))
	}
	d.endAt(ch.next.Key, kept)
	return nil
}

// claimOf returns the claim of d for key, one of its keys.
func (d *Delete) claimOf(key uint32) *claim {
	if _, ok := d.ends[key]; !ok {
		return d.c
	}
	c := *d.c
	c.end = d.EndOf(key) - 1
	return &c
}

// owns reports whether c is a claim of d.
func (d *Delete) owns(c *claim) bool { return c.released == d.c.released }

// holds reports whether a claim of d holds ch.
func (d *Delete) holds(ch *keyEntry) bool {
	return slices.ContainsFunc(ch.claims, d.owns)
}

// checkDelete checks ts, in order, with the rules that a durable Tombstone must pass
// after the Tombstones before it. The Tombstones of one key must follow each other.
func (s *State) checkDelete(d *Delete, ts []*log.Tombstone) error {
	before := make(map[uint32][]*log.Tombstone)
	for len(ts) > 0 {
		key := ts[0].Key
		n := slices.IndexFunc(ts, func(t *log.Tombstone) bool { return t.Key != key })
		if n < 0 {
			n = len(ts)
		}
		ch := s.core.channels[key]
		if ch == nil || !d.holds(ch) || s.core.intents.Contains(key) {
			return channel.Wrap(key, channel.ErrNotFound)
		}
		if before[key] != nil {
			return refuse("tombstones of key %d lie apart in their entry", key)
		}
		if err := s.core.checkTombstones(ts[:n], before); err != nil {
			if fe, ok := errors.AsType[FallError](err); ok && d.c.cuts {
				// The check pass bounds each raise below the next pointer that it
				// read, so the pointer that a raise reaches came after the read.
				return errors.Wrapf(ErrStale, "%s", fe.text())
			}
			return err
		}
		before[key], ts = ts[:n], ts[n:]
	}
	return nil
}

// endDelete drops the claims of d, wakes each writer open and each BeginDelete that
// waits for them, and answers d with err.
func (s *State) endDelete(d *Delete, err error) {
	for _, ch := range d.claimed {
		ch.claims = slices.DeleteFunc(ch.claims, d.owns)
	}
	close(d.c.released)
	d.done <- err
}

// inFlight returns the released channel of a delete that claims one of entries, or nil.
func inFlight(entries []*keyEntry) <-chan struct{} {
	for _, ch := range entries {
		for _, c := range ch.claims {
			if c.w == nil {
				return c.released
			}
		}
	}
	return nil
}

// endDeletes ends each delete whose entry holds records, with err.
func (s *State) endDeletes(records []log.Record, err error) {
	for _, rec := range records {
		i := slices.IndexFunc(s.deletes, func(d *Delete) bool {
			return sameLogged(d.logged, rec)
		})
		if i >= 0 {
			d := s.deletes[i]
			s.deletes = slices.Delete(s.deletes, i, i+1)
			s.endDelete(d, err)
		}
	}
}

// sameLogged reports whether rec matches logged, the first record of the entry of a
// delete. A claim keeps a second delete of a key from the range of the first, so no two
// deletes in flight log a Tombstone of one key from one start. A claim of a clock, and
// the lock of the DB around a Delete of keys, keep two deletes in flight from the
// intent of one key.
func sameLogged(logged, rec log.Record) bool {
	switch r := rec.(type) {
	case *log.Tombstone:
		l, ok := logged.(*log.Tombstone)
		return ok && l.Key == r.Key && l.Start == r.Start
	case *log.Intent:
		l, ok := logged.(*log.Intent)
		return ok && l.Key == r.Key && !r.Cleared
	}
	return false
}

// Log checks ts, the Tombstones of d, in order, with the rules that a durable Tombstone
// must pass, each after the ones before it, and logs them in one entry. It ends d: it
// returns once the state applied the durable entry, or with the error of the log that
// refused it, and then drops the claims of d. With no Tombstone, it ends d at once. The
// Tombstones of one key follow each other in ts, and their ranges fall. log.Tombstones
// returns how many an entry can hold. Log returns an error that wraps
// channel.ErrNotFound when the key of a Tombstone went since BeginDelete, a ClockError
// when a key that ts leaves keeps a sample in the range of a clock that ts deletes, a
// FallError when a cut raises the last stamp of its pointer into another pointer, or an
// error that wraps ErrRefused for another rule that a Tombstone breaks. For a delete of
// BeginCuts, it returns an error that wraps ErrStale in place of a FallError. Then it
// logs nothing.
func (d *Delete) Log(ts []*log.Tombstone) error {
	missed := false
	err := d.s.preloaded(&d.pre, func() error {
		missed = false
		if err := d.s.enqueue(&logDeleteRequest{d: d, ts: ts}); err != nil {
			return err
		}
		err := wait(d.s, d.done)
		missed = errors.Is(err, errMissing)
		return err
	})
	if missed {
		// The load of parts failed, and the step left d open.
		return errors.Join(err, d.Release())
	}
	return err
}

// errBusy is the error of the log step of a delete of BeginIntents that finds a delete
// in flight on one of its clocks, or on a user of one. The step changed nothing.
var errBusy = errors.New("delete in flight on a clock")

// LogIntents logs, in one entry, the delete intent of each key of a delete of
// BeginIntents, and of each of its clocks that no key outside the delete uses after the
// entry. A clock stays in use while a writer claims it, or while a key with no intent
// has a segment on it in memory or a live record on it in the parts that the begin
// loaded. LogIntents leaves such a clock out, and refuses none. It ends d: it returns
// once the state applied the entry, or with the error of the log that refused it. It
// loads no parts and waits for no other delete: when parts changed or a delete began on
// a clock since the begin, it logs nothing and returns an error that wraps ErrStale,
// and the caller begins again. Until the entry is durable, a writer open whose claim
// reaches a clock of the entry waits.
func (d *Delete) LogIntents() error {
	if err := d.s.enqueue(&logDeleteRequest{d: d}); err != nil {
		return err
	}
	err := wait(d.s, d.done)
	if errors.Is(err, errMissing) || errors.Is(err, errBusy) {
		return errors.Wrap(ErrStale, err.Error())
	}
	return err
}

type releaseDeleteRequest struct{ d *Delete }

func (r *releaseDeleteRequest) fail(err error) { r.d.done <- err }

func (r *releaseDeleteRequest) run(s *State) { s.endDelete(r.d, nil) }

// Release ends d with nothing logged: it drops the claims of d, and wakes each writer
// open that waits for them. A delete that claims no key ends at once.
func (d *Delete) Release() error {
	if len(d.claimed) == 0 {
		return nil
	}
	if err := d.s.enqueue(&releaseDeleteRequest{d: d}); err != nil {
		return err
	}
	return wait(d.s, d.done)
}
