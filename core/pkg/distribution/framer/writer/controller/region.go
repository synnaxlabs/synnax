// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller

import (
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

type region struct {
	// curr is the gate currently in control of the region.
	// [not safe for unprotected concurrent access]
	curr *Gate
	// gates are the gates vying for control of the region. curr is one of the gates
	// in this map.
	// [not safe for unprotected concurrent access]
	gates set.Set[*Gate]
	// controller is the parent controller.
	// [not safe for unprotected concurrent access]
	controller *Controller
	// timeRange tracks the time period that the region controls. Gates that access
	// independent regions can access the channel at the same time.
	// [not safe for unprotected concurrent access]
	timeRange telem.TimeRange
	// counter tracks the total number of gates opened in the region. This counter
	// does not get decremented.
	// [not safe for unprotected concurrent access]
	counter uint
	// barrier holds the writes that lost control of the region and may not have ended,
	// or nil. A transfer sets it under the write lock, and Enter clears it under the
	// read lock once they end.
	barrier atomic.Pointer[barrier]
	// RWMutex locks access to the region's state. Only specified fields in a region are
	// safe for concurrent access without locking the mutex.
	sync.RWMutex
}

// open opens a new gate on the region with the given config.
func (r *region) open(cfg GateConfig) (g *Gate, t Transfer, err error) {
	r.Lock()
	defer r.Unlock()
	if *cfg.ErrIfControlled && r.curr != nil {
		err = errors.Wrapf(
			control.ErrUnauthorized,
			"cannot access time range %v because writer %v holds it",
			cfg.TimeRange.Intersection(r.timeRange),
			r.curr.subject,
		)
		return g, t, err
	}

	// Check if any gates have the same subject key.
	for existingG := range r.gates {
		if existingG.subject.Key == cfg.Subject.Key {
			return g, t, errors.Wrapf(
				control.ErrSubjectTaken,
				"control subject %s is already registered in the region",
				cfg.Subject,
			)
		}
	}

	g = &Gate{
		region:    r,
		subject:   cfg.Subject,
		authority: cfg.Authority,
		position:  r.counter,
		flight:    cfg.Flight,
	}
	// held reads the gates before the transfer, and seal runs after it.
	var buf [4]*Gate
	defer r.seal(r.held(buf[:0]))

	// If no one is in control or this gate has a higher authority, take control.
	if r.curr == nil || g.authority > r.curr.authority {
		if r.curr != nil {
			t.From = r.curr.state()
		}
		r.curr = g
		t.To = g.state()
	} else if *cfg.ErrOnUnauthorizedOpen && (r.controller.Concurrency != control.ConcurrencyShared || g.authority != r.curr.authority) {
		err = errors.Wrapf(
			control.ErrUnauthorized,
			"%s has no control authority - it is currently held by %s",
			g.subject,
			r.curr.subject,
		)
		g = nil
		return g, t, err
	}
	r.timeRange = r.timeRange.Union(cfg.TimeRange)
	r.gates.Add(g)
	r.counter++
	return g, t, nil
}

// state returns the control State of the gate in control.
func (r *region) state() *State {
	r.RLock()
	defer r.RUnlock()
	return r.curr.state()
}

func (r *region) shouldBeInControl(candidate *Gate) bool {
	if r.curr == nil {
		return true
	}
	// Three cases here: no one is in control, provided-gate has higher authority,
	// a provided gate has equal authority and a higher position.
	higherAuth := candidate.authority > r.curr.authority
	betterPos := candidate.authority == r.curr.authority &&
		candidate.position < r.curr.position
	return higherAuth || betterPos
}

// release releases g from the region. Releasing the last gate removes the region from
// the controller in the same critical section, so no gate joins a removed region. A
// release takes control from no gate, so it seals nothing.
func (r *region) release(g *Gate) (transfer Transfer) {
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	r.Lock()
	defer r.Unlock()
	r.gates.Remove(g)
	if r.curr != g {
		return transfer
	}
	r.curr = nil
	transfer.From = g.state()
	for candidate := range r.gates {
		if r.shouldBeInControl(candidate) {
			r.curr = candidate
			transfer.To = candidate.state()
		}
	}
	if transfer.IsRelease() {
		r.controller.unsafeRemove(r)
	}
	return transfer
}

func (r *region) update(g *Gate, auth control.Authority) (t Transfer) {
	r.Lock()
	defer r.Unlock()
	if !r.gates.Contains(g) {
		return t
	}
	// held reads the gates before the transfer, and seal runs after it.
	var buf [4]*Gate
	defer r.seal(r.held(buf[:0]))
	prevAuth := g.authority
	g.authority = auth

	// Gate is in control, should it not be?
	if g == r.curr {
		t.From = g.state()
		t.From.Authority = prevAuth
		// Iterate all gates to find the best candidate, not just the first match,
		// since map iteration order is non-deterministic.
		for existingGate := range r.gates {
			if r.shouldBeInControl(existingGate) {
				r.curr = existingGate
			}
		}
		if r.curr != g {
			t.To = r.curr.state()
			return t
		}
		// No transfer happened, gate remains in control.
		t.To = g.state()
		return t
	}

	if r.shouldBeInControl(g) {
		t.From = r.curr.state()
		r.curr = g
		t.To = g.state()
	}
	return t
}

// held appends to buf the gates of r that have control and a mark of a running write.
// The caller holds the write lock.
func (r *region) held(buf []*Gate) []*Gate {
	for g := range r.gates {
		if g.flight != nil && g.flight.marks(g) && g.unsafeAuthorized() {
			buf = append(buf, g)
		}
	}
	return buf
}

// seal makes each gate of held that lost control stale, and adds its write to the
// barrier of r. held holds the gates that had control and a marked write before a
// transfer. seal never waits. The caller holds the write lock.
func (r *region) seal(held []*Gate) {
	var ended []chan struct{}
	for _, g := range held {
		if g.unsafeAuthorized() {
			continue
		}
		if ch, ok := g.flight.markStale(g); ok {
			ended = append(ended, ch)
		}
	}
	if len(ended) > 0 {
		r.barrier.Store(r.barrier.Load().extend(ended))
	}
}

// unsafeBarrier returns the barrier of r, or nil once its writes have ended. The caller
// holds a lock of r.
func (r *region) unsafeBarrier() *barrier {
	b := r.barrier.Load()
	if b != nil && b.pending() == nil {
		r.barrier.CompareAndSwap(b, nil)
		return nil
	}
	return b
}
