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
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/start"
	. "github.com/synnaxlabs/x/testutil"
)

// useDrive makes dir the root of a free drive letter, and that drive the current one,
// so a spec can write to a path at the root of the drive. It returns the drive.
func useDrive(dir string) string {
	GinkgoHelper()
	var drive string
	for letter := 'Z'; letter >= 'D' && drive == ""; letter-- {
		d := string(letter) + ":"
		if _, err := os.Stat(d + `\`); err == nil {
			continue
		}
		if exec.Command("subst", d, dir).Run() == nil {
			drive = d
		}
	}
	Expect(drive).ToNot(BeEmpty(), "no drive letter is free")
	before := MustSucceed(os.Getwd())
	DeferCleanup(func() {
		Expect(os.Chdir(before)).To(Succeed())
		Expect(exec.Command("subst", drive, "/D").Run()).To(Succeed())
	})
	Expect(os.Chdir(drive + `\`)).To(Succeed())
	return drive
}

var _ = Describe("Config file on Windows", func() {
	var (
		root *cobra.Command
		old  string
	)
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		folder := filepath.Join(dir, "usr", "local", "synnax")
		Expect(os.MkdirAll(folder, 0o700)).To(Succeed())
		Expect(os.WriteFile(
			filepath.Join(folder, "config.yaml"), []byte("insecure: [true"), 0o600,
		)).To(Succeed())
		old = useDrive(dir) + `\usr\local\synnax\config.yaml`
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
		Entry("cert node", "cert", "node"),
		Entry("service install", "service", "install"),
	)

	It("Should ignore the file at the old default path in another command", func() {
		root.SetArgs([]string{"version"})
		Expect(root.Execute()).To(Succeed())
	})

	It("Should read the file at the old default path when its path is passed", func() {
		root.SetArgs([]string{"version", "--config", old})
		Expect(root.Execute()).To(And(
			MatchError(ContainSubstring("failed to read config file")),
			WithTransform(exit.Code, Equal(exit.Config)),
		))
	})
})
