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
	"crypto/tls"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// certificateSource serves the certificate that a spec sets.
type certificateSource struct {
	served *tls.Certificate
	err    error
}

func (s *certificateSource) GetCertificate(
	*tls.ClientHelloInfo,
) (*tls.Certificate, error) {
	return s.served, s.err
}

var _ = Describe("CNSA 2.0 certificate warning", func() {
	var logs *observer.ObservedLogs

	// sign returns a new certificate with a key of the node algorithm. A new CA with a
	// key of the ca algorithm signs it and ends its chain.
	sign := func(ca, node cert.KeyAlgorithm) *tls.Certificate {
		GinkgoHelper()
		fs := xfs.NewMem()
		factory := func(a cert.KeyAlgorithm) *cert.Factory {
			GinkgoHelper()
			return MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:           fs,
				KeySize:      testutil.SmallKeySize,
				KeyAlgorithm: a,
				Hosts:        []string{"localhost"},
			}))
		}
		Expect(factory(ca).CreateCAPair()).To(Succeed())
		return MustSucceed(factory(node).SignNodeCert([]string{"localhost"}))
	}

	// serve starts a listener in mode that serves src, and returns its TLS config.
	serve := func(mode security.KeyExchange, src cert.Source) *tls.Config {
		GinkgoHelper()
		if mode == security.KeyExchangeCNSA2 {
			if !tlsOverlay {
				Skip("cnsa2 needs a build of core/go.sh")
			}
			DeferCleanup(resetTLS13Suites)
		}
		ins, observed := ObservedInstrumentation(zapcore.DebugLevel)
		logs = observed
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			FS:              xfs.NewMem(),
			Instrumentation: ins,
			Insecure:        new(false),
			KeyExchange:     mode,
		}))
		prov.WarnCertificate(src)
		return prov.TLSConfigFor(src)
	}

	warnings := func() []string {
		entries := logs.FilterLevelExact(zapcore.WarnLevel).All()
		messages := make([]string, len(entries))
		for i, e := range entries {
			messages[i] = e.Message
		}
		return messages
	}

	It("Should not warn about a chain that uses only ML-DSA-87", func() {
		serve(security.KeyExchangeCNSA2, &certificateSource{
			served: sign(cert.KeyAlgorithmMLDSA87, cert.KeyAlgorithmMLDSA87),
		})
		Expect(warnings()).To(BeEmpty())
	})

	const (
		leafHas = `the certificate "CN=Synnax Node" \(\w{8}\) has the key algorithm `
		caHas   = `the CA certificate "[^"]+" \(\w{8}\) has the key algorithm `
	)

	DescribeTable("Should warn at start and name each other algorithm",
		func(ca, node cert.KeyAlgorithm, problems string) {
			serve(security.KeyExchangeCNSA2, &certificateSource{served: sign(ca, node)})
			Expect(warnings()).To(ConsistOf(And(
				MatchRegexp("but "+problems+`\. The Core`),
				ContainSubstring("--key-algorithm=ml-dsa-87"),
			)))
		},
		Entry(
			"ML-DSA-65",
			cert.KeyAlgorithmMLDSA65,
			cert.KeyAlgorithmMLDSA65,
			leafHas+"ML-DSA-65, and "+caHas+"ML-DSA-65",
		),
		Entry(
			"RSA",
			cert.KeyAlgorithmRSA,
			cert.KeyAlgorithmRSA,
			leafHas+"RSA, and "+caHas+"RSA",
		),
		Entry(
			"an ML-DSA-87 key under an RSA CA",
			cert.KeyAlgorithmRSA,
			cert.KeyAlgorithmMLDSA87,
			caHas+"RSA",
		),
		Entry(
			"an RSA key under an ML-DSA-87 CA",
			cert.KeyAlgorithmMLDSA87,
			cert.KeyAlgorithmRSA,
			leafHas+"RSA",
		),
	)

	It("Should name a CA that is not in the chain", func() {
		c := sign(cert.KeyAlgorithmRSA, cert.KeyAlgorithmMLDSA87)
		c.Certificate = c.Certificate[:1]
		serve(security.KeyExchangeCNSA2, &certificateSource{served: c})
		Expect(warnings()).To(ConsistOf(MatchRegexp(
			`the CA "[^"]+" signed the certificate "CN=Synnax Node" ` +
				`\(\w{8}\) with SHA384-RSA`,
		)))
	})

	It("Should warn again only when a different certificate is served", func() {
		src := &certificateSource{
			served: sign(cert.KeyAlgorithmRSA, cert.KeyAlgorithmRSA),
		}
		cfg := serve(security.KeyExchangeCNSA2, src)
		handshake := func() {
			GinkgoHelper()
			MustSucceed(cfg.GetCertificate(&tls.ClientHelloInfo{}))
		}
		handshake()
		Expect(warnings()).To(HaveLen(1))
		// A source can read the same files again.
		src.served = &tls.Certificate{Certificate: src.served.Certificate}
		handshake()
		Expect(warnings()).To(HaveLen(1))
		src.served = sign(cert.KeyAlgorithmMLDSA65, cert.KeyAlgorithmMLDSA65)
		handshake()
		handshake()
		Expect(warnings()).To(HaveLen(2))
		Expect(warnings()[1]).To(ContainSubstring("ML-DSA-65"))
		src.served = sign(cert.KeyAlgorithmMLDSA87, cert.KeyAlgorithmMLDSA87)
		handshake()
		Expect(warnings()).To(HaveLen(2))
	})

	It("Should say when it cannot read a certificate at start", func() {
		src := &certificateSource{err: errors.New("no certificate")}
		cfg := serve(security.KeyExchangeCNSA2, src)
		Expect(warnings()).To(ConsistOf(
			ContainSubstring("failed to read the certificate of a listener"),
		))
		Expect(
			logs.All()[0].ContextMap(),
		).To(HaveKeyWithValue("error", "no certificate"))
		Expect(cfg.GetCertificate(&tls.ClientHelloInfo{})).Error().
			To(MatchError("no certificate"))
		src.served, src.err = sign(cert.KeyAlgorithmRSA, cert.KeyAlgorithmRSA), nil
		MustSucceed(cfg.GetCertificate(&tls.ClientHelloInfo{}))
		Expect(warnings()).To(HaveLen(2))
	})

	It("Should name a certificate of the chain that it cannot read", func() {
		c := sign(cert.KeyAlgorithmMLDSA87, cert.KeyAlgorithmMLDSA87)
		c.Certificate[1] = []byte("damaged")
		serve(security.KeyExchangeCNSA2, &certificateSource{served: c})
		Expect(warnings()).To(ConsistOf(
			ContainSubstring("but the Core cannot read certificate 2 of the chain"),
		))
	})

	DescribeTable("Should not warn in another mode",
		func(mode security.KeyExchange) {
			cfg := serve(mode, &certificateSource{
				served: sign(cert.KeyAlgorithmRSA, cert.KeyAlgorithmRSA),
			})
			MustSucceed(cfg.GetCertificate(&tls.ClientHelloInfo{}))
			Expect(warnings()).To(BeEmpty())
		},
		Entry("any", security.KeyExchangeAny),
		Entry("hybrid", security.KeyExchangeHybrid),
	)
})
