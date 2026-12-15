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
	"io"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Cmd", func() {
	It("Should print the version when using the --version flag", func() {
		var buf bytes.Buffer
		root := cmd.NewCmd(start.Options{})
		root.SetArgs([]string{"--version"})
		root.SetOut(&buf)
		Expect(root.Execute()).To(Succeed())
		Expect(buf.String()).To(Equal("Synnax " + version.Full() + "\n"))
	})

	It("Should run the command named by the process arguments", func() {
		args, stdout := os.Args, os.Stdout
		dir := GinkgoT().TempDir()
		cfg := filepath.Join(dir, "empty.yaml")
		Expect(os.WriteFile(cfg, nil, 0o600)).To(Succeed())
		out := MustSucceed(os.CreateTemp(dir, "out"))
		DeferCleanup(func() {
			os.Args, os.Stdout = args, stdout
			Expect(out.Close()).To(Succeed())
		})
		os.Args = []string{"synnax", "--version", "--config", cfg}
		os.Stdout = out
		cmd.RunMain(start.Options{})
		MustSucceed(out.Seek(0, io.SeekStart))
		Expect(io.ReadAll(out)).
			To(BeEquivalentTo("Synnax " + version.Full() + "\n"))
	})

	It("Should report a flag that does not parse as a validation error", func() {
		root := cmd.NewCmd(start.Options{})
		root.SetArgs([]string{"version", "--bogus"})
		root.SetOut(new(bytes.Buffer))
		root.SetErr(new(bytes.Buffer))
		Expect(root.Execute()).To(And(
			MatchError(
				func(err error) bool { return errors.Is(err, validate.ErrValidation) },
				"validate.ErrValidation",
			),
			MatchError("unknown flag: --bogus"),
		))
	})

	Describe("Config file", func() {
		var root *cobra.Command
		BeforeEach(func() {
			root = cmd.NewCmd(start.Options{})
			root.SetOut(new(bytes.Buffer))
			root.SetErr(new(bytes.Buffer))
		})

		It(
			"Should fail with the config exit code when the file does not parse",
			func() {
				path := filepath.Join(GinkgoT().TempDir(), "config.yaml")
				Expect(
					os.WriteFile(path, []byte("insecure: [true"), 0o600),
				).To(Succeed())
				root.SetArgs([]string{"version", "--config", path})
				Expect(root.Execute()).To(And(
					MatchError(ContainSubstring(path)),
					WithTransform(exit.Code, Equal(exit.Config)),
				))
			},
		)

		It(
			"Should fail with the config exit code when a passed path does not exist",
			func() {
				path := filepath.Join(GinkgoT().TempDir(), "missing.yaml")
				root.SetArgs([]string{"version", "--config", path})
				Expect(root.Execute()).To(And(
					MatchError(ContainSubstring(path)),
					WithTransform(exit.Code, Equal(exit.Config)),
				))
			},
		)

		It("Should succeed when the default path does not exist", func() {
			flag := root.PersistentFlags().Lookup("config")
			path := filepath.Join(GinkgoT().TempDir(), "missing.yaml")
			Expect(flag.Value.Set(path)).To(Succeed())
			root.SetArgs([]string{"version"})
			Expect(root.Execute()).To(Succeed())
		})
	})
})
