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
	"crypto/x509"
	"encoding/pem"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// noService is the lookup of a computer with no Core service.
func noService() (string, error) { return "", nil }

var _ = Describe("cert ca", func() {
	var (
		cmd *cobra.Command
		dir string
	)
	BeforeEach(func() {
		cmd = cmdcert.NewCmd(noService)
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		dir = GinkgoT().TempDir()
	})

	readCA := func() *x509.Certificate {
		GinkgoHelper()
		b := MustSucceed(fs.ReadFile(os.DirFS(dir), "ca.crt"))
		block, _ := pem.Decode(b)
		Expect(block).ToNot(BeNil())
		return MustSucceed(x509.ParseCertificate(block.Bytes))
	}

	It("Should create an RSA CA by default", func() {
		cmd.SetArgs([]string{"ca", "--certs-dir", dir})
		Expect(cmd.Execute()).To(Succeed())
		Expect(readCA().PublicKeyAlgorithm).To(Equal(x509.RSA))
	})

	It("Should create an ML-DSA CA when --key-algorithm selects one", func() {
		cmd.SetArgs([]string{"ca", "--certs-dir", dir, "--key-algorithm", "ml-dsa-65"})
		Expect(cmd.Execute()).To(Succeed())
		Expect(readCA().SignatureAlgorithm).To(Equal(x509.MLDSA65))
	})

	It("Should reject an unknown key algorithm", func() {
		cmd.SetArgs([]string{"ca", "--certs-dir", dir, "--key-algorithm", "dilithium"})
		Expect(cmd.Execute()).To(MatchError(validate.ErrValidation))
		Expect(filepath.Join(dir, "ca.crt")).ToNot(BeAnExistingFile())
	})
})

var _ = Describe("cert code", func() {
	var dir string
	// code executes the command on a computer whose Core service has the certificate
	// directory that serviceDir returns.
	code := func(serviceDir func() (string, error), args ...string) (string, error) {
		cmd, out := cmdcert.NewCmd(serviceDir), new(bytes.Buffer)
		cmd.SetOut(out)
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs(append([]string{"code"}, args...))
		err := cmd.Execute()
		return out.String(), err
	}
	// createCA creates a CA certificate in dir, and returns what the command prints.
	createCA := func(dir string) string {
		GinkgoHelper()
		f := MustSucceed(cert.NewFactory(cert.FactoryConfig{CertsDir: dir}))
		Expect(f.CreateCAPair()).To(Succeed())
		ca, _ := MustSucceed2(f.Loader.LoadCAPair())
		return MustSucceed(cert.Code(cert.Fingerprint(ca))) + "\n"
	}
	BeforeEach(func() {
		viper.Reset()
		dir = GinkgoT().TempDir()
	})

	It("Should show the code of the CA certificate", func() {
		want := createCA(dir)
		Expect(code(noService, "--certs-dir", dir)).To(Equal(want))
	})

	It("Should show the code of the Core service with no --certs-dir", func() {
		want := createCA(dir)
		service := func() (string, error) { return dir, nil }
		Expect(code(service)).To(Equal(want))
	})

	It("Should not look for a Core service with --certs-dir", func() {
		want := createCA(dir)
		service := func() (string, error) { return "", fs.ErrPermission }
		Expect(code(service, "--certs-dir", dir)).To(Equal(want))
		Expect(code(service)).Error().To(MatchError(fs.ErrPermission))
	})

	It("Should read the default folder when there is no Core service", func() {
		cmd := cmdcert.NewCmd(noService)
		sub, _ := MustSucceed2(cmd.Find([]string{"code"}))
		Expect(sub.Flags().Lookup(cmdcert.FlagCertsDir).Value.Set(dir)).To(Succeed())
		out := new(bytes.Buffer)
		cmd.SetOut(out)
		cmd.SetArgs([]string{"code"})
		want := createCA(dir)
		Expect(cmd.Execute()).To(Succeed())
		Expect(out.String()).To(Equal(want))
	})

	It("Should fail when there is no CA certificate", func() {
		Expect(code(noService, "--certs-dir", dir)).Error().
			To(MatchError(fs.ErrNotExist))
	})

	It("Should fail when the file holds no certificate", func() {
		Expect(os.WriteFile(filepath.Join(dir, "ca.crt"), []byte("text"), 0o600)).
			To(Succeed())
		Expect(code(noService, "--certs-dir", dir)).Error().
			To(MatchError(ContainSubstring("holds no certificate")))
	})
})

var _ = Describe("Log file", func() {
	DescribeTable("Should fail when it cannot create the folder of the log file",
		func(args ...string) {
			file := filepath.Join(GinkgoT().TempDir(), "logs")
			Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
			cmd := cmdcert.NewCmd(noService)
			cmd.SetOut(new(bytes.Buffer))
			cmd.SetErr(new(bytes.Buffer))
			cmd.SetArgs(append(
				args,
				"--certs-dir", GinkgoT().TempDir(),
				"--log-file-path", filepath.Join(file, "synnax.log"),
			))
			Expect(cmd.Execute()).To(MatchError(os.ErrExist))
		},
		Entry("ca", "ca"),
		Entry("node", "node", "localhost"),
	)
})

var _ = Describe("Setting types", func() {
	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
	})

	DescribeTable("Should reject a setting of another type and write no file",
		func(flag, value, message string, args ...string) {
			viper.SetConfigType("yaml")
			Expect(viper.ReadConfig(strings.NewReader(flag + ": " + value))).
				To(Succeed())
			dir := filepath.Join(GinkgoT().TempDir(), "certs")
			cmd := cmdcert.NewCmd(noService)
			cmd.SetOut(new(bytes.Buffer))
			cmd.SetErr(new(bytes.Buffer))
			cmd.SetArgs(append(args, "--certs-dir", dir))
			Expect(cmd.Execute()).To(And(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix(message)),
			))
			Expect(dir).ToNot(BeADirectory())
		},
		Entry("a key size of ca", cmdcert.FlagKeySize, "big",
			`invalid --key-size: "big" is not a number`, "ca"),
		Entry("a key reuse of ca", cmdcert.FlagAllowKeyReuse, "yes",
			`invalid --allow-key-reuse: "yes" is not true or false`, "ca"),
		Entry("a key size of node", cmdcert.FlagKeySize, "big",
			`invalid --key-size: "big" is not a number`, "node", "localhost"),
	)
})

var _ = Describe("Node", func() {
	var run func(args ...string) error
	BeforeEach(func() {
		viper.Reset()
		dir := GinkgoT().TempDir()
		run = func(args ...string) error {
			cmd := cmdcert.NewCmd(noService)
			cmd.SetArgs(append(
				args,
				"--certs-dir", dir,
				"--key-size", "1024",
				"--log-file-path", filepath.Join(dir, "sy.log"),
			))
			return cmd.Execute()
		}
		Expect(run("ca")).To(Succeed())
	})

	It("Should sign for the host of each address", func() {
		Expect(run("node", "[::1]:9090", "localhost:9090", "10.0.0.5")).To(Succeed())
		l := MustSucceed(
			cert.NewLoader(
				cmdcert.BuildLoaderConfig(viper.GetViper(), alamos.Instrumentation{}),
			),
		)
		c, _ := MustSucceed2(l.LoadNodePair())
		Expect(c.DNSNames).To(ConsistOf("localhost"))
		Expect(c.IPAddresses).To(HaveLen(2))
		Expect(c.IPAddresses[0].Equal(net.ParseIP("::1"))).To(BeTrue())
		Expect(c.IPAddresses[1].Equal(net.ParseIP("10.0.0.5"))).To(BeTrue())
	})

	It("Should sign for a bare IPv6 host", func() {
		Expect(run("node", "::1")).To(Succeed())
		l := MustSucceed(
			cert.NewLoader(
				cmdcert.BuildLoaderConfig(viper.GetViper(), alamos.Instrumentation{}),
			),
		)
		c, _ := MustSucceed2(l.LoadNodePair())
		Expect(c.DNSNames).To(BeEmpty())
		Expect(c.VerifyHostname("::1")).To(Succeed())
	})

	DescribeTable("Should reject a bad address",
		func(addr, msg string) {
			Expect(run("node", addr)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("bad port", "localhost:abc", `invalid port "abc"`),
		Entry("empty host", ":9090", `invalid host ":9090"`),
		Entry("bad host", "a b:9090", `invalid host "a b:9090"`),
		Entry("port 0", "localhost:0", `invalid host "localhost:0"`),
	)
})
