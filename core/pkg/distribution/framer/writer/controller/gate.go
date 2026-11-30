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
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
)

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
}

// State returns the current control State of the gate.
func (g *Gate) state() *State {
	return &State{
		Subject:   g.subject,
		Resource:  g.region.controller.Key,
		Authority: g.authority,
	}
}

// Authorize returns nil if the gate has control of its channel, and otherwise an error
// that wraps control.ErrUnauthorized and names the gate in control. Control can move
// once it returns.
func (g *Gate) Authorize() error {
	g.region.RLock()
	defer g.region.RUnlock()
	if g.unsafeAuthorized() {
		return nil
	}
	if g.region.curr == nil {
		return errors.Wrapf(
			control.ErrUnauthorized,
			"%s has no control authority - gate was already released",
			g.subject,
		)
	}
	return errors.Wrapf(
		control.ErrUnauthorized,
		"%s has no control authority - it is currently held by %s",
		g.subject,
		g.region.curr.subject,
	)
}

// Authorized reports whether the gate has control of its channel, as Authorize does,
// with no error to build. Control can move once it returns.
func (g *Gate) Authorized() bool {
	g.region.RLock()
	defer g.region.RUnlock()
	return g.unsafeAuthorized()
}

func (g *Gate) unsafeAuthorized() bool {
	curr := g.region.curr
	if curr == nil {
		return false
	}
	// In the case of exclusive concurrency, we only need to check if the gate is the
	// current gate.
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
