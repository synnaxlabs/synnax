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
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/cert"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("cert ca", func() {
	var (
		cmd *cobra.Command
		dir string
	)
	BeforeEach(func() {
		cmd = cert.NewCmd()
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

var _ = Describe("Log file", func() {
	DescribeTable("Should fail when it cannot create the folder of the log file",
		func(args ...string) {
			file := filepath.Join(GinkgoT().TempDir(), "logs")
			Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
			cmd := cert.NewCmd()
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
