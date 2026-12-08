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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/signal"
)

// drop is the storage delete of one committed delete, with the release of its delete
// claim.
type drop struct {
	ctx     context.Context
	pending PendingDrop
	release func()
}

// drops runs the storage deletes of committed channel deletes in commit order on one
// routine. A commit hook only queues a delete, since a hook must not commit and a
// failed delete commits its error status.
type drops struct {
	run func(context.Context, PendingDrop)
	// wake holds a signal when mu.pending holds a drop.
	wake   chan struct{}
	sCtx   signal.Context
	cancel context.CancelFunc
	mu     struct {
		sync.Mutex
		pending []drop
		closed  bool
	}
}

// openDrops starts the routine that runs each queued storage delete with run, then
// releases its claim.
func openDrops(
	ins alamos.Instrumentation,
	run func(context.Context, PendingDrop),
) *drops {
	d := &drops{run: run, wake: make(chan struct{}, 1)}
	d.sCtx, d.cancel = signal.Isolated(signal.WithInstrumentation(ins))
	d.sCtx.Go(func(context.Context) error {
		d.loop()
		return nil
	})
	return d
}

// push queues the storage delete of pending and the release of its claim. After Close,
// push releases the claim and deletes nothing, so the next start deletes the storage.
func (d *drops) push(ctx context.Context, pending PendingDrop, release func()) {
	d.mu.Lock()
	if d.mu.closed {
		d.mu.Unlock()
		release()
		return
	}
	defer d.mu.Unlock()
	d.mu.pending = append(d.mu.pending, drop{
		ctx:     context.WithoutCancel(ctx),
		pending: pending,
		release: release,
	})
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *drops) loop() {
	for range d.wake {
		for {
			d.mu.Lock()
			if len(d.mu.pending) == 0 {
				d.mu.Unlock()
				break
			}
			next := d.mu.pending[0]
			d.mu.pending = d.mu.pending[1:]
			d.mu.Unlock()
			d.run(next.ctx, next.pending)
			next.release()
		}
	}
}

// Close runs the queued storage deletes, then stops the routine.
func (d *drops) Close() error {
	d.mu.Lock()
	d.mu.closed = true
	close(d.wake)
	d.mu.Unlock()
	defer d.cancel()
	return d.sCtx.Wait()
}
