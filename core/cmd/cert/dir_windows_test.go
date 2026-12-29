// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cert_test

import (
	"bytes"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Certificates folder on Windows", func() {
	var root, dir, old string
	BeforeEach(func() {
		viper.Reset()
		root = GinkgoT().TempDir()
		old = filepath.Join(root, "usr", "local", "synnax", "certs")
		Expect(os.MkdirAll(old, 0o700)).To(Succeed())
		local := GinkgoT().TempDir()
		GinkgoT().Setenv("LocalAppData", local)
		dir = filepath.Join(local, "Synnax", "certs")
	})
	run := func(args ...string) error {
		cmd := cmdcert.NewCmd(noService)
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs(append(args, "--key-size", "1024"))
		return cmd.Execute()
	}
	write := func(path string) {
		GinkgoHelper()
		Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
		Expect(os.WriteFile(path, nil, 0o600)).To(Succeed())
	}

	DescribeTable("Should write to the folder of the user by default",
		func(flags ...string) {
			testutil.UseDrive(root)
			Expect(run(append([]string{"ca"}, flags...)...)).To(Succeed())
			Expect(run(append([]string{"node", "localhost"}, flags...)...)).
				To(Succeed())
			Expect(filepath.Join(dir, "ca.key")).To(BeARegularFile())
			Expect(filepath.Join(dir, "node.key")).To(BeARegularFile())
			Expect(os.ReadDir(old)).To(BeEmpty())
		},
		Entry("no flag"),
		Entry("empty flag", "--certs-dir", ""),
	)

	DescribeTable("Should stop when the certificates are in the old default folder",
		func(name string, args ...string) {
			write(filepath.Join(old, name))
			drive := testutil.UseDrive(root)
			Expect(run(args...)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(drive+`\usr\local\synnax\certs`)),
				MatchError(ContainSubstring(dir)),
			))
			Expect(dir).ToNot(BeADirectory())
		},
		Entry("ca certificate", "ca.crt", "ca"),
		Entry("ca key", "ca.key", "ca"),
		Entry("node certificate", "node.crt", "node", "localhost"),
		Entry("node key", "node.key", "node", "localhost"),
		Entry("empty flag", "ca.key", "ca", "--certs-dir", ""),
	)

	Describe("CheckDir", func() {
		var cfg cert.LoaderConfig
		BeforeEach(func() {
			write(filepath.Join(old, "ca.crt"))
			testutil.UseDrive(root)
			cfg = cert.DefaultLoaderConfig
			cfg.CertsDir = dir
		})

		It("Should return an error when only the old folder has certificates", func() {
			Expect(cmdcert.CheckDir(cfg)).To(MatchError(validate.ErrValidation))
		})

		It("Should return an error when the user has no default folder", func() {
			GinkgoT().Setenv("LocalAppData", "")
			cmd := &cobra.Command{}
			cmdcert.AddFlags(cmd)
			cfg.CertsDir = cmd.Flags().Lookup(cmdcert.FlagCertsDir).DefValue
			Expect(cmdcert.CheckDir(cfg)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("set --certs-dir")),
			))
		})

		It("Should succeed when the default folder has certificates", func() {
			write(filepath.Join(dir, "node.crt"))
			Expect(cmdcert.CheckDir(cfg)).To(Succeed())
		})

		It("Should succeed for another folder, the old one included", func() {
			cfg.CertsDir = GinkgoT().TempDir()
			Expect(cmdcert.CheckDir(cfg)).To(Succeed())
			cfg.CertsDir = "/usr/local/synnax/certs"
			Expect(cmdcert.CheckDir(cfg)).To(Succeed())
		})

		It("Should succeed when no folder has the files that the config names", func() {
			cfg.CACertPath = "root.crt"
			Expect(cmdcert.CheckDir(cfg)).To(Succeed())
		})
	})
})
