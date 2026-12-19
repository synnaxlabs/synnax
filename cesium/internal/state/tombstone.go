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
	"fmt"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// cutAt is a pointer that a Tombstone cuts: its segment and its index there.
type cutAt struct {
	seg *segEntry
	i   int
}

// checkTombstone checks t against the durable view: the key is live, no live pointer of
// another key on the key's clock keeps a sample at an alignment that t takes out of the
// clock, and each cut names a live pointer that the range reaches, inside it. A pointer
// that holds an end of the range by time must be the one that the cut of that end
// names. The clock check first applies the earlier Tombstones of each key in before.
func (c *core) checkTombstone(
	t *log.Tombstone,
	before map[uint32][]*log.Tombstone,
) error {
	start, end := telem.TimeStamp(t.Start), telem.TimeStamp(t.End)
	ch := c.channels[t.Key]
	var left, right, leftEnd, rightEnd cutAt
	switch {
	case start >= end:
		return refuse("tombstone of key %d from %d to %d is empty", t.Key,
			start, end)
	case ch == nil:
		return refuse("tombstone of key %d, which holds no segment", t.Key)
	}
	if err := c.checkClock(t, before); err != nil {
		return err
	}
	for _, s := range ch.segs {
		for i, p := range s.dur.pointers.All() {
			if p.First < start && p.Last >= start {
				leftEnd = cutAt{s, i}
			}
			if p.First < end && p.Last >= end {
				rightEnd = cutAt{s, i}
			}
			if p.First < end && p.Last >= start {
				if names(t.Left, s.vis.ID, p) {
					left = cutAt{s, i}
				}
				if names(t.Right, s.vis.ID, p) {
					right = cutAt{s, i}
				}
			}
		}
	}
	if err := checkCut(t.Key, "left", t.Left, leftEnd, left); err != nil {
		return err
	}
	if err := checkCut(t.Key, "right", t.Right, rightEnd, right); err != nil {
		return err
	}
	if l, r := t.Left, t.Right; l != nil && r != nil && left == right &&
		(l.Offset > r.Offset || l.Alignment > r.Alignment) {
		return refuse("tombstone of key %d cuts its right end before its "+
			"left end", t.Key)
	}
	return nil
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

// checkClock returns a ClockError when a segment of another key that names the key of t
// as its clock keeps a sample at an alignment that t takes out of the clock, once the
// Tombstones of its key in before apply.
func (c *core) checkClock(t *log.Tombstone, before map[uint32][]*log.Tombstone) error {
	gone := removed(c.channels[t.Key], t)
	for s := range c.clocks[t.Key] {
		if s.key == t.Key || !s.dur.created {
			continue
		}
		ptrs := s.dur.pointers
		for _, b := range before[s.key] {
			ptrs = cut(s.vis.ID, ptrs, b)
		}
		for _, p := range ptrs.All() {
			if hits(p, gone) {
				return ClockError{
					Clock: t.Key,
					Key:   s.key,
					start: t.Start,
					end:   t.End,
					first: p.First,
					last:  p.Last,
				}
			}
		}
	}
	return nil
}

// checkCut checks that cut names the pointer at, the pointer of the range that holds
// the alignment of cut, and lies inside it. end is the pointer that holds that end of
// the range by time, which cut must name.
func checkCut(key uint32, side string, cut *log.Cut, end, at cutAt) error {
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
	p := at.seg.dur.pointers.At(at.i)
	a := telem.Alignment(cut.Alignment)
	first, last := p.Alignment.SampleIndex(), p.Alignment.SampleIndex()+p.Samples-1
	stamp := telem.TimeStamp(cut.Stamp)
	if a.DomainIndex() != p.Alignment.DomainIndex() || a.SampleIndex() <= first ||
		a.SampleIndex() > last || cut.Offset <= p.Offset ||
		cut.Offset >= p.Offset+p.Length || stamp < p.First || stamp > p.Last {
		return refuse("tombstone of key %d has a %s cut at offset %d and alignment %d "+
			"outside its pointer from %d to %d", key, side, cut.Offset, uint64(a),
			p.First, p.Last)
	}
	return nil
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

// alignSpan is the samples from alignment lo up to hi.
type alignSpan struct{ lo, hi telem.Alignment }

// removed returns the samples of ch, the channel of the key of t, that t takes out.
func removed(ch *keyEntry, t *log.Tombstone) []alignSpan {
	start, end := telem.TimeStamp(t.Start), telem.TimeStamp(t.End)
	var out []alignSpan
	for _, s := range ch.segs {
		for _, p := range s.dur.pointers.All() {
			left, right := names(t.Left, s.vis.ID, p), names(t.Right, s.vis.ID, p)
			if !left && !right && (p.Last < start || p.First >= end) {
				continue
			}
			sp := alignSpan{lo: p.Alignment, hi: p.next()}
			if left {
				sp.lo = telem.Alignment(t.Left.Alignment)
			}
			if right {
				sp.hi = telem.Alignment(t.Right.Alignment)
			}
			out = append(out, sp)
		}
	}
	return out
}

// hits reports whether p holds a sample in one of spans.
func hits(p Pointer, spans []alignSpan) bool {
	lo, hi := p.Alignment, p.next()
	return slices.ContainsFunc(spans, func(sp alignSpan) bool {
		return lo < sp.hi && hi > sp.lo
	})
}

// tombstone applies t to both views, which a durable Tombstone changes at once, and
// buries each sealed segment that no live pointer is left in. The visible samples that
// no durable record covers stay, grown on the cut durable view as their records will
// grow it.
func (c *core) tombstone(t *log.Tombstone) error {
	if err := c.checkTombstone(t, nil); err != nil {
		return err
	}
	ch := c.channels[t.Key]
	gone := false
	for _, s := range ch.segs {
		dur := cut(s.vis.ID, s.dur.pointers, t)
		vis := cut(s.vis.ID, s.vis.Pointers, t)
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
			ch.kill(Kill{Key: t.Key, Segment: s.vis.ID, Generation: c.generation})
		}
		s.vis.Pointers, s.visSpan = vis, spanOf(vis)
		s.dur.pointers, s.dur.span = dur, spanOf(dur)
	}
	if telem.TimeStamp(t.End) > ch.partedLast {
		// The range holds every sample of a part at or after its start.
		before := max(telem.TimeStamp(t.Start), telem.TimeStampMin+1) - 1
		ch.partedLast = min(ch.partedLast, before)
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

// growPending returns dur, the durable pointers of s with a Tombstone applied, with the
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

// cut returns ptrs, the pointers of segment seg, with the samples of t's range taken
// out, in a new array. A pointer that a cut names keeps its samples on the far side of
// the cut.
func cut(seg uint64, ptrs Pointers, t *log.Tombstone) Pointers {
	start, end := telem.TimeStamp(t.Start), telem.TimeStamp(t.End)
	out := make([]Pointer, 0, ptrs.Len()+1)
	for _, p := range ptrs.All() {
		left, right := names(t.Left, seg, p), names(t.Right, seg, p)
		if !left && !right && (p.Last < start || p.First >= end) {
			out = append(out, p)
			continue
		}
		if left {
			l := t.Left
			kept := telem.Alignment(l.Alignment).
				SampleIndex() -
				p.Alignment.SampleIndex()
			out = append(out, Pointer{
				First:     p.First,
				Last:      telem.TimeStamp(l.Stamp),
				Alignment: p.Alignment,
				Offset:    p.Offset,
				Length:    l.Offset - p.Offset,
				Samples:   kept,
			})
		}
		if right {
			r := t.Right
			gone := telem.Alignment(r.Alignment).
				SampleIndex() -
				p.Alignment.SampleIndex()
			out = append(out, Pointer{
				First:     telem.TimeStamp(r.Stamp),
				Last:      p.Last,
				Alignment: telem.Alignment(r.Alignment),
				Offset:    r.Offset,
				Length:    p.Offset + p.Length - r.Offset,
				Samples:   p.Samples - gone,
			})
		}
	}
	return ownedPointers(out)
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
}

// ends returns the ends of the range from start to end in c, and false when no durable
// pointer of c lies in the range. With pre, the records of pre stand for the segments
// that a part holds.
func (c *keyEntry) ends(start, end telem.TimeStamp, pre *Preload) (Ends, bool) {
	e, found := Ends{Key: c.key}, false
	for seg, ptrs := range c.stored(pre) {
		found = e.add(seg, ptrs, start, end) || found
	}
	return e, found
}

// add sets the ends of e to the pointers of ptrs, the durable pointers of seg, that
// hold start or end, and reports whether one of ptrs lies in the range from start to
// end.
func (e *Ends) add(seg Segment, ptrs Pointers, start, end telem.TimeStamp) bool {
	found := false
	for _, p := range ptrs.All() {
		if p.First >= end || p.Last < start {
			continue
		}
		found = true
		if p.First < start {
			e.Left = &Edge{Segment: seg, Pointer: p}
		}
		if p.Last >= end {
			e.Right = &Edge{Segment: seg, Pointer: p}
		}
	}
	return found
}

// pending returns the writer of the first visible pointer of c that reaches the range
// from start to last with samples that the durable view does not hold, and the span of
// those samples. It returns false when the durable view holds every sample of c in the
// range. A writer moves its claim to its new stretch before the old one is durable, so
// its claim does not cover them.
func (s *State) pending(
	c *keyEntry,
	start, last telem.TimeStamp,
) (*Writer, span, bool) {
	for _, seg := range c.segs {
		dur := seg.dur.pointers
		for i, p := range seg.vis.Pointers.All() {
			first := p.First
			if i < dur.Len() {
				d := dur.At(i)
				if d.Last >= p.Last {
					continue
				}
				first = d.Last + 1
			}
			if first > last || p.Last < start {
				continue
			}
			return seg.holder, span{first: first, last: p.Last}, true
		}
	}
	return nil, span{}, false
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
	// claimed holds the entry of each key that c claims.
	claimed []*keyEntry
	// logged is the first Tombstone of the entry of the delete, which the owner matches
	// to the entry once the log takes or refuses it.
	logged log.Tombstone
	// Ends holds the ends of the range of each key with a durable pointer whose span
	// overlaps the range, in the order of the keys of BeginDelete.
	Ends []Ends
}

type beginDeleteRequest struct {
	d *Delete
	// own is the writer that runs the delete, whose claims do not refuse it, or nil.
	own        *Writer
	keys       []uint32
	drops      uint64
	start, end telem.TimeStamp
	// released is that of the delete claim that the begin waits for, or nil when the
	// begin claimed its keys.
	released <-chan struct{}
}

func (r *beginDeleteRequest) fail(err error) { r.d.done <- err }

func (r *beginDeleteRequest) run(s *State) {
	if err := s.core.checkDropped(r.keys, r.drops); err != nil {
		r.d.done <- err
		return
	}
	last := r.end - 1
	entries := make([]*keyEntry, 0, len(r.keys))
	pres := make([]*Preload, 0, len(r.keys))
	users := map[uint32][]Segment{}
	for _, key := range r.keys {
		ch := s.core.channels[key]
		if ch == nil {
			continue
		}
		for _, cl := range ch.claims {
			if cl.w != nil && cl.w == r.own {
				continue
			}
			if cl.reaches(r.start, last) {
				r.d.done <- errors.Wrapf(
					cl.held(key, telem.TimeRange{Start: r.start, End: r.end}, false),
					"delete of key %d from %d to %d reaches the claim of %s from %d",
					key,
					r.start,
					r.end,
					cl.owner(),
					cl.start,
				)
				return
			}
		}
		if w, sp, ok := s.pending(ch, r.start, last); ok {
			r.d.done <- errors.Wrapf(
				heldBy(
					w,
					key,
					claimed(sp.first, sp.last),
					telem.TimeRange{Start: r.start, End: r.end},
					false,
				),
				"delete of key %d from %d to %d reaches samples of another writer that "+
					"are not durable, from %d",
				key,
				r.start,
				r.end,
				sp.first,
			)
			return
		}
		pl, _ := r.d.pre.of(ch, r.start, last)
		entries, pres = append(entries, ch), append(pres, pl)
		s.core.addUsers(users, &r.d.pre, ch, r.start, last)
	}
	if r.released = inFlight(entries); r.released != nil {
		r.d.done <- nil
		return
	}
	if s.rep != nil && slices.ContainsFunc(r.keys, s.rep.touches) {
		r.released = s.rep.released
		r.d.done <- nil
		return
	}
	var ends []Ends
	if !r.d.pre.missing {
		for i, ch := range entries {
			if e, ok := ch.ends(r.start, r.end, pres[i]); ok {
				s.addStamps(&r.d.pre, e.Left)
				s.addStamps(&r.d.pre, e.Right)
				ends = append(ends, e)
			}
		}
	}
	if r.d.pre.missing {
		r.d.done <- errMissing
		return
	}
	for i, ch := range entries {
		ch.claims = append(ch.claims, r.d.c)
		if pres[i] != nil {
			s.core.putBack(ch, pres[i].Segments)
		}
	}
	for key, records := range users {
		s.core.putBack(s.core.channels[key], records)
	}
	r.d.Ends, r.d.claimed = ends, entries
	r.d.done <- nil
}

// BeginDelete claims the time range from start to end of each of keys for a delete, in
// one step, and returns the durable pointers at the ends of the range of each key, from
// which the caller builds the cuts of the Tombstones. keys holds no key twice. Until
// the delete ends, a commit that reaches the range of a claimed key gets an error that
// wraps validate.ErrValidation, and a writer open whose claim reaches it waits, so the
// durable view of the range does not change. It returns a claim.HeldError of the key,
// and claims nothing, when the claim of a writer or another delete reaches the range of
// one of keys, or when the range of one of keys holds visible samples of a writer that
// are not durable. Otherwise, while another delete of one of keys is in flight, it
// claims nothing and waits for that delete to end, then checks again on the durable
// view that the delete leaves. It waits the same way for a Replace in flight of a
// segment whose key or clock is one of keys. A key that the state does not hold gets no
// claim. drops is the value of Drops when the caller read the channels of keys:
// BeginDelete returns an error that wraps channel.ErrNotFound, and claims nothing, when
// a later Drop took one of keys before the claim, on the first check or on a check
// after a wait.
func (s *State) BeginDelete(
	keys []uint32,
	drops uint64,
	start, end telem.TimeStamp,
) (*Delete, error) {
	return s.beginDelete(nil, keys, drops, start, end)
}

// BeginDelete is State.BeginDelete for a delete that w runs, such as the repair of a
// torn tail at a takeover: a claim of w does not refuse it.
func (w *Writer) BeginDelete(
	keys []uint32,
	drops uint64,
	start, end telem.TimeStamp,
) (*Delete, error) {
	return w.s.beginDelete(w, keys, drops, start, end)
}

func (s *State) beginDelete(
	own *Writer,
	keys []uint32,
	drops uint64,
	start, end telem.TimeStamp,
) (*Delete, error) {
	d := &Delete{
		s:    s,
		done: make(chan error, 1),
		c: &claim{
			start:    start,
			end:      end - 1,
			bounded:  true,
			released: make(chan struct{}),
		},
	}
	for {
		r := &beginDeleteRequest{
			d: d, own: own, keys: keys, drops: drops, start: start, end: end,
		}
		if err := s.preloaded(&d.pre, func() error {
			if err := s.enqueue(r); err != nil {
				return err
			}
			return wait(s, d.done)
		}); err != nil {
			return nil, err
		}
		if r.released == nil {
			return d, nil
		}
		select {
		case <-r.released:
		case <-s.exit:
		}
	}
}

type logDeleteRequest struct {
	d  *Delete
	ts []*log.Tombstone
}

func (r *logDeleteRequest) fail(err error) { r.d.done <- err }

func (r *logDeleteRequest) run(s *State) {
	if err := s.checkDelete(r.d, r.ts); err != nil || len(r.ts) == 0 {
		s.endDelete(r.d, err)
		return
	}
	var e log.Entry
	for _, t := range r.ts {
		e.Add(t)
	}
	r.d.logged = *r.ts[0]
	s.deletes = append(s.deletes, r.d)
	s.cfg.Append(&e)
}

// checkDelete checks each of ts, in order, with the rules that a durable Tombstone must
// pass after the Tombstones before it.
func (s *State) checkDelete(d *Delete, ts []*log.Tombstone) error {
	before := make(map[uint32][]*log.Tombstone, len(ts))
	for _, t := range ts {
		ch := s.core.channels[t.Key]
		if ch == nil || !slices.Contains(ch.claims, d.c) ||
			s.core.intents.Contains(t.Key) {
			return channel.Wrap(t.Key, channel.ErrNotFound)
		}
		if err := s.core.checkTombstone(t, before); err != nil {
			return err
		}
		before[t.Key] = append(before[t.Key], t)
	}
	return nil
}

// endDelete drops the claims of d, wakes each writer open and each BeginDelete that
// waits for them, and answers d with err.
func (s *State) endDelete(d *Delete, err error) {
	for _, ch := range d.claimed {
		ch.claims = slices.DeleteFunc(
			ch.claims,
			func(c *claim) bool { return c == d.c },
		)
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
		t, ok := rec.(*log.Tombstone)
		if !ok {
			continue
		}
		// A claim keeps a second delete of a key from the range of the first, so no two
		// deletes in flight log a Tombstone of one key from one start.
		i := slices.IndexFunc(s.deletes, func(d *Delete) bool {
			return d.logged.Key == t.Key && d.logged.Start == t.Start
		})
		if i >= 0 {
			d := s.deletes[i]
			s.deletes = slices.Delete(s.deletes, i, i+1)
			s.endDelete(d, err)
		}
	}
}

// Log checks ts, the Tombstones of d, in order, with the rules that a durable Tombstone
// must pass, each after the ones before it, and logs them in one entry. It ends d: it
// returns once the state applied the durable entry, or with the error of the log that
// refused it, and then drops the claims of d. With no Tombstone, it ends d at once. It
// returns an error that wraps channel.ErrNotFound when the key of a Tombstone went
// since BeginDelete, a ClockError when a key that ts leaves keeps a sample in the range
// of a clock that ts deletes, or an error that wraps ErrRefused for another rule that a
// Tombstone breaks. Then it logs nothing.
func (d *Delete) Log(ts []*log.Tombstone) error {
	if err := d.s.enqueue(&logDeleteRequest{d: d, ts: ts}); err != nil {
		return err
	}
	return wait(d.s, d.done)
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
