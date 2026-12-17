// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller

import "github.com/synnaxlabs/x/control"

// Gate controls access to a channel for a given region of time.
type Gate struct {
	// region is the control region in time for the channel
	region *region
	// subject is the subject attempting to control the channel that the gate is
	// guarding access to.
	subject control.Subject
	// position is the number of gates that had been opened in the region before
	// this gate. Gates with a lower position yet equal authority take precedence
	// over this gate. This position is constant for the lifetime of the gate.
	position uint
	// authority is the authority that the subject has over the channel.
	authority control.Authority
	// flight is the flight that the gate's writes mark, or nil.
	flight *Flight
	// mark is the epoch of the last write of flight that marked the gate. The writer
	// sets it under the region's read lock, and a transfer reads it under the write
	// lock.
	mark uint64
	// staleAt is the epoch of the write that lost control of the gate while marked, and
	// ended closes when that write ends or drops the gate. flight.mu guards both.
	staleAt uint64
	ended   chan struct{}
}

func (g *Gate) state() *State {
	return &State{
		Subject:   g.subject,
		Resource:  g.region.controller.Key,
		Authority: g.authority,
	}
}

// Authorized reports whether the gate has control of its channel. Control can move once
// it returns.
func (g *Gate) Authorized() bool {
	g.region.RLock()
	defer g.region.RUnlock()
	return g.unsafeAuthorized()
}

// Leads reports whether the gate leads the control of its channel. Under shared
// concurrency, several gates can have control, and one of them leads.
func (g *Gate) Leads() bool {
	g.region.RLock()
	defer g.region.RUnlock()
	return g.region.curr == g
}

// Enter reports whether the gate has control of its channel, as Authorized does. When
// it does, Enter marks the gate with the running write of its flight. A transfer that
// then takes control from the gate makes the later writes of its channel wait until
// that write ends or drops the gate.
func (g *Gate) Enter() bool {
	g.region.RLock()
	defer g.region.RUnlock()
	if !g.unsafeAuthorized() {
		return false
	}
	if f := g.flight; f != nil && g.mark != f.epoch {
		g.mark = f.epoch
		if b := g.region.unsafeBarrier(); b != nil {
			f.add(b)
		}
	}
	return true
}

func (g *Gate) unsafeAuthorized() bool {
	curr := g.region.curr
	if curr == nil {
		return false
	}
	if g.region.controller.Concurrency == control.ConcurrencyExclusive {
		return curr == g
	}
	return g.authority >= curr.authority
}

// Release releases the gate's access to the channel, returning any transfer of control
// that occurred as a result.
func (g *Gate) Release() Transfer { return g.region.release(g) }

// SetAuthority changes the gate's authority, returning any transfer of control that
// may have occurred as a result.
func (g *Gate) SetAuthority(auth control.Authority) Transfer {
	return g.region.update(g, auth)
}
