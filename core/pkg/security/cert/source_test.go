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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Leaf", func() {
	selfSigned := func() []byte {
		GinkgoHelper()
		key := MustSucceed(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "leaf"},
			NotBefore:    time.Now(),
			NotAfter:     time.Now().Add(time.Hour),
		}
		return MustSucceed(
			x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key),
		)
	}

	It("Should return the cached leaf", func() {
		leaf := &x509.Certificate{}
		c := &tls.Certificate{Leaf: leaf}
		Expect(MustSucceed(cert.Leaf(c))).To(BeIdenticalTo(leaf))
	})

	It("Should parse the first certificate when no leaf is cached", func() {
		c := &tls.Certificate{Certificate: [][]byte{selfSigned()}}
		Expect(MustSucceed(cert.Leaf(c)).Subject.CommonName).To(Equal("leaf"))
	})

	It("Should return an error for an empty chain", func() {
		Expect(cert.Leaf(&tls.Certificate{})).Error().To(MatchError(
			ContainSubstring("empty"),
		))
	})
})
