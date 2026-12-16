// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"sync"
)

// appendGate lets the close of the engine wait for the calls in progress whose entries
// must reach the log while the state and the log run: writer syncs, writer closes, and
// range deletes. Use newAppendGate.
type appendGate struct {
	// mu guards closed, bound, and next, so no enter adds to active after close starts
	// to wait.
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
	// bound holds the cancel of each ctx that bind returned and that is not released.
	bound map[uint64]context.CancelFunc
	next  uint64
}

func newAppendGate() *appendGate {
	return &appendGate{bound: make(map[uint64]context.CancelFunc)}
}

// enter starts a call, and returns false once close starts. A call that enters calls
// exit when it ends.
func (g *appendGate) enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.active.Add(1)
	return true
}

func (g *appendGate) exit() { g.active.Done() }

// close refuses later calls, ends the waits of syncs for stamps, and waits for the
// calls in progress to end.
func (g *appendGate) close() {
	g.mu.Lock()
	g.closed = true
	for _, cancel := range g.bound {
		cancel()
	}
	g.mu.Unlock()
	g.active.Wait()
}

// bind returns ctx, which also ends when close starts, and the function that releases
// it.
func (g *appendGate) bind(ctx context.Context) (context.Context, context.CancelFunc) {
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

func (g *appendGate) closingStarted() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed
}
