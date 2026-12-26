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
	"time"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
)

// newFileCost is what a new file counts as in the limiter of the new files. The syncs
// that make a file durable hold up those of the live writers, whatever its size.
const newFileCost = 4 << 20

// limiter is a budget that the owners of the background work of an engine share: one
// for the bytes they read, and one for the files they make. Each owner counts its work,
// so together they take at most rate bytes a second on clock. It is safe for concurrent
// use.
type limiter struct {
	clock xtime.Clock
	rate  float64
	mu    sync.Mutex
	// next is when the reads counted so far fit the rate.
	next time.Time
}

func newLimiter(clock xtime.Clock, rate telem.Size) *limiter {
	return &limiter{clock: clock, rate: float64(rate)}
}

// reserve counts n bytes of work that the caller did, and returns when the work counted
// so far fits the rate. The caller waits until then before it does more.
func (l *limiter) reserve(n int64) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := l.clock.Now(); l.next.Before(now) {
		l.next = now
	}
	l.next = l.next.Add(time.Duration(float64(n) / l.rate * float64(time.Second)))
	return l.next
}

// errStopped is the error of a wait of a pacer whose owner closed.
var errStopped = errors.New("background reads stopped")

// pacer paces the work of one background owner by a limiter that the owners share.
// Its waits stop once stop closes.
type pacer struct {
	clock xtime.Clock
	limit *limiter
	stop  <-chan struct{}
	fire  func()
	fired chan struct{}
}

func newPacer(clock xtime.Clock, limit *limiter, stop <-chan struct{}) *pacer {
	p := &pacer{clock: clock, limit: limit, stop: stop, fired: make(chan struct{}, 1)}
	p.fire = func() { p.fired <- struct{}{} }
	return p
}

// pace counts n bytes of work in the limiter, and waits until the work fits its rate.
// It returns the error of ctx, or errStopped once stop closes, even when the work fits
// at once.
func (p *pacer) pace(ctx context.Context, n int64) error {
	return p.wait(ctx, p.limit.reserve(n))
}

// wait waits until at on the clock. It returns the error of ctx, or errStopped once
// stop closes, even when at has passed.
func (p *pacer) wait(ctx context.Context, at time.Time) error {
	if !at.After(p.clock.Now()) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.stop:
			return errStopped
		default:
			return nil
		}
	}
	t := p.clock.RunAt(at, p.fire)
	var err error
	select {
	case <-p.fired:
		return nil
	case <-ctx.Done():
		err = ctx.Err()
	case <-p.stop:
		err = errStopped
	}
	if !t.Stop() {
		<-p.fired
	}
	return err
}
