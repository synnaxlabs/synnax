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

// syncGate lets the close of the engine wait for the writer syncs in progress, so the
// entry of each one reaches the log before the log closes. Use newSyncGate.
type syncGate struct {
	// mu guards closed, so no enter adds to active after close starts to wait.
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
	// closing ends when close starts, so the waits of syncs for stamps end.
	closing context.Context
	end     context.CancelFunc
}

func newSyncGate() *syncGate {
	g := &syncGate{}
	g.closing, g.end = context.WithCancel(context.Background())
	return g
}

// enter starts a sync, and returns false once close starts. A sync that enters calls
// exit when it ends.
func (g *syncGate) enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.active.Add(1)
	return true
}

func (g *syncGate) exit() { g.active.Done() }

// close refuses later syncs, ends the waits for stamps of the syncs in progress, and
// waits for those syncs to end.
func (g *syncGate) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	g.end()
	g.active.Wait()
}

// bind returns ctx, which also ends when close starts, and the function that releases
// it.
func (g *syncGate) bind(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(g.closing, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// closingStarted reports whether close started.
func (g *syncGate) closingStarted() bool { return g.closing.Err() != nil }
