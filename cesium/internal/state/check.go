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
	"slices"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// ErrStale is returned by Check when the segment no longer reaches the last stamp that
// the check read, or when a delete or a Drop may change the segment before the Check
// applies.
var ErrStale = errors.New("segment changed during its check")

// checking is the Check that the owner appended and has yet to see applied or refused.
// The state holds at most one Check in flight.
type checking struct {
	segment    uint64
	key, clock uint32
	done       chan error
	// released closes once the Check applies or fails, which wakes each BeginDelete of
	// key or clock, and each Check, that waits for it.
	released chan struct{}
}

func (c *checking) touches(key uint32) bool { return key == c.key || key == c.clock }

type checkRequest struct {
	r    *log.Check
	pre  preloads
	done chan error
	// released is that of the Check in flight that the request waits for, or nil once
	// the request ran.
	released <-chan struct{}
}

func (r *checkRequest) fail(err error) { r.done <- err }

func (r *checkRequest) run(s *State) {
	if s.chk != nil {
		r.released = s.chk.released
		r.done <- nil
		return
	}
	r.released = nil
	if s.core.putBackCheck(r.r, &r.pre); r.pre.missing {
		r.done <- errMissing
		return
	}
	seg := s.core.segments[r.r.Segment]
	if err := s.checkCheck(seg, r.r); err != nil {
		r.done <- err
		return
	}
	s.chk = &checking{
		segment:  r.r.Segment,
		key:      seg.key,
		clock:    seg.vis.Clock,
		done:     r.done,
		released: make(chan struct{}),
	}
	var e log.Entry
	e.Add(r.r)
	s.cfg.Append(&e)
}

// checkCheck returns an error that wraps ErrStale when the state no longer holds seg,
// the segment of r, when seg no longer reaches r.At, where a replay looks for it, when
// the key of seg has a delete intent, or when the claim of a delete of the key reaches
// seg, so that a Tombstone may take seg out before r applies. It returns an error that
// wraps ErrRefused when r breaks a rule of a Check.
func (s *State) checkCheck(seg *segEntry, r *log.Check) error {
	if seg == nil || !seg.dur.created {
		return errors.Wrapf(ErrStale, "segment %d is not live", r.Segment)
	}
	if err := s.core.checkCheck(r); err != nil {
		return err
	}
	if at := telem.TimeStamp(r.At); !seg.dur.span.overlaps(at, at) {
		return errors.Wrapf(
			ErrStale,
			"segment %d no longer reaches %d",
			r.Segment,
			r.At,
		)
	}
	if s.core.intents.Contains(seg.key) {
		return errors.Wrapf(
			ErrStale,
			"key %d of segment %d has a delete intent",
			seg.key,
			r.Segment,
		)
	}
	if slices.ContainsFunc(s.core.channels[seg.key].claims, func(cl *claim) bool {
		return cl.w == nil && cl.reaches(seg.dur.span.first, seg.dur.span.last)
	}) {
		return errors.Wrapf(
			ErrStale,
			"a delete of key %d reaches segment %d",
			seg.key,
			r.Segment,
		)
	}
	return nil
}

// Check checks r, the Check of a sealed version 0 segment whose check file is durable,
// then logs r in its own entry. When only a part holds the segment, the live record of
// the key of r at r.At must be the segment, and Check puts that record back. It returns
// once the state applies the entry, or with the error of the log that refused it. It
// returns an error that wraps ErrStale, and logs nothing, when neither the state nor
// that record holds the segment, when the segment no longer reaches r.At, when its key
// has a delete intent, or when the claim of a delete of its key reaches it. It returns
// an error that wraps ErrRefused, and logs nothing, when the segment is not an
// unchecked version 0 segment of the key of r. While a Check is in flight, it waits
// until that one applies or fails, then checks r. Until the entry applies or fails,
// BeginDelete of the key or the clock of the segment waits, and a Parted keeps the
// segment.
func (s *State) Check(r *log.Check) error {
	req := &checkRequest{r: r, done: make(chan error, 1)}
	for {
		if err := s.preloaded(&req.pre, func() error {
			if err := s.enqueue(req); err != nil {
				return err
			}
			return wait(s, req.done)
		}); err != nil || req.released == nil {
			return err
		}
		select {
		case <-req.released:
		case <-s.exit:
		}
	}
}

// endCheck ends the Check in flight with err when records, an entry that the log made
// durable or refused, hold it.
func (s *State) endCheck(records []log.Record, err error) {
	if s.chk == nil {
		return
	}
	for _, rec := range records {
		if c, ok := rec.(*log.Check); ok && c.Segment == s.chk.segment {
			chk := s.chk
			s.chk = nil
			close(chk.released)
			chk.done <- err
			return
		}
	}
}

// putBackCheck puts back from p the record of the segment of r when c does not hold
// the segment: the live part record of the key of r at r.At, when it is that segment.
// When p lacks the records, it sets p.missing and puts back nothing.
func (c *core) putBackCheck(r *log.Check, p *preloads) {
	ch := c.channels[r.Key]
	if c.segments[r.Segment] != nil || ch == nil {
		return
	}
	at := telem.TimeStamp(r.At)
	pl, _ := p.of(ch, at, at)
	if pl == nil {
		return
	}
	if i := slices.IndexFunc(pl.Segments, func(seg Segment) bool {
		return seg.ID == r.Segment
	}); i >= 0 {
		c.putBack(ch, pl.Segments[i:i+1])
	}
}
