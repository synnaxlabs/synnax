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
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// shownUpdate is what a person sees of an update.
type shownUpdate struct {
	Phase installation.UpdatePhase `json:"phase"`
	Error *string                  `json:"error"`
}

// shownCase is an update.json, and what a person sees of it. Live is whether the
// updater works.
type shownCase struct {
	Name  string                   `json:"name"`
	Phase installation.UpdatePhase `json:"phase"`
	To    *string                  `json:"to"`
	Error *string                  `json:"error"`
	Live  bool                     `json:"live"`
	Shown *shownUpdate             `json:"shown"`
}

// shownCases returns the cases for a Core with version own. The specs of the management
// tool read the same file.
func shownCases(own string) []TableEntry {
	var file struct {
		Core  string      `json:"core"`
		Cases []shownCase `json:"cases"`
	}
	lo.Must0(json.Unmarshal(
		lo.Must(os.ReadFile("../../testdata/manager/updates_shown.json")),
		&file,
	))
	lo.Must0(file.Core == own)
	return lo.Map(file.Cases, func(c shownCase, _ int) TableEntry {
		return Entry(c.Name, c)
	})
}

var _ = Describe("Update", func() {
	const (
		on  = "console-updates: true\n"
		off = "console-updates: false\n"
	)
	var (
		state   string
		data    string
		cfg     installation.ServiceConfig
		updater *installation.Updater
		// calls are the calls of updater, in order.
		calls []string
		s     *installation.Service
		logs  *observer.ObservedLogs
		self  = uint32(os.Getpid())
	)
	setConfig := func(content string) {
		GinkgoHelper()
		Expect(os.WriteFile(cfg.ConfigPath, []byte(content), 0o600)).To(Succeed())
	}
	// show writes update.json as an updater does. This process is then the updater.
	show := func(phase installation.UpdatePhase, to string) installation.Update {
		GinkgoHelper()
		update := installation.Update{
			From:  "0.63.0",
			To:    &to,
			Phase: phase,
			Step:  installation.UpdateStepDownload,
		}
		if phase == installation.UpdatePhaseFailed {
			update.Error = new("the disk is full")
		}
		Expect(installation.WriteUpdate(state, update)).To(Succeed())
		return *MustSucceed(installation.ReadUpdate(state))
	}
	file := func() string { return filepath.Join(state, "update.json") }
	// kill makes update.json one of a process that ended.
	kill := func(update installation.Update) {
		GinkgoHelper()
		update.Started--
		Expect(os.WriteFile(file(), MustSucceed(json.Marshal(update)), 0o600)).
			To(Succeed())
	}
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		state, data = filepath.Join(dir, "state"), filepath.Join(dir, "data")
		calls = nil
		Expect(os.Mkdir(data, 0o700)).To(Succeed())
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		reporter := MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:     state,
			Version: "0.63.0",
			Data:    data,
		}))
		DeferCleanup(func() { reporter.Close(nil) })
		updater = &installation.Updater{
			Check: func() error { return nil },
			Update: func(version string, whenIdle bool) (uint32, error) {
				phase := installation.UpdatePhaseRunning
				call := "update " + version
				if whenIdle {
					call, phase = call+" when idle", installation.UpdatePhaseWaiting
				}
				calls = append(calls, call)
				show(phase, version)
				return self, nil
			},
			Resume: func() (uint32, error) {
				calls = append(calls, "resume")
				show(installation.UpdatePhaseRunning, "0.64.0")
				return self, nil
			},
			Cancel: func(context.Context) error {
				calls = append(calls, "cancel")
				return os.Remove(file())
			},
		}
		cfg = installation.ServiceConfig{
			Instrumentation: alamos.New("installation", alamos.WithLogger(MustSucceed(
				alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
			))),
			Reporter:   reporter,
			ConfigPath: filepath.Join(dir, "config.yaml"),
			Restart:    func() error { return nil },
			Updater:    updater,
		}
		setConfig(on)
		s = MustSucceed(installation.NewService(cfg))
	})

	// request is one of the requests that change the version, over a connection with or
	// without TLS.
	type request = func(ctx context.Context, encrypted bool) error
	update := func(ctx context.Context, encrypted bool) error {
		return s.Update(ctx, "0.64.0", installation.UpdateOptions{
			Encrypted: encrypted,
		})
	}
	resume := func(ctx context.Context, encrypted bool) error {
		return s.ResumeUpdate(ctx, encrypted)
	}
	cancel := func(ctx context.Context, encrypted bool) error {
		return s.CancelUpdate(ctx, encrypted)
	}

	DescribeTable("Should do what the client asks for",
		func(ctx SpecContext, waits bool, request request, call string) {
			if waits {
				show(installation.UpdatePhaseWaiting, "0.64.0")
			}
			Expect(request(ctx, true)).To(Succeed())
			Expect(calls).To(Equal([]string{call}))
		},
		Entry("an update", false, update, "update 0.64.0"),
		Entry("an update that waits", false, func(ctx context.Context, _ bool) error {
			return s.Update(ctx, "0.64.0-rc.1", installation.UpdateOptions{
				WhenIdle:  true,
				Encrypted: true,
			})
		}, "update 0.64.0-rc.1 when idle"),
		Entry("the update that waits, now", true, resume, "resume"),
		Entry("the end of a wait", true, cancel, "cancel"),
	)

	Describe("With a condition that does not hold", func() {
		refuses := func(
			ctx SpecContext,
			encrypted bool,
			message string,
			blocks ...installation.UpdateBlock,
		) {
			GinkgoHelper()
			show(installation.UpdatePhaseWaiting, "0.64.0")
			for _, request := range []request{update, resume, cancel} {
				Expect(request(ctx, encrypted)).To(And(
					matchMark(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			}
			Expect(calls).To(BeEmpty())
			Expect(s.Info(encrypted).UpdateBlocks).To(Equal(blocks))
		}

		It("Should refuse when the Core is not a service that can update", func(
			ctx SpecContext,
		) {
			cfg.Updater = nil
			s = MustSucceed(installation.NewService(cfg))
			refuses(ctx, true, "a service of Windows or macOS",
				installation.UpdateBlockNoService)
			refuses(ctx, false, "a service of Windows or macOS",
				installation.UpdateBlockNoService)
		})

		It("Should refuse while the setting is off", func(ctx SpecContext) {
			setConfig(off)
			refuses(ctx, true, "updates from the Console are off",
				installation.UpdateBlockSettingOff)
		})

		It("Should refuse when it cannot read the setting", func(ctx SpecContext) {
			setConfig(on + "listen: [\n")
			refuses(ctx, true, "updates from the Console are off",
				installation.UpdateBlockSettingOff)
			Expect(os.Remove(cfg.ConfigPath)).To(Succeed())
			refuses(ctx, true, "updates from the Console are off",
				installation.UpdateBlockSettingOff)
		})

		It("Should refuse a connection with no encryption", func(ctx SpecContext) {
			refuses(ctx, false, "is not encrypted",
				installation.UpdateBlockNotEncrypted)
		})

		It("Should name each condition", func(ctx SpecContext) {
			setConfig(off)
			refuses(ctx, false, "updates from the Console are off",
				installation.UpdateBlockSettingOff,
				installation.UpdateBlockNotEncrypted)
		})

		It("Should read the setting again for each request", func(ctx SpecContext) {
			setConfig(off)
			Expect(update(ctx, true)).
				To(MatchError(ContainSubstring("updates from the Console are off")))
			setConfig(on)
			Expect(s.Info(true).UpdateBlocks).To(BeEmpty())
			Expect(update(ctx, true)).To(Succeed())
		})
	})

	DescribeTable("Should refuse a version, and not repeat a wrong one",
		func(ctx SpecContext, version, message string) {
			for _, whenIdle := range []bool{false, true} {
				err := s.Update(ctx, version, installation.UpdateOptions{
					WhenIdle:  whenIdle,
					Encrypted: true,
				})
				Expect(err).To(MatchError(ContainSubstring(message)))
				Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
			}
			Expect(calls).To(BeEmpty())
			Expect(installation.ReadUpdate(state)).To(BeNil())
		},
		Entry("an older one", "0.62.9", "Core 0.62.9 is older than this Core"),
		Entry("a candidate of its own", "0.63.0-rc.2", "is older than this Core"),
		Entry("its own", "0.63.0", "this Core has version 0.63.0 already"),
		Entry("none", "", "the version is not one of a release"),
		Entry("a word", "latest", "the version is not one of a release"),
		Entry("a tag", "v0.64.0", "the version is not one of a release"),
		Entry("a flag", "--file=/tmp/x", "the version is not one of a release"),
		Entry("a version and a flag", "0.64.0 --file=/tmp/x",
			"the version is not one of a release"),
		Entry("a path", "../0.64.0", "the version is not one of a release"),
		Entry("a URL", "https://example.com/0.64.0",
			"the version is not one of a release"),
		Entry("a second line", "0.64.0\nstop", "the version is not one of a release"),
		Entry("one with a build", "0.64.0+1", "the version is not one of a release"),
		Entry("one that is too long", "0.64.0-rc.1234567890123456789012345678901",
			"the version is not one of a release"),
	)

	Describe("With a version that the Core refuses", func() {
		mark := func() string { return filepath.Join(data, "UPDATE_FAILED") }
		BeforeEach(func() {
			Expect(os.WriteFile(mark(), []byte("0.64.0"), 0o600)).To(Succeed())
		})

		It("Should refuse the version, and keep why it failed", func(ctx SpecContext) {
			failed := show(installation.UpdatePhaseFailed, "0.64.0")
			Expect(update(ctx, true)).To(And(
				matchMark(validate.ErrValidation),
				MatchError(ContainSubstring("allow this version again")),
			))
			Expect(calls).To(BeEmpty())
			info := s.Info(true)
			Expect(info.Update).To(HaveValue(Equal(failed)))
			Expect(info.RefusedVersion).To(HaveValue(Equal("0.64.0")))
		})

		It("Should update to another version", func(ctx SpecContext) {
			Expect(s.Update(ctx, "0.64.1", installation.UpdateOptions{
				Encrypted: true,
			})).To(Succeed())
			Expect(calls).To(Equal([]string{"update 0.64.1"}))
		})

		It("Should take the version again after a retry", func(ctx SpecContext) {
			Expect(os.Remove(mark())).To(Succeed())
			Expect(s.Info(true).RefusedVersion).To(BeNil())
			Expect(update(ctx, true)).To(Succeed())
		})
	})

	Describe("With another update", func() {
		It("Should refuse a new one while one goes on", func(ctx SpecContext) {
			before := show(installation.UpdatePhaseRunning, "0.64.0")
			for _, request := range []request{update, resume, cancel} {
				Expect(request(ctx, true)).To(MatchError(
					ContainSubstring("an update or an undo of the Core is in progress"),
				))
			}
			Expect(calls).To(BeEmpty())
			Expect(installation.ReadUpdate(state)).To(HaveValue(Equal(before)))
		})

		It("Should refuse a new one while one waits", func(ctx SpecContext) {
			before := show(installation.UpdatePhaseWaiting, "0.64.0")
			Expect(s.Update(ctx, "0.65.0", installation.UpdateOptions{
				WhenIdle:  true,
				Encrypted: true,
			})).To(MatchError(
				HavePrefix("the update to Core 0.64.0 waits until nothing records"),
			))
			Expect(calls).To(BeEmpty())
			Expect(installation.ReadUpdate(state)).To(HaveValue(Equal(before)))
		})

		DescribeTable("Should start a new one after one that ended",
			func(ctx SpecContext, end func()) {
				end()
				Expect(update(ctx, true)).To(Succeed())
			},
			Entry("done", func() { show(installation.UpdatePhaseDone, "0.63.0") }),
			Entry("failed", func() { show(installation.UpdatePhaseFailed, "0.64.0") }),
			Entry("an updater that stopped", func() {
				kill(show(installation.UpdatePhaseRunning, "0.64.0"))
			}),
		)

		DescribeTable("Should not resume or cancel when none waits",
			func(ctx SpecContext, prepare func()) {
				prepare()
				for _, request := range []request{resume, cancel} {
					Expect(request(ctx, true)).To(And(
						MatchError(query.ErrNotFound),
						MatchError(ContainSubstring("no update waits")),
					))
				}
				Expect(calls).To(BeEmpty())
			},
			Entry("no update", func() {}),
			Entry("a failed one", func() {
				show(installation.UpdatePhaseFailed, "0.64.0")
			}),
			Entry("an updater that stopped", func() {
				kill(show(installation.UpdatePhaseRunning, "0.64.0"))
			}),
		)

		It("Should refuse when it cannot read the update", func(ctx SpecContext) {
			show(installation.UpdatePhaseWaiting, "0.64.0")
			Expect(os.WriteFile(file(), []byte("{"), 0o600)).To(Succeed())
			for _, request := range []request{update, resume, cancel} {
				Expect(request(ctx, true)).
					To(MatchError(ContainSubstring("failed to read")))
			}
			Expect(calls).To(BeEmpty())
		})

		It("Should let one of two requests through", func(ctx SpecContext) {
			started, end := make(chan struct{}), make(chan struct{})
			start := updater.Update
			updater.Update = func(version string, whenIdle bool) (uint32, error) {
				close(started)
				<-end
				return start(version, whenIdle)
			}
			first := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				first <- update(ctx, true)
			}()
			Eventually(started).Should(BeClosed())
			for _, request := range []request{update, resume, cancel} {
				Expect(request(ctx, true)).To(MatchError(
					"another request changes the version of the Core at this moment",
				))
			}
			close(end)
			Eventually(first).Should(Receive(BeNil()))
			Expect(calls).To(Equal([]string{"update 0.64.0"}))
			// The next request gets the cause from the update itself.
			Expect(update(ctx, true)).
				To(MatchError(ContainSubstring("is in progress")))
		})
	})

	It("Should refuse a Core that would not start again", func(ctx SpecContext) {
		held := errors.New("ana stopped the Core")
		updater.Check = func() error { return held }
		Expect(update(ctx, true)).To(MatchError(held))
		show(installation.UpdatePhaseWaiting, "0.64.0")
		Expect(resume(ctx, true)).To(MatchError(held))
		Expect(calls).To(BeEmpty())
		// A cancel starts nothing, and a hold must not keep an update that waits.
		Expect(cancel(ctx, true)).To(Succeed())
	})

	It("Should not start the updater during a move of the data", func(ctx SpecContext) {
		Expect(installation.WriteMove(state, installation.Move{
			From:  data,
			To:    "/new",
			Phase: installation.MovePhaseCopying,
		})).To(Succeed())
		const moves = "a move of the data to /new is in progress"
		Expect(update(ctx, true)).To(MatchError(moves))
		show(installation.UpdatePhaseWaiting, "0.64.0")
		Expect(resume(ctx, true)).To(MatchError(moves))
		Expect(calls).To(BeEmpty())
		Expect(cancel(ctx, true)).To(Succeed())
	})

	Describe("An updater that does not begin", func() {
		It("Should return why it did not start", func(ctx SpecContext) {
			missing := errors.New("the binary is gone")
			updater.Update = func(string, bool) (uint32, error) { return 0, missing }
			updater.Resume = func() (uint32, error) { return 0, missing }
			Expect(update(ctx, true)).To(MatchError(missing))
			show(installation.UpdatePhaseWaiting, "0.64.0")
			Expect(resume(ctx, true)).To(MatchError(missing))
		})

		// ended returns the ID of a process that ended.
		ended := func(ctx SpecContext) uint32 {
			GinkgoHelper()
			cmd := exec.CommandContext(
				ctx,
				MustSucceed(os.Executable()),
				"-test.run=^$",
			)
			Expect(cmd.Run()).To(Succeed())
			return uint32(cmd.Process.Pid)
		}

		It("Should answer at once when it ended", func(ctx SpecContext) {
			id := ended(ctx)
			updater.Update = func(string, bool) (uint32, error) { return id, nil }
			began := time.Now()
			Expect(update(ctx, true)).To(MatchError(
				HavePrefix("the updater ended before it began the update"),
			))
			Expect(time.Since(began)).To(BeNumerically("<", 20*time.Second))
			Expect(installation.ReadUpdate(state)).To(BeNil())
		})

		It("Should return the cause when another update kept it out", func(
			ctx SpecContext,
		) {
			id := ended(ctx)
			var other installation.Update
			updater.Update = func(string, bool) (uint32, error) {
				other = show(installation.UpdatePhaseWaiting, "0.65.0")
				return id, nil
			}
			Expect(update(ctx, true)).
				To(MatchError(HavePrefix("the update to Core 0.65.0 waits")))
			Expect(installation.ReadUpdate(state)).To(HaveValue(Equal(other)))
		})

		It("Should end the wait for one that hangs", func(ctx SpecContext) {
			cfg.UpdateTimeout = 50 * time.Millisecond
			s = MustSucceed(installation.NewService(cfg))
			// This process wrote the file before the request, so it does not count.
			show(installation.UpdatePhaseFailed, "0.64.0")
			updater.Update = func(string, bool) (uint32, error) { return self, nil }
			Expect(update(ctx, true)).To(And(
				matchMark(installation.ErrUnconfirmed),
				MatchError("the updater did not begin the update within 50ms. It can "+
					"still begin"),
			))
		})

		It("Should not confirm one after the client left", func(ctx SpecContext) {
			client, leave := context.WithCancel(ctx)
			updater.Update = func(string, bool) (uint32, error) {
				leave()
				return self, nil
			}
			Expect(update(client, true)).To(And(
				matchMark(installation.ErrUnconfirmed),
				MatchError(context.Canceled),
			))
		})
	})

	It("Should confirm an update that stops the Core at once", func(ctx SpecContext) {
		// A server that stops ends the requests that are open.
		server, stop := context.WithCancel(ctx)
		start, resumeNow := updater.Update, updater.Resume
		updater.Update = func(version string, whenIdle bool) (uint32, error) {
			defer stop()
			return start(version, whenIdle)
		}
		updater.Resume = func() (uint32, error) {
			defer stop()
			return resumeNow()
		}
		Expect(update(server, true)).To(Succeed())
		show(installation.UpdatePhaseWaiting, "0.64.0")
		Expect(resume(server, true)).To(Succeed())
	})

	Describe("Info", func() {
		shown := func() *installation.Update {
			GinkgoHelper()
			return s.Info(true).Update
		}

		It("Should show no update when there is none", func() {
			Expect(shown()).To(BeNil())
		})

		It("Should show an update that goes on, and one that waits", func() {
			running := show(installation.UpdatePhaseRunning, "0.64.0")
			Expect(shown()).To(HaveValue(Equal(running)))
			waiting := show(installation.UpdatePhaseWaiting, "0.64.0")
			Expect(shown()).To(HaveValue(Equal(waiting)))
		})

		DescribeTable("Should show the same updates as the management tool",
			func(c shownCase) {
				Expect(installation.WriteUpdate(state, installation.Update{
					From:  "0.62.0",
					To:    c.To,
					Phase: c.Phase,
					Step:  installation.UpdateStepDownload,
					Error: c.Error,
				})).To(Succeed())
				if !c.Live {
					kill(*MustSucceed(installation.ReadUpdate(state)))
				}
				var got *shownUpdate
				if update := shown(); update != nil {
					got = &shownUpdate{Phase: update.Phase, Error: update.Error}
				}
				Expect(got).To(Equal(c.Shown))
			},
			shownCases("0.63.0"),
		)

		It("Should warn once about an update that it cannot read", func() {
			show(installation.UpdatePhaseWaiting, "0.64.0")
			Expect(os.WriteFile(file(), []byte("{"), 0o600)).To(Succeed())
			Expect(shown()).To(BeNil())
			Expect(shown()).To(BeNil())
			Expect(
				logs.FilterMessage("failed to read the last update of the Core").Len(),
			).
				To(Equal(1))
		})

		It("Should leave out a detail that it cannot read, and warn once", func() {
			// A read of a folder as a file fails.
			mark := filepath.Join(data, "UPDATE_FAILED")
			Expect(os.Mkdir(mark, 0o700)).To(Succeed())
			for range 2 {
				info := s.Info(true)
				Expect(info.State.Version).To(Equal("0.63.0"))
				Expect(info.FreeSpace).ToNot(BeNil())
				Expect(info.RefusedVersion).To(BeNil())
			}
			Expect(logs.All()).To(HaveExactElements(HaveField(
				"Message", "failed to read the version that the Core refuses",
			)))
			Expect(os.Remove(mark)).To(Succeed())
			Expect(os.Remove(data)).To(Succeed())
			for range 2 {
				info := s.Info(true)
				Expect(info.State.Version).To(Equal("0.63.0"))
				Expect(info.FreeSpace).To(BeNil())
				Expect(info.LastBackup).To(BeNil())
			}
			Expect(logs.All()[1:]).To(HaveExactElements(
				HaveField("Message", "failed to read the backups of the data"),
				HaveField("Message", "failed to read the free space of the disk"),
			))
		})

		It("Should show no update of a Core with no state folder", func() {
			cfg.Reporter = MustSucceed(installation.OpenReporter(
				installation.ReporterConfig{Version: "0.63.0"},
			))
			DeferCleanup(func() { cfg.Reporter.Close(nil) })
			s = MustSucceed(installation.NewService(cfg))
			Expect(shown()).To(BeNil())
		})
	})

	DescribeTable("Should refuse an updater with no",
		func(change func(), field string) {
			change()
			Expect(installation.NewService(cfg)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("check", func() { updater.Check = nil }, "updater.check"),
		Entry("update", func() { updater.Update = nil }, "updater.update"),
		Entry("resume", func() { updater.Resume = nil }, "updater.resume"),
		Entry("cancel", func() { updater.Cancel = nil }, "updater.cancel"),
	)
})
