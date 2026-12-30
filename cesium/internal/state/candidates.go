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
	"maps"
	"slices"

	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Candidate is a segment that passes the candidate test of a rewrite.
type Candidate struct {
	// Key is the key whose samples the segment holds.
	Key uint32
	// Segment is the durable record of the segment.
	Segment Segment
	// Encodable is true for a candidate of encoding: as progressions when it is a
	// clock, or in packed blocks.
	Encodable bool
	// Reclaimable is true when a rewrite of the live samples frees more than the
	// threshold of the segment.
	Reclaimable bool
}

// candidacy is what a rewrite of a segment does. The zero value is no candidate.
type candidacy struct {
	// encodable is true for a raw segment without a Kept mark that has 2 blocks or more
	// live, of a type that a rewrite can encode.
	encodable bool
	// reclaimable is true when a rewrite of the live samples frees more than the
	// threshold of the segment.
	reclaimable bool
	// live is the number of live sample bytes, and pointers the number of pointers that
	// name them.
	live     int64
	pointers int
}

// records returns the bytes that the records of the segment and its pointers take in a
// head.
func (c candidacy) records() int64 {
	return segmentRecord + pointerRecord*int64(c.pointers)
}

// candidateSet holds the segments that pass the candidate test, by identity.
type candidateSet struct {
	byID map[uint64]candidacy
	// reclaims holds the reclaimable ones.
	reclaims set.Set[uint64]
	// queue holds the encodable ones, the next one to try first. One that stops being
	// encodable stays in it until it comes first.
	queue []uint64
	// byPointers holds the encodable ones by their number of pointers.
	byPointers map[int]set.Set[uint64]
	// waiting adds up the encodable ones.
	waiting Waiting
}

func newCandidateSet() candidateSet {
	return candidateSet{
		byID:       map[uint64]candidacy{},
		reclaims:   set.New[uint64](),
		byPointers: map[int]set.Set[uint64]{},
	}
}

// put gives segment id the candidacy to, or takes it out when to is zero.
func (s *candidateSet) put(id uint64, to candidacy) {
	was := s.byID[id]
	if to == was {
		return
	}
	if was.encodable {
		s.waiting.add(was, -1)
		same := s.byPointers[was.pointers].Remove(id)
		if len(same) == 0 {
			delete(s.byPointers, was.pointers)
		}
	}
	if to.encodable {
		s.waiting.add(to, 1)
		same, ok := s.byPointers[to.pointers]
		if !ok {
			same = set.New[uint64]()
			s.byPointers[to.pointers] = same
		}
		same.Add(id)
	}
	// Live bytes only fall and a Kept mark stays, so the queue holds each one once. The
	// exception is one whose pointers fell back under their limit, which can get a
	// second turn.
	if to.encodable && !was.encodable {
		s.queue = append(s.queue, id)
	}
	if to.reclaimable {
		s.reclaims.Add(id)
	} else {
		s.reclaims.Remove(id)
	}
	if to == (candidacy{}) {
		delete(s.byID, id)
	} else {
		s.byID[id] = to
	}
}

// Waiting adds up the candidates of encoding.
type Waiting struct {
	// Segments is the number of them.
	Segments int
	// Live is the size of their live samples, and Records that of their records, which
	// stay in the head while they wait.
	Live, Records telem.Size
}

// add adds c to w, or takes it out when sign is -1.
func (w *Waiting) add(c candidacy, sign int64) {
	w.Segments += int(sign)
	w.Live += telem.Size(sign * c.live)
	w.Records += telem.Size(sign * c.records())
}

// candidateOf returns segment id, which passes the candidate test.
func (c *core) candidateOf(id uint64) Candidate {
	seg, cand := c.segments[id], c.candidates.byID[id]
	return Candidate{
		Key:         seg.key,
		Segment:     seg.durable(),
		Encodable:   cand.encodable,
		Reclaimable: cand.reclaimable,
	}
}

// intended reports whether the key of segment id has a delete intent. Replace and Keep
// refuse such a segment.
func (c *core) intended(id uint64) bool {
	return c.intents.Contains(c.segments[id].key)
}

// Reclaimable returns the candidates whose rewrite frees enough space, in rising order
// of identity. It leaves out those of a key with a delete intent, which Replace
// refuses.
func (s *State) Reclaimable() ([]Candidate, error) {
	var found []Candidate
	err := s.ask(func() error {
		for _, id := range slices.Sorted(maps.Keys(s.core.candidates.reclaims)) {
			if !s.core.intended(id) {
				found = append(found, s.core.candidateOf(id))
			}
		}
		return nil
	})
	return found, err
}

// NextEncodable returns the candidate of encoding that waits longest since the last
// call that returned it, and false when there is none. It leaves out those of a key
// with a delete intent, which Replace and Keep refuse.
func (s *State) NextEncodable() (next Candidate, ok bool, err error) {
	err = s.ask(func() error {
		c := &s.core.candidates
		for range len(c.queue) {
			id := c.queue[0]
			c.queue = c.queue[1:]
			if !c.byID[id].encodable {
				continue
			}
			c.queue = append(c.queue, id)
			if !s.core.intended(id) {
				next, ok = s.core.candidateOf(id), true
				return nil
			}
		}
		return nil
	})
	return next, ok, err
}

// Waiting returns the totals of the candidates of encoding.
func (s *State) Waiting() (Waiting, error) {
	var w Waiting
	err := s.ask(func() error {
		w = s.core.candidates.waiting
		return nil
	})
	return w, err
}

// Excess returns candidates of encoding whose records take over bytes or more, the ones
// with the most pointers first, and at most n of them. The same state always gives the
// same ones. It leaves out those of a key with a delete intent, which Keep refuses.
func (s *State) Excess(over telem.Size, n int) ([]Candidate, error) {
	var found []Candidate
	err := s.ask(func() error {
		c := &s.core.candidates
		for _, count := range slices.Backward(slices.Sorted(maps.Keys(c.byPointers))) {
			same := c.byPointers[count]
			// The log gets a Kept for each, so the order of a map cannot choose them. A
			// sort of a large set takes long, and the queue soon meets n of them.
			ids := c.queue
			if len(same) <= n {
				ids = slices.Sorted(maps.Keys(same))
			}
			for _, id := range ids {
				if over <= 0 || len(found) == n {
					return nil
				}
				if same.Contains(id) && !s.core.intended(id) {
					over -= telem.Size(c.byID[id].records())
					found = append(found, s.core.candidateOf(id))
				}
			}
		}
		return nil
	})
	return found, err
}
