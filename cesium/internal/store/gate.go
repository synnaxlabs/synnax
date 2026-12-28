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
)

// AppendGate tracks active seeks, reads, writer syncs, writer closes and range deletes.
// It excludes idle iterators and calls to emit. Use newAppendGate.
type AppendGate struct {
	// mu guards closed, bound, and next, so no Enter adds to active after close starts
	// to wait.
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
	// bound holds the cancel of each ctx that Bind returned and that is not released.
	bound map[uint64]context.CancelFunc
	next  uint64
}

func newAppendGate() *AppendGate {
	return &AppendGate{bound: make(map[uint64]context.CancelFunc)}
}

// Enter starts a call, and returns false once close starts. A call that enters calls
// Exit when it ends.
func (g *AppendGate) Enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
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
	g.closed = true
	for _, cancel := range g.bound {
		cancel()
	}
	g.mu.Unlock()
	g.active.Wait()
}

// Bind returns ctx, which also ends when close starts, and the function that releases
// it.
func (g *AppendGate) Bind(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		cancel()
		return ctx, cancel
	}
	id := g.next
	g.next++
	g.bound[id] = cancel
	return ctx, func() {
		g.mu.Lock()
		delete(g.bound, id)
		g.mu.Unlock()
		cancel()
	}
}

// ClosingStarted reports whether close started, after which Enter refuses each call.
func (g *AppendGate) ClosingStarted() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed
}
