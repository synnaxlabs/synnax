// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/x/errors"
)

// GoRun calls run in a goroutine with a child of ctx. It returns once that goroutine
// and the goroutines it starts, directly or through others, are parked or gone and none
// appears between two polls. The goroutines of run are then in the baseline of a later
// leak check. Until ctx ends, it waits as long as they take. When ctx ends before they
// settle, by its deadline or a cancel, it ends the child and panics with their states.
// While it waits, each Ginkgo progress report, such as the report of a timeout, holds
// their states. The returned stop ends the child, waits for run to return, and returns
// its error. Later calls to stop return the same error. GoRun works outside Ginkgo,
// such as in benchmarks.
func GoRun(
	ctx context.Context,
	run func(ctx context.Context) error,
) (stop func() error) {
	runCtx, cancel := context.WithCancel(ctx)
	errs := make(chan error, 1)
	id := make(chan uint64, 1)
	go func() {
		id <- currentGoroutineID()
		errs <- run(runCtx)
	}()
	root := <-id
	detach := ginkgo.AttachProgressReporter(func() string {
		var d stackDumper
		return "the goroutines of the run have not settled:" +
			goroutineStates(descendants(&d, root))
	})
	defer detach()
	if err := waitUntilSettled(ctx, root); err != nil {
		cancel()
		panic(err)
	}
	return sync.OnceValue(func() error {
		cancel()
		return <-errs
	})
}

// StartRun calls run with GoRun under a child of GinkgoT().Context(), so the run
// outlives the setup node that calls StartRun. Ginkgo ends that context only at
// cleanup, so StartRun waits as long as the run takes to settle. The returned stop ends
// the run, waits for it to return, and asserts that its error satisfies every matcher,
// or is nil when there are no matchers. A DeferCleanup calls stop, and stop does
// nothing after its first call.
func StartRun(
	run func(ctx context.Context) error,
	matchers ...types.GomegaMatcher,
) (stop func()) {
	ginkgo.GinkgoHelper()
	stopRun := GoRun(ginkgo.GinkgoT().Context(), run)
	matcher := gomega.Succeed()
	if len(matchers) > 0 {
		matcher = gomega.SatisfyAll(matchers...)
	}
	stop = sync.OnceFunc(func() {
		returned, err := awaitStop(stopRun, stopTimeout, ginkgo.GinkgoWriter)
		gomega.Expect(returned).To(
			gomega.BeTrue(),
			"the run did not return within %s of its stop, and the spec output holds "+
				"the stack of every goroutine",
			stopTimeout,
		)
		gomega.Expect(err).To(matcher)
	})
	ginkgo.DeferCleanup(stop)
	return stop
}

// awaitStop calls stopRun and waits up to timeout for it to return, and then returns
// its error. When timeout passes first, it writes the stack of every goroutine to w and
// reports false.
func awaitStop(
	stopRun func() error,
	timeout time.Duration,
	w io.Writer,
) (returned bool, err error) {
	errs := make(chan error, 1)
	go func() { errs <- stopRun() }()
	select {
	case err = <-errs:
		return true, err
	case <-time.After(timeout):
		var d stackDumper
		_, err = fmt.Fprintf(
			w,
			"the run did not return within %s of its stop. The stack of every "+
				"goroutine:\n\n%s\n",
			timeout,
			d.dump(),
		)
		return false, err
	}
}

const (
	stopTimeout = 10 * time.Second
	// settleWindow is how long a parked run must start no goroutine before it counts as
	// settled.
	settleWindow = time.Millisecond
	// minPollInterval is the first wait before the next poll of a run that is not
	// parked. The wait doubles up to settleWindow.
	minPollInterval = 20 * time.Microsecond
	// maxQuiesceYields bounds the yields of quiesce.
	maxQuiesceYields = 64
)

// waitUntilSettled waits until the goroutine with ID root and every goroutine it
// started, directly or through others, are parked or gone, and no goroutine of that set
// appears for settleWindow after. A poll that finds the set parked sleeps settleWindow,
// and needs no second dump when the process starts no goroutine at all in that time.
// Once ctx ends, the first poll that finds them not settled returns an error with their
// states.
func waitUntilSettled(ctx context.Context, root uint64) error {
	var (
		start    = time.Now()
		dumper   stackDumper
		prev     []uint64
		interval = minPollInterval
	)
	quiesce()
	for {
		created := goroutinesCreated()
		gs := descendants(&dumper, root)
		ids := make([]uint64, len(gs))
		settled := true
		for i, g := range gs {
			ids[i] = g.id
			settled = settled && parked(g.state)
		}
		if settled && slices.Equal(ids, prev) {
			return nil
		}
		if ctx.Err() != nil {
			return unsettledError(gs, time.Since(start), context.Cause(ctx))
		}
		if !settled {
			prev = nil
			time.Sleep(interval)
			interval = min(2*interval, settleWindow)
			continue
		}
		time.Sleep(settleWindow)
		if goroutinesCreated() == created {
			return nil
		}
		prev = ids
	}
}

// quiesce yields until the process starts no goroutine across two yields in a row, so
// the first dump of a run rarely finds the goroutines it starts still on their way. It
// does not stop the world.
func quiesce() {
	prev := goroutinesCreated()
	for range maxQuiesceYields {
		runtime.Gosched()
		runtime.Gosched()
		created := goroutinesCreated()
		if created == prev {
			return
		}
		prev = created
	}
}

// parked reports whether a goroutine in state waits on a channel, a select, a timer, a
// sync.Cond, a sync.WaitGroup, or IO, as the goroutines of a settled run do. A
// goroutine that runs, is in a system call, or waits for a lock or the garbage
// collector is still on its way.
func parked(state string) bool {
	reason, _, _ := strings.Cut(state, ",")
	switch strings.TrimSuffix(reason, " (scan)") {
	case "chan receive", "chan send", "chan receive (nil chan)", "chan send (nil chan)",
		"select", "select (no cases)", "sleep", "sync.Cond.Wait", "sync.WaitGroup.Wait",
		"IO wait":
		return true
	}
	return false
}

// unsettledError describes the goroutines of a run that did not settle before its
// context ended with cause.
func unsettledError(gs []goroutineInfo, waited time.Duration, cause error) error {
	return errors.Newf(
		"the goroutines of the run did not settle within %s, when its context ended "+
			"with %s:%s",
		waited.Round(time.Millisecond),
		cause.Error(),
		goroutineStates(gs),
	)
}

// goroutineStates lists the ID, state, and top function of each goroutine in gs, one to
// a line.
func goroutineStates(gs []goroutineInfo) string {
	var b strings.Builder
	for _, g := range gs {
		fmt.Fprintf(&b, "\n  goroutine %d [%s]: %s", g.id, g.state, g.top)
	}
	return b.String()
}

// descendants returns root and the goroutines it started, directly or through others,
// sorted by ID, from one dump of d. Goroutine IDs do not follow creation order across
// processors, so it follows the creator of each goroutine instead.
func descendants(d *stackDumper, root uint64) []goroutineInfo {
	all := d.goroutines()
	children := make(map[uint64][]goroutineInfo, len(all))
	queue := make([]goroutineInfo, 0, 1)
	for _, g := range all {
		if g.id == root {
			queue = append(queue, g)
		}
		if g.creator != 0 {
			children[g.creator] = append(children[g.creator], g)
		}
	}
	var gs []goroutineInfo
	for len(queue) > 0 {
		g := queue[0]
		queue = queue[1:]
		gs = append(gs, g)
		queue = append(queue, children[g.id]...)
	}
	slices.SortFunc(gs, func(a, b goroutineInfo) int { return cmp.Compare(a.id, b.id) })
	return gs
}
