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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
)

var _ = Describe("BootupCore", func() {
	var data string
	BeforeEach(func() {
		data = GinkgoT().TempDir()
		cache := GinkgoT().TempDir()
		GinkgoT().Setenv("HOME", cache)
		GinkgoT().Setenv("XDG_CACHE_HOME", cache)
		GinkgoT().Setenv("LocalAppData", cache)
		viper.Reset()
		cmd := &cobra.Command{}
		start.AddFlags(cmd)
		Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
		viper.Set(listener.FlagListen, "127.0.0.1:0")
		viper.Set(start.FlagInsecure, true)
		viper.Set(start.FlagNoDriver, true)
		viper.Set(start.FlagData, data)
		DeferCleanup(viper.Reset)
	})

	bootup := func(ctx SpecContext) error {
		GinkgoHelper()
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.NewNop(),
		}))
		ins := alamos.New("start", alamos.WithLogger(logger))
		cfg := MustSucceed(start.GetCoreConfigFromViper(ins))
		return start.BootupCore(ctx, ctx, nil, cfg)
	}

	It("Should not start with an invalid key in the secrets key file", func(
		ctx SpecContext,
	) {
		keyFile := filepath.Join(GinkgoT().TempDir(), "synnax.key")
		Expect(os.WriteFile(keyFile, []byte("short"), xfs.UserRW)).To(Succeed())
		viper.Set(start.FlagMem, true)
		viper.Set(start.FlagSecretsKeyFile, keyFile)
		Expect(bootup(ctx)).To(MatchError(
			ContainSubstring("invalid secrets key in " + keyFile),
		))
	})

	It("Should not start with an invalid key in the data folder", func(
		ctx SpecContext,
	) {
		keyFile := filepath.Join(data, "secrets.key")
		Expect(os.WriteFile(keyFile, []byte("short"), xfs.UserRW)).To(Succeed())
		viper.Set(start.FlagMem, false)
		Expect(bootup(ctx)).To(MatchError(
			ContainSubstring("invalid secrets key in " + keyFile),
		))
	})
})
