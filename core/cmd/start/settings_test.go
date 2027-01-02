// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Setting types", func() {
	// setFile gives viper the flags of the start command and a config file.
	setFile := func(content string) {
		GinkgoHelper()
		path := filepath.Join(GinkgoT().TempDir(), "synnax.yaml")
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
		viper.SetConfigFile(path)
		Expect(viper.ReadInConfig()).To(Succeed())
	}
	// setEnv sets the environment variable of a flag, and makes viper read the
	// environment as the synnax command does.
	setEnv := func(flag, value string) {
		replacer := strings.NewReplacer("-", "_")
		GinkgoT().Setenv("SYNNAX_"+strings.ToUpper(replacer.Replace(flag)), value)
		viper.SetEnvPrefix("synnax")
		viper.SetEnvKeyReplacer(replacer)
		viper.AutomaticEnv()
	}
	fail := func(message string) {
		GinkgoHelper()
		Expect(start.GetCoreConfigFromViper(alamos.Instrumentation{}, "")).
			Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix(message)),
			))
	}

	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
		cmd := &cobra.Command{}
		start.AddFlags(cmd)
		Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
	})

	DescribeTable("Should reject a config file value of another type",
		func(content, message string) {
			setFile(content)
			fail(message)
		},
		Entry("a number", "disk-reserve: plenty",
			`invalid --disk-reserve: "plenty" is not a number`),
		Entry("a number of the log", "log-file-max-age: 30d",
			`invalid --log-file-max-age: "30d" is not a number`),
		Entry("a number of the certificates", "key-size: big",
			`invalid --key-size: "big" is not a number`),
		Entry("a number in a list", "disk-reserve: [1000]",
			"invalid --disk-reserve: the value is not a number"),
		Entry("a boolean", "insecure: plenty",
			`invalid --insecure: "plenty" is not true or false`),
		Entry("a boolean that YAML reads as text", "fips: yes",
			`invalid --fips: "yes" is not true or false`),
		Entry("a key in place of a boolean", "reset-secrets-key: the-key",
			"invalid --reset-secrets-key: the value is not true or false"),
		Entry("a port", "profiler-port: http",
			`invalid --profiler-port: "http" is not a number from 0 to 65535`),
		Entry("a text", "password: [secret-password]",
			"invalid --password: the value is not text"),
		Entry("a duration", "session-idle-timeout: [1h]",
			"invalid --session-idle-timeout: the value is not text"),
		Entry("a list", "auth-methods: {password: true}",
			"invalid --auth-methods: the value is not a list of text"),
	)

	DescribeTable("Should check the type of each start flag",
		func(flag string) {
			viper.Set(flag, map[string]any{"a": 1})
			fail("invalid --" + flag + ": the value is not ")
		},
		func() (entries []TableEntry) {
			cmd := &cobra.Command{}
			start.AddFlags(cmd)
			cmd.Flags().VisitAll(func(flag *pflag.Flag) {
				// listener.Parse checks the listen setting.
				if flag.Name != listener.FlagListen {
					entries = append(entries, Entry(flag.Name, flag.Name))
				}
			})
			return entries
		}(),
	)

	DescribeTable("Should reject an environment variable of another type",
		func(flag, value, message string) {
			setEnv(flag, value)
			fail(message)
		},
		Entry("a number", start.FlagDiskReserve, "plenty",
			`invalid --disk-reserve: "plenty" is not a number`),
		Entry("a boolean", start.FlagInsecure, "on",
			`invalid --insecure: "on" is not true or false`),
	)

	DescribeTable("Should accept each value that viper converts",
		func(content string) {
			setFile(content)
			MustSucceed(start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""))
		},
		Entry("a number", "disk-reserve: 500"),
		Entry("a number as text", `disk-reserve: "500"`),
		Entry("a hexadecimal number as text", `disk-reserve: "0x10"`),
		Entry("a number with a fraction", "disk-reserve: 1.5"),
		Entry("a number with a fraction as text", `disk-reserve: "500.0"`),
		Entry("an empty number", `disk-reserve: ""`),
		Entry("a boolean", "insecure: true"),
		Entry("a boolean as text", `insecure: "T"`),
		Entry("a boolean as a number", "insecure: 1"),
		Entry("an empty boolean", `insecure: ""`),
		Entry("a key with no value", "insecure:"),
		Entry("a text as a number", "username: 1234"),
		Entry("a duration as a number", "session-idle-timeout: 3600000000000"),
		Entry("a list as text", "auth-methods: password oidc"),
		Entry("a list of listeners",
			"listen: [{address: 'localhost:9090', cert: {source: auto}}]"),
	)

	It("Should accept a config file with no flags, as a service reads it", func() {
		viper.Reset()
		setFile("listen: localhost:9090")
		MustSucceed(start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""))
	})

	Describe("CheckSettings", func() {
		It("Should accept settings of the correct type", func() {
			setFile("insecure: true\nlisten: [{address: 'localhost:9090'}]")
			Expect(start.CheckSettings()).To(Succeed())
		})

		It("Should return an error for a setting of another type", func() {
			setFile("insecure: yes")
			Expect(start.CheckSettings()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(`invalid --insecure: "yes" is not true or false`),
			))
		})
	})

	It("Should use the default background disk rate for empty text", func() {
		setFile(`background-disk-rate: ""`)
		cfg := MustSucceed(start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""))
		Expect(cfg.Validate()).To(Succeed())
	})

	DescribeTable("Should accept each environment variable that viper converts",
		func(flag, value string) {
			setEnv(flag, value)
			MustSucceed(start.GetCoreConfigFromViper(alamos.Instrumentation{}, ""))
		},
		Entry("a number", instrumentation.FlagLogFileMaxSize, "100"),
		Entry("an empty number", start.FlagDiskReserve, ""),
		Entry("a boolean", cert.FlagAutoCert, "1"),
		Entry("an empty boolean", start.FlagInsecure, ""),
	)
})
