// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/cmd/start/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The configs start a Core that touches no other Core on the computer.
const (
	onDisk = "listen: 127.0.0.1:0\ninsecure: true\nno-driver: true\n" +
		"password: test-password\n"
	valid = onDisk + "mem: true\n"
)

// isolate gives the spec its own cache folder and the flags of the Core.
func isolate() {
	GinkgoHelper()
	cache := GinkgoT().TempDir()
	GinkgoT().Setenv("HOME", cache)
	GinkgoT().Setenv("XDG_CACHE_HOME", cache)
	GinkgoT().Setenv("LocalAppData", cache)
	viper.Reset()
	DeferCleanup(viper.Reset)
	cmd := &cobra.Command{}
	start.AddFlags(cmd)
	Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
}

var _ = Describe("Run", func() {
	var config, state string
	BeforeEach(func() {
		isolate()
		config = filepath.Join(GinkgoT().TempDir(), "config.yaml")
		state = filepath.Join(GinkgoT().TempDir(), "state")
	})
	write := func(content string) {
		GinkgoHelper()
		Expect(os.WriteFile(config, []byte(content), 0o600)).To(Succeed())
	}
	read := func() installation.State {
		GinkgoHelper()
		return *MustSucceed(installation.ReadState(state))
	}

	run := func(ctx context.Context, cfgs ...session.Config) <-chan error {
		cfg := session.Config{
			Path:        config,
			StateDir:    state,
			StopTimeout: time.Minute,
			Starting:    func() error { return nil },
			Ready:       func(context.Context) error { return nil },
			GoBack: func(
				_ context.Context,
				data string,
			) (*installation.GoBack, error) {
				return &installation.GoBack{Version: "of " + data}, nil
			},
			Resume: func(context.Context) error { return nil },
		}
		for _, other := range cfgs {
			cfg.StateDir = cmp.Or(other.StateDir, cfg.StateDir)
			cfg.StopTimeout = cmp.Or(other.StopTimeout, cfg.StopTimeout)
			if other.Starting != nil {
				cfg.Starting = other.Starting
			}
			if other.Ready != nil {
				cfg.Ready = other.Ready
			}
			if other.Restart != nil {
				cfg.Restart = other.Restart
			}
			cfg.Restarts = cmp.Or(other.Restarts, cfg.Restarts)
			if other.Move != nil {
				cfg.Move = other.Move
			}
			cfg.Moves = cmp.Or(other.Moves, cfg.Moves)
			if other.Updater != nil {
				cfg.Updater = other.Updater
			}
		}
		errs := make(chan error, 1)
		go func() { errs <- session.Run(ctx, cfg) }()
		return errs
	}
	phase := func() (installation.Phase, error) {
		state, err := installation.ReadState(state)
		if err != nil || state == nil {
			return "", err
		}
		return state.Phase, nil
	}

	It("Should run the Core of the config file until the stop", func(ctx SpecContext) {
		write(valid)
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		errs := run(runCtx)
		Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
		Expect(read().Version).To(Equal(version.Get()))
		Expect(read().Data).To(BeEmpty())
		// A Core that keeps its data in memory has no update to undo.
		Expect(read().GoBack).To(BeNil())
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
		Expect(read().Phase).To(Equal(installation.PhaseStopped))
		Expect(read().Cause).To(BeNil())
	}, SpecTimeout(2*time.Minute))

	It("Should close the log when the Core stops", func(ctx SpecContext) {
		path := filepath.Join(GinkgoT().TempDir(), "synnax.log")
		// The crash log in this folder stays open until the process ends.
		DeferCleanup(debug.SetCrashOutput, (*os.File)(nil), debug.CrashOptions{})
		write(valid + "log-file-path: '" + path + "'\n")
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		errs := run(runCtx)
		Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
		Expect(path).To(BeAnExistingFile())
		// Windows deletes no file that is open.
		Expect(os.Remove(path)).To(Succeed())
	}, SpecTimeout(2*time.Minute))

	It("Should copy the log and the config file for each user", func(ctx SpecContext) {
		// The Core has no log file here, and the copy does not need one.
		write(valid)
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		errs := run(runCtx)
		Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
		copies := MustSucceed(installation.FindCopies(state))
		Expect(os.ReadFile(copies.Config)).To(And(
			ContainSubstring("listen: 127.0.0.1:0"),
			ContainSubstring("password: <removed>"),
		))
		log := func() []installation.LogEntry {
			GinkgoHelper()
			return installation.ParseLog(MustSucceed(os.ReadFile(copies.Log)))
		}
		Expect(log()).ToNot(BeEmpty())
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
		// Windows deletes no file that is open.
		Expect(os.Remove(copies.Log)).To(Succeed())
	}, SpecTimeout(2*time.Minute))

	It("Should report the settings of the config file", func(ctx SpecContext) {
		write(valid + "verbose: true\ndisk-reserve: 2000\n")
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		errs := run(runCtx)
		Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
		Expect(read().Settings).To(HaveValue(And(
			HaveField("Listener", HaveValue(HaveField("Networks", "all"))),
			HaveField("DiskReserve", HaveValue(Equal(2*telem.Gigabyte))),
			HaveField("Driver", BeFalse()),
			HaveField("Verbose", BeTrue()),
		)))
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
	}, SpecTimeout(2*time.Minute))

	It("Should copy the last crash log for each user", func(ctx SpecContext) {
		dir := GinkgoT().TempDir()
		DeferCleanup(debug.SetCrashOutput, (*os.File)(nil), debug.CrashOptions{})
		write(valid + "log-file-path: '" + filepath.Join(dir, "synnax.log") + "'\n")
		Expect(os.WriteFile(
			filepath.Join(dir, installation.CrashLogFile),
			[]byte("panic: test-password\n"),
			0o600,
		)).To(Succeed())
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		errs := run(runCtx)
		Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
		copies := MustSucceed(installation.FindCopies(state))
		Expect(os.ReadFile(copies.CrashLog)).To(BeEquivalentTo("panic: <removed>\n"))
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
	}, SpecTimeout(2*time.Minute))

	It("Should restart for a user of the computer, and log a refusal", func(
		ctx SpecContext,
	) {
		write(valid)
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		requests, restarts := make(chan struct{}), make(chan struct{}, 2)
		errs := run(runCtx, session.Config{
			Restarts: requests,
			Restart: func() error {
				restarts <- struct{}{}
				return errors.New("an update is in progress")
			},
		})
		Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
		copies := MustSucceed(installation.FindCopies(state))
		for range 2 {
			Eventually(requests).WithContext(ctx).Should(BeSent(struct{}{}))
			Eventually(restarts).WithContext(ctx).Should(Receive())
		}
		Eventually(os.ReadFile).WithContext(ctx).WithArguments(copies.Log).Should(And(
			ContainSubstring("a user of this computer asks for a restart"),
			ContainSubstring("an update is in progress"),
		))
		Expect(errs).ToNot(Receive())
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
	}, SpecTimeout(2*time.Minute))

	It("Should start a move of the data, and log a refusal", func(ctx SpecContext) {
		write(valid)
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		requests := make(chan struct{})
		results := make(chan error, 2)
		results <- errors.New("no move of the data waits")
		results <- nil
		errs := run(runCtx, session.Config{
			Moves: requests,
			Move:  func() error { return <-results },
		})
		Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
		copies := MustSucceed(installation.FindCopies(state))
		for range 2 {
			Eventually(requests).WithContext(ctx).Should(BeSent(struct{}{}))
		}
		Eventually(os.ReadFile).WithContext(ctx).WithArguments(copies.Log).Should(And(
			ContainSubstring("no move of the data waits"),
			ContainSubstring("an administrator of this computer moves the data"),
		))
		Expect(errs).ToNot(Receive())
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
	}, SpecTimeout(2*time.Minute))

	Describe("Requests of an administrator", func() {
		const secret = "test-password"
		logIn := func() testutil.Client {
			GinkgoHelper()
			address := read().Addresses[0]
			return testutil.LogIn(
				net.JoinHostPort(address.Host, strconv.Itoa(int(address.Port))),
				secret,
			)
		}

		It("Should end with an error for a restart, and report no failure", func(
			ctx SpecContext,
		) {
			write(valid)
			errs := run(ctx)
			Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
			logIn().Post("installation/restart", struct{}{})
			var err error
			Eventually(errs).WithContext(ctx).Should(Receive(&err))
			Expect(err).To(MatchError(start.ErrRestart))
			// The service manager starts the Core again after this code.
			Expect(exit.Code(err)).To(Equal(exit.Failure))
			Expect(read().Phase).To(Equal(installation.PhaseStopped))
			Expect(read().Cause).To(BeNil())
		}, SpecTimeout(2*time.Minute))

		It("Should leave a restart to the function that does it", func(
			ctx SpecContext,
		) {
			write(valid)
			runCtx, stop := context.WithCancel(ctx)
			defer stop()
			restarts := make(chan struct{}, 1)
			errs := run(runCtx, session.Config{
				Restart: func() error { restarts <- struct{}{}; return nil },
			})
			Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
			logIn().Post("installation/restart", struct{}{})
			Expect(restarts).To(Receive())
			Consistently(errs).ShouldNot(Receive())
			stop()
			Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
		}, SpecTimeout(2*time.Minute))

		It("Should follow the setting for updates from the Console", func(
			ctx SpecContext,
		) {
			write(valid)
			runCtx, stop := context.WithCancel(ctx)
			defer stop()
			errs := run(runCtx, session.Config{Updater: &installation.Updater{
				Check:  func() error { return nil },
				Update: func(string, bool) (uint32, error) { return 0, nil },
				Resume: func() (uint32, error) { return 0, nil },
				Cancel: func(context.Context) error { return nil },
			}})
			Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
			started, client := read().Started, logIn()
			blocks := func() []installation.UpdateBlock {
				GinkgoHelper()
				var res struct {
					Installation installation.Info `json:"installation"`
				}
				Expect(json.Unmarshal(
					client.Post("installation/retrieve", struct{}{}),
					&res,
				)).To(Succeed())
				return res.Installation.UpdateBlocks
			}
			shown := func() (bool, error) {
				state, err := installation.ReadState(state)
				return err == nil && state != nil && state.ConsoleUpdates, err
			}
			Expect(shown()).To(BeFalse())
			// The plain connection of this client counts in each answer.
			Expect(blocks()).To(Equal([]installation.UpdateBlock{
				installation.UpdateBlockSettingOff,
				installation.UpdateBlockNotEncrypted,
			}))
			write(valid + "console-updates: true\n")
			Expect(blocks()).To(Equal([]installation.UpdateBlock{
				installation.UpdateBlockNotEncrypted,
			}))
			Eventually(shown).WithContext(ctx).Should(BeTrue())
			status, answer := client.Try(
				"installation/update",
				map[string]any{"version": "99.0.0"},
			)
			Expect(status).ToNot(Equal(http.StatusOK))
			Expect(string(answer)).To(ContainSubstring("is not encrypted"))
			write(valid)
			Eventually(shown).WithContext(ctx).Should(BeFalse())
			// None of this restarted the Core.
			Expect(read().Started).To(Equal(started))
			stop()
			Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
		}, SpecTimeout(2*time.Minute))

		It("Should send a support file with no secret", func(ctx SpecContext) {
			path := filepath.Join(GinkgoT().TempDir(), "synnax.log")
			DeferCleanup(debug.SetCrashOutput, (*os.File)(nil), debug.CrashOptions{})
			write(valid + "log-file-path: '" + path + "'\n")
			runCtx, stop := context.WithCancel(ctx)
			defer stop()
			errs := run(runCtx)
			Eventually(phase).WithContext(ctx).Should(Equal(installation.PhaseRunning))
			var files zip.Files
			Expect(zip.Codec.Decode(
				logIn().Post("installation/support-file", struct{}{}),
				&files,
			)).To(Succeed())
			Expect(files).To(And(
				HaveKey("summary.json"),
				HaveKey("config.yaml"),
				HaveKey("state/core.json"),
				HaveKey("logs/synnax.log"),
			))
			for _, data := range files {
				Expect(string(data)).ToNot(ContainSubstring(secret))
			}
			stop()
			Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
		}, SpecTimeout(2*time.Minute))
	})

	DescribeTable("Should keep a secret out of the log and the state",
		func(ctx SpecContext, content string) {
			const secret = "hunter2-secret-value"
			path := filepath.Join(GinkgoT().TempDir(), "synnax.log")
			DeferCleanup(debug.SetCrashOutput, (*os.File)(nil), debug.CrashOptions{})
			write("listen: 127.0.0.1:0\ninsecure: true\nno-driver: true\nmem: true\n" +
				"verbose: true\nlog-file-path: '" + path + "'\n" +
				strings.ReplaceAll(content, "SECRET", secret) + "\n")
			runCtx, stop := context.WithCancel(ctx)
			defer stop()
			errs := run(runCtx)
			Eventually(phase).WithContext(ctx).Should(Or(
				Equal(installation.PhaseRunning),
				Equal(installation.PhaseFailed),
			))
			stop()
			Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
			files := MustSucceed(os.ReadDir(state))
			Expect(files).ToNot(BeEmpty())
			for _, file := range files {
				path := filepath.Clean(filepath.Join(state, file.Name()))
				Expect(os.ReadFile(path)).
					ToNot(ContainSubstring(secret), file.Name())
			}
			log, err := os.ReadFile(filepath.Clean(path))
			// The Core has no log yet when it cannot read the config file.
			Expect(errors.Skip(err, os.ErrNotExist)).To(Succeed())
			Expect(string(log)).ToNot(ContainSubstring(secret))
		},
		Entry("a password", "password: SECRET", SpecTimeout(time.Minute)),
		Entry("a password that YAML reads as an alias", "password: *SECRET",
			SpecTimeout(time.Minute)),
		Entry("a password that is a list", "password: [SECRET]",
			SpecTimeout(time.Minute)),
		Entry("a license key", "password: test-password\nlicense-key: SECRET",
			SpecTimeout(time.Minute)),
		Entry("an encryption key", "password: test-password\nsecrets-key: SECRET",
			SpecTimeout(time.Minute)),
		Entry("a client secret of a provider with no issuer",
			"password: test-password\noidc-providers: [{client-secret: SECRET}]",
			SpecTimeout(time.Minute)),
		Entry("a client secret that is a list",
			"password: test-password\noidc-providers: [{client-secret: [SECRET]}]",
			SpecTimeout(time.Minute)),
		Entry("a client secret where the list has text",
			"password: test-password\noidc-providers: SECRET",
			SpecTimeout(time.Minute)),
	)

	It("Should stop a Core that still starts", func(ctx SpecContext) {
		write(valid)
		runCtx, stop := context.WithCancel(ctx)
		stop()
		Eventually(run(runCtx)).WithContext(ctx).Should(Receive(BeNil()))
		Expect(read().Phase).To(Equal(installation.PhaseStopped))
		Expect(read().Cause).To(BeNil())
	}, SpecTimeout(2*time.Minute))

	It("Should serve when it cannot report or set up the service", func(
		ctx SpecContext,
	) {
		Expect(os.WriteFile(state, nil, 0o600)).To(Succeed())
		write(valid)
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		ready := make(chan struct{})
		errs := run(runCtx, session.Config{
			StateDir: filepath.Join(state, "below"),
			Ready: func(context.Context) error {
				close(ready)
				return errors.New("no rights")
			},
		})
		Eventually(ready).WithContext(ctx).Should(BeClosed())
		Consistently(errs).ShouldNot(Receive())
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
	}, SpecTimeout(2*time.Minute))

	It("Should not return an error of a stop, so that no new start follows", func(
		ctx SpecContext,
	) {
		write(valid)
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		errs := run(runCtx, session.Config{
			StopTimeout: time.Nanosecond,
			Ready:       func(context.Context) error { stop(); return nil },
		})
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
		Expect(read().Phase).To(Equal(installation.PhaseStopped))
	}, SpecTimeout(2*time.Minute))

	Describe("Errors that need a person", func() {
		It("Should report a config file that does not exist", func(ctx SpecContext) {
			Eventually(run(ctx)).WithContext(ctx).Should(Receive(BeNil()))
			Expect(read().Phase).To(Equal(installation.PhaseFailed))
			Expect(read().Step).To(Equal(installation.StepConfig))
			Expect(read().Data).To(BeEmpty())
			Expect(read().Settings).To(BeNil())
			Expect(read().Cause.Variant).
				To(BeAssignableToTypeOf(installation.ConfigInvalidCause{}))
			Expect(read().Cause.Base().Message).To(And(
				ContainSubstring("failed to read service configuration"),
				ContainSubstring(filepath.Base(config)),
			))
		})

		It("Should report a config that is not valid", func(ctx SpecContext) {
			write(onDisk + "session-idle-timeout: never\ndata: synnax-data\n")
			Eventually(run(ctx)).WithContext(ctx).Should(Receive(BeNil()))
			Expect(read().Data).To(Equal(MustSucceed(filepath.Abs("synnax-data"))))
			Expect(read().Cause.Variant).
				To(BeAssignableToTypeOf(installation.ConfigInvalidCause{}))
		})

		It("Should report data that the Core refuses", func(ctx SpecContext) {
			data := filepath.Join(GinkgoT().TempDir(), "data")
			Expect(os.Mkdir(data, 0o755)).To(Succeed())
			Expect(os.WriteFile(
				filepath.Join(data, "RESTORING"),
				[]byte("0000000001-0.62.0"),
				0o600,
			)).To(Succeed())
			write(onDisk + "data: '" + data + "'\n")
			Eventually(run(ctx)).WithContext(ctx).Should(Receive(BeNil()))
			Expect(read().Phase).To(Equal(installation.PhaseFailed))
			Expect(read().Cause.Variant).
				To(BeAssignableToTypeOf(installation.DataRefusedCause{}))
			Expect(read().Data).To(Equal(data))
			Expect(read().GoBack.Version).To(Equal("of " + data))
		}, SpecTimeout(time.Minute))
	})

	It("Should report how to undo the last update once the Core serves", func(
		ctx SpecContext,
	) {
		data := filepath.Join(GinkgoT().TempDir(), "data")
		write(onDisk + "data: '" + data + "'\n")
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		errs := run(runCtx)
		Eventually(func() (*installation.GoBack, error) {
			state, err := installation.ReadState(state)
			if err != nil || state == nil {
				return nil, err
			}
			return state.GoBack, nil
		}).WithContext(ctx).Should(HaveField("Version", "of "+data))
		stop()
		Eventually(errs).WithContext(ctx).Should(Receive(BeNil()))
	}, SpecTimeout(2*time.Minute))

	// holdPort binds a free port until the end of the spec, and returns it.
	holdPort := func() string {
		GinkgoHelper()
		held := DeferClose(MustSucceed(net.ListenTCP("tcp", nil)))
		_, port := MustSucceed2(net.SplitHostPort(held.Addr().String()))
		return port
	}

	It("Should return an error that a new start can fix", func(ctx SpecContext) {
		port := holdPort()
		write(strings.Replace(valid, ":0", ":"+port, 1))
		Eventually(run(ctx)).WithContext(ctx).
			Should(Receive(MatchError(ContainSubstring("port " + port + " is in use"))))
		Expect(read().Phase).To(Equal(installation.PhaseFailed))
		Expect(read().Cause.Variant).
			To(BeAssignableToTypeOf(installation.PortInUseCause{}))
	}, SpecTimeout(time.Minute))

	It("Should make no data folder while the disk of the data is not there", func(
		ctx SpecContext,
	) {
		disk := filepath.Join(GinkgoT().TempDir(), "disk")
		data := filepath.Join(disk, "data")
		write(onDisk + "data: '" + data + "'\n")
		missing := "the data folder " + data + " is not there"
		Eventually(run(ctx)).WithContext(ctx).Should(Receive(MatchError(missing)))
		Expect(read().Phase).To(Equal(installation.PhaseFailed))
		Expect(read().Cause.Variant).To(Equal(installation.DataMissingCause{
			BaseCause: installation.BaseCause{Message: missing},
		}))
		Expect(disk).ToNot(BeAnExistingFile())
		// Another disk with the same name holds no data of the Core.
		Expect(os.Mkdir(disk, 0o700)).To(Succeed())
		Expect(installation.WriteMove(state, installation.Move{
			From: "/old", To: data, Phase: installation.MovePhaseDone,
		})).To(Succeed())
		Eventually(run(ctx)).WithContext(ctx).Should(Receive(MatchError(missing)))
		Expect(data).ToNot(BeAnExistingFile())
	}, SpecTimeout(time.Minute))

	It("Should prepare the service also for a Core that never serves", func(
		ctx SpecContext,
	) {
		write(strings.Replace(valid, ":0", ":"+holdPort(), 1))
		starts := make(chan struct{}, 1)
		Eventually(run(ctx, session.Config{Starting: func() error {
			starts <- struct{}{}
			return errors.New("no rights")
		}})).WithContext(ctx).
			Should(Receive(MatchError(ContainSubstring("is in use"))))
		Expect(starts).To(Receive())
	}, SpecTimeout(time.Minute))
})
