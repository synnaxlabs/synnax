// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
	. "github.com/synnaxlabs/x/testutil"
	"go.yaml.in/yaml/v3"
)

var _ = Describe("WriteConfig", func() {
	var path string
	// install writes a new service config file from the start flags in args, and
	// returns the settings in the file.
	install := func(args ...string) map[string]any {
		GinkgoHelper()
		cmd := &cobra.Command{}
		cmdstart.AddFlags(cmd)
		Expect(cmd.ParseFlags(args)).To(Succeed())
		Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
		Expect(service.WriteConfig(path)).To(Succeed())
		settings := make(map[string]any)
		data := MustSucceed(os.ReadFile(filepath.Clean(path)))
		Expect(yaml.Unmarshal(data, &settings)).To(Succeed())
		return settings
	}

	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
		path = filepath.Join(GinkgoT().TempDir(), "synnax", "config.yaml")
	})

	It("Should write the config version", func() {
		Expect(install()).To(HaveKeyWithValue(
			cmdstart.FlagConfigVersion,
			cmdstart.ServiceConfigVersion,
		))
	})

	It("Should leave out fips when the operator does not give the flag", func() {
		settings := install()
		Expect(settings).ToNot(HaveKey(cmdstart.FlagFIPS))
		Expect(settings).To(HaveKey(cmdstart.FlagInsecure))
	})

	It("Should write a false fips flag", func() {
		Expect(install("--fips=false")).
			To(HaveKeyWithValue(cmdstart.FlagFIPS, false))
	})

	It("Should write a true fips flag", func() {
		Expect(install("--fips")).To(HaveKeyWithValue(cmdstart.FlagFIPS, true))
	})
})
