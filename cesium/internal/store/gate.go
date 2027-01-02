// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package store

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/x/set"
)

// AppendGate tracks active seeks, reads, writer syncs, writer closes and range deletes.
// It excludes idle iterators and calls to emit. Use newAppendGate.
type AppendGate struct {
	// mu makes Enter and close exclude each other, so no Enter adds to active after
	// close starts to wait.
	mu     sync.Mutex
	active sync.WaitGroup
	// closing is true once close starts.
	closing atomic.Bool
	// bound holds the end of each ctx of Bind that is not released. mu guards it.
	bound set.Set[*context.CancelFunc]
}

func newAppendGate() *AppendGate {
	return &AppendGate{bound: make(set.Set[*context.CancelFunc])}
}

// Enter starts a call, and returns false once close starts. A call that enters calls
// Exit when it ends.
func (g *AppendGate) Enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ClosingStarted() {
		return false
	}
	g.active.Add(1)
	return true
}

// Exit ends a call that entered.
func (g *AppendGate) Exit() { g.active.Done() }

// close refuses later calls, ends the waits of syncs for stamps, and waits for the
// calls in progress to end.
func (g *AppendGate) close() {
	g.mu.Lock()
	g.closing.Store(true)
	for end := range g.bound {
		(*end)()
	}
	g.mu.Unlock()
	g.active.Wait()
}

// Bind returns ctx, which also ends when close starts, and the function that releases
// it. Use it only to end a wait, and read ClosingStarted for the cause.
func (g *AppendGate) Bind(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ClosingStarted() {
		cancel()
		return ctx, cancel
	}
	g.bound.Add(&cancel)
	return ctx, func() {
		cancel()
		g.mu.Lock()
		defer g.mu.Unlock()
		g.bound.Remove(&cancel)
	}
}

// ClosingStarted reports whether close started, after which Enter refuses each call.
func (g *AppendGate) ClosingStarted() bool { return g.closing.Load() }
