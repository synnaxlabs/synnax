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
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/start"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/sys/windows"
)

var _ = Describe("Access to the folders of a service", func() {
	var (
		logs *observer.ObservedLogs
		ins  alamos.Instrumentation
		// config and telemetry are files that every account can open.
		config, telemetry string
	)
	BeforeEach(func() {
		configureCore()
		var core zapcore.Core
		core, logs = observer.New(zapcore.InfoLevel)
		ins = alamos.New("start", alamos.WithLogger(MustSucceed(
			alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
		)))
		dir := GinkgoT().TempDir()
		SetDACL(dir, "D:(A;OICI;FA;;;WD)")
		config = filepath.Join(dir, "Synnax", "config.yaml")
		telemetry = filepath.Join(dir, "data", "cesium", "0.domain")
		for _, file := range []string{config, telemetry} {
			Expect(os.MkdirAll(filepath.Dir(file), xfs.UserRWX)).To(Succeed())
			Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
			Expect(AllowedSIDs(file)).To(ContainElement(EveryoneSID))
		}
		viper.Set(start.FlagMem, false)
		viper.Set(start.FlagData, filepath.Join(dir, "data"))
	})

	// prepare closes the folders as the service with the given config file does. For an
	// empty path, it does what a Core of no service does. The Core stops before it
	// opens its data.
	prepare := func(ctx context.Context, serviceConfigPath string) {
		GinkgoHelper()
		if serviceConfigPath != "" {
			start.RestrictConfigDir(ins, serviceConfigPath)
		}
		core := MustSucceed(start.New(
			MustSucceed(start.GetCoreConfigFromViper(ins, serviceConfigPath)),
		))
		core.Stop()
		Expect(core.Run(ctx)).To(Succeed())
	}

	It("Should stop the access of other accounts to the config and the data", func(
		ctx SpecContext,
	) {
		prepare(ctx, config)
		Expect(AllowedSIDs(config)).ToNot(ContainElement(EveryoneSID))
		Expect(AllowedSIDs(telemetry)).ToNot(ContainElement(EveryoneSID))
		restricted := logs.FilterMessage("restricted access to a folder of the service")
		Expect(restricted.Len()).To(Equal(2))
		Expect(filepath.Join(viper.GetString(start.FlagData), "kv")).
			ToNot(BeADirectory())
	})

	DescribeTable(
		"Should stop the access of other accounts to a folder on another disk",
		func(ctx SpecContext, name string) {
			disk := GinkgoT().TempDir()
			SetDACL(disk, "D:(A;OICI;FA;;;WD)")
			target := filepath.Join(disk, name)
			Expect(os.Mkdir(target, xfs.UserRWX)).To(Succeed())
			file := filepath.Join(target, "file")
			Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
			Expect(AllowedSIDs(file)).To(ContainElement(EveryoneSID))
			store := filepath.Join(viper.GetString(start.FlagData), name)
			Expect(os.RemoveAll(store)).To(Succeed())
			LinkDir(ctx, store, target)
			prepare(ctx, config)
			Expect(AllowedSIDs(file)).ToNot(ContainElement(EveryoneSID))
			restricted := logs.
				FilterMessage("restricted access to a folder of the service").
				FilterField(zap.String("path", store))
			Expect(restricted.Len()).To(Equal(1))
		},
		Entry("for the metadata", "kv"),
		Entry("for the telemetry", "cesium"),
		Entry("for the backups", "backups"),
	)

	DescribeTable("Should warn at each start about a link that another account owns",
		func(ctx SpecContext, name string) {
			disk := GinkgoT().TempDir()
			SetDACL(disk, "D:(A;OICI;FA;;;WD)")
			link := filepath.Join(filepath.Dir(config), name)
			LinkDir(ctx, link, disk)
			SetOwner(ctx, link, LocalSID(windows.WinAccountGuestSid))
			for range 2 {
				prepare(ctx, config)
			}
			Expect(AllowedSIDs(disk)).To(ContainElement(EveryoneSID))
			Expect(logs.FilterMessageSnippet("could not restrict access").
				FilterField(zap.String("path", link)).Len()).To(Equal(2))
		},
		Entry("for the certificates", "certs"),
		Entry("for the logs", "logs"),
	)

	It("Should warn about a file that another account owns", func(ctx SpecContext) {
		SetOwner(ctx, telemetry, LocalSID(windows.WinAccountGuestSid))
		prepare(ctx, config)
		warnings := logs.FilterMessageSnippet("another account owns at least one file")
		Expect(warnings.Len()).To(Equal(1))
		Expect(warnings.All()[0].ContextMap()["first"]).
			To(HaveSuffix(`\data\cesium\0.domain`))
	})

	It("Should warn at each start when another account owns the config file", func(
		ctx SpecContext,
	) {
		warnings := func() int {
			return logs.FilterMessageSnippet("another account owns the config file").
				FilterField(zap.String("path", config)).Len()
		}
		prepare(ctx, config)
		Expect(warnings()).To(Equal(0))
		SetOwner(ctx, config, LocalSID(windows.WinAccountGuestSid))
		for range 2 {
			prepare(ctx, config)
		}
		Expect(warnings()).To(Equal(2))
	})

	It("Should not make a store whose disk is not mounted", func(ctx SpecContext) {
		target := filepath.Join(GinkgoT().TempDir(), "kv")
		Expect(os.Mkdir(target, xfs.UserRWX)).To(Succeed())
		store := filepath.Join(viper.GetString(start.FlagData), "kv")
		LinkDir(ctx, store, target)
		Expect(os.Remove(target)).To(Succeed())
		prepare(ctx, config)
		Expect(target).ToNot(BeADirectory())
		Expect(logs.FilterMessageSnippet("could not restrict access").
			FilterField(zap.String("path", store)).Len()).To(Equal(1))
	})

	It("Should not change the folders of a Core that no service runs", func(
		ctx SpecContext,
	) {
		prepare(ctx, "")
		Expect(AllowedSIDs(config)).To(ContainElement(EveryoneSID))
		Expect(AllowedSIDs(telemetry)).To(ContainElement(EveryoneSID))
	})

	It("Should not change the data folder of a Core in memory", func(ctx SpecContext) {
		viper.Set(start.FlagMem, true)
		prepare(ctx, config)
		Expect(AllowedSIDs(config)).ToNot(ContainElement(EveryoneSID))
		Expect(AllowedSIDs(telemetry)).To(ContainElement(EveryoneSID))
	})

	It("Should warn about access that an administrator gave", func(ctx SpecContext) {
		SetOwner(ctx, filepath.Dir(config), "S-1-5-32-544")
		SetDACL(filepath.Dir(config), "D:(A;OICI;FR;;;WD)")
		prepare(ctx, config)
		Expect(AllowedSIDs(config)).To(ContainElement(EveryoneSID))
		Expect(logs.FilterMessageSnippet("give access to other accounts").Len()).
			To(Equal(1))
	})

	It("Should run when it cannot restrict a folder", func(ctx SpecContext) {
		viper.Set(start.FlagData, "data")
		prepare(ctx, config)
		Expect(logs.FilterMessageSnippet("could not restrict access").Len()).
			To(Equal(1))
	})
})

var _ = Describe("Certificates in the old default folder", func() {
	BeforeEach(func() {
		root := GinkgoT().TempDir()
		old := filepath.Join(root, "usr", "local", "synnax", "certs")
		Expect(os.MkdirAll(old, xfs.UserRWX)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(old, "node.crt"), nil, xfs.UserRW)).
			To(Succeed())
		configureCore()
		UseDrive(root)
	})

	// prepare runs a Core that stops before it opens its data.
	prepare := func(ctx context.Context, insecure, autoCert bool) error {
		GinkgoHelper()
		viper.Set(start.FlagInsecure, insecure)
		viper.Set(cert.FlagAutoCert, autoCert)
		core := newCore()
		core.Stop()
		return core.Run(ctx)
	}

	DescribeTable("Should stop a Core that uses certificates",
		func(ctx SpecContext, insecure, autoCert bool) {
			Expect(prepare(ctx, insecure, autoCert)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`\usr\local\synnax\certs`)),
			))
		},
		Entry("in secure mode", false, false),
		Entry("in secure mode with auto certificates", false, true),
		Entry("in insecure mode with auto certificates", true, true),
	)

	It("Should start an insecure Core", func(ctx SpecContext) {
		Expect(prepare(ctx, true, false)).To(Succeed())
	})
})
