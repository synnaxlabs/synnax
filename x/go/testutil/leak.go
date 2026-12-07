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
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/onsi/gomega/gleak"
)

// ShouldNotLeakGoroutines snapshots the currently running goroutines and registers a
// Ginkgo DeferCleanup that asserts no new goroutines remain when the enclosing node
// finishes.
//
// Place this inside a lifecycle hook (BeforeSuite, BeforeAll, BeforeEach,
// JustBeforeEach). Do not call it from inside an It block unless you specifically want
// a mid-test baseline.
//
// For the common case of "check every spec in this Describe", prefer
// ShouldNotLeakGoroutinesPerSpec.
func ShouldNotLeakGoroutines() {
	snapshot := gleak.Goroutines()
	ginkgo.DeferCleanup(func() { assertNoLeakedGoroutines(snapshot) })
}

// ShouldNotLeakGoroutinesPerSpec wires per-spec leak checking into the current
// container. Every spec inside it gets a fresh snapshot taken just before the spec body
// runs and a cleanup assertion that fires after every AfterEach and DeferCleanup the
// user registered.
//
// Two hooks split the work to satisfy contradictory ordering constraints:
//
// 1. The DeferCleanup that runs the assertion is registered from a BeforeEach (early in
// spec setup) so that Ginkgo's LIFO cleanup chain runs every user-registered
// DeferCleanup BEFORE the leak check fires.
//
// 2. The snapshot itself is captured in a JustBeforeEach (the last hook before the spec
// body) so that goroutines spawned by BeforeEach AND BeforeAll setup are part of the
// steady-state baseline.
//
// The snapshot is stashed in a holder allocated fresh for every spec, so the assertion
// DeferCleanup closes over a stable per-spec value even though snapshot capture happens
// later in the lifecycle.
//
// Returns a bool so it can be invoked at file scope for suite-wide coverage:
//
//	var _ = ShouldNotLeakGoroutinesPerSpec()
func ShouldNotLeakGoroutinesPerSpec() bool {
	var current *snapshotHolder
	ginkgo.BeforeEach(func() {
		h := &snapshotHolder{}
		current = h
		ginkgo.DeferCleanup(func() {
			// If a BeforeEach panicked or skipped before JustBeforeEach captured the
			// snapshot, h.snapshot is nil. Running the assertion in that state would
			// treat every currently running goroutine as a leak, stacking a noisy
			// second failure on top of the real one. Bail out instead.
			if h.snapshot == nil {
				return
			}
			assertNoLeakedGoroutines(h.snapshot)
		})
	})
	return ginkgo.JustBeforeEach(func() { current.snapshot = gleak.Goroutines() })
}

type snapshotHolder struct{ snapshot []gleak.Goroutine }

// assertNoLeakedGoroutines runs the leak assertion synchronously against the supplied
// baseline, ignoring goroutines that are known to be unstoppable process-globals.
func assertNoLeakedGoroutines(snapshot []gleak.Goroutine) {
	ginkgo.GinkgoHelper()
	args := []any{
		snapshot,
		// fasthttp lazily starts a single process-global goroutine (guarded by
		// serverDateOnce) the first time any server writes a response; it refreshes the
		// cached HTTP Date header every second and loops forever with no way to stop
		// it. Upstream closed the request to add a shutdown mechanism as not-planned:
		// https://github.com/valyala/fasthttp/issues/2257
		gleak.IgnoringCreator("github.com/valyala/fasthttp.updateServerDate"),
		// Pebble gives every WAL file a flushLoop goroutine that lives until that WAL
		// is closed. The commit that fills a memtable rotates the WAL, replacing the
		// goroutine 1:1 with one for the new WAL file — a swap, not a leak. Against a
		// DB shared across specs the swap lands mid-spec (pebble's first memtable is
		// only 256KB, doubling per rotation, so cumulative suite writes cross the early
		// boundaries), and the per-spec check would misattribute the replacement to
		// whichever spec was running. An unclosed DB is still caught through its other
		// long-lived goroutines (e.g. pebble's cleanupManager.mainLoop).
		gleak.IgnoringCreator("github.com/cockroachdb/pebble/v2/record.NewLogWriter"),
		// A large commit to a shared DB starts flushes, compactions, and table stats
		// jobs that can outlast the spec. Each job ends by itself, and closing the DB
		// waits for it.
		gleak.IgnoringCreator(
			"github.com/cockroachdb/pebble/v2.(*DB).maybeScheduleFlush",
		),
		gleak.IgnoringCreator(
			"github.com/cockroachdb/pebble/v2.(*DB).runPickedCompaction",
		),
		gleak.IgnoringCreator(
			"github.com/cockroachdb/pebble/v2.(*DB).tryScheduleDeleteOnlyCompaction",
		),
		gleak.IgnoringCreator(
			"github.com/cockroachdb/pebble/v2.(*DB).maybeCollectTableStatsLocked",
		),
		gleak.IgnoringCreator("github.com/cockroachdb/pebble/v2.(*Iterator).Close"),
		gleak.IgnoringCreator(
			"github.com/cockroachdb/pebble/v2/sstable.newColumnarWriter",
		),
		gleak.IgnoringCreator("github.com/cockroachdb/pebble/v2/sstable.newWriteQueue"),
	}
	gomega.Eventually(gleak.Goroutines).ShouldNot(gleak.HaveLeaked(args...))
}
