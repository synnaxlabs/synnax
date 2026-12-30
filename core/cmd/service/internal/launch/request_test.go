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
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("RequestRestart", func() {
	var (
		dir      string
		g        *gate
		out      *bytes.Buffer
		cfg      launch.Config
		requests int
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		g = &gate{start: installation.StartTypeAutomatic}
		out = &bytes.Buffer{}
		requests = 0
		// The state of this process, which lives.
		reporter := MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:      dir,
			Version:  "0.64.0",
			Interval: time.Millisecond,
		}))
		DeferCleanup(func() { reporter.Close(nil) })
		reporter.Running([]installation.Address{})
		Eventually(installation.ReadState).WithArguments(dir).
			Should(HaveField("Phase", installation.PhaseRunning))
		cfg = launch.Config{
			Dir:  dir,
			Gate: g,
			Start: func() error {
				Fail("the Core starts by itself")
				return nil
			},
			Look: func(state *installation.State) (launch.Progress, error) {
				switch {
				case state == nil:
					return launch.ProgressNone, nil
				case state.Phase == installation.PhaseRunning:
					return launch.ProgressServes, nil
				case state.Phase == installation.PhaseFailed:
					return launch.ProgressStopped, nil
				default:
					return launch.ProgressMoves, nil
				}
			},
			Interval: time.Millisecond,
			Quiet:    10 * time.Second,
		}
	})
	// become replaces the state with one of another process, which does not live. On
	// Linux, the next ID can be a thread of this process, which lives.
	become := func(phase installation.Phase, cause installation.Cause) {
		GinkgoHelper()
		state := *MustSucceed(installation.ReadState(dir))
		state.Started--
		state.Phase, state.Step = phase, installation.StepData
		state.Updated = telem.NewTimeStamp(time.Now())
		if cause.Variant != nil {
			state.Cause = &cause
		}
		Expect(xfs.ReplaceFile(
			filepath.Join(dir, "core.json"),
			bytes.NewReader(MustSucceed(json.Marshal(state))),
			0o644,
		)).To(Succeed())
	}
	request := func() error { requests++; return nil }

	It("Should wait until another process serves", func(ctx SpecContext) {
		Expect(launch.RequestRestart(ctx, out, func() error {
			go func() {
				defer GinkgoRecover()
				time.Sleep(20 * time.Millisecond)
				become(installation.PhaseStarting, installation.Cause{})
				time.Sleep(50 * time.Millisecond)
				become(installation.PhaseRunning, installation.Cause{})
			}()
			return request()
		}, cfg)).To(Succeed())
		Expect(requests).To(Equal(1))
		Expect(out.String()).
			To(ContainSubstring(launch.StepText(installation.StepData) + "\n"))
	}, SpecTimeout(time.Minute))

	It("Should start a Core that never wrote a state", func(ctx SpecContext) {
		folder := MustOpen(os.OpenRoot(dir))
		state := MustSucceed(folder.ReadFile("core.json"))
		Expect(folder.Remove("core.json")).To(Succeed())
		Expect(launch.RequestRestart(ctx, out, func() error {
			return folder.WriteFile("core.json", state, 0o644)
		}, cfg)).To(Succeed())
	}, SpecTimeout(time.Minute))

	It("Should return why the Core did not start again", func(ctx SpecContext) {
		Expect(launch.RequestRestart(ctx, out, func() error {
			become(installation.PhaseFailed, installation.Cause{
				Variant: installation.OtherCause{
					BaseCause: installation.BaseCause{Message: "a problem"},
				},
			})
			return nil
		}, cfg)).To(MatchError("the Core did not start: a problem"))
	}, SpecTimeout(time.Minute))

	It("Should fail when the Core goes on", func(ctx SpecContext) {
		cfg.Patience = 10 * time.Millisecond
		Expect(launch.RequestRestart(ctx, out, request, cfg)).To(MatchError(
			"the Core did not restart. Run `synnax service log` to see why",
		))
		Expect(requests).To(Equal(1))
	}, SpecTimeout(time.Minute))

	It("Should fail when the Core stops and does not start", func(ctx SpecContext) {
		cfg.Quiet = 10 * time.Millisecond
		become(installation.PhaseRunning, installation.Cause{})
		Expect(launch.RequestRestart(ctx, out, request, cfg)).
			To(MatchError(HavePrefix("the Core stopped, and it did not start again")))
	}, SpecTimeout(time.Minute))

	It("Should wait through a state that it cannot read", func(ctx SpecContext) {
		folder := MustOpen(os.OpenRoot(dir))
		state := MustSucceed(folder.ReadFile("core.json"))
		Expect(launch.RequestRestart(ctx, out, func() error {
			go func() {
				defer GinkgoRecover()
				time.Sleep(20 * time.Millisecond)
				Expect(folder.WriteFile("core.json", state, 0o644)).To(Succeed())
				become(installation.PhaseRunning, installation.Cause{})
			}()
			return folder.WriteFile("core.json", state[:len(state)/2], 0o644)
		}, cfg)).To(Succeed())
	}, SpecTimeout(time.Minute))

	It("Should say that it cannot read the state of a Core that does not start", func(
		ctx SpecContext,
	) {
		cfg.Quiet = 10 * time.Millisecond
		Expect(launch.RequestRestart(ctx, out, func() error {
			return os.WriteFile(filepath.Join(dir, "core.json"), []byte("{"), 0o644)
		}, cfg)).To(MatchError(And(
			HavePrefix("the Core stopped, and it did not start again"),
			ContainSubstring("failed to read "),
		)))
	}, SpecTimeout(time.Minute))

	It("Should ask for nothing while an update goes on", func(ctx SpecContext) {
		Expect(installation.WriteUpdate(dir, installation.Update{
			Phase: installation.UpdatePhaseRunning,
			Step:  installation.UpdateStepStop,
			To:    new("0.64.0"),
		})).To(Succeed())
		Expect(launch.RequestRestart(ctx, out, request, cfg)).
			To(MatchError("an update or an undo of the Core is in progress"))
		Expect(requests).To(BeZero())
	})

	It("Should ask for nothing while a hold is on", func(ctx SpecContext) {
		Expect(launch.Hold(dir, "ana", g)).To(Succeed())
		Expect(launch.RequestRestart(ctx, out, request, cfg)).
			To(MatchError(ContainSubstring(" stopped the Core on ")))
		Expect(requests).To(BeZero())
	})

	It("Should return the error of the request", func(ctx SpecContext) {
		Expect(launch.RequestRestart(ctx, out, func() error {
			return errors.New("no service")
		}, cfg)).To(MatchError("no service"))
	})

	It("Should stop waiting when the context ends", func(ctx SpecContext) {
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(launch.RequestRestart(ended, out, request, cfg)).
			To(MatchError(context.Canceled))
	})
})
