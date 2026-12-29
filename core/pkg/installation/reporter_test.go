// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Reporter", func() {
	const version = "0.63.0"
	var (
		dir   string
		clock *timetestutil.Clock
		cfg   installation.ReporterConfig
		logs  *observer.ObservedLogs
		start = time.Unix(1766500000, 0)
		cause = &installation.Cause{Variant: installation.PortInUseCause{
			BaseCause: installation.BaseCause{Message: "port 9090 is in use by nginx"},
			Port:      9090,
			Program:   new("nginx"),
		}}
	)
	BeforeEach(func() {
		dir = filepath.Join(GinkgoT().TempDir(), "state")
		clock = timetestutil.NewClock(start)
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		cfg = installation.ReporterConfig{
			Instrumentation: alamos.New("installation", alamos.WithLogger(MustSucceed(
				alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
			))),
			Dir:     dir,
			Version: version,
			Clock:   clock,
		}
	})

	open := func() *installation.Reporter {
		GinkgoHelper()
		r := MustSucceed(installation.OpenReporter(cfg))
		DeferCleanup(func() { r.Close(nil) })
		return r
	}
	read := func() installation.State {
		GinkgoHelper()
		state := MustSucceed(installation.ReadState(dir))
		Expect(state).ToNot(BeNil())
		return *state
	}
	// now returns the state that a Service gets from the Reporter.
	now := func(r *installation.Reporter) installation.State {
		GinkgoHelper()
		s := MustSucceed(installation.NewService(installation.ServiceConfig{
			Reporter: r,
			Restart:  func() error { return nil },
		}))
		return s.Info(true).State
	}
	// current is for Eventually, because on Windows a read can fail while the Reporter
	// replaces the file.
	current := func() (installation.State, error) {
		state, err := installation.ReadState(dir)
		if err != nil || state == nil {
			return installation.State{}, err
		}
		return *state, nil
	}
	step := func() (installation.Step, error) {
		state, err := current()
		return state.Step, err
	}
	// eventually waits until ctx ends, because the Reporter syncs the file and a busy
	// disk can take seconds for that.
	eventually := func(ctx context.Context, actual any) AsyncAssertion {
		GinkgoHelper()
		return Eventually(actual).WithContext(ctx)
	}

	Describe("OpenReporter", func() {
		It("Should write at once that this process starts", func() {
			open()
			state := read()
			Expect(state.Version).To(Equal(version))
			Expect(state.Phase).To(Equal(installation.PhaseStarting))
			Expect(state.Step).To(Equal(installation.StepConfig))
			Expect(state.Process).To(BeEquivalentTo(os.Getpid()))
			Expect(state.Updated).To(Equal(telem.NewTimeStamp(start)))
			Expect(state.Cause).To(BeNil())
		})

		It("Should name the data folder from the first state to the last", func() {
			cfg.Data = filepath.Join(GinkgoT().TempDir(), "data")
			r := open()
			Expect(read().Data).To(Equal(cfg.Data))
			r.Close(cause)
			Expect(read().Data).To(Equal(cfg.Data))
		})

		It("Should keep the cause of the last failure until the Core serves", func(
			ctx SpecContext,
		) {
			open().Close(cause)
			r := open()
			Expect(read().Phase).To(Equal(installation.PhaseStarting))
			Expect(read().Cause).To(Equal(cause))
			r.Running(nil)
			clock.Advance(time.Second)
			eventually(ctx, current).Should(HaveField("Cause", BeNil()))
		}, SpecTimeout(time.Minute))

		It("Should keep a hold", func() {
			hold := installation.Hold{StartType: installation.StartTypeAutomatic}
			Expect(installation.WriteHold(dir, hold)).To(Succeed())
			open()
			Expect(installation.ReadHold(dir)).To(HaveValue(Equal(hold)))
		})

		It("Should start with no cause when it cannot read the last state", func() {
			open().Close(cause)
			// The file keeps its owner, so Windows trusts it.
			Expect(os.WriteFile(filepath.Join(dir, "core.json"), []byte("{"), 0o644)).
				To(Succeed())
			open()
			Expect(read().Cause).To(BeNil())
			Expect(logs.FilterMessageSnippet("failed to read the last state").Len()).
				To(Equal(1))
		})

		DescribeTable("Should reject a bad config",
			func(change func(*installation.ReporterConfig), message string) {
				bad := installation.ReporterConfig{Dir: dir, Version: version}
				change(&bad)
				Expect(installation.OpenReporter(bad)).Error().
					To(MatchError(ContainSubstring(message)))
				Expect(dir).ToNot(BeADirectory())
			},
			Entry("with no version", func(c *installation.ReporterConfig) {
				c.Version = ""
			}, "version: required"),
			Entry("with a negative interval", func(c *installation.ReporterConfig) {
				c.Interval = -time.Second
			}, "interval: must be positive"),
		)
	})

	It("Should write each phase of a Core that serves", func(ctx SpecContext) {
		r := open()
		addresses := []installation.Address{{
			Host:          "localhost",
			Port:          9090,
			Secure:        true,
			Loopback:      true,
			PlainLoopback: true,
		}}
		activities := []installation.Activity{
			{Variant: installation.TaskActivity{
				BaseActivity: installation.BaseActivity{
					Name:    "Read tank",
					Started: 5 * telem.SecondTS,
				},
				AutoStart: true,
			}},
			{Variant: installation.WriterActivity{
				BaseActivity: installation.BaseActivity{
					Name:    "Notebook",
					Started: 6 * telem.SecondTS,
				},
			}},
		}
		r.Running(addresses)
		r.Activities(activities)
		clock.Advance(time.Second)
		eventually(ctx, current).Should(HaveField("Phase", installation.PhaseRunning))
		Expect(read().Step).To(Equal(installation.StepServe))
		Expect(read().Addresses).To(Equal(addresses))
		Expect(read().Activities).To(Equal(activities))
		r.Stopping()
		clock.Advance(time.Second)
		eventually(ctx, current).Should(HaveField("Phase", installation.PhaseStopping))
		r.Close(nil)
		Expect(read().Phase).To(Equal(installation.PhaseStopped))
		Expect(read().Step).To(Equal(installation.StepServe))
		Expect(read().Addresses).To(BeEmpty())
		Expect(read().Activities).To(BeEmpty())
	}, SpecTimeout(time.Minute))

	It("Should write at most once in each interval, and then the last step", func(
		ctx SpecContext,
	) {
		r := open()
		r.Step(installation.StepData)
		r.Step(installation.StepServices)
		Expect(clock.Deadlines()).To(Equal([]time.Time{start.Add(time.Second)}))
		Expect(step()).To(Equal(installation.StepConfig))
		clock.Advance(time.Second)
		eventually(ctx, step).Should(Equal(installation.StepServices))
		Expect(clock.Pending()).To(BeZero())
	}, SpecTimeout(time.Minute))

	It("Should write a list of activities only when it changed", func(ctx SpecContext) {
		r := open()
		activities := func(name string) []installation.Activity {
			return []installation.Activity{{Variant: installation.WriterActivity{
				BaseActivity: installation.BaseActivity{Name: name},
			}}}
		}
		r.Activities(nil)
		Expect(clock.Pending()).To(BeZero())
		r.Activities(activities("Notebook"))
		Expect(clock.Pending()).To(Equal(1))
		clock.Advance(time.Second)
		eventually(ctx, current).Should(HaveField("Activities", activities("Notebook")))
		r.Activities(activities("Notebook"))
		Expect(clock.Pending()).To(BeZero())
		r.Activities(activities("Script"))
		Expect(clock.Pending()).To(Equal(1))
	}, SpecTimeout(time.Minute))

	It("Should write that the disk is full until it has room", func(ctx SpecContext) {
		r := open()
		r.DiskFull(false)
		Expect(clock.Pending()).To(BeZero())
		r.DiskFull(true)
		clock.Advance(time.Second)
		Eventually(current).WithContext(ctx).Should(HaveField("DiskFull", BeTrue()))
		r.DiskFull(true)
		Expect(clock.Pending()).To(BeZero())
		r.DiskFull(false)
		clock.Advance(time.Second)
		Eventually(current).WithContext(ctx).Should(HaveField("DiskFull", BeFalse()))
	}, SpecTimeout(time.Minute))

	It("Should show whether the Console can update the Core", func(ctx SpecContext) {
		r := open()
		r.ConsoleUpdates(false)
		Expect(clock.Pending()).To(BeZero())
		r.ConsoleUpdates(true)
		clock.Advance(time.Second)
		Eventually(current).WithContext(ctx).
			Should(HaveField("ConsoleUpdates", BeTrue()))
		r.ConsoleUpdates(true)
		Expect(clock.Pending()).To(BeZero())
		r.ConsoleUpdates(false)
		clock.Advance(time.Second)
		Eventually(current).WithContext(ctx).
			Should(HaveField("ConsoleUpdates", BeFalse()))
	}, SpecTimeout(time.Minute))

	Describe("The settings and the disk", func() {
		disk := installation.Disk{
			Telemetry: 3 * telem.Gigabyte,
			Free:      5 * telem.Gigabyte,
			Size:      20 * telem.Gigabyte,
			Reserve:   telem.Gigabyte,
		}

		It("Should write the settings at once, and keep them after the stop", func() {
			cfg.Settings = &installation.Settings{
				Listener: &installation.ListenerSettings{Port: 9090, Networks: "all"},
				Driver:   true,
			}
			cfg.ConsoleUpdates = new(true)
			r := open()
			written := And(
				HaveField("Settings", Equal(cfg.Settings)),
				HaveField("ConsoleUpdates", BeTrue()),
			)
			Expect(read()).To(written)
			r.Close(cause)
			Expect(read()).To(written)
		})

		It("Should keep the use of the disk until the Core measures it again", func(
			ctx SpecContext,
		) {
			r := open()
			Expect(read().Disk).To(BeNil())
			r.Disk(disk)
			clock.Advance(time.Second)
			eventually(ctx, current).
				Should(HaveField("Disk", HaveValue(Equal(disk))))
			r.Close(cause)
			Expect(read().Disk).To(HaveValue(Equal(disk)))
			open()
			Expect(read().Disk).To(HaveValue(Equal(disk)))
		}, SpecTimeout(time.Minute))

		It("Should keep the first setup until the Core looks again", func() {
			left := &installation.Setup{Username: "synnax"}
			r := open()
			r.Setup(left)
			r.Close(cause)
			r = open()
			Expect(read().Setup).To(Equal(left))
			r.Setup(nil)
			r.Close(cause)
			Expect(read().Setup).To(BeNil())
		})

		It("Should not keep what belongs to another folder", func() {
			r := open()
			r.Disk(disk)
			r.Setup(&installation.Setup{Username: "synnax"})
			r.Close(nil)
			cfg.Data = filepath.Join(GinkgoT().TempDir(), "data")
			open()
			Expect(read()).To(And(
				HaveField("Disk", BeNil()), HaveField("Setup", BeNil()),
			))
		})
	})

	It("Should not say after a stop that the disk is full", func(ctx SpecContext) {
		r := open()
		r.DiskFull(true)
		clock.Advance(time.Second)
		Eventually(current).WithContext(ctx).Should(HaveField("DiskFull", BeTrue()))
		r.Close(cause)
		Expect(read().DiskFull).To(BeFalse())
	}, SpecTimeout(time.Minute))

	It("Should give a Service its state before it writes the file", func() {
		r := open()
		clock.Advance(time.Millisecond)
		r.Step(installation.StepData)
		state := now(r)
		Expect(state.Step).To(Equal(installation.StepData))
		Expect(state.Updated).To(Equal(telem.NewTimeStamp(clock.Now())))
		Expect(read().Step).To(Equal(installation.StepConfig))
	})

	It("Should write the authority of the Core, also after the stop", func(
		ctx SpecContext,
	) {
		r := open()
		ca := installation.Authority{
			Certificate: "-----BEGIN CERTIFICATE-----",
			Fingerprint: "0a1b",
			Expires:     telem.NewTimeStamp(start),
		}
		r.Authority(ca)
		clock.Advance(time.Second)
		eventually(ctx, current).Should(HaveField("Ca", HaveValue(Equal(ca))))
		r.Close(nil)
		Expect(read().Ca).To(HaveValue(Equal(ca)))
	}, SpecTimeout(time.Minute))

	Describe("With no folder", func() {
		It("Should keep the state in memory and write nothing", func() {
			GinkgoT().Chdir(GinkgoT().TempDir())
			cfg.Dir = ""
			r := open()
			r.Running([]installation.Address{{Host: "localhost", Port: 9090}})
			Expect(now(r).Phase).To(Equal(installation.PhaseRunning))
			Expect(clock.Pending()).To(BeZero())
			r.Close(cause)
			Expect(now(r).Phase).To(Equal(installation.PhaseFailed))
			Expect(now(r).Cause).To(Equal(cause))
			Expect(os.ReadDir(".")).To(BeEmpty())
			Expect(logs.Len()).To(BeZero())
		})
	})

	Describe("Idle", func() {
		writer := []installation.Activity{{Variant: installation.WriterActivity{
			BaseActivity: installation.BaseActivity{Name: "Notebook"},
		}}}

		It("Should count from the first report of no activity", func() {
			r := open()
			clock.Advance(time.Minute)
			Expect(r.Idle()).To(BeZero())
			r.Activities(nil)
			clock.Advance(10 * time.Second)
			r.Activities(nil)
			clock.Advance(20 * time.Second)
			Expect(r.Idle()).To(Equal(30 * time.Second))
		})

		It("Should start again after an activity", func() {
			r := open()
			r.Activities(nil)
			clock.Advance(time.Minute)
			r.Activities(writer)
			clock.Advance(time.Minute)
			Expect(r.Idle()).To(BeZero())
			r.Activities(nil)
			clock.Advance(time.Second)
			Expect(r.Idle()).To(Equal(time.Second))
		})
	})

	It("Should write how to undo the last update, also after the stop", func(
		ctx SpecContext,
	) {
		r := open()
		back := &installation.GoBack{
			Version:        "0.62.1",
			Created:        telem.NewTimeStamp(start),
			LosesTelemetry: true,
		}
		r.GoBack(back)
		clock.Advance(time.Second)
		eventually(ctx, current).Should(HaveField("GoBack", back))
		r.Close(nil)
		Expect(read().GoBack).To(Equal(back))
	}, SpecTimeout(time.Minute))

	It("Should write the first setup that is left, until nothing is", func(
		ctx SpecContext,
	) {
		r := open()
		left := &installation.Setup{Username: "synnax"}
		r.Setup(left)
		clock.Advance(time.Second)
		eventually(ctx, current).Should(HaveField("Setup", left))
		left = &installation.Setup{Username: "synnax", Shared: true}
		r.Setup(left)
		clock.Advance(time.Second)
		eventually(ctx, current).Should(HaveField("Setup", left))
		r.Setup(nil)
		clock.Advance(time.Second)
		eventually(ctx, current).Should(HaveField("Setup", BeNil()))
		r.Close(nil)
	}, SpecTimeout(time.Minute))

	Describe("Close", func() {
		It("Should write the cause of a failure without the wait", func() {
			r := open()
			r.Step(installation.StepPort)
			r.Close(cause)
			state := read()
			Expect(state.Phase).To(Equal(installation.PhaseFailed))
			Expect(state.Step).To(Equal(installation.StepPort))
			Expect(state.Cause).To(Equal(cause))
			Expect(clock.Pending()).To(BeZero())
		})

		It("Should end the reports", func() {
			r := open()
			r.Close(cause)
			r.Running(nil)
			r.Close(nil)
			Expect(clock.Pending()).To(BeZero())
			Expect(read().Phase).To(Equal(installation.PhaseFailed))
		})
	})

	It("Should log a failed write once, and try again", func(ctx SpecContext) {
		Expect(os.WriteFile(dir, nil, 0o644)).To(Succeed())
		cfg.Dir = filepath.Join(dir, "state")
		r := MustSucceed(installation.OpenReporter(cfg))
		r.Step(installation.StepData)
		warnings := logs.FilterMessage("failed to write the state of the Core")
		Expect(warnings.Len()).To(Equal(1))
		clock.Advance(time.Second)
		eventually(ctx, clock.Pending).Should(Equal(1))
		Expect(logs.Len()).To(Equal(1))
		Expect(os.Remove(dir)).To(Succeed())
		dir = cfg.Dir
		clock.Advance(time.Second)
		eventually(ctx, step).Should(Equal(installation.StepData))
		r.Close(nil)
	}, SpecTimeout(time.Minute))

	It("Should report nothing when it is nil", func() {
		var r *installation.Reporter
		r.Step(installation.StepData)
		r.Running(nil)
		r.Activities(nil)
		r.DiskFull(true)
		r.ConsoleUpdates(true)
		r.Disk(installation.Disk{})
		Expect(r.Idle()).To(BeZero())
		r.GoBack(nil)
		r.Setup(nil)
		r.Authority(installation.Authority{})
		r.Stopping()
		r.Close(nil)
		Expect(dir).ToNot(BeADirectory())
	})
})
