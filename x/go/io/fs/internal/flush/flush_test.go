// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package flush_test

import (
	"sync"
	"testing"
	"testing/synctest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs/internal/flush"
	"github.com/synnaxlabs/x/set"
)

// drive is a fake drive with a cache. A flush makes durable only what the cache held
// when the flush started.
type drive struct {
	mu              sync.Mutex
	cached, durable set.Set[int]
	running, most   int
	flushes         int
	// hold, when set, gives each flush its result, so a flush runs until a send.
	hold chan error
}

func newDrive(hold chan error) *drive {
	return &drive{cached: set.New[int](), durable: set.New[int](), hold: hold}
}

func (d *drive) move(file int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cached.Add(file)
	return nil
}

func (d *drive) flush(file int) error {
	d.mu.Lock()
	d.cached.Add(file)
	covered := d.cached.Copy()
	d.flushes++
	d.running++
	d.most = max(d.most, d.running)
	d.mu.Unlock()
	var err error
	if d.hold != nil {
		err = <-d.hold
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.running--
	if err == nil {
		d.durable.Add(covered.Slice()...)
	}
	return err
}

func (d *drive) isDurable(file int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.durable.Contains(file)
}

func (d *drive) sync(g *flush.Group, dev uint64, file int) error {
	return g.Sync(
		dev,
		func() error { return d.move(file) },
		func() error { return d.flush(file) },
	)
}

var _ = Describe("Group", func() {
	It("Should only flush for a lone sync", func() {
		var g flush.Group
		flushes := 0
		for range 2 {
			Expect(g.Sync(
				1,
				func() error { return errors.New("a lone sync moved its file twice") },
				func() error { flushes++; return nil },
			)).To(Succeed())
		}
		Expect(flushes).To(Equal(2))
	})

	It("Should return the error of a lone flush", func() {
		var g flush.Group
		failed := errors.New("flush failed")
		Expect(g.Sync(1, nil, func() error { return failed })).To(MatchError(failed))
	})

	It("Should make every file durable before its sync returns", func() {
		var (
			g  flush.Group
			d  = newDrive(nil)
			wg sync.WaitGroup
		)
		const files, syncs = 32, 200
		for f := range files {
			wg.Go(func() {
				defer GinkgoRecover()
				for i := range syncs {
					id := f*syncs + i
					Expect(d.sync(&g, 1, id)).To(Succeed())
					Expect(d.isDurable(id)).To(BeTrue())
				}
			})
		}
		wg.Wait()
		Expect(d.most).To(Equal(1))
	})
})

// call is a sync that runs on its own goroutine.
type call struct {
	returned bool
	err      error
}

func start(f func() error) *call {
	c := &call{}
	go func() {
		c.err = f()
		c.returned = true
	}()
	synctest.Wait()
	return c
}

// synctest needs a testing.T to wait until each sync blocks.

func TestSyncOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			g    flush.Group
			gt   = NewWithT(t)
			hold = make(chan error)
			d    = newDrive(hold)
		)
		first := start(func() error { return d.sync(&g, 1, 1) })
		second := start(func() error { return d.sync(&g, 1, 2) })
		third := start(func() error { return d.sync(&g, 1, 3) })
		gt.Expect(d.flushes).To(Equal(1))

		hold <- nil
		synctest.Wait()
		gt.Expect(first.returned).To(BeTrue())
		// The first flush started before the second and third files were on the drive.
		gt.Expect(second.returned).To(BeFalse())
		gt.Expect(third.returned).To(BeFalse())
		gt.Expect(d.flushes).To(Equal(2))

		// This file reaches the drive while the shared flush runs, so it needs another.
		fourth := start(func() error { return d.sync(&g, 1, 4) })
		hold <- nil
		synctest.Wait()
		gt.Expect(second.returned).To(BeTrue())
		gt.Expect(third.returned).To(BeTrue())
		gt.Expect(set.New(2, 3).IsSubsetOf(d.durable)).To(BeTrue())
		gt.Expect(fourth.returned).To(BeFalse())
		gt.Expect(d.flushes).To(Equal(3))

		hold <- nil
		synctest.Wait()
		gt.Expect(fourth.returned).To(BeTrue())
		gt.Expect(d.durable.Contains(4)).To(BeTrue())
		gt.Expect(d.most).To(Equal(1))
	})
}

func TestSyncMovesDuringFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			g     flush.Group
			gt    = NewWithT(t)
			hold  = make(chan error)
			moved = make(chan struct{})
			d     = newDrive(hold)
		)
		first := start(func() error { return d.sync(&g, 1, 1) })
		second := start(func() error { return d.sync(&g, 1, 2) })
		slow := start(func() error {
			return g.Sync(
				1,
				func() error { <-moved; return d.move(3) },
				func() error { return d.flush(3) },
			)
		})
		hold <- nil
		synctest.Wait()
		gt.Expect(first.returned).To(BeTrue())
		// The move ends after the second flush started, so that flush does not cover
		// it.
		close(moved)
		synctest.Wait()
		hold <- nil
		synctest.Wait()
		gt.Expect(second.returned).To(BeTrue())
		gt.Expect(slow.returned).To(BeFalse())
		hold <- nil
		synctest.Wait()
		gt.Expect(slow.returned).To(BeTrue())
		gt.Expect(d.durable.Contains(3)).To(BeTrue())
	})
}

func TestSyncErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			g          flush.Group
			gt         = NewWithT(t)
			hold       = make(chan error)
			d          = newDrive(hold)
			ownFailed  = errors.New("own flush failed")
			failed     = errors.New("shared flush failed")
			moveFailed = errors.New("move failed")
		)
		first := start(func() error { return d.sync(&g, 1, 1) })
		unmoved := start(func() error {
			return g.Sync(1, func() error { return moveFailed }, func() error {
				return d.flush(0)
			})
		})
		gt.Expect(unmoved.returned).To(BeTrue())
		gt.Expect(unmoved.err).To(MatchError(moveFailed))

		waiters := make([]*call, 3)
		for i := range waiters {
			waiters[i] = start(func() error { return d.sync(&g, 1, i+2) })
		}
		// The waiters do not share the first flush, so they do not get its error.
		hold <- ownFailed
		synctest.Wait()
		gt.Expect(first.err).To(MatchError(ownFailed))
		for _, w := range waiters {
			gt.Expect(w.returned).To(BeFalse())
		}
		hold <- failed
		synctest.Wait()
		for _, w := range waiters {
			gt.Expect(w.returned).To(BeTrue())
			gt.Expect(w.err).To(MatchError(failed))
		}

		// A failed flush does not fail a later sync.
		later := start(func() error { return d.sync(&g, 1, 9) })
		hold <- nil
		synctest.Wait()
		gt.Expect(later.returned).To(BeTrue())
		gt.Expect(later.err).NotTo(HaveOccurred())
	})
}

func TestSyncDevices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			g            flush.Group
			gt           = NewWithT(t)
			holdA, holdB = make(chan error), make(chan error)
			a, b         = newDrive(holdA), newDrive(holdB)
		)
		onA := start(func() error { return a.sync(&g, 1, 1) })
		onB := start(func() error { return b.sync(&g, 2, 1) })
		waitsOnB := start(func() error { return b.sync(&g, 2, 2) })
		// A flush of one device runs beside a flush of another.
		gt.Expect(a.flushes).To(Equal(1))
		gt.Expect(b.flushes).To(Equal(1))

		holdB <- nil
		synctest.Wait()
		holdB <- nil
		synctest.Wait()
		gt.Expect(onB.returned).To(BeTrue())
		gt.Expect(waitsOnB.returned).To(BeTrue())
		gt.Expect(onA.returned).To(BeFalse())
		holdA <- nil
		synctest.Wait()
		gt.Expect(onA.returned).To(BeTrue())
	})
}
