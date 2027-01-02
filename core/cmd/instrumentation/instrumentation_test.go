// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package instrumentation_test

import (
	"bytes"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AddFlags", func() {
	It("Should name the embedded Driver only in the debug help", func() {
		cmd := &cobra.Command{}
		instrumentation.AddFlags(cmd)
		usage := func(flag string) string { return cmd.Flags().Lookup(flag).Usage }
		Expect(usage(instrumentation.FlagVerbose)).To(ContainSubstring("Core only"))
		Expect(usage(instrumentation.FlagDebug)).To(ContainSubstring("embedded Driver"))
	})
})

var _ = Describe("Configure", func() {
	AfterEach(viper.Reset)

	It("Should not write a log file by default", func() {
		cmd := &cobra.Command{}
		instrumentation.AddFlags(cmd)
		Expect(viper.BindPFlags(cmd.Flags())).To(Succeed())
		dir := GinkgoT().TempDir()
		GinkgoT().Chdir(dir)
		ins, closeLog := MustSucceed2(instrumentation.Configure())
		ins.L.Info("entry")
		Expect(closeLog()).To(Succeed())
		Expect(MustSucceed(os.ReadDir(dir))).To(BeEmpty())
	})

	It("Should give each copy the entries of the log file", func() {
		path := filepath.Join(GinkgoT().TempDir(), "synnax.log")
		viper.Set(instrumentation.FlagLogFilePath, path)
		var first, second bytes.Buffer
		ins, closeLog := MustSucceed2(instrumentation.Configure(&first, &second))
		ins.L.Info("entry")
		Expect(closeLog()).To(Succeed())
		log := MustSucceed(os.ReadFile(filepath.Clean(path)))
		Expect(log).To(ContainSubstring(`"msg":"entry"`))
		Expect(first.Bytes()).To(Equal(log))
		Expect(second.Bytes()).To(Equal(log))
	})

	DescribeTable("Should set only the log level",
		func(flag string, logged bool) {
			viper.Set(flag, true)
			var log bytes.Buffer
			ins, closeLog := MustSucceed2(instrumentation.Configure(&log))
			ins.L.Debug("entry")
			Expect(func() { ins.L.DPanic("defect") }).ToNot(Panic())
			Expect(closeLog()).To(Succeed())
			Expect(bytes.Contains(log.Bytes(), []byte(`"msg":"entry"`))).
				To(Equal(logged))
		},
		Entry("to debug with verbose", instrumentation.FlagVerbose, true),
		Entry("to debug with debug", instrumentation.FlagDebug, true),
		Entry("to info with neither", "unset", false),
	)

	It("Should close the log file when the caller calls closeLog", func() {
		path := filepath.Join(GinkgoT().TempDir(), "synnax.log")
		viper.Set(instrumentation.FlagLogFilePath, path)
		ins, closeLog := MustSucceed2(instrumentation.Configure())
		ins.L.Info("first")
		Expect(closeLog()).To(Succeed())
		Expect(os.Remove(path)).To(Succeed())
		ins.L.Info("second")
		Expect(closeLog()).To(Succeed())
		Expect(MustSucceed(os.ReadFile(filepath.Clean(path)))).To(SatisfyAll(
			ContainSubstring(`"msg":"second"`),
			Not(ContainSubstring(`"msg":"first"`)),
		))
	})

	It("Should fail when it cannot create the folder of the log file", func() {
		file := filepath.Join(GinkgoT().TempDir(), "logs")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		viper.Set(
			instrumentation.FlagLogFilePath,
			filepath.Join(file, "synnax.log"),
		)
		Expect(instrumentation.Configure()).Error().To(MatchError(os.ErrExist))
	})
})
