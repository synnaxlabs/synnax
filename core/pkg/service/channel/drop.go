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

// drop is the storage delete of the channels of one committed delete, with the release
// of their delete claim.
type drop struct {
	ctx     context.Context
	keys    Keys
	release func()
}

// drops runs the storage deletes of committed channel deletes in commit order on one
// goroutine. A commit hook only queues a delete, since a hook must not commit and a
// failed delete commits its error status.
type drops struct {
	run     func(context.Context, Keys)
	wake    chan struct{}
	done    chan struct{}
	pending []drop
	mu      sync.Mutex
	closed  bool
}

// openDrops starts the goroutine that runs each queued storage delete with run, then
// releases its claim.
func openDrops(run func(context.Context, Keys)) *drops {
	d := &drops{run: run, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go d.loop()
	return d
}

// push queues the storage delete of keys and the release of their claim. After Close,
// push releases the claim and deletes nothing, so the storage stays for the next start.
func (d *drops) push(ctx context.Context, keys Keys, release func()) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		release()
		return
	}
	defer d.mu.Unlock()
	d.pending = append(d.pending, drop{
		ctx:     context.WithoutCancel(ctx),
		keys:    keys,
		release: release,
	})
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *drops) loop() {
	defer close(d.done)
	for range d.wake {
		for {
			d.mu.Lock()
			if len(d.pending) == 0 {
				d.mu.Unlock()
				break
			}
			next := d.pending[0]
			d.pending = d.pending[1:]
			d.mu.Unlock()
			d.run(next.ctx, next.keys)
			next.release()
		}
	}
}

// Close runs the queued storage deletes, then stops the goroutine.
func (d *drops) Close() error {
	d.mu.Lock()
	d.closed = true
	close(d.wake)
	d.mu.Unlock()
	<-d.done
	return nil
}
