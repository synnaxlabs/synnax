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
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Launch", func() {
	var (
		dir string
		g   *gate
		out *bytes.Buffer
		cfg launch.Config
	)
	open := func() *installation.Reporter {
		GinkgoHelper()
		reporter := MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:      dir,
			Version:  "0.64.0",
			Interval: time.Millisecond,
		}))
		DeferCleanup(func() { reporter.Close(nil) })
		return reporter
	}
	look := func(state *installation.State) (launch.Progress, error) {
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
	}
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		g = &gate{start: installation.StartTypeAutomatic}
		out = &bytes.Buffer{}
		cfg = launch.Config{
			Dir:      dir,
			Gate:     g,
			Start:    func() error { return nil },
			Look:     look,
			Interval: time.Millisecond,
			Quiet:    10 * time.Second,
		}
	})

	It("Should print each step and return once the Core serves", func(ctx SpecContext) {
		cfg.Start = func() error {
			reporter := open()
			reporter.Step(installation.StepData)
			go func() {
				defer GinkgoRecover()
				Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
					Should(HaveField("Step", installation.StepData))
				time.Sleep(50 * time.Millisecond)
				reporter.Running([]installation.Address{{
					Host: "127.0.0.1",
					Port: 9090,
				}})
			}()
			return nil
		}
		Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
		Expect(out.String()).
			To(ContainSubstring(launch.StepText(installation.StepData) + "\n"))
	}, SpecTimeout(time.Minute))

	It("Should return the cause of a Core that fails", func(ctx SpecContext) {
		cfg.Start = func() error {
			open().Close(&installation.Cause{Variant: installation.PortInUseCause{
				BaseCause: installation.BaseCause{Message: "port 9090 is\x1b in use"},
				Port:      9090,
			}})
			return nil
		}
		err := launch.Launch(ctx, out, cfg)
		Expect(err).To(MatchError("the Core did not start: port 9090 is  in use"))
		Expect(errors.Is(err, launch.ErrPortInUse)).To(BeTrue())
	})

	It("Should not blame the port for another cause", func(ctx SpecContext) {
		cfg.Start = func() error {
			open().Close(&installation.Cause{Variant: installation.OtherCause{
				BaseCause: installation.BaseCause{Message: "a problem"},
			}})
			return nil
		}
		err := launch.Launch(ctx, out, cfg)
		Expect(err).To(MatchError("the Core did not start: a problem"))
		Expect(errors.Is(err, launch.ErrPortInUse)).To(BeFalse())
	})

	It("Should not blame an old cause for a Core that stops with none", func(
		ctx SpecContext,
	) {
		open().Close(&installation.Cause{Variant: installation.OtherCause{
			BaseCause: installation.BaseCause{Message: "an old problem"},
		}})
		cfg.Start = func() error {
			open()
			return nil
		}
		cfg.Look = func(*installation.State) (launch.Progress, error) {
			return launch.ProgressStopped, nil
		}
		Expect(launch.Launch(ctx, out, cfg)).To(MatchError(And(
			HavePrefix("the Core stopped before it was ready"),
			Not(ContainSubstring("an old problem")),
		)))
	})

	It("Should ignore the state of a Core that ended before the start", func(
		ctx SpecContext,
	) {
		open().Close(nil)
		time.Sleep(time.Millisecond)
		seen := false
		cfg.Look = func(state *installation.State) (launch.Progress, error) {
			seen = seen || state != nil
			return launch.ProgressServes, nil
		}
		Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
		Expect(seen).To(BeFalse())
	})

	It("Should return at once for a Core that serves already", func(ctx SpecContext) {
		open().Running([]installation.Address{})
		Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
			Should(HaveField("Phase", installation.PhaseRunning))
		time.Sleep(time.Millisecond)
		Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
	}, SpecTimeout(time.Minute))

	It("Should give up on a start that shows no progress", func(ctx SpecContext) {
		cfg.Quiet = 10 * time.Millisecond
		Expect(launch.Launch(ctx, out, cfg)).
			To(MatchError(ContainSubstring("shows no progress for 10ms")))
	})

	Describe("A state that this version cannot read", func() {
		BeforeEach(func() {
			open().Close(nil)
			Expect(os.WriteFile(
				filepath.Join(dir, "core.json"),
				[]byte(`{"phase": "paused"}`),
				0o644,
			)).To(Succeed())
		})

		It("Should not stop the start", func(ctx SpecContext) {
			seen := false
			cfg.Look = func(state *installation.State) (launch.Progress, error) {
				if state == nil && !seen {
					seen = true
					open().Running([]installation.Address{})
				}
				return look(state)
			}
			Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
			Expect(seen).To(BeTrue())
		})

		It("Should be in the error of a start with no progress", func(ctx SpecContext) {
			cfg.Quiet = 10 * time.Millisecond
			Expect(launch.Launch(ctx, out, cfg)).To(MatchError(And(
				HavePrefix("the start of the Core shows no progress for 10ms. Run "),
				ContainSubstring("failed to read %s", filepath.Join(dir, "core.json")),
			)))
		})

		It("Should be in the error of a Core that stopped", func(ctx SpecContext) {
			cfg.Look = func(*installation.State) (launch.Progress, error) {
				return launch.ProgressStopped, nil
			}
			Expect(launch.Launch(ctx, out, cfg)).To(MatchError(And(
				HavePrefix("the Core stopped before it was ready. Run "),
				ContainSubstring("failed to read %s", filepath.Join(dir, "core.json")),
			)))
		})
	})

	It("Should wait for a start that goes on", func(ctx SpecContext) {
		cfg.Quiet = 20 * time.Millisecond
		began := time.Now()
		cfg.Look = func(*installation.State) (launch.Progress, error) {
			if time.Since(began) > 10*cfg.Quiet {
				return launch.ProgressServes, nil
			}
			return launch.ProgressMoves, nil
		}
		Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
	})

	It("Should stop waiting when the context ends", func(ctx SpecContext) {
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(launch.Launch(ended, out, cfg)).To(MatchError(context.Canceled))
	})

	It("Should return the errors of the service manager", func(ctx SpecContext) {
		cfg.Look = func(*installation.State) (launch.Progress, error) {
			return launch.ProgressNone, errors.New("no answer")
		}
		Expect(launch.Launch(ctx, out, cfg)).To(MatchError("no answer"))
		cfg.Start = func() error { return errors.New("no service") }
		Expect(launch.Launch(ctx, out, cfg)).To(MatchError("no service"))
	})

	It("Should not change a service with no hold", func(ctx SpecContext) {
		g.err = errors.New("changed")
		cfg.Start = func() error {
			open().Running([]installation.Address{})
			return nil
		}
		Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
	})

	Describe("Hold", func() {
		BeforeEach(func() {
			Expect(installation.WriteHold(dir, installation.Hold{
				User:      "Operator",
				Created:   telem.NewTimeStamp(time.Now()),
				StartType: installation.StartTypeManual,
			})).To(Succeed())
			g.off = true
		})

		It("Should end a hold before the start", func(ctx SpecContext) {
			cfg.Start = func() error {
				Expect(g.off).To(BeFalse())
				open().Running([]installation.Address{})
				return nil
			}
			Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
			Expect(g.start).To(Equal(installation.StartTypeManual))
			Expect(installation.ReadHold(dir)).To(BeNil())
		})

		It("Should tell a user who may not end it who can", func(ctx SpecContext) {
			g.err = errors.Wrap(fs.ErrPermission, "cannot change the service")
			cfg.Start = func() error {
				Fail("the hold must block the start")
				return nil
			}
			Expect(launch.Launch(ctx, out, cfg)).
				To(MatchError(HavePrefix("Operator stopped the Core on ")))
			Expect(installation.ReadHold(dir)).ToNot(BeNil())
		})

		It("Should tell how to go on when a person disabled the service", func(
			ctx SpecContext,
		) {
			Expect(installation.RemoveHold(dir)).To(Succeed())
			Expect(launch.Launch(ctx, out, cfg)).To(MatchError(And(
				HavePrefix("the Core service is disabled"),
				ContainSubstring("Services program of Windows"),
			)))
			Expect(g.off).To(BeTrue())
		})

		It("Should name a record that it cannot read once", func(ctx SpecContext) {
			path := filepath.Join(dir, "hold.json")
			Expect(os.WriteFile(path, []byte("{"), 0o644)).To(Succeed())
			err := launch.Launch(ctx, out, cfg)
			Expect(err).To(MatchError(HavePrefix("failed to read %s: ", path)))
			Expect(strings.Count(err.Error(), "failed to read")).To(Equal(1))
			Expect(g.off).To(BeTrue())
		})

		It("Should start with a warning when the record cannot be removed", func(
			ctx SpecContext,
		) {
			blockRemoval(filepath.Join(dir, "hold.json"))
			cfg.Look = func(*installation.State) (launch.Progress, error) {
				return launch.ProgressServes, nil
			}
			Expect(launch.Launch(ctx, out, cfg)).To(Succeed())
			Expect(out.String()).To(HavePrefix("Warning: the hold ended, but "))
			Expect(installation.ReadHold(dir)).ToNot(BeNil())
			Expect(launch.CheckHold(dir, g)).To(Succeed())
		})

		It("Should fail when the record cannot be removed and is the hold", func(
			ctx SpecContext,
		) {
			blockRemoval(filepath.Join(dir, "hold.json"))
			cfg.Gate = recordGate{gate: g, dir: dir}
			cfg.Start = func() error {
				Fail("the hold must block the start")
				return nil
			}
			Expect(launch.Launch(ctx, out, cfg)).
				To(MatchError(HavePrefix("Operator stopped the Core on ")))
		})

		It("Should add the error of the operating system to the hold", func(
			ctx SpecContext,
		) {
			g.err = errors.New("the service manager failed")
			Expect(launch.Launch(ctx, out, cfg)).To(MatchError(And(
				HavePrefix("Operator stopped the Core on "),
				HaveSuffix(": the service manager failed"),
			)))
		})
	})
})

var _ = Describe("Printable", func() {
	DescribeTable("Should replace each control character", func(text, printed string) {
		Expect(launch.Printable(text)).To(Equal(printed))
	},
		Entry("none", "Prüfstand 1 → ok", "Prüfstand 1 → ok"),
		Entry("escape", "\x1b[31mred", " [31mred"),
		Entry("line end", "a\r\nb", "a  b"),
		Entry("delete and C1", "a\x7fb\u009bc", "a b c"),
	)
})

var _ = Describe("StepText", func() {
	It("Should describe each step with its own sentence", func() {
		texts := make(set.Set[string])
		for _, step := range []installation.Step{
			installation.StepConfig,
			installation.StepData,
			installation.StepServices,
			installation.StepPort,
			installation.StepDriver,
		} {
			text := launch.StepText(step)
			Expect(text).To(HaveSuffix("."))
			texts.Add(text)
		}
		Expect(texts).To(HaveLen(5))
	})
})
