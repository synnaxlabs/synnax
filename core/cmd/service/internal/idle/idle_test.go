// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package idle_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/idle"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// idleTime is how long the Core must record nothing.
const idleTime = 30 * time.Second

var _ = Describe("Watch", func() {
	var (
		dir     string
		clock   *timetestutil.Clock
		idleFor time.Duration
		resumes int
		failure error
	)
	BeforeEach(func(ctx SpecContext) {
		dir = filepath.Join(GinkgoT().TempDir(), "state")
		clock = timetestutil.NewClock(time.Unix(1766500000, 0))
		idleFor, resumes, failure = idleTime, 0, nil
		watchCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan struct{})
		// The watch reads the variables only between an Advance of the clock and its
		// next timer, so look needs no lock.
		go func() {
			defer close(done)
			idle.Watch(watchCtx, idle.Config{
				StateDir: dir,
				Idle:     func() time.Duration { return idleFor },
				Resume:   func(context.Context) error { resumes++; return failure },
				Clock:    clock,
			})
		}()
		DeferCleanup(func() {
			stop()
			Eventually(done).Should(BeClosed())
			Expect(clock.Pending()).To(BeZero())
		})
		Eventually(clock.Pending).Should(Equal(1))
	})
	write := func(phase installation.UpdatePhase) {
		GinkgoHelper()
		Expect(installation.WriteUpdate(dir, installation.Update{
			Phase: phase,
			Step:  installation.UpdateStepDownload,
		})).To(Succeed())
	}
	// next returns how long the watch waits before it looks again.
	next := func() time.Duration { return clock.Deadlines()[0].Sub(clock.Now()) }
	// look lets the watch look once, and returns how long it waits after it.
	look := func() time.Duration {
		GinkgoHelper()
		clock.Advance(next())
		Eventually(clock.Pending).Should(Equal(1))
		return next()
	}

	It("Should start an update that waits", func() {
		write(installation.UpdatePhaseWaiting)
		Expect(look()).To(Equal(time.Minute))
		Expect(resumes).To(Equal(1))
	})

	It("Should start it also when the Console can no longer start one", func() {
		reporter := MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:     dir,
			Version: "0.63.0",
		}))
		DeferCleanup(func() { reporter.Close(nil) })
		reporter.ConsoleUpdates(false)
		write(installation.UpdatePhaseWaiting)
		look()
		Expect(resumes).To(Equal(1))
	})

	It("Should try again when the updater did not stop the Core", func() {
		failure = errors.New("no program")
		write(installation.UpdatePhaseWaiting)
		look()
		Expect(look()).To(Equal(time.Minute))
		Expect(resumes).To(Equal(2))
	})

	It("Should wait until the Core is idle for long enough", func() {
		write(installation.UpdatePhaseWaiting)
		idleFor = idleTime - 1
		Expect(look()).To(Equal(5 * time.Second))
		Expect(resumes).To(BeZero())
		idleFor++
		look()
		Expect(resumes).To(Equal(1))
	})

	DescribeTable("Should start no update that does not wait",
		func(phase installation.UpdatePhase) {
			write(phase)
			Expect(look()).To(Equal(5 * time.Second))
			Expect(resumes).To(BeZero())
		},
		Entry("in progress", installation.UpdatePhaseRunning),
		Entry("done", installation.UpdatePhaseDone),
		Entry("failed", installation.UpdatePhaseFailed),
	)

	It("Should start nothing with no update", func() {
		look()
		Expect(resumes).To(BeZero())
	})

	It("Should start nothing when it cannot read the update", func() {
		Expect(os.WriteFile(dir, nil, 0o600)).To(Succeed())
		look()
		Expect(resumes).To(BeZero())
	})
})
