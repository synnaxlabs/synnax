// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cmd_test

import (
	"bytes"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/x/io/fs/testutil"
)

var _ = Describe("Config file on Windows", func() {
	var (
		root *cobra.Command
		old  string
	)
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		folder := filepath.Join(dir, "usr", "local", "synnax")
		Expect(os.MkdirAll(folder, 0o700)).To(Succeed())
		file := filepath.Join(folder, "config.yaml")
		Expect(os.WriteFile(file, []byte("insecure: [true"), 0o600)).To(Succeed())
		// With a file as the parent of the service's folder, and with the data folders
		// below, a command that does not stop cannot reach a real service or its data.
		GinkgoT().Setenv("ProgramData", file)
		old = testutil.UseDrive(dir) + `\usr\local\synnax\config.yaml`
		root = cmd.NewCmd(start.Options{})
		root.SetOut(new(bytes.Buffer))
		root.SetErr(new(bytes.Buffer))
	})

	It("Should have no default path", func() {
		Expect(root.PersistentFlags().Lookup("config").DefValue).To(BeEmpty())
	})

	DescribeTable("Should stop a command that used the file at the old default path",
		func(args ...string) {
			root.SetArgs(args)
			Expect(root.Execute()).To(And(
				MatchError(ContainSubstring(old)),
				MatchError(ContainSubstring("--config")),
				WithTransform(exit.Code, Equal(exit.Config)),
			))
		},
		Entry("start", "start"),
		Entry("cert ca", "cert", "ca"),
		Entry("cert node", "cert", "node", "localhost"),
		Entry("purge", "purge", "--data", "data"),
		Entry("repair", "repair", "--data", "data"),
		Entry("restore", "restore", "backup.tar", "--data", "data"),
		Entry("update undo", "update", "undo", "--data", "data"),
		Entry("update retry", "update", "retry", "--data", "data"),
		Entry("update history", "update", "history", "--data", "data"),
		Entry("service install", "service", "install"),
	)

	DescribeTable("Should ignore the file at the old default path in another command",
		func(args ...string) {
			root.SetArgs(args)
			Expect(root.Execute()).To(Succeed())
		},
		Entry("version", "version"),
		Entry("update", "update"),
		Entry("service status", "service", "status"),
	)

	It("Should read the file at the old default path when its path is passed", func() {
		root.SetArgs([]string{"start", "--config", old})
		Expect(root.Execute()).To(And(
			MatchError(ContainSubstring("failed to read config file")),
			WithTransform(exit.Code, Equal(exit.Config)),
		))
	})
})
