// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package launch_test

import (
	"bytes"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Restart", func() {
	var (
		dir   string
		g     *gate
		out   *bytes.Buffer
		cfg   launch.Config
		calls []string
	)
	stop := func() error {
		calls = append(calls, "stop")
		return nil
	}
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		g = &gate{start: installation.StartTypeDelayed}
		out = &bytes.Buffer{}
		calls = nil
		cfg = launch.Config{
			Dir:  dir,
			Gate: g,
			Start: func() error {
				calls = append(calls, "start")
				return nil
			},
			Look: func(*installation.State) (launch.Progress, error) {
				return launch.ProgressServes, nil
			},
			Interval: time.Millisecond,
		}
	})
	// expectNoHold checks that any user can start the Core.
	expectNoHold := func() {
		GinkgoHelper()
		Expect(installation.ReadHold(dir)).To(BeNil())
		Expect(g.off).To(BeFalse())
		Expect(g.start).To(Equal(installation.StartTypeDelayed))
	}

	It("Should stop the Core, then start it", func(ctx SpecContext) {
		Expect(launch.Restart(ctx, out, stop, cfg)).To(Succeed())
		Expect(calls).To(Equal([]string{"stop", "start"}))
		expectNoHold()
	})

	It("Should change nothing while the data moves", func(ctx SpecContext) {
		move := installation.Move{To: "/new", Phase: installation.MovePhaseCopying}
		Expect(installation.WriteMove(dir, move)).To(Succeed())
		refusal := MatchError("a move of the data to /new is in progress")
		Expect(launch.Restart(ctx, out, stop, cfg)).To(refusal)
		Expect(calls).To(BeEmpty())
		By("Starting a Core that is stopped while its data is copied")
		Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
		Expect(calls).To(Equal([]string{"start"}))
		calls = nil
		move.Phase = installation.MovePhaseSwitching
		Expect(installation.WriteMove(dir, move)).To(Succeed())
		Expect(launch.Restart(ctx, out, stop, cfg)).To(refusal)
		Expect(launch.Launch(ctx, out, cfg)).To(refusal)
		Expect(calls).To(BeEmpty())
		By("Letting the move itself start the Core")
		Expect(launch.Start(ctx, out, cfg)).To(Succeed())
		Expect(calls).To(Equal([]string{"start"}))
	})

	It("Should change nothing while an update goes on", func(ctx SpecContext) {
		update := installation.Update{
			Phase: installation.UpdatePhaseRunning,
			Step:  installation.UpdateStepStop,
			To:    new("0.64.0"),
		}
		Expect(installation.WriteUpdate(dir, update)).To(Succeed())
		Expect(launch.Restart(ctx, out, stop, cfg)).
			To(MatchError("an update or an undo of the Core is in progress"))
		Expect(calls).To(BeEmpty())
		update.Phase = installation.UpdatePhaseWaiting
		Expect(installation.WriteUpdate(dir, update)).To(Succeed())
		Expect(launch.Restart(ctx, out, stop, cfg)).To(Succeed())
		Expect(calls).To(Equal([]string{"stop", "start"}))
	})

	It("Should not start a Core that did not stop", func(ctx SpecContext) {
		Expect(launch.Restart(ctx, out, func() error {
			return errors.New("no answer")
		}, cfg)).To(MatchError(
			"the Core did not stop, so it did not start again: no answer",
		))
		Expect(calls).To(BeEmpty())
		expectNoHold()
	})

	It("Should leave no hold on a Core that does not start again", func(
		ctx SpecContext,
	) {
		cfg.Look = func(*installation.State) (launch.Progress, error) {
			return launch.ProgressStopped, nil
		}
		Expect(launch.Restart(ctx, out, stop, cfg)).
			To(MatchError(HavePrefix("the Core stopped before it was ready")))
		Expect(calls).To(Equal([]string{"stop", "start"}))
		expectNoHold()
	})

	It("Should change nothing while a hold is on", func(ctx SpecContext) {
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		Expect(launch.Restart(ctx, out, stop, cfg)).
			To(MatchError(ContainSubstring(" stopped the Core on ")))
		Expect(calls).To(BeEmpty())
		Expect(installation.ReadHold(dir)).To(HaveValue(HaveField("User", "ana")))
		Expect(g.off).To(BeTrue())
	})

	It("Should not stop a Core whose service another program disabled", func(
		ctx SpecContext,
	) {
		g.off = true
		Expect(launch.Restart(ctx, out, stop, cfg)).
			To(MatchError(HavePrefix("the Core service is disabled")))
		Expect(calls).To(BeEmpty())
	})

	It("Should keep a hold that another administrator starts during the stop", func(
		ctx SpecContext,
	) {
		Expect(launch.Restart(ctx, out, func() error {
			return errors.Combine(stop(), launch.Hold(dir, "ana", g))
		}, cfg)).To(MatchError(ContainSubstring(" stopped the Core on ")))
		Expect(calls).To(Equal([]string{"stop"}))
		Expect(installation.ReadHold(dir)).To(HaveValue(HaveField("User", "ana")))
		Expect(g.off).To(BeTrue())
	})
})

var _ = Describe("Relaunch", func() {
	var (
		dir   string
		g     *gate
		cfg   launch.Config
		calls []string
	)
	stop := func() error {
		calls = append(calls, "stop")
		return nil
	}
	relaunch := func(ctx SpecContext, held *installation.Hold) error {
		return launch.Relaunch(ctx, &bytes.Buffer{}, held, stop, cfg)
	}
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		g = &gate{start: installation.StartTypeDelayed}
		calls = nil
		cfg = launch.Config{
			Dir:  dir,
			Gate: g,
			Start: func() error {
				calls = append(calls, "start")
				return nil
			},
			Look: func(*installation.State) (launch.Progress, error) {
				return launch.ProgressServes, nil
			},
			Interval: time.Millisecond,
		}
	})

	It("Should stop the Core, then start it", func(ctx SpecContext) {
		Expect(launch.CheckRelaunch(dir, g)).To(BeNil())
		Expect(relaunch(ctx, nil)).To(Succeed())
		Expect(calls).To(Equal([]string{"stop", "start"}))
	})

	It("Should end a hold and start the Core", func(ctx SpecContext) {
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		held := MustSucceed(launch.CheckRelaunch(dir, g))
		Expect(held).To(HaveValue(HaveField("User", "ana")))
		Expect(relaunch(ctx, held)).To(Succeed())
		Expect(calls).To(Equal([]string{"stop", "start"}))
		Expect(installation.ReadHold(dir)).To(BeNil())
		Expect(g.off).To(BeFalse())
		Expect(g.start).To(Equal(installation.StartTypeDelayed))
	})

	It("Should keep a hold that begins after the check", func(ctx SpecContext) {
		held := MustSucceed(launch.CheckRelaunch(dir, g))
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		Expect(relaunch(ctx, held)).
			To(MatchError(HavePrefix("ana stopped the Core on ")))
		Expect(calls).To(BeEmpty())
		Expect(installation.ReadHold(dir)).To(HaveValue(HaveField("User", "ana")))
		Expect(g.off).To(BeTrue())
	})

	It("Should keep a hold that begins after the one that it ended", func(
		ctx SpecContext,
	) {
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		held := MustSucceed(launch.CheckRelaunch(dir, g))
		Expect(relaunch(ctx, held)).To(Succeed())
		Expect(launch.Hold(dir, "ben", g)).To(Succeed())
		calls = nil
		Expect(relaunch(ctx, held)).
			To(MatchError(HavePrefix("ben stopped the Core on ")))
		Expect(calls).To(BeEmpty())
		Expect(installation.ReadHold(dir)).To(HaveValue(HaveField("User", "ben")))
		Expect(g.off).To(BeTrue())
	})

	DescribeTable("Should keep the hold when it refuses",
		func(ctx SpecContext, write func() error, message string) {
			Expect(launch.Hold(dir, "ana", g)).To(Succeed())
			held := MustSucceed(launch.CheckRelaunch(dir, g))
			Expect(write()).To(Succeed())
			Expect(launch.CheckRelaunch(dir, g)).Error().To(MatchError(message))
			Expect(relaunch(ctx, held)).To(MatchError(message))
			Expect(calls).To(BeEmpty())
			Expect(installation.ReadHold(dir)).To(HaveValue(HaveField("User", "ana")))
			Expect(g.off).To(BeTrue())
		},
		Entry("during a move of the data", func() error {
			return installation.WriteMove(dir, installation.Move{
				To:    "/new",
				Phase: installation.MovePhaseCopying,
			})
		}, "a move of the data to /new is in progress"),
		Entry("during an update", func() error {
			return installation.WriteUpdate(dir, installation.Update{
				Phase: installation.UpdatePhaseRunning,
				Step:  installation.UpdateStepStop,
				To:    new("0.64.0"),
			})
		}, "an update or an undo of the Core is in progress"),
	)

	It("Should not start a service that another program disabled", func(
		ctx SpecContext,
	) {
		g.off = true
		refusal := MatchError(HavePrefix("the Core service is disabled"))
		Expect(launch.CheckRelaunch(dir, g)).Error().To(refusal)
		Expect(relaunch(ctx, nil)).To(refusal)
		Expect(calls).To(BeEmpty())
	})

	It("Should return the error of a gate that does not answer", func(
		ctx SpecContext,
	) {
		g.offErr = errors.New("no answer")
		Expect(launch.CheckRelaunch(dir, g)).Error().To(MatchError("no answer"))
		Expect(relaunch(ctx, nil)).To(MatchError("no answer"))
		Expect(calls).To(BeEmpty())
	})

	It("Should not start a Core whose hold does not end", func(ctx SpecContext) {
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		held := MustSucceed(launch.CheckRelaunch(dir, g))
		g.err = errors.New("no right")
		Expect(relaunch(ctx, held)).To(MatchError("no right"))
		Expect(calls).To(BeEmpty())
	})
})

var _ = Describe("Start", func() {
	var (
		dir    string
		g      *gate
		starts int
		cfg    launch.Config
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		g = &gate{start: installation.StartTypeAutomatic}
		starts = 0
		cfg = launch.Config{
			Dir:   dir,
			Gate:  g,
			Start: func() error { starts++; return nil },
			Look: func(*installation.State) (launch.Progress, error) {
				return launch.ProgressServes, nil
			},
			Interval: time.Millisecond,
		}
	})

	It("Should start the Core", func(ctx SpecContext) {
		Expect(launch.Start(ctx, &bytes.Buffer{}, cfg)).To(Succeed())
		Expect(starts).To(Equal(1))
	})

	It("Should not end a hold", func(ctx SpecContext) {
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		Expect(launch.Start(ctx, &bytes.Buffer{}, cfg)).
			To(MatchError(ContainSubstring(" stopped the Core on ")))
		Expect(starts).To(BeZero())
		Expect(installation.ReadHold(dir)).To(HaveValue(HaveField("User", "ana")))
		Expect(g.off).To(BeTrue())
	})
})
