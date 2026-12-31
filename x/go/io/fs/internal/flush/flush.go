// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package flush shares one flush of a drive cache among the file syncs that wait for it
// at the same time.
package flush

import "sync"

// Group shares the flushes of each device among its callers. A drive runs its flushes
// one at a time, so a Group runs at most one per device. The zero value is ready to
// use. A Group is safe for concurrent use, and must not be copied after first use.
type Group struct {
	mu      sync.Mutex
	devices map[uint64]*device
}

type device struct {
	mu sync.Mutex
	// flushing is true from the start of a flush until no flush runs or waits.
	flushing bool
	// next is the flush that starts after the one that runs, or nil when no caller
	// waits for it.
	next *round
}

// round is one flush that its callers share. The caller that made it runs it.
type round struct {
	start, done chan struct{}
	// err is set before done closes.
	err error
}

// Sync makes the writes to one file on the device dev durable. move must move them to
// the drive. flush must do the same, and then make all that the drive holds durable.
// When no flush of dev runs, Sync only calls flush. When one does, Sync calls move, and
// then waits for a flush that starts after move returned, by this caller or by another.
// Every caller that shares a flush gets its error.
func (g *Group) Sync(dev uint64, move, flush func() error) error {
	d := g.device(dev)
	if d.tryStart() {
		defer d.finish()
		return flush()
	}
	if err := move(); err != nil {
		return err
	}
	r, leads := d.join()
	if !leads {
		<-r.done
		return r.err
	}
	<-r.start
	d.seal()
	defer d.finish()
	defer close(r.done)
	r.err = flush()
	return r.err
}

func (g *Group) device(dev uint64) *device {
	g.mu.Lock()
	defer g.mu.Unlock()
	d, ok := g.devices[dev]
	if !ok {
		d = &device{}
		if g.devices == nil {
			g.devices = make(map[uint64]*device)
		}
		g.devices[dev] = d
	}
	return d
}

// tryStart reports whether no flush ran, in which case the caller must flush and then
// call finish.
func (d *device) tryStart() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.flushing {
		return false
	}
	d.flushing = true
	return true
}

// join adds the caller to the next round. leads reports whether the caller must run it
// once its start closes.
func (d *device) join() (r *round, leads bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.next != nil {
		return d.next, false
	}
	d.next = &round{start: make(chan struct{}), done: make(chan struct{})}
	if !d.flushing {
		d.flushing = true
		close(d.next.start)
	}
	return d.next, true
}

// seal closes the next round to new callers. The leader calls it before its flush, so
// that a caller never shares a flush that started before its move returned.
func (d *device) seal() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next = nil
}

// finish starts the next round, if a caller waits for one.
func (d *device) finish() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.next == nil {
		d.flushing = false
		return
	}
	close(d.next.start)
}
