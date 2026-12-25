// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start_test

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Core", func() {
	var data string
	BeforeEach(func() { data = configureCore() })

	It("Should not start with an invalid key in the secrets key file", func(
		ctx SpecContext,
	) {
		keyFile := filepath.Join(GinkgoT().TempDir(), "synnax.key")
		Expect(os.WriteFile(keyFile, []byte("short"), xfs.UserRW)).To(Succeed())
		viper.Set(start.FlagMem, true)
		viper.Set(start.FlagPassword, "test-password")
		viper.Set(start.FlagSecretsKeyFile, keyFile)
		core := newCore()
		Expect(core.Run(ctx)).To(MatchError(
			ContainSubstring("invalid secrets key in " + keyFile),
		))
		// A caller that selects on Ready and on Run gets the error from Run.
		Expect(core.Ready()).ToNot(BeClosed())
	})

	It("Should not start with an invalid key in the data folder", func(
		ctx SpecContext,
	) {
		keyFile := filepath.Join(data, "secrets.key")
		Expect(os.WriteFile(keyFile, []byte("short"), xfs.UserRW)).To(Succeed())
		viper.Set(start.FlagMem, false)
		Expect(newCore().Run(ctx)).To(MatchError(
			ContainSubstring("invalid secrets key in " + keyFile),
		))
	})

	Describe("Lost secrets key", func() {
		// startStop starts a Core on the data folder with the secrets key file at
		// keyFile, then stops it.
		startStop := func(
			ctx SpecContext,
			keyFile string,
			cfgs ...start.CoreConfig,
		) {
			GinkgoHelper()
			viper.Set(start.FlagSecretsKeyFile, keyFile)
			core := newCore(cfgs...)
			errs := runCore(ctx, core)
			select {
			case <-core.Ready():
			case err := <-errs:
				Fail(fmt.Sprintf("the Core stopped before it was ready: %v", err))
			case <-time.After(startTimeout):
				Fail("the Core did not become ready")
			}
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
		}
		It("Should refuse a new key and name the reset flag", func(ctx SpecContext) {
			viper.Set(start.FlagMem, false)
			startStop(ctx, filepath.Join(GinkgoT().TempDir(), "old.key"))
			viper.Set(
				start.FlagSecretsKeyFile,
				filepath.Join(GinkgoT().TempDir(), "new.key"),
			)
			err := newCore().Run(ctx)
			Expect(err).To(MatchError(secret.ErrKeyMismatch))
			Expect(err).To(MatchError(ContainSubstring("--reset-secrets-key")))
		})
		It("Should start with a new key and the reset flag", func(ctx SpecContext) {
			viper.Set(start.FlagMem, false)
			startStop(ctx, filepath.Join(GinkgoT().TempDir(), "old.key"))
			newKey := filepath.Join(GinkgoT().TempDir(), "new.key")
			viper.Set(start.FlagResetSecretsKey, true)
			// The CLI appends the config of its Options, which leaves the flag unset.
			startStop(ctx, newKey, start.CoreConfig{})
			viper.Set(start.FlagResetSecretsKey, false)
			startStop(ctx, newKey)
		})
	})

	It("Should not be created with an invalid configuration", func() {
		Expect(start.New()).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should commit an update before it serves clients", func(ctx SpecContext) {
		viper.Set(start.FlagMem, false)
		createData(ctx, data)
		core := newCore(start.CoreConfig{Version: "0.64.0"})
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		Expect(filepath.Join(data, "UPDATING")).ToNot(BeAnExistingFile())
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
		expectData(ctx, data, "0.64.0")
	})

	It("Should serve clients in secure mode with an auto certificate", func(
		ctx SpecContext,
	) {
		viper.Set(start.FlagMem, true)
		viper.Set(start.FlagInsecure, false)
		viper.Set(cert.FlagAutoCert, true)
		viper.Set(cert.FlagCertsDir, GinkgoT().TempDir())
		core := newCore()
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	})

	Describe("Reporter", func() {
		var (
			dir      string
			reporter *installation.Reporter
		)
		BeforeEach(func() {
			viper.Set(start.FlagMem, true)
			viper.Set(start.FlagPassword, "test-password")
			dir = filepath.Join(GinkgoT().TempDir(), "state")
			reporter = MustSucceed(
				installation.OpenReporter(installation.ReporterConfig{
					Dir:      dir,
					Version:  "0.63.0",
					Interval: time.Millisecond,
				}),
			)
			DeferCleanup(func() { reporter.Close(nil) })
		})

		It("Should report the addresses of a Core that serves", func(ctx SpecContext) {
			core := newCore(start.CoreConfig{Reporter: reporter})
			errs := runCore(ctx, core)
			Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			Eventually(installation.ReadState).WithArguments(dir).Should(And(
				HaveField("Phase", installation.PhaseRunning),
				HaveField("Step", installation.StepDriver),
				HaveField("Activities", BeEmpty()),
				HaveField("Addresses", ConsistOf(And(
					HaveField("Host", "127.0.0.1"),
					HaveField("Port", Not(BeZero())),
					HaveField("Secure", BeFalse()),
				))),
			))
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
			Eventually(installation.ReadState).WithArguments(dir).
				Should(HaveField("Phase", installation.PhaseStopping))
		})

		It("Should report the step that failed", func(ctx SpecContext) {
			// The Core binds each interface, and macOS lets it share a port that is
			// bound on one interface only.
			held := DeferClose(MustSucceed(net.ListenTCP("tcp", nil)))
			addr, ok := held.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			viper.Set(listener.FlagListen, fmt.Sprintf("127.0.0.1:%d", addr.Port))
			err := newCore(start.CoreConfig{Reporter: reporter}).Run(ctx)
			Expect(MustBeOK(errors.AsType[*server.PortInUseError](err)).Port).
				To(BeEquivalentTo(addr.Port))
			reporter.Close(exit.Cause(err))
			state := MustSucceed(installation.ReadState(dir))
			Expect(state.Phase).To(Equal(installation.PhaseFailed))
			Expect(state.Step).To(Equal(installation.StepPort))
			Expect(state.Cause.Variant).
				To(BeAssignableToTypeOf(installation.PortInUseCause{}))
		})
	})

	Describe("Stop", func() {
		It("Should end a Run that starts after it", func(ctx SpecContext) {
			viper.Set(start.FlagMem, false)
			core := newCore()
			core.Stop()
			Expect(core.Run(ctx)).To(Succeed())
			Expect(core.Ready()).ToNot(BeClosed())
			Expect(filepath.Join(data, "VERSION")).ToNot(BeAnExistingFile())
			Expect(filepath.Join(data, "cesium")).ToNot(BeAnExistingFile())
		})

		It("Should end a Core that serves clients, and do nothing after", func(
			ctx SpecContext,
		) {
			viper.Set(start.FlagMem, true)
			viper.Set(start.FlagPassword, "test-password")
			core := newCore()
			errs := runCore(ctx, core)
			Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
			Expect(errs).ToNot(Receive())
			core.Stop()
			core.Stop()
			Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
			core.Stop()
			Expect(core.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
	})
})

var _ = Describe("Cmd", func() {
	AfterEach(viper.Reset)

	It("Should fail when it cannot create the folder of the log file", func() {
		file := filepath.Join(GinkgoT().TempDir(), "logs")
		Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
		cmd := start.NewCmd(start.Options{})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--log-file-path", filepath.Join(file, "synnax.log")})
		Expect(cmd.Execute()).To(MatchError(os.ErrExist))
	})
})

var _ = Describe("Root password", func() {
	var data string
	BeforeEach(func() { data = configureCore() })

	It("Should write a generated password for the empty password that a service "+
		"config file holds", func(ctx SpecContext) {
		config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(
			config,
			[]byte("username: synnax\npassword: \"\"\n"),
			xfs.UserRW,
		)).To(Succeed())
		viper.SetConfigFile(config)
		Expect(viper.ReadInConfig()).To(Succeed())
		viper.Set(start.FlagMem, false)
		core := newCore()
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		file := filepath.Clean(filepath.Join(data, "root-password"))
		Expect(MustSucceed(os.ReadFile(file))).To(HaveLen(26))
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	})

	It("Should print a generated password for a Core in memory", func(
		ctx SpecContext,
	) {
		viper.Set(start.FlagMem, true)
		var stderr bytes.Buffer
		core := newCore(start.CoreConfig{Stderr: &stderr})
		errs := runCore(ctx, core)
		Eventually(core.Ready()).WithTimeout(startTimeout).Should(BeClosed())
		Expect(stderr.String()).To(MatchRegexp(
			`^generated root password for synnax: [A-Z2-7]{26}\n.*in memory`,
		))
		Expect(filepath.Join(data, "root-password")).ToNot(BeAnExistingFile())
		core.Stop()
		Eventually(errs).WithTimeout(30 * time.Second).Should(Receive(BeNil()))
	})
})
