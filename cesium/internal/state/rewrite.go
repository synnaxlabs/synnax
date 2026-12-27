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

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
)

// ErrStale is returned by Replace, Encode, Keep, and Check when the segment changed
// after the read of its samples, or when a delete or a Drop may change it before the
// entry applies. A Check also returns it when the segment no longer reaches the last
// stamp that the check read.
var ErrStale = errors.New("segment changed during its read")

// ErrNotLogged marks the error of a Replace, an Encode, or a Keep whose entry the log
// refused and does not hold, so no open applies it.
var ErrNotLogged = errors.New("the log does not hold the entry")

// Candidate is a segment that passes the candidate test of a rewrite.
type Candidate struct {
	// Key is the key whose samples the segment holds.
	Key uint32
	// Segment is the durable record of the segment.
	Segment Segment
	// Encodable is true for a candidate of encoding as progressions.
	Encodable bool
	// Reclaimable is true when a rewrite of the live bytes, padded to whole blocks,
	// frees more than the threshold of the length of the segment.
	Reclaimable bool
}

// Candidates returns the segments that pass the candidate test of a rewrite, in rising
// order of identity. It leaves out the segments of a key with a delete intent, since
// Replace refuses them.
func (s *State) Candidates() ([]Candidate, error) {
	var found []Candidate
	err := s.ask(func() error {
		found = s.core.listCandidates()
		return nil
	})
	return found, err
}

func (c *core) listCandidates() []Candidate {
	ids := slices.Sorted(maps.Keys(c.candidates))
	found := make([]Candidate, 0, len(ids))
	for _, id := range ids {
		seg := c.segments[id]
		if c.intents.Contains(seg.key) {
			continue
		}
		rec := seg.vis
		rec.Pointers = seg.dur.pointers
		rec.Length, rec.TailCRC = seg.dur.length, seg.dur.tailCRC
		found = append(found, Candidate{
			Key:         seg.key,
			Segment:     rec,
			Encodable:   c.candidates[id].encodable,
			Reclaimable: c.candidates[id].reclaimable,
		})
	}
	return found
}

type idRequest struct {
	id   uint64
	done chan error
}

func (r *idRequest) fail(err error) { r.done <- err }

func (r *idRequest) run(s *State) {
	if s.nextID >= s.core.limits.Segments {
		s.park(r)
		return
	}
	r.id = s.nextID
	s.nextID++
	s.reserveAhead()
	r.done <- nil
}

// NewID gives out the identity of the new segment of a rewrite. It waits for a durable
// Reserve when every reserved identity is given out.
func (s *State) NewID() (uint64, error) {
	r := &idRequest{done: make(chan error, 1)}
	if err := s.enqueue(r); err != nil {
		return 0, err
	}
	if err := wait(s, r.done); err != nil {
		return 0, err
	}
	return r.id, nil
}

// replacing is the Replace or the Kept that the owner appended and has yet to see
// applied or refused.
type replacing struct {
	old        uint64
	key, clock uint32
	done       chan error
	// released closes once the Replace applies or fails, which wakes each BeginDelete
	// of key or clock that waits for it.
	released chan struct{}
}

func (r *replacing) touches(key uint32) bool { return key == r.key || key == r.clock }

type replaceRequest struct {
	key uint32
	r   *log.Replace
	pre preloads
	// encoded is true for a copy of version 2.
	encoded bool
	done    chan error
}

func (r *replaceRequest) fail(err error) { r.done <- err }

func (r *replaceRequest) run(s *State) {
	if s.core.putBackReplaced(r.key, r.r, &r.pre); r.pre.missing {
		r.done <- errMissing
		return
	}
	old := s.core.segments[r.r.Old]
	if err := s.checkReplace(old, r.r, r.encoded); err != nil {
		r.done <- err
		return
	}
	s.rep = &replacing{
		old:      r.r.Old,
		key:      old.key,
		clock:    old.vis.Clock,
		done:     r.done,
		released: make(chan struct{}),
	}
	version := old.vis.Version
	switch {
	case r.encoded:
		version = progressionVersion
	case version == 0:
		version = s.core.version(old.vis.DataType)
	}
	var e log.Entry
	e.Add(&log.Create{
		Segment:  r.r.New,
		Key:      old.key,
		Clock:    old.vis.Clock,
		Version:  version,
		DataType: old.vis.DataType,
	})
	e.Add(r.r)
	s.cfg.Append(&e)
}

// checkReplace returns an error that wraps ErrStale when the durable pointers of old
// differ from the copy of r, when a delete of the key or the clock of old is in flight,
// or when the key of old has a delete intent, whose Drop may come first in the log. A
// copy of version 2 needs old to be a candidate of encoding.
func (s *State) checkReplace(old *segEntry, r *log.Replace, encoded bool) error {
	cand := s.core.candidates[r.Old]
	if old != nil && cand == (candidacy{}) {
		cand = s.core.oldCandidacy(old.key, &old.vis)
	}
	switch {
	case s.rep != nil:
		return errors.Newf(
			"replace of segment %d while the replace of segment %d is in flight",
			r.Old,
			s.rep.old,
		)
	case old == nil || !copied(old.dur.pointers, r.Pointers):
		return errors.Wrapf(ErrStale, "segment %d changed after its copy", r.Old)
	case cand == (candidacy{}):
		return errors.Newf(
			"replace of segment %d, which is no candidate of a rewrite",
			r.Old,
		)
	case encoded && !cand.encodable:
		return errors.Newf(
			"replace of segment %d by progressions, which is no candidate of "+
				"encoding",
			r.Old,
		)
	}
	return s.checkReaders(old)
}

type keepRequest struct {
	// segment is the durable record whose samples the try read.
	segment Segment
	done    chan error
}

func (r *keepRequest) fail(err error) { r.done <- err }

func (r *keepRequest) run(s *State) {
	seg := s.core.segments[r.segment.ID]
	if err := s.checkKeep(seg, r.segment); err != nil {
		r.done <- err
		return
	}
	s.rep = &replacing{
		old:      r.segment.ID,
		key:      seg.key,
		clock:    seg.vis.Clock,
		done:     r.done,
		released: make(chan struct{}),
	}
	var e log.Entry
	e.Add(&log.Kept{Segment: r.segment.ID})
	s.cfg.Append(&e)
}

// checkKeep returns an error that wraps ErrStale when seg, the segment of tried, is no
// longer a candidate of encoding, when its durable pointers differ from those of tried,
// or when checkReaders refuses it.
func (s *State) checkKeep(seg *segEntry, tried Segment) error {
	switch {
	case s.rep != nil:
		return errors.Newf(
			"kept of segment %d while the rewrite of segment %d is in flight",
			tried.ID,
			s.rep.old,
		)
	case !s.core.candidates[tried.ID].encodable:
		return errors.Wrapf(
			ErrStale,
			"segment %d is no candidate of encoding",
			tried.ID,
		)
	case !seg.dur.pointers.equal(tried.Pointers):
		return errors.Wrapf(ErrStale, "segment %d changed during its try", tried.ID)
	}
	return s.checkReaders(seg)
}

// checkReaders returns an error that wraps ErrStale when the key of old has a delete
// intent, whose Drop may come first in the log, or a delete of the key or the clock of
// old is in flight.
func (s *State) checkReaders(old *segEntry) error {
	if s.core.intents.Contains(old.key) {
		return errors.Wrapf(ErrStale, "key %d of segment %d has a delete intent",
			old.key, old.vis.ID)
	}
	for _, key := range [2]uint32{old.key, old.vis.Clock} {
		ch := s.core.channels[key]
		if ch == nil {
			continue
		}
		if inFlight([]*keyEntry{ch}) != nil {
			return errors.Wrapf(ErrStale, "a delete of key %d is in flight", key)
		}
	}
	return nil
}

// Replace checks r, the Replace of a sealed segment of key by the copy of its durable
// pointers in a new segment from NewID, then logs a Create of the new segment and r in
// one entry. The old segment is one of Candidates or an OldCandidate, whose record
// Replace puts back when only a part holds it. It returns once the state applies the
// entry, or with the error of the log that refused it, marked with ErrNotLogged unless
// the log can hold the entry. It returns an error that wraps ErrStale, and logs
// nothing, when the durable pointers of the old segment differ from those of r, when a
// delete of its key or its clock is in flight, or when its key has a delete intent.
// Until the entry applies or fails, BeginDelete of the key or the clock waits. The
// caller runs one Replace, Encode, or Keep at a time.
func (s *State) Replace(key uint32, r *log.Replace) error {
	return s.replace(&replaceRequest{key: key, r: r, done: make(chan error, 1)})
}

// Encode is Replace for a new segment of version 2 that holds the stamps of a candidate
// of encoding as progressions. Its pointers keep the offsets of raw stamps.
func (s *State) Encode(key uint32, r *log.Replace) error {
	return s.replace(&replaceRequest{
		key:     key,
		r:       r,
		encoded: true,
		done:    make(chan error, 1),
	})
}

func (s *State) replace(req *replaceRequest) error {
	return s.preloaded(&req.pre, func() error {
		if err := s.enqueue(req); err != nil {
			return err
		}
		return wait(s, req.done)
	})
}

// Keep checks that segment, the durable record of a Candidate, is a candidate of
// encoding, then logs a Kept of it, for a try that did not encode it in half of its
// live bytes. It returns once the state applies the entry, or with the error of the log
// that refused it. It returns an error that wraps ErrStale, and logs nothing, when the
// segment is no candidate of encoding, when its durable pointers differ from those of
// segment, when a delete of its key is in flight, or when its key has a delete intent.
// Until the entry applies or fails, BeginDelete of the key waits. The caller runs one
// Replace, Encode, or Keep at a time.
func (s *State) Keep(segment Segment) error {
	req := &keepRequest{segment: segment, done: make(chan error, 1)}
	if err := s.enqueue(req); err != nil {
		return err
	}
	return wait(s, req.done)
}

// endReplace ends the Replace or the Kept in flight with err when records, an entry
// that the log made durable or refused, hold it.
func (s *State) endReplace(records []log.Record, err error) {
	if s.rep == nil {
		return
	}
	if !errors.Is(err, log.ErrSyncFailed) {
		err = errors.Mark(err, ErrNotLogged)
	}
	for _, rec := range records {
		if rewrites(rec, s.rep.old) {
			rep := s.rep
			s.rep = nil
			close(rep.released)
			rep.done <- err
			return
		}
	}
}

// rewrites reports whether rec is the Replace or the Kept of segment.
func rewrites(rec log.Record, segment uint64) bool {
	switch rec := rec.(type) {
	case *log.Replace:
		return rec.Old == segment
	case *log.Kept:
		return rec.Segment == segment
	}
	return false
}
