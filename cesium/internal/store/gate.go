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
	// mu makes Enter and close exclude each other, so no Enter adds to active after
	// close starts to wait.
	mu     sync.Mutex
	active sync.WaitGroup
	// closing ends when close starts, by a call of end.
	closing context.Context
	end     context.CancelFunc
}

func newAppendGate() *AppendGate {
	closing, end := context.WithCancel(context.Background())
	return &AppendGate{closing: closing, end: end}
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
	g.end()
	g.mu.Unlock()
	g.active.Wait()
}

// Bind returns ctx, which also ends a moment after close starts, and the function that
// releases it. Use it only to end a wait, and read ClosingStarted for the cause.
func (g *AppendGate) Bind(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(g.closing, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// ClosingStarted reports whether close started, after which Enter refuses each call.
func (g *AppendGate) ClosingStarted() bool { return g.closing.Err() != nil }
