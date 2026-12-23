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
	"io"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/start"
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
		viper.Set(start.FlagPassword, "synnax-test-password")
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
			viper.Set(start.FlagPassword, "synnax-test-password")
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
