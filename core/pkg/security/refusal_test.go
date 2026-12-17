// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"math/big"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security"
)

var _ = Describe("CertificateRefusal", func() {
	rsaKey := func(bits int) *rsa.PublicKey {
		return &rsa.PublicKey{N: new(big.Int).Lsh(big.NewInt(1), uint(bits-1)), E: 3}
	}
	withKey := func(key crypto.PublicKey, alg x509.PublicKeyAlgorithm) *x509.Certificate {
		return &x509.Certificate{PublicKey: key, PublicKeyAlgorithm: alg}
	}
	DescribeTable(
		"Should name the reason that the next release refuses a key",
		func(c *x509.Certificate, fips bool, reason string) {
			if reason == "" {
				Expect(security.CertificateRefusal(c, fips)).To(BeEmpty())
				return
			}
			Expect(security.CertificateRefusal(c, fips)).To(ContainSubstring(reason))
		},
		Entry(
			"a 1024-bit RSA key in the normal mode",
			withKey(rsaKey(1024), x509.RSA), false, "1024 bits, under 2048",
		),
		Entry(
			"a 1024-bit RSA key in FIPS mode",
			withKey(rsaKey(1024), x509.RSA), true, "1024 bits, under 2048",
		),
		Entry(
			"a 2048-bit RSA key in FIPS mode",
			withKey(rsaKey(2048), x509.RSA),
			true,
			"",
		),
		Entry(
			"a P-224 key in FIPS mode",
			withKey(&ecdsa.PublicKey{Curve: elliptic.P224()}, x509.ECDSA),
			true,
			"ECDSA curve P-224",
		),
		Entry(
			"a P-224 key in the normal mode",
			withKey(&ecdsa.PublicKey{Curve: elliptic.P224()}, x509.ECDSA),
			false,
			"",
		),
		Entry(
			"a P-384 key in FIPS mode",
			withKey(&ecdsa.PublicKey{Curve: elliptic.P384()}, x509.ECDSA),
			true,
			"",
		),
		Entry(
			"an Ed25519 key in FIPS mode",
			withKey(make(ed25519.PublicKey, ed25519.PublicKeySize), x509.Ed25519),
			true,
			"",
		),
		Entry(
			"a DSA key in FIPS mode",
			withKey(struct{}{}, x509.DSA),
			true,
			"does not accept its DSA key",
		),
		Entry("a DSA key in the normal mode", withKey(struct{}{}, x509.DSA), false, ""),
	)
})

var _ = Describe("ReadFIPSFile", func() {
	DescribeTable(
		"Should read the FIPS mode of a Linux system",
		func(content string, on bool) {
			path := filepath.Join(GinkgoT().TempDir(), "fips_enabled")
			Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
			Expect(security.ReadFIPSFile(path)).To(Equal(on))
		},
		Entry("on", "1\n", true),
		Entry("off", "0\n", false),
	)

	It("Should report off when the file is missing", func() {
		path := filepath.Join(GinkgoT().TempDir(), "fips_enabled")
		Expect(security.ReadFIPSFile(path)).To(BeFalse())
	})
})
