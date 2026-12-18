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
	// Parts and Kills are those of the published Channel of the key that the records
	// come from.
	Parts []Part
	Kills []Kill
	// Segments are the live records of the key in the parts of that Channel whose
	// pointers reach the time range of the step, in rising order of identity.
	Segments []Segment
	// order indexes Segments in time order across all stretches of a commit.
	order []ref
}

func (p *Preload) ordered() Channel {
	return Channel{sealed: p.Segments, order: p.order}
}

// Needs names the part records that a step needs: those of each of Keys, in rising
// order, whose pointers reach the stamps from First to Last.
type Needs struct {
	Keys        []uint32
	First, Last telem.TimeStamp
}

// preloads holds the part records that the steps of one call on the state read. The
// caller owns it, except while the owner runs a step of the call.
type preloads struct {
	// An ordered load supports time searches across the stretches of a write.
	ordered bool
	// loaded is in rising order of key. It holds the records from first to last.
	loaded      []Preload
	first, last telem.TimeStamp
	// needs names the part records that the last step needs. missing is true when
	// loaded lacks some of them.
	needs   Needs
	missing bool
}

// of returns the preload of c for a step that reads c from first to last, or nil when
// no part holds a record of c that can reach them. It returns false when p lacks the
// records, has them from older parts or kills of c, or loaded a range that does not
// hold first to last.
func (p *preloads) of(c *keyEntry, first, last telem.TimeStamp) (*Preload, bool) {
	if c.oldest == 0 || c.visSpan.last < first {
		return nil, true
	}
	// A load replaces every preload, so the step names the keys that it has too.
	p.needs.Keys = append(p.needs.Keys, c.key)
	p.needs.First, p.needs.Last = min(p.needs.First, first), max(p.needs.Last, last)
	i, found := slices.BinarySearchFunc(
		p.loaded,
		c.key,
		func(l Preload, key uint32) int { return cmp.Compare(l.Key, key) },
	)
	if !found || first < p.first || last > p.last ||
		!same(p.loaded[i].Parts, c.parts) || !same(p.loaded[i].Kills, c.kills) {
		p.missing = true
		return nil, false
	}
	return &p.loaded[i], true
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
	p.loaded = p.loaded[:0]
	p.first, p.last = telem.TimeStampMax, telem.TimeStampMin
	for {
		p.missing = false
		p.needs = Needs{
			Keys:  p.needs.Keys[:0],
			First: telem.TimeStampMax,
			Last:  telem.TimeStampMin,
		}
		if err := step(); !errors.Is(err, errMissing) {
			return err
		}
		slices.Sort(p.needs.Keys)
		p.needs.Keys = slices.Compact(p.needs.Keys)
		if s.cfg.Preload == nil {
			return refuse("no preload of key %d, which parts hold", p.needs.Keys[0])
		}
		var err error
		if p.loaded, err = s.cfg.Preload(p.loaded, p.needs); err != nil {
			return err
		}
		p.first, p.last = p.needs.First, p.needs.Last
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
