// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// serial is an executor that runs one job at a time, in the order of the calls, as the
// harness of a run key does.
type serial struct {
	jobs chan func()
	done chan struct{}
}

func (s *serial) run(f func()) {
	select {
	case s.jobs <- f:
	case <-s.done:
	}
}

// executor returns the executor of a spec: one that runs one job at a time, or one that
// runs each job on a new goroutine, as production does.
func executor(oneAtATime bool) func(func()) {
	if !oneAtATime {
		return goExec
	}
	s := &serial{jobs: make(chan func(), 1024), done: make(chan struct{})}
	go func() {
		for {
			select {
			case f := <-s.jobs:
				f()
			case <-s.done:
				return
			}
		}
	}()
	DeferCleanup(func() { close(s.done) })
	return s.run
}

// ownerErrs holds the errors of owners and their hooks until the cleanup of the spec
// stops them. An error after that point is the stop itself.
type ownerErrs struct {
	mu       sync.Mutex
	errs     []error
	stopping atomic.Bool
}

func (o *ownerErrs) add(err error) {
	if err == nil || o.stopping.Load() {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.errs = append(o.errs, err)
}

func (o *ownerErrs) err() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return errors.Join(o.errs...)
}

// runOwners runs each owner until the spec ends, and waits for them all to return at
// its cleanup, before the cleanup of the executor that they share. The cleanup fails
// on an error of errs.
func runOwners(errs *ownerErrs, runs ...func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, run := range runs {
		wg.Go(func() { errs.add(run(ctx)) })
	}
	DeferCleanup(func() {
		errs.stopping.Store(true)
		cancel()
		wg.Wait()
		Expect(errs.err()).To(Succeed())
	})
}

// runOf returns the Run of cp as an owner run for runOwners.
func runOf(cp *checkpoint.Owner) func(context.Context) error {
	return func(ctx context.Context) error {
		cp.Run(ctx)
		return nil
	}
}

var _ = Describe("Check: owners that share an executor", func() {
	executors := []TableEntry{
		Entry("that runs each job on a goroutine", false),
		Entry("that runs one job at a time", true),
	}

	DescribeTable("Should write the head of a switched log, when the state owner and "+
		"the checkpointer share one", func(oneAtATime bool) {
		fs := xfs.NewMem()
		Expect(log.Prepare(fs, 2, logSize)).To(Succeed())
		w := wire(fs, executor(oneAtATime), owns{state: true, heads: true})
		runOwners(w.errs, w.st.Run, runOf(w.cp))
		Expect(w.st.Switch(2)).To(Succeed())
		Eventually(func() error { return readErr(fs, 2) }).Should(Succeed())
	}, executors)

	DescribeTable("Should switch to the next log, when the log owner and the state "+
		"owner share one", func(oneAtATime bool) {
		fs := xfs.NewMem()
		Expect(log.Prepare(fs, 1, logSize)).To(Succeed())
		Expect(log.Prepare(fs, 2, logSize)).To(Succeed())
		w := wire(fs, executor(oneAtATime), owns{log: true, state: true})
		runOwners(w.errs, w.st.Run, w.l.Run)
		Eventually(fill(w.l)).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
		Expect(w.switched).To(Receive(Equal(uint64(2))))
	}, executors)

	DescribeTable("Should switch to the next log, when the log owner and the "+
		"checkpointer share one", func(oneAtATime bool) {
		fs := xfs.NewMem()
		Expect(log.Prepare(fs, 1, logSize)).To(Succeed())
		w := wire(fs, executor(oneAtATime), owns{log: true, heads: true})
		// The log passes three quarters before the checkpointer's first step is on the
		// executor.
		runOwners(w.errs, w.l.Run)
		Eventually(fill(w.l)).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
		runOwners(w.errs, runOf(w.cp))
		Eventually(w.ready).WithTimeout(10 * time.Second).
			Should(Receive(Equal(uint64(2))))
		var e log.Entry
		e.Add(&log.Intent{Key: 1})
		MustSucceed(w.l.Append(&e).Wait())
		Eventually(w.switched).WithTimeout(10 * time.Second).
			Should(Receive(Equal(uint64(2))))
		Eventually(func() error { return readErr(fs, 2) }).Should(Succeed())
	}, executors)
})
