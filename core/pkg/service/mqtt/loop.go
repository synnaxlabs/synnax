// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"context"
	"sync"
)

// loop is one connect loop of a connection, with one configuration. loops runs it, and
// a loop that never runs ends when stop is called or loops ends. Safe for concurrent
// use.
type loop struct {
	conn *connection
	cfg  clientConfig
	// settled closes when the first connection attempt ends, or when the loop ends.
	settled chan struct{}
	settle  func()
	// done closes when the loop ends.
	done chan struct{}
	mu   struct {
		sync.Mutex
		// started is true once loops runs the loop.
		started bool
		// ended is true once the loop ends or can no longer start.
		ended bool
		// stopped is true once stop is called.
		stopped bool
		// cancel ends the context of the connects of a started loop.
		cancel context.CancelFunc
	}
}

func newLoop(conn *connection, cfg clientConfig) *loop {
	settled := make(chan struct{})
	return &loop{
		conn:    conn,
		cfg:     cfg,
		settled: settled,
		settle:  sync.OnceFunc(func() { close(settled) }),
		done:    make(chan struct{}),
	}
}

// begin marks the loop started. It returns false when the loop must not start. When it
// returns true, the caller runs the loop, which calls end.
func (lp *loop) begin() bool {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	if lp.mu.ended {
		return false
	}
	lp.mu.started = true
	return true
}

// connectContext returns the context of the connects of a started loop: a child of ctx
// that stop ends.
func (lp *loop) connectContext(ctx context.Context) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	lp.mu.Lock()
	defer lp.mu.Unlock()
	lp.mu.cancel = cancel
	if lp.mu.stopped {
		cancel()
	}
	return ctx
}

// end marks a started loop ended.
func (lp *loop) end() {
	lp.mu.Lock()
	lp.mu.ended = true
	cancel := lp.mu.cancel
	lp.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	lp.finish()
}

// abandon ends a loop that never started.
func (lp *loop) abandon() {
	lp.mu.Lock()
	if lp.mu.started || lp.mu.ended {
		lp.mu.Unlock()
		return
	}
	lp.mu.ended = true
	lp.mu.Unlock()
	lp.finish()
}

func (lp *loop) finish() {
	lp.settle()
	close(lp.done)
}

// stop ends the loop and waits until its client has left the broker.
func (lp *loop) stop() {
	lp.mu.Lock()
	lp.mu.stopped = true
	cancel := lp.mu.cancel
	lp.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	lp.abandon()
	<-lp.done
}

// loops holds the connect loops of a pool that run has not started. Safe for
// concurrent use.
type loops struct {
	// wake tells a running run that add added a loop.
	wake chan struct{}
	mu   struct {
		sync.Mutex
		pending []*loop
		// ended is true once run returns or end is called, so that add ends each new
		// loop.
		ended bool
	}
}

func newLoops() *loops { return &loops{wake: make(chan struct{}, 1)} }

// add gives lp to run. After end, it ends lp at once.
func (l *loops) add(lp *loop) {
	l.mu.Lock()
	if l.mu.ended {
		l.mu.Unlock()
		lp.abandon()
		return
	}
	l.mu.pending = append(l.mu.pending, lp)
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *loops) take() []*loop {
	l.mu.Lock()
	defer l.mu.Unlock()
	taken := l.mu.pending
	l.mu.pending = nil
	return taken
}

// end makes add end each new loop, and ends each loop that run has not started.
func (l *loops) end() {
	l.mu.Lock()
	l.mu.ended = true
	pending := l.mu.pending
	l.mu.pending = nil
	l.mu.Unlock()
	for _, lp := range pending {
		lp.abandon()
	}
}

// run runs each loop on ctx, also one added before or while it runs, until ctx ends.
// It then ends the loops that have not started, and waits for the others.
func (l *loops) run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	defer l.end()
	for {
		for _, lp := range l.take() {
			if lp.begin() {
				wg.Go(func() { lp.conn.run(ctx, lp) })
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-l.wake:
		}
	}
}
