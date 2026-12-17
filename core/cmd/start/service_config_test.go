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
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("FIPS setting", func() {
	var (
		ins         alamos.Instrumentation
		servicePath string
	)
	// readConfig makes viper read content from a config file at path.
	readConfig := func(path, content string) {
		GinkgoHelper()
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
		viper.SetConfigFile(path)
		Expect(viper.ReadInConfig()).To(Succeed())
	}
	// parseFlags binds the start flags to viper, parsed from args.
	parseFlags := func(args ...string) {
		GinkgoHelper()
		cmd := &cobra.Command{}
		start.AddFlags(cmd)
		Expect(cmd.ParseFlags(args)).To(Succeed())
		Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
	}
	// useEnv makes viper read the environment as the synnax command does.
	useEnv := func() {
		viper.SetEnvPrefix("synnax")
		viper.AutomaticEnv()
		viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	}

	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
		servicePath = filepath.Join(GinkgoT().TempDir(), "config.yaml")
	})

	It("Should be not set when no source sets it", func() {
		parseFlags()
		Expect(start.FIPSFromViper(ins, servicePath)).To(BeNil())
	})

	It("Should count a false flag as set", func() {
		parseFlags("--fips=false")
		Expect(start.FIPSFromViper(ins, servicePath)).To(HaveValue(BeFalse()))
	})

	It("Should count a true flag as set", func() {
		parseFlags("--fips")
		Expect(start.FIPSFromViper(ins, servicePath)).To(HaveValue(BeTrue()))
	})

	It("Should count a false environment variable as set", func() {
		GinkgoT().Setenv("SYNNAX_FIPS", "false")
		useEnv()
		parseFlags()
		Expect(start.FIPSFromViper(ins, servicePath)).To(HaveValue(BeFalse()))
	})

	It("Should count a false in a config file as set", func() {
		readConfig(filepath.Join(GinkgoT().TempDir(), "synnax.yaml"), "fips: false\n")
		Expect(start.FIPSFromViper(ins, servicePath)).To(HaveValue(BeFalse()))
	})

	It("Should count a false in a service config file with a version as set", func() {
		readConfig(servicePath, "config-version: 2\nfips: false\n")
		Expect(start.FIPSFromViper(ins, servicePath)).To(HaveValue(BeFalse()))
	})

	Describe("Service config file with no config-version", func() {
		It("Should count a false as not set", func() {
			readConfig(servicePath, "fips: false\nlisten: localhost:9091\n")
			Expect(start.FIPSFromViper(ins, servicePath)).To(BeNil())
			Expect(viper.GetString(listener.FlagListen)).To(Equal("localhost:9091"))
		})

		It("Should count a true as set", func() {
			readConfig(servicePath, "fips: true\n")
			Expect(start.FIPSFromViper(ins, servicePath)).To(HaveValue(BeTrue()))
		})

		It("Should count a false flag as set", func() {
			readConfig(servicePath, "fips: false\n")
			parseFlags("--fips=false")
			Expect(start.FIPSFromViper(ins, servicePath)).To(HaveValue(BeFalse()))
		})

		It("Should count a false environment variable as set", func() {
			GinkgoT().Setenv("SYNNAX_FIPS", "false")
			useEnv()
			readConfig(servicePath, "fips: false\n")
			Expect(start.FIPSFromViper(ins, servicePath)).To(HaveValue(BeFalse()))
		})
	})

	It("Should build a Core config that has no FIPS setting", func() {
		viper.SetDefault(listener.FlagListen, "localhost:9090")
		viper.Set(start.FlagInsecure, true)
		cfg := MustSucceed(start.GetCoreConfigFromViper(ins))
		Expect(cfg.Validate()).To(Succeed())
	})
})
