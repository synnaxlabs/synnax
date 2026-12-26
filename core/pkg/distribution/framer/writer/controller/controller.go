// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package controller controls which writers of a channel have its control.
package controller

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
)

type (
	// State is the control State of a gate over a channel.
	State = control.State[channel.Key]
	// Transfer is a transfer of control over a channel.
	Transfer = control.Transfer[channel.Key]
)

// Controller controls access to one channel through the gates that writers open on it.
// The gate with the highest authority leads the control of the channel, and on a tie,
// the one that opened first. Under control.ConcurrencyExclusive only the leader has
// control. Under control.ConcurrencyShared each gate with the authority of the leader
// has control too.
type Controller struct {
	key         channel.Key
	concurrency control.Concurrency
	// mu guards gates, leader, and the authority of each gate.
	mu sync.RWMutex
	// gates holds the open gates in the order they opened.
	gates []*Gate
	// leader is the gate that leads the control, or nil when no gate is open.
	leader *Gate
	// barrier holds the writes that lost control of the channel and may not have ended,
	// or nil. A transfer sets it under the write lock, and Enter clears it under the
	// read lock once they end.
	barrier atomic.Pointer[barrier]
}

// New creates a new Controller of the channel of key.
func New(key channel.Key, concurrency control.Concurrency) *Controller {
	return &Controller{key: key, concurrency: concurrency}
}

// GateConfig is the configuration for opening a gate.
type GateConfig struct {
	// Subject sets the identity of the gate, and names it in control states and
	// transfers.
	//
	// [REQUIRED]
	Subject control.Subject
	// Authority sets the authority of the gate over the channel.
	//
	// [REQUIRED]
	Authority control.Authority
	// ErrOnUnauthorized makes OpenGate return an error if the gate does not have
	// control when it opens.
	//
	// [OPTIONAL] Defaults to false.
	ErrOnUnauthorized bool
	// Flight is the flight that the writes through the gate mark.
	//
	// [OPTIONAL] A gate with no flight marks no writes.
	Flight *Flight
}

// LeadingState returns the state of the gate that leads the control of the channel, or
// nil when no gate is open.
func (c *Controller) LeadingState() *State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.leader == nil {
		return nil
	}
	return c.leader.state()
}

// OpenGate opens a new gate on the channel, and returns the transfer of control that
// the open caused. It returns control.ErrSubjectTaken when an open gate has the subject
// of cfg.
func (c *Controller) OpenGate(cfg GateConfig) (*Gate, Transfer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, g := range c.gates {
		if g.subject.Key == cfg.Subject.Key {
			return nil, Transfer{}, errors.Wrapf(
				control.ErrSubjectTaken,
				"control subject %s is already registered on the channel",
				cfg.Subject,
			)
		}
	}
	g := &Gate{
		controller: c,
		subject:    cfg.Subject,
		authority:  cfg.Authority,
		flight:     cfg.Flight,
	}
	// held reads the gates before the transfer, and seal runs after it.
	var buf [4]*Gate
	held := c.held(buf[:0])
	c.gates = append(c.gates, g)
	t := c.elect()
	if cfg.ErrOnUnauthorized && !g.unsafeAuthorized() {
		c.gates = slices.Delete(c.gates, len(c.gates)-1, len(c.gates))
		return nil, Transfer{}, errors.Wrapf(
			control.ErrHeld,
			"%s has no control authority - it is currently held by %s",
			g.subject,
			c.leader.subject,
		)
	}
	c.seal(held)
	return g, t, nil
}

// elect makes the gate with the highest authority the leader, and on a tie, the one
// that opened first. It returns the transfer from the last leader, or none when the
// leader stays. The caller holds the write lock.
func (c *Controller) elect() (t Transfer) {
	prev := c.leader
	c.leader = nil
	for _, g := range c.gates {
		if c.leader == nil || g.authority > c.leader.authority {
			c.leader = g
		}
	}
	if c.leader == prev {
		return t
	}
	if prev != nil {
		t.From = prev.state()
	}
	if c.leader != nil {
		t.To = c.leader.state()
	}
	return t
}

// release closes g. It takes control from no other gate, so it seals nothing.
func (c *Controller) release(g *Gate) Transfer {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.Index(c.gates, g)
	if i < 0 {
		return Transfer{}
	}
	c.gates = slices.Delete(c.gates, i, i+1)
	return c.elect()
}

func (c *Controller) setAuthority(g *Gate, auth control.Authority) Transfer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.Contains(c.gates, g) {
		return Transfer{}
	}
	// held reads the gates before the transfer, and seal runs after it.
	var buf [4]*Gate
	held := c.held(buf[:0])
	led, from := c.leader == g, g.state()
	g.authority = auth
	t := c.elect()
	if led {
		// The state that elect gives for g has the new authority, so From is the state
		// before it. A leader that stays reports its new authority too.
		t = Transfer{From: from, To: c.leader.state()}
	}
	c.seal(held)
	return t
}

// held appends to buf the gates of c that have control and a mark of a running write.
// The caller holds the write lock.
func (c *Controller) held(buf []*Gate) []*Gate {
	for _, g := range c.gates {
		if g.flight != nil && g.flight.marks(g) && g.unsafeAuthorized() {
			buf = append(buf, g)
		}
	}
	return buf
}

// seal makes each gate of held that lost control stale, and adds its write to the
// barrier of c. held holds the gates that had control and a marked write before a
// transfer. seal never waits. The caller holds the write lock.
func (c *Controller) seal(held []*Gate) {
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
		c.barrier.Store(c.barrier.Load().extend(ended))
	}
}

// unsafeBarrier returns the barrier of c, or nil once its writes have ended. The caller
// holds a lock of c.
func (c *Controller) unsafeBarrier() *barrier {
	b := c.barrier.Load()
	if b != nil && b.pending() == nil {
		c.barrier.CompareAndSwap(b, nil)
		return nil
	}
	return b
}
