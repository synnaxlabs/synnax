// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"sync"
)

// drop is the storage delete of one committed delete, with the release of its delete
// claim.
type drop struct {
	pending PendingDrop
	release func()
}

// drops runs the storage deletes of committed channel deletes in commit order. A commit
// hook only queues a delete, since a hook must not commit and a failed delete commits
// its error status.
type drops struct {
	exec func(context.Context, PendingDrop)
	wake chan struct{}
	mu   struct {
		sync.Mutex
		pending []drop
		closed  bool
	}
}

func newDrops(exec func(context.Context, PendingDrop)) *drops {
	return &drops{exec: exec, wake: make(chan struct{}, 1)}
}

// push queues the storage delete of pending. After Close, it releases the claim at
// once, and the delete runs at the next start.
func (d *drops) push(pending PendingDrop, release func()) {
	d.mu.Lock()
	if d.mu.closed {
		d.mu.Unlock()
		release()
		return
	}
	defer d.mu.Unlock()
	d.mu.pending = append(d.mu.pending, drop{pending: pending, release: release})
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// run runs the queued storage deletes in commit order until ctx ends.
func (d *drops) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
		}
		for ctx.Err() == nil {
			next, ok := d.next()
			if !ok {
				break
			}
			d.exec(ctx, next.pending)
			next.release()
		}
	}
}

func (d *drops) next() (drop, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.mu.pending) == 0 {
		return drop{}, false
	}
	next := d.mu.pending[0]
	d.mu.pending = d.mu.pending[1:]
	return next, true
}

// Close releases the claims of the deletes that did not run. They run at the next
// start.
func (d *drops) Close() error {
	d.mu.Lock()
	d.mu.closed = true
	left := d.mu.pending
	d.mu.pending = nil
	d.mu.Unlock()
	for _, l := range left {
		l.release()
	}
	return nil
}
