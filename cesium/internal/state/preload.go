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
	// Next is a stamp after that range, or zero. No other live record of the key in
	// those parts has a pointer between the two, so Segments also serve a later step
	// that ends before Next. It does not cover Users, which a delete reads over one
	// range alone.
	Next telem.TimeStamp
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
	First, Last telem.TimeStamp
}

// preloads holds the part records that the steps of calls on the state read. It keeps
// them from one call to the next, since a writer often commits again before the next
// stored pointer. The caller owns it, except while the owner runs a step of a call.
type preloads struct {
	// An ordered load supports time searches across the stretches of a write.
	ordered bool
	// loaded is in rising order of key.
	loaded []Preload
	// covered is the time range that the last load was for.
	covered span
	// needs names the part records that the last step needs. missing is true when
	// loaded lacks some of them.
	needs   Needs
	missing bool
}

// need adds key, which a step reads from first to last, to the needs of p. It returns
// the preload of key, or nil when the last load does not cover that range.
func (p *preloads) need(key uint32, first, last telem.TimeStamp) *Preload {
	// A load replaces every preload, so the step names the keys that it has too.
	p.needs.Keys = append(p.needs.Keys, key)
	p.needs.First, p.needs.Last = min(p.needs.First, first), max(p.needs.Last, last)
	i, found := slices.BinarySearchFunc(
		p.loaded,
		key,
		func(l Preload, key uint32) int { return cmp.Compare(l.Key, key) },
	)
	if !found {
		return nil
	}
	l := &p.loaded[i]
	if first < p.covered.first || p.covered.last < last && l.Next <= last {
		return nil
	}
	return l
}

// of returns the preload of c for a step that reads c from first to last, or nil when
// no part holds a record of c that can reach them. It returns false when p lacks the
// records, or has them from older parts or kills of c.
func (p *preloads) of(c *keyEntry, first, last telem.TimeStamp) (*Preload, bool) {
	if c.oldest == 0 || c.visSpan.last < first {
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
	if len(parts) == 0 || ch.visSpan.last < first {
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
		user := c.channels[u.Key]
		if user != nil && user.oldest != 0 && !slices.ContainsFunc(
			user.kills,
			func(k Kill) bool { return k.Segment == u.Segment.ID },
		) {
			users[u.Key] = append(users[u.Key], u.Segment)
		}
	}
}

// overlaps returns the first visible pointer of c that shares a stamp with the range
// from first to last, and false when there is none or when p lacks the records of c.
func (p *preloads) overlaps(c *keyEntry, first, last telem.TimeStamp) (Pointer, bool) {
	l, ok := p.of(c, first, last)
	if !ok {
		return Pointer{}, false
	}
	return c.overlaps(first, last, false, l)
}

// preloaded runs step, which waits for a step of the owner that reads p. While step
// returns errMissing, it loads the records that the step named and runs step again.
func (s *State) preloaded(p *preloads, step func() error) error {
	for {
		p.missing = false
		p.needs = Needs{
			Keys:  p.needs.Keys[:0],
			Users: p.needs.Users[:0],
			First: telem.TimeStampMax,
			Last:  telem.TimeStampMin,
		}
		if err := step(); !errors.Is(err, errMissing) {
			return err
		}
		slices.Sort(p.needs.Keys)
		p.needs.Keys = slices.Compact(p.needs.Keys)
		slices.Sort(p.needs.Users)
		if s.cfg.Preload == nil {
			return refuse("no preload of key %d, which parts hold", p.needs.Keys[0])
		}
		var err error
		if p.loaded, err = s.cfg.Preload(p.loaded, p.needs); err != nil {
			p.loaded = p.loaded[:0]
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
