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
	"slices"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// errMissing is the error of a step that lacks part records that it needs. The step
// changed nothing.
var errMissing = errors.New("part records missing")

// Preload holds the part records of a key that Config.Preload reads before a step of
// the owner that needs them, since a step does no I/O.
type Preload struct {
	Key uint32
	// Parts and Kills are those of the published Channel of the key that Segments come
	// from.
	Parts []Part
	Kills []Kill
	// Segments are the live records of the key in the parts of that Channel whose
	// pointers reach the time range of the step, in rising order of identity.
	Segments []Segment
	// With Neighbors, Before and After hold the nearest live pointers outside the
	// range. Earlier and Later mark sides with unsearched parts. AfterOnly skips
	// parts before the range until a pointer after it can continue a stretch.
	Neighbors, AfterOnly bool
	Before, After        Pointer
	Earlier, Later       bool
	// The retained pointers bounded the search at Lower and Upper. A later step
	// must check these bounds again before it uses the result.
	Lower, Upper telem.TimeStamp
	// UserParts are the parts of the State that Users come from, or nil when the step
	// needs no users of the key.
	UserParts []Part
	// Users are the live records of other keys in UserParts that name the key as their
	// clock and whose pointers reach the time range of the step. The kills of their
	// keys can name some of them.
	Users []User
	// order indexes Segments in time order across all stretches of a commit.
	order []ref
}

func (p *Preload) ordered() Channel {
	return Channel{sealed: p.Segments, order: p.order}
}

// User is a record in a part of a key that names another key as its clock.
type User struct {
	Key     uint32
	Segment Segment
}

// Needs names the part records that a step needs: those of each of Keys, and those of
// the users of each of Users, whose pointers reach the stamps from First to Last. Both
// are in rising order, and Keys holds each of Users.
type Needs struct {
	Keys, Users []uint32
	// Neighbors names the keys to check for a gap. Previous names those that need
	// records from earlier parts too.
	Neighbors, Previous []uint32
	First, Last         telem.TimeStamp
}

// preloads holds the part records that the steps of one call on the state read. The
// caller owns it, except while the owner runs a step of the call.
type preloads struct {
	// An ordered load supports time searches across the stretches of a write.
	ordered bool
	// loaded is in rising order of key.
	loaded []Preload
	// covered is the time range that loaded covers.
	covered span
	// needs names the part records that the last step needs. missing is true when
	// loaded lacks some of them.
	needs   Needs
	missing bool
}

// need adds key, which a step reads from first to last, to the needs of p. It returns
// the preload of key, or nil when the last load does not cover the needs.
func (p *preloads) need(key uint32, first, last telem.TimeStamp) *Preload {
	// A load replaces every preload, so the step names the keys that it has too.
	p.needs.Keys = append(p.needs.Keys, key)
	p.needs.First, p.needs.Last = min(p.needs.First, first), max(p.needs.Last, last)
	if first < p.covered.first || p.covered.last < last {
		return nil
	}
	i, found := slices.BinarySearchFunc(
		p.loaded,
		key,
		func(l Preload, key uint32) int { return cmp.Compare(l.Key, key) },
	)
	if !found {
		return nil
	}
	return &p.loaded[i]
}

// of returns the preload of c for a step that reads c from first to last, or nil when
// no part holds a record of c that can reach them. It returns false when p lacks the
// records, or has them from older parts or kills of c.
func (p *preloads) of(c *keyEntry, first, last telem.TimeStamp) (*Preload, bool) {
	if c.oldest == 0 || c.last() < first {
		return nil, true
	}
	l := p.need(c.key, first, last)
	if l == nil || !same(l.Parts, c.parts) || !same(l.Kills, c.kills) {
		p.missing = true
		return nil, false
	}
	return l, true
}

// addUsers adds to users, by key, the live records in the parts of the last head that
// use the stamps of ch from first to last. It adds none, and sets p.missing, when p
// lacks them or has them from the parts of an older head.
func (c *core) addUsers(
	users map[uint32][]Segment,
	p *preloads,
	ch *keyEntry,
	first, last telem.TimeStamp,
) {
	parts := c.headParts()
	if len(parts) == 0 || ch.last() < first || !ch.mayTime() {
		return
	}
	if ch.oldest == 0 &&
		(ch.visSpan.first > ch.visSpan.last || last < ch.visSpan.first) {
		return
	}
	p.needs.Users = append(p.needs.Users, ch.key)
	l := p.need(ch.key, first, last)
	if l == nil || !same(l.UserParts, parts) {
		p.missing = true
		return
	}
	for _, u := range l.Users {
		// A key that a Drop took out has no part range, also once a writer creates it
		// again.
		if user := c.channels[u.Key]; user != nil && user.inParts(u.Segment) {
			users[u.Key] = append(users[u.Key], u.Segment)
		}
	}
}

// mayTime reports whether a record can use the stamps of c. A clock times its own
// segments, so a key with a visible segment on another clock is not one.
func (c *keyEntry) mayTime() bool {
	return len(c.clocks) == 0 || slices.Contains(c.clocks, c.key)
}

// inParts reports whether record, which its part does not mark dead, is live in c: the
// part range of c holds its part, and no kill of c names it. A Drop takes the range.
func (c *keyEntry) inParts(record Segment) bool {
	return c.oldest != 0 && c.oldest <= record.Part && record.Part <= c.newest &&
		!slices.ContainsFunc(
			c.kills,
			func(k Kill) bool { return k.Segment == record.ID },
		)
}

// overlaps returns the first visible pointer of c that shares a stamp with the range
// from first to last, and false when there is none or when p lacks the records of c.
func (p *preloads) overlaps(c *keyEntry, first, last telem.TimeStamp) (Pointer, bool) {
	l, ok := p.of(c, first, last)
	if !ok {
		return Pointer{}, false
	}
	if ptr, hit := c.overlaps(first, last, false, l); hit || c.last() < first {
		return ptr, hit
	}
	var before, afterGap Pointer
	i := after(c.order, last)
	if i > 0 {
		before = c.visible(c.order[i-1])
	}
	if i < len(c.order) {
		afterGap = c.visible(c.order[i])
	}
	if l != nil {
		if !l.Neighbors && (l.Earlier || l.Later) &&
			(l.Earlier || before.Samples != 0) && (l.Later || afterGap.Samples != 0) {
			p.missing = true
			p.needs.Neighbors = append(p.needs.Neighbors, c.key)
			return Pointer{}, false
		}
		before, afterGap = l.nearest(first, last, before, afterGap)
		if l.Neighbors && l.Later &&
			(afterGap.Samples == 0 || afterGap.First > l.Upper) {
			p.missing = true
			p.needs.Neighbors = append(p.needs.Neighbors, c.key)
			return Pointer{}, false
		}
		if l.Neighbors && l.Earlier && afterGap.Alignment.SampleIndex() != 0 &&
			(l.AfterOnly || before.Samples == 0 || before.Last < l.Lower) {
			p.missing = true
			p.needs.Neighbors = append(p.needs.Neighbors, c.key)
			p.needs.Previous = append(p.needs.Previous, c.key)
			return Pointer{}, false
		}
	}
	if before.Samples == 0 || afterGap.Samples == 0 ||
		!afterGap.Follows(before) {
		return Pointer{}, false
	}
	afterGap.First = before.Last + 1
	return afterGap, true
}

// next returns the first stamp of the first visible pointer of c that starts after
// last, or telem.TimeStampMax when there is none or when p lacks the records of c. No
// pointer of c shares a stamp with the range from first to last.
func (p *preloads) next(c *keyEntry, first, last telem.TimeStamp) telem.TimeStamp {
	l, ok := p.of(c, first, last)
	if !ok {
		return telem.TimeStampMax
	}
	var next Pointer
	if i := after(c.order, last); i < len(c.order) {
		next = c.visible(c.order[i])
	}
	if l != nil {
		_, next = l.nearest(first, last, Pointer{}, next)
		if l.Later && (!l.Neighbors || next.Samples == 0 || next.First > l.Upper) {
			p.missing = true
			p.needs.Neighbors = append(p.needs.Neighbors, c.key)
			return telem.TimeStampMax
		}
	}
	if next.Samples == 0 {
		return telem.TimeStampMax
	}
	return next.First
}

// newest returns the last visible pointer of c, and false when it ends before first,
// when c has none, or when p lacks the records of c.
func (p *preloads) newest(c *keyEntry, first telem.TimeStamp) (Pointer, bool) {
	l, ok := p.of(c, first, telem.TimeStampMax)
	if !ok {
		return Pointer{}, false
	}
	var newest Pointer
	if n := len(c.order); n > 0 {
		newest = c.visible(c.order[n-1])
	}
	if l != nil && len(l.order) > 0 {
		parts := l.ordered()
		_, ptr := parts.pointer(len(parts.order) - 1)
		if newest.Samples == 0 || ptr.Last > newest.Last {
			newest = ptr
		}
	}
	return newest, newest.Samples != 0 && newest.Last >= first
}

// A step can check a smaller range than the load, or use it again before Next. The
// records that reached the load can then supply either neighbor.
func (p *Preload) nearest(
	first, last telem.TimeStamp,
	before, after Pointer,
) (Pointer, Pointer) {
	add := func(ptr Pointer) {
		if ptr.Last < first && (before.Samples == 0 || ptr.Last > before.Last) {
			before = ptr
		}
		if ptr.First > last && (after.Samples == 0 || ptr.First < after.First) {
			after = ptr
		}
	}
	if p.Before.Samples != 0 {
		add(p.Before)
	}
	if p.After.Samples != 0 {
		add(p.After)
	}
	parts := p.ordered()
	i := parts.SearchGE(first)
	if i > 0 {
		_, ptr := parts.pointer(i - 1)
		add(ptr)
	}
	if i < len(parts.order) {
		_, ptr := parts.pointer(i)
		add(ptr)
	}
	return before, after
}

// preloaded runs step, which waits for a step of the owner that reads p. While step
// returns errMissing, it loads the records that the step named and runs step again.
func (s *State) preloaded(p *preloads, step func() error) error {
	p.loaded = p.loaded[:0]
	p.covered = noSpan()
	p.needs.Neighbors = p.needs.Neighbors[:0]
	p.needs.Previous = p.needs.Previous[:0]
	for {
		p.missing = false
		p.needs = Needs{
			Neighbors: p.needs.Neighbors,
			Previous:  p.needs.Previous,
			Keys:      p.needs.Keys[:0],
			Users:     p.needs.Users[:0],
			First:     telem.TimeStampMax,
			Last:      telem.TimeStampMin,
		}
		if err := step(); !errors.Is(err, errMissing) {
			return err
		}
		slices.Sort(p.needs.Keys)
		p.needs.Keys = slices.Compact(p.needs.Keys)
		slices.Sort(p.needs.Users)
		slices.Sort(p.needs.Neighbors)
		p.needs.Neighbors = slices.Compact(p.needs.Neighbors)
		slices.Sort(p.needs.Previous)
		p.needs.Previous = slices.Compact(p.needs.Previous)
		if s.cfg.Preload == nil {
			return refuse("no preload of key %d, which parts hold", p.needs.Keys[0])
		}
		var err error
		if p.loaded, err = s.cfg.Preload(p.loaded, p.needs); err != nil {
			return err
		}
		p.covered = span{first: p.needs.First, last: p.needs.Last}
		if !p.ordered {
			continue
		}
		for i := range p.loaded {
			l := &p.loaded[i]
			l.order = l.order[:0]
			for j := range l.Segments {
				l.order = appendRefs(l.order, &l.Segments[j], 0)
			}
			sortRefs(l.order)
		}
	}
}

// same reports whether a and b are the same list: of one length, and empty or on one
// array. The owner gives a key a new list of parts or kills at each change, except for
// an append to its kills, which grows their length.
func same[T any](a, b []T) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// stored yields each segment of c with its durable pointers. With pre, the records of
// pre stand for the segments that a part holds.
func (c *keyEntry) stored(pre *Preload) iter.Seq2[Segment, Pointers] {
	return func(yield func(Segment, Pointers) bool) {
		for _, seg := range c.segs {
			if (pre == nil || seg.vis.Part == 0) &&
				!yield(seg.vis, seg.dur.pointers) {
				return
			}
		}
		if pre == nil {
			return
		}
		for _, seg := range pre.Segments {
			if !yield(seg, seg.Pointers) {
				return
			}
		}
	}
}

// putBack adds to c each of records, live records of ch in parts, that c does not hold,
// with its part, so that a Tombstone can cut it and checkClock finds it. It publishes
// nothing, since a reader takes a record with a part from that part.
func (c *core) putBack(ch *keyEntry, records []Segment) {
	added := false
	for _, seg := range records {
		if c.segments[seg.ID] != nil {
			continue
		}
		s := storedEntry(ch.key, seg)
		c.addSegment(s)
		i, _ := slices.BinarySearchFunc(ch.segs, seg.ID, byID)
		ch.segs = slices.Insert(ch.segs, i, s)
		added = true
	}
	if added {
		ch.split()
		ch.respan()
	}
}
