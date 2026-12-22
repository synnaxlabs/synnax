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
	"context"
	"slices"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

type holderClockRequest struct {
	key         uint32
	first, last telem.TimeStamp
	clock       uint32
	done        chan error
}

func (r *holderClockRequest) fail(err error) { r.done <- err }

func (r *holderClockRequest) run(s *State) {
	if ch := s.core.channels[r.key]; ch != nil {
		for _, c := range ch.claims {
			if c.w != nil && !c.pinned && c.reaches(r.first, r.last) {
				r.clock = c.w.cfg.Clock
				break
			}
		}
	}
	r.done <- nil
}

// HolderClock returns the clock of an open writer whose claim on key reaches a time
// from first to last, or zero when no open writer claims key in that time.
func (s *State) HolderClock(key uint32, first, last telem.TimeStamp) (uint32, error) {
	r := &holderClockRequest{
		key:   key,
		first: first,
		last:  last,
		done:  make(chan error, 1),
	}
	if err := s.enqueue(r); err != nil {
		return 0, err
	}
	if err := wait(s, r.done); err != nil {
		return 0, err
	}
	return r.clock, nil
}

type moveClockRequest struct {
	w     *Writer
	clock uint32
	first telem.TimeStamp
	// released is that of the delete claim that the move waits for, or nil when the
	// move ran. The owner sets it before it answers.
	released <-chan struct{}
}

func (r *moveClockRequest) fail(err error) { r.w.done <- err }

func (r *moveClockRequest) run(s *State) {
	var err error
	r.released, err = s.moveClock(r.w, r.clock, r.first)
	r.w.done <- err
}

// moveClock moves the pin of w to clock from first, and releases the open segments
// that w holds, or returns the released channel of a delete claim that the pin reaches.
func (s *State) moveClock(
	w *Writer,
	clock uint32,
	first telem.TimeStamp,
) (<-chan struct{}, error) {
	if _, written := w.types[w.cfg.Clock]; written {
		return nil, errors.Newf(
			"state: writer of clock %d cannot move to another clock",
			w.cfg.Clock,
		)
	}
	if err := s.core.liveIntent([]uint32{clock}); err != nil {
		return nil, err
	}
	start, end := w.claimFrom(first)
	if released := s.core.deleting(clock, start, end); released != nil {
		return released, nil
	}
	for key, seg := range w.held {
		if p, ok := seg.vis.Pointers.Last(); ok {
			w.last[key] = p
		}
		seg.holder = nil
	}
	clear(w.held)
	if pin, ok := w.claims[w.cfg.Clock]; ok {
		ch := s.core.channels[w.cfg.Clock]
		ch.claims = slices.DeleteFunc(
			ch.claims,
			func(o *claim) bool { return o == pin },
		)
		delete(w.claims, w.cfg.Clock)
	}
	c := &claim{w: w, start: start, end: end, bounded: w.cfg.Bounded, pinned: true}
	w.claims[clock] = c
	ch := s.core.channel(clock)
	ch.claims = append(ch.claims, c)
	w.cfg.Clock = clock
	return nil, nil
}

// MoveClock makes w, which writes data against the stored stamps of its clock, write
// against those of clock from first. It waits as an open does for a delete of clock
// that reaches first. It then pins clock from first, releases the pin of the old
// clock, and releases the open segments of w, which a later writer may take over. The
// next segment of each key is on clock. Call it once every commit of w is durable.
func (w *Writer) MoveClock(
	ctx context.Context,
	clock uint32,
	first telem.TimeStamp,
) error {
	for {
		r := &moveClockRequest{w: w, clock: clock, first: first}
		if err := waitFor(ctx, w.s, r, w.done); err != nil {
			return err
		}
		if r.released == nil {
			return nil
		}
		select {
		case <-r.released:
		case <-w.s.exit:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
