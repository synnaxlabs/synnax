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

// ErrStale is returned by Replace when the old segment changed after its copy, or when
// a delete or a Drop may change it before the Replace applies.
var ErrStale = errors.New("segment changed during its rewrite")

// ErrNotLogged marks the error of a Replace whose entry the log refused and does not
// hold, so no open applies it.
var ErrNotLogged = errors.New("the log does not hold the entry")

// Candidate is a segment that passes the candidate test of a rewrite.
type Candidate struct {
	// Key is the key whose samples the segment holds.
	Key uint32
	// Segment is the durable record of the segment.
	Segment Segment
}

type candidatesRequest struct {
	candidates []Candidate
	done       chan error
}

func (r *candidatesRequest) fail(err error) { r.done <- err }

func (r *candidatesRequest) run(s *State) {
	ids := slices.Sorted(maps.Keys(s.core.candidates))
	r.candidates = make([]Candidate, 0, len(ids))
	for _, id := range ids {
		seg := s.core.segments[id]
		if s.core.intents.Contains(seg.key) {
			continue
		}
		rec := seg.vis
		rec.Pointers = seg.dur.pointers
		rec.Length, rec.TailCRC = seg.dur.length, seg.dur.tailCRC
		r.candidates = append(r.candidates, Candidate{Key: seg.key, Segment: rec})
	}
	r.done <- nil
}

// Candidates returns the segments that pass the candidate test of a rewrite, in rising
// order of identity. It leaves out the segments of a key with a delete intent, since
// Replace refuses them.
func (s *State) Candidates() ([]Candidate, error) {
	r := &candidatesRequest{done: make(chan error, 1)}
	if err := s.enqueue(r); err != nil {
		return nil, err
	}
	if err := wait(s, r.done); err != nil {
		return nil, err
	}
	return r.candidates, nil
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

// replacing is the Replace that the owner appended and has yet to see applied or
// refused.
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
	r    *log.Replace
	done chan error
}

func (r *replaceRequest) fail(err error) { r.done <- err }

func (r *replaceRequest) run(s *State) {
	old := s.core.segments[r.r.Old]
	if err := s.checkReplace(old, r.r); err != nil {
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
	var e log.Entry
	e.Add(&log.Create{
		Segment:  r.r.New,
		Key:      old.key,
		Clock:    old.vis.Clock,
		Version:  old.vis.Version,
		DataType: old.vis.DataType,
	})
	e.Add(r.r)
	s.cfg.Append(&e)
}

// checkReplace returns an error that wraps ErrStale when the durable pointers of old
// differ from the copy of r, when a delete of the key or the clock of old is in flight,
// or when the key of old has a delete intent, whose Drop may come first in the log.
func (s *State) checkReplace(old *segEntry, r *log.Replace) error {
	switch {
	case s.rep != nil:
		return errors.Newf(
			"replace of segment %d while the replace of segment %d is in flight",
			r.Old,
			s.rep.old,
		)
	case old == nil || !copied(old.dur.pointers, r.Pointers):
		return errors.Wrapf(ErrStale, "segment %d changed after its copy", r.Old)
	case s.core.intents.Contains(old.key):
		return errors.Wrapf(ErrStale, "key %d of segment %d has a delete intent",
			old.key, r.Old)
	case !s.core.candidates.Contains(r.Old):
		return errors.Newf(
			"replace of segment %d, which is no candidate of a rewrite",
			r.Old,
		)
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

// Replace checks r, the Replace of a sealed segment by the copy of its durable pointers
// in a new segment from NewID, then logs a Create of the new segment and r in one
// entry. It returns once the state applies the entry, or with the error of the log that
// refused it, marked with ErrNotLogged unless the log can hold the entry. It returns an
// error that wraps ErrStale, and logs nothing, when the
// durable pointers of the old segment differ from those of r, when a delete of its key
// or its clock is in flight, or when its key has a delete intent. Until the entry
// applies or fails, BeginDelete of the key or the clock waits. The caller runs one
// Replace at a time.
func (s *State) Replace(r *log.Replace) error {
	req := &replaceRequest{r: r, done: make(chan error, 1)}
	if err := s.enqueue(req); err != nil {
		return err
	}
	return wait(s, req.done)
}

// endReplace ends the Replace in flight with err when records, an entry that the log
// made durable or refused, hold it.
func (s *State) endReplace(records []log.Record, err error) {
	if s.rep == nil {
		return
	}
	if !errors.Is(err, log.ErrSyncFailed) {
		err = errors.Mark(err, ErrNotLogged)
	}
	for _, rec := range records {
		if r, ok := rec.(*log.Replace); ok && r.Old == s.rep.old {
			rep := s.rep
			s.rep = nil
			close(rep.released)
			rep.done <- err
			return
		}
	}
}
