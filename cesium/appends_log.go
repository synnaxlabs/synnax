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
	// mu guards closed, so no enter adds to active after close starts to wait.
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
	// closing ends when close starts, so the waits of syncs for stamps end.
	closing context.Context
	end     context.CancelFunc
}

func newAppendGate() *appendGate {
	g := &appendGate{}
	g.closing, g.end = context.WithCancel(context.Background())
	return g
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
	g.mu.Unlock()
	g.end()
	g.active.Wait()
}

// bind returns ctx, which also ends when close starts, and the function that releases
// it.
func (g *appendGate) bind(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(g.closing, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// closingStarted reports whether close started.
func (g *appendGate) closingStarted() bool { return g.closing.Err() != nil }
