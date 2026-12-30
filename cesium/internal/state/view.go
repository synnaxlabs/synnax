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
	"slices"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

// sealState tells who logs the Seal of a segment that is sealed in view, so that no two
// Seals of it reach the log.
type sealState uint8

const (
	// sealOfWriter is the state of a Seal that the writer of the segment logs.
	sealOfWriter sealState = iota
	// sealHeld is the state of a Seal that the log refused, and that the state logs.
	sealHeld
	// sealLogged is the state of a Seal that the state gave to the log.
	sealLogged
)

// segEntry is the state of one segment. vis is what readers see, and dur is what a
// durable log record covers. Visible data that is not durable is always a suffix of
// vis.
type segEntry struct {
	key  uint32
	seal sealState
	// sealRetried is true once retrySeal logged the Seal of the segment, so a later
	// refusal of it waits for a delete or the next log.
	sealRetried bool
	vis         Segment
	visSpan     span
	dur         durable
	// holder is the writer that holds the open segment, or nil.
	holder *Writer
	// commits holds the alignment and first stamp of each commit of the segment that no
	// durable record covers, in commit order. A durable Seal frees it.
	commits []commitStart
}

// atDurable reports whether the visible view of s is as long as its durable view, after
// a durable Create. Until then, a Seal of s that the state holds waits for a take back.
func (s *segEntry) atDurable() bool {
	return s.dur.created && s.vis.Length == s.dur.length
}

// sealRecord returns the Seal of s at its visible length.
func (s *segEntry) sealRecord() log.Seal {
	return log.Seal{Segment: s.vis.ID, Length: s.vis.Length, TailCRC: s.vis.TailCRC}
}

// logSeal notes that the state gave the Seal of s to the log, and returns that Seal, at
// the visible length of s, for the caller to log.
func (s *segEntry) logSeal() log.Seal {
	s.seal = sealLogged
	return s.sealRecord()
}

// unused reports whether no writer holds s and no visible pointer uses it, after a
// durable Create, so a durable Seal of s frees its file.
func (s *segEntry) unused() bool {
	return s.holder == nil && s.dur.created && s.vis.Pointers.Len() == 0
}

// trimCommits drops the commits of s that start below end, the alignment after the
// samples of a durable commit. Commits apply in order, so a durable record covers each.
func (s *segEntry) trimCommits(end telem.Alignment) {
	i := 0
	for i < len(s.commits) && s.commits[i].alignment < end {
		i++
	}
	s.commits = s.commits[i:]
}

// commitStart is the alignment and the stamp of the first sample of a commit.
type commitStart struct {
	alignment telem.Alignment
	first     telem.TimeStamp
}

// durable is the part of a segment that the log covers.
type durable struct {
	created bool
	sealed  bool
	length  uint32
	tailCRC uint32
	// pointers can share an array with vis.Pointers. Until both views are sealed, at
	// most one of the two has room in it.
	pointers Pointers
	span     span
}

// span is the time range from the least First to the greatest Last of a set of
// pointers.
type span struct{ first, last telem.TimeStamp }

// noSpan returns the span of no pointer, which overlaps nothing.
func noSpan() span { return span{first: telem.TimeStampMax, last: telem.TimeStampMin} }

func spanOf(ptrs Pointers) span {
	s := noSpan()
	for _, p := range ptrs.All() {
		s = s.cover(p)
	}
	return s
}

// cover returns s grown to cover p.
func (s span) cover(p Pointer) span {
	return s.join(span{first: p.First, last: p.Last})
}

func (s span) join(o span) span {
	return span{first: min(s.first, o.first), last: max(s.last, o.last)}
}

func (s span) overlaps(first, last telem.TimeStamp) bool {
	return s.first <= last && first <= s.last
}

// keyEntry is the state of one key: its segments, in rising order of identity, and the
// visible Channel that readers load. A segment whose record a part holds leaves segs at
// the Parted that names the part.
type keyEntry struct {
	// next is the next Channel that the owner publishes, without its open segments and
	// its last stamp, which publish sets. Published Channels share its slices: only a
	// seal appends to sealed, an append to order, and a kill to Kills, and every other
	// change makes a new array. Both sealed and order are ready once replay ends.
	next Channel
	segs []*segEntry
	// open holds the open segments in rising order of identity, once replay ends.
	open   []*segEntry
	claims []*claim
	// pub is the visible Channel that readers load. Each change of the visible pointers
	// publishes it, so the owner reads them from it too.
	pub   atomic.Pointer[Channel]
	count *pubCount
	// visSpan and durSpan join the spans of every segment in each view.
	visSpan, durSpan span
}

// last returns a stamp that no visible sample of c comes after, in the segments of c or
// in a part, or telem.TimeStampMin when c holds no sample.
func (c *keyEntry) last() telem.TimeStamp {
	return max(c.visSpan.last, c.next.PartedLast)
}

// kill adds k to the kills of c.
func (c *keyEntry) kill(k Kill) { c.next.Kills = append(c.next.Kills, k) }

// tag notes that part holds the record of s, a segment of c, or that no part does when
// part is 0. The parted size of c counts s while a part holds it, and the last stamp in
// parts of c covers it.
func (c *keyEntry) tag(s *segEntry, part uint64) {
	if s.vis.Part != 0 {
		c.next.PartedSize -= s.vis.Pointers.Size()
	}
	if part != 0 {
		c.next.PartedSize += s.vis.Pointers.Size()
		c.next.PartedLast = max(c.next.PartedLast, s.visSpan.last)
	}
	s.vis.Part = part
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

func byID(o *segEntry, id uint64) int { return cmp.Compare(o.vis.ID, id) }

// insert adds s, which is open, to c in order of identity.
func (c *keyEntry) insert(s *segEntry) {
	i, _ := slices.BinarySearchFunc(c.segs, s.vis.ID, byID)
	c.segs = slices.Insert(c.segs, i, s)
	i, _ = slices.BinarySearchFunc(c.open, s.vis.ID, byID)
	c.open = slices.Insert(c.open, i, s)
	c.next.clocks = addClock(c.next.clocks, s.vis.Clock)
	c.next.variable = c.next.variable || s.vis.variable()
}

// seal seals the visible view of s, and moves it from the open segments of c to the
// sealed ones.
func (c *keyEntry) seal(s *segEntry) {
	s.vis.Sealed = true
	c.open = slices.DeleteFunc(c.open, func(o *segEntry) bool { return o == s })
	n := len(c.next.sealed)
	if n == 0 || c.next.sealed[n-1].ID < s.vis.ID {
		c.next.sealed = append(c.next.sealed, s.vis)
		return
	}
	i, _ := slices.BinarySearchFunc(
		c.next.sealed,
		s.vis.ID,
		func(o Segment, id uint64) int { return cmp.Compare(o.ID, id) },
	)
	c.next.sealed = slices.Concat(
		c.next.sealed[:i],
		[]Segment{s.vis},
		c.next.sealed[i:],
	)
}

// place adds the visible pointers of s from index from to the time order of c.
func (c *keyEntry) place(s *segEntry, from int) {
	for i := from; i < s.vis.Pointers.Len(); i++ {
		r := ref{first: s.vis.Pointers.At(i).First, seg: s.vis.ID, ptr: uint32(i)}
		n := len(c.next.order)
		if n == 0 || c.next.order[n-1].first < r.first {
			c.next.order = append(c.next.order, r)
			continue
		}
		j, _ := slices.BinarySearchFunc(c.next.order, r.first, byFirst)
		c.next.order = slices.Concat(c.next.order[:j], []ref{r}, c.next.order[j:])
	}
}

// cut takes the visible pointers of s from index from out of the time order of c, in a
// new array.
func (c *keyEntry) cut(s *segEntry, from int) {
	gone := func(r ref) bool { return r.seg == s.vis.ID && int(r.ptr) >= from }
	if !slices.ContainsFunc(c.next.order, gone) {
		return
	}
	c.next.order = slices.DeleteFunc(slices.Clone(c.next.order), gone)
	if len(c.next.order) == 0 {
		c.next.order = nil
	}
}

// toDurable takes the visible view of s, a segment of c, back to its durable view.
func (c *keyEntry) toDurable(s *segEntry) {
	c.cut(s, s.dur.pointers.Len())
	s.vis.Pointers, s.visSpan = s.dur.pointers.clip(), s.dur.span
	s.vis.Length, s.vis.TailCRC = s.dur.length, s.dur.tailCRC
	c.respan()
}

// reseal puts the visible view of s, a sealed segment of c, back in the sealed views,
// in a new array, as published Channels share the old one.
func (c *keyEntry) reseal(s *segEntry) {
	c.next.sealed = slices.Clone(c.next.sealed)
	for i := range c.next.sealed {
		if c.next.sealed[i].ID == s.vis.ID {
			c.next.sealed[i] = s.vis
		}
	}
}

// remove takes s out of c. A sealed s leaves the sealed views in a new array, as
// published Channels share the old one.
func (c *keyEntry) remove(s *segEntry) {
	c.segs = slices.DeleteFunc(c.segs, func(o *segEntry) bool { return o == s })
	c.cut(s, 0)
	if s.vis.Sealed {
		c.next.sealed = slices.DeleteFunc(
			slices.Clone(c.next.sealed),
			func(o Segment) bool { return o.ID == s.vis.ID },
		)
	} else {
		c.open = slices.DeleteFunc(c.open, func(o *segEntry) bool { return o == s })
	}
	if !slices.ContainsFunc(c.segs, func(o *segEntry) bool {
		return o.vis.Clock == s.vis.Clock
	}) {
		c.next.clocks = slices.DeleteFunc(
			slices.Clone(c.next.clocks),
			func(clock uint32) bool { return clock == s.vis.Clock },
		)
	}
	c.next.variable = c.next.variable && c.holdsVariable()
	c.respan()
}

func (c *keyEntry) refreshTags(segments map[uint64]*segEntry) {
	c.next.sealed = slices.Clone(c.next.sealed)
	for i := range c.next.sealed {
		seg := &c.next.sealed[i]
		seg.Part = segments[seg.ID].vis.Part
	}
}

// split sets the open segments, the sealed views, and the time order of c from its
// segments, in new arrays.
func (c *keyEntry) split() {
	c.open, c.next.sealed = nil, nil
	c.next.order, c.next.clocks = c.orderOf(), c.clocksOf()
	c.next.variable = c.holdsVariable()
	for _, s := range c.segs {
		if s.vis.Sealed {
			c.next.sealed = append(c.next.sealed, s.vis)
		} else {
			c.open = append(c.open, s)
		}
	}
}

// orderOf returns the visible pointers of c in time order, or nil when there is none.
func (c *keyEntry) orderOf() []ref {
	var order []ref
	for _, s := range c.segs {
		order = appendRefs(order, &s.vis, 0)
	}
	sortRefs(order)
	return order
}

// clocksOf returns the clocks that the segments of c name, in rising order, or nil when
// c has no segment.
func (c *keyEntry) clocksOf() []uint32 {
	var clocks []uint32
	for _, s := range c.segs {
		clocks = addClock(clocks, s.vis.Clock)
	}
	return clocks
}

// holdsVariable reports whether a segment of c holds samples of a variable type.
func (c *keyEntry) holdsVariable() bool {
	return slices.ContainsFunc(
		c.segs,
		func(s *segEntry) bool { return s.vis.variable() },
	)
}

// respan sets the spans of c from the spans of its segments.
func (c *keyEntry) respan() {
	c.visSpan, c.durSpan = noSpan(), noSpan()
	for _, s := range c.segs {
		c.visSpan, c.durSpan = c.visSpan.join(s.visSpan), c.durSpan.join(s.dur.span)
	}
}

// checkViews panics when the views, spans, or open and sealed lists of c break an
// invariant, or when the holder of a segment and the segments its writer holds
// disagree. It runs only in a build with invariants.
func (c *keyEntry) checkViews() {
	if !invariants.Enabled {
		return
	}
	var (
		vis, dur []Segment
		opens    []*segEntry
		sealed   []Segment
	)
	visSpan, durSpan := noSpan(), noSpan()
	for _, s := range c.segs {
		c.checkSegment(s)
		visSpan, durSpan = visSpan.join(s.visSpan), durSpan.join(s.dur.span)
		if s.vis.Sealed {
			sealed = append(sealed, s.vis)
		} else {
			opens = append(opens, s)
		}
		vis = append(vis, s.vis)
		dur = append(dur, Segment{ID: s.vis.ID, Pointers: s.dur.pointers})
	}
	if c.visSpan != visSpan || c.durSpan != durSpan {
		panic(errors.Newf("state: span of key %d is stale", c.next.Key))
	}
	c.checkHolders()
	if !slices.Equal(c.open, opens) ||
		!slices.EqualFunc(c.next.sealed, sealed, sameSegment) {
		panic(
			errors.Newf(
				"state: open or sealed segments of key %d are stale",
				c.next.Key,
			),
		)
	}
	if !slices.Equal(c.next.order, c.orderOf()) {
		panic(errors.Newf("state: time order of key %d is stale", c.next.Key))
	}
	if !slices.Equal(c.next.clocks, c.clocksOf()) {
		panic(errors.Newf("state: clocks of key %d are stale", c.next.Key))
	}
	if c.next.variable != c.holdsVariable() {
		panic(errors.Newf("state: variable flag of key %d is stale", c.next.Key))
	}
	for _, segs := range [][]Segment{vis, dur} {
		if err := checkApart(NewChannel(c.next.Key, segs...)); err != nil {
			panic(err)
		}
	}
}

// checkSegment panics when the views, spans, or pointers of the segment s of c break
// an invariant.
func (c *keyEntry) checkSegment(s *segEntry) {
	if s.dur.length > s.vis.Length || s.dur.pointers.Len() > s.vis.Pointers.Len() {
		panic(errors.Newf("state: durable view of segment %d runs past its "+
			"visible view", s.vis.ID))
	}
	if s.visSpan != spanOf(s.vis.Pointers) || s.dur.span != spanOf(s.dur.pointers) {
		panic(errors.Newf("state: span of segment %d is stale", s.vis.ID))
	}
	if s.vis.Part != 0 && s.visSpan.last > c.next.PartedLast {
		panic(errors.Newf("state: part %d holds segment %d of key %d, which ends "+
			"at %d, after the last stamp in parts, %d", s.vis.Part, s.vis.ID, c.next.Key,
			s.visSpan.last, c.next.PartedLast))
	}
	if (!s.vis.Sealed || !s.dur.sealed) &&
		shareRoom(s.vis.Pointers.head, s.dur.pointers.head) {
		panic(errors.Newf("state: views of segment %d can add to one array",
			s.vis.ID))
	}
	for _, ptrs := range []Pointers{s.vis.Pointers, s.dur.pointers} {
		for i := 1; i < ptrs.Len(); i++ {
			prev := ptrs.At(i - 1)
			if ptrs.At(i).Offset < prev.Offset+prev.Length {
				panic(errors.Newf("state: pointers of segment %d are out of "+
					"stream order", s.vis.ID))
			}
		}
	}
}

// publishCut counts a change that took visible samples out of c, and publishes c.
func (c *keyEntry) publishCut() {
	c.next.Cuts++
	c.publish()
}

// publishBack publishes c after a take back, and counts a cut when gone, which says
// that visible samples left c.
func (c *keyEntry) publishBack(gone bool) {
	c.checkViews()
	if gone {
		c.publishCut()
	} else {
		c.publish()
	}
}

// shareRoom reports whether a and b both have room in one array, so that an add to
// each writes the same slot.
func shareRoom(a, b []Pointer) bool {
	ca, cb := cap(a), cap(b)
	return ca > len(a) && cb > len(b) && &a[:ca][ca-1] == &b[:cb][cb-1]
}

// samples returns the number of samples that ptrs hold.
func samples(ptrs Pointers) uint64 {
	var n uint64
	for _, p := range ptrs.All() {
		n += uint64(p.Samples)
	}
	return n
}

// checkHolders panics when the holder of a segment of c and the segments that its
// writer holds disagree.
func (c *keyEntry) checkHolders() {
	for _, s := range c.segs {
		if s.holder != nil && s.holder.held[s.key] != s {
			panic(errors.Newf("state: the holder of segment %d does not hold it",
				s.vis.ID))
		}
	}
	for _, cl := range c.claims {
		if cl.w == nil {
			continue
		}
		if h := cl.w.held[c.next.Key]; h != nil && h.holder != cl.w {
			panic(errors.Newf("state: a writer holds segment %d of key %d, which "+
				"names another holder", h.vis.ID, c.next.Key))
		}
	}
}

// sameSegment reports whether a and b hold the same fields and pointers.
func sameSegment(a, b Segment) bool {
	return a.Part == b.Part && sameRecord(a, b)
}

// sameRecord reports whether a and b hold the same fields and pointers, whatever part
// each names.
func sameRecord(a, b Segment) bool {
	return a.ID == b.ID && a.Clock == b.Clock && a.Version == b.Version &&
		a.File == b.File && a.DataType == b.DataType && a.Unit == b.Unit &&
		a.Sealed == b.Sealed &&
		a.Checked == b.Checked && a.Length == b.Length && a.TailCRC == b.TailCRC &&
		a.Kept == b.Kept && a.Pointers.equal(b.Pointers)
}

// channelOne is a Channel with room for one open segment, so that a publish of a key
// with at most one open segment, the common case, makes one allocation.
type channelOne struct {
	Channel
	one [1]Segment
}

// publish stores a new visible Channel of c for readers, which holds no segment when c
// has none. Only a Drop stores nil, as the state then does not hold the key.
func (c *keyEntry) publish() {
	var (
		ch   *Channel
		open []Segment
	)
	if len(c.open) <= 1 {
		box := new(channelOne)
		ch, open = &box.Channel, box.one[:0]
	} else {
		ch, open = new(Channel), make([]Segment, 0, len(c.open))
	}
	for _, s := range c.open {
		open = append(open, s.vis)
	}
	*ch = c.next
	ch.Kills, ch.open, ch.last = slices.Clip(c.next.Kills), open, c.last()
	c.count.begin()
	c.pub.Store(ch)
}

// overlaps returns the first pointer of c, in the durable view or the visible one, that
// shares a stamp with [first, last], and false when there is none. With no pre, the
// visible view also gives the time after a pointer that it goes on with, as Channel.At
// does, with First at the start of that time. With pre, the records of pre stand for
// the segments that a part holds, and preloads.overlaps checks that time after a
// pointer.
func (c *keyEntry) overlaps(
	first, last telem.TimeStamp,
	durableView bool,
	pre *Preload,
) (Pointer, bool) {
	if !durableView && pre == nil {
		if len(c.next.order) == 0 || !c.visSpan.overlaps(first, last) {
			return Pointer{}, false
		}
		ch := c.pub.Load()
		r, ok := ch.At(ch.SearchGE(first))
		if !ok || r.Start > last {
			return Pointer{}, false
		}
		r.Pointer.First = r.Start
		return r.Pointer, true
	}
	whole := c.visSpan
	if durableView {
		whole = c.durSpan
	}
	if whole.overlaps(first, last) {
		for _, s := range c.segs {
			if pre != nil && s.vis.Part != 0 {
				continue
			}
			ptrs, sp := s.vis.Pointers, s.visSpan
			if durableView {
				ptrs, sp = s.dur.pointers, s.dur.span
			}
			if p, ok := overlapping(ptrs, sp, first, last); ok {
				return p, true
			}
		}
	}
	if pre != nil {
		parts := pre.ordered()
		i := parts.SearchGE(first)
		if i < len(parts.order) && parts.order[i].first <= last {
			_, p := parts.pointer(i)
			return p, true
		}
	}
	return Pointer{}, false
}

// visible returns the visible pointer that r names.
func (c *keyEntry) visible(r ref) Pointer {
	i, _ := slices.BinarySearchFunc(c.segs, r.seg, byID)
	return c.segs[i].vis.Pointers.At(int(r.ptr))
}

// sharing returns the first visible pointer of c that reaches sp and holds a sample at
// one of the n alignments from a, and false when there is none. With pre, the records
// of pre stand for the segments that a part holds.
func (c *keyEntry) sharing(
	a telem.Alignment,
	n uint32,
	sp span,
	pre *Preload,
) (Pointer, bool) {
	end := a.AddSamples(n)
	shares := func(ptrs Pointers) (Pointer, bool) {
		for _, p := range ptrs.All() {
			if sp.overlaps(p.First, p.Last) && p.Alignment < end &&
				a < p.Alignment.AddSamples(p.Samples) {
				return p, true
			}
		}
		return Pointer{}, false
	}
	if c.visSpan.overlaps(sp.first, sp.last) {
		for _, s := range c.segs {
			if (pre != nil && s.vis.Part != 0) ||
				!s.visSpan.overlaps(sp.first, sp.last) {
				continue
			}
			if p, ok := shares(s.vis.Pointers); ok {
				return p, true
			}
		}
	}
	if pre != nil {
		for _, seg := range pre.Segments {
			if p, ok := shares(seg.Pointers); ok {
				return p, true
			}
		}
	}
	return Pointer{}, false
}

// overlapping returns the first pointer of ptrs, whose span is sp, that shares a stamp
// with [first, last], and false when there is none.
func overlapping(ptrs Pointers, sp span, first, last telem.TimeStamp) (Pointer, bool) {
	if !sp.overlaps(first, last) {
		return Pointer{}, false
	}
	return ptrs.Reaching(first, last)
}

// grow returns the pointer that a commit of samples at alignment from first to last
// over the stream range [from, to) leaves last in ptrs, and true when it extends the
// last pointer, which it does when the alignment and the range follow it.
func grow(
	ptrs Pointers,
	alignment telem.Alignment,
	first, last telem.TimeStamp,
	from, to, samples uint32,
) (Pointer, bool) {
	if p, ok := ptrs.Last(); ok {
		if p.next() == alignment && p.Offset+p.Length == from {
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

// checkOrder checks that slot i of c names a segment above the slot before it.
func checkOrder(c *log.Commit, i int) error {
	if i > 0 && c.Slots[i].Segment <= c.Slots[i-1].Segment {
		return refuse("commit slot %d names segment %d, not above segment %d", i,
			c.Slots[i].Segment, c.Slots[i-1].Segment)
	}
	return nil
}

// checkGrow checks slot of c against one view of its segment of key, whose pointers
// ptrs end at length: the slot grows the length, the stamps of c go on after the
// stretch that it extends, and the pointer that it leaves last passes checkShape. It
// returns the first stamp that the slot adds to the view: the stamp after the stretch
// that it extends, or else the first stamp of c.
func checkGrow(
	c *log.Commit,
	slot log.Slot,
	key uint32,
	ptrs Pointers,
	length uint32,
) (telem.TimeStamp, error) {
	if slot.Length <= length {
		return 0, refuse("commit gives segment %d length %d, not above %d",
			slot.Segment, slot.Length, length)
	}
	first := telem.TimeStamp(c.First)
	p, extended := grow(ptrs, telem.Alignment(c.Alignment), first,
		telem.TimeStamp(c.Last), length, slot.Length, c.Samples)
	if extended {
		last, _ := ptrs.Last()
		reach := last.Last
		if first <= reach {
			return 0, refuse("commit of key %d at %d goes back inside its stretch, "+
				"which reaches %d", key, first, reach)
		}
		first = reach + 1
	}
	if err := checkShape(slot.Segment, key, p); err != nil {
		return 0, err
	}
	return first, nil
}

// growView returns the pointers ptrs and span sp of one view of a segment, which ends
// at length, after slot of c, with the pointer that c leaves last.
func growView(
	ptrs Pointers,
	sp span,
	length uint32,
	c *log.Commit,
	slot log.Slot,
) (Pointers, span, Pointer) {
	p, extended := grow(ptrs, telem.Alignment(c.Alignment), telem.TimeStamp(c.First),
		telem.TimeStamp(c.Last), length, slot.Length, c.Samples)
	return extend(ptrs, p, extended), sp.cover(p), p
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
// pointer when extended is true.
func extend(ptrs Pointers, p Pointer, extended bool) Pointers {
	if extended {
		return ptrs.extend(p)
	}
	return ptrs.add(p)
}
