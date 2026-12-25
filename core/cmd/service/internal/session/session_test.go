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
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// The configs start a Core that touches no other Core on the computer.
const (
	onDisk = "listen: 127.0.0.1:0\ninsecure: true\nno-driver: true\n" +
		"password: synnax-test-password\n"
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
