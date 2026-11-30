// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tls_test

import (
	"context"
	gotls "crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ClientConfig", func() {
	var (
		tx      gorp.Tx
		certs   *certificate.Service
		certPEM string
		keyPEM  string
	)
	BeforeEach(func(ctx SpecContext) {
		var db *gorp.DB
		db, certs = openCertificates(ctx)
		tx = DeferClose(db.OpenTx())
		certPEM, keyPEM = certtestutil.NewPair()
	})
	create := func(ctx context.Context, privateKey []byte) certificate.Key {
		GinkgoHelper()
		c := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: "Broker"},
			Pem:  certPEM,
		}}
		Expect(certs.NewWriter(tx).Set(ctx, &c, privateKey)).To(Succeed())
		return c.Base().Key
	}
	trust := func(v tls.ServerTrustVariant) tls.TLS {
		return tls.TLS{ServerTrust: tls.ServerTrust{Variant: v}}
	}

	It("Should trust the system roots", func(ctx SpecContext) {
		cfg := MustSucceed(tls.ClientConfig(
			ctx, tx, certs, trust(tls.SystemRootsServerTrust{}),
		))
		Expect(cfg.RootCAs).To(BeNil())
		Expect(cfg.InsecureSkipVerify).To(BeFalse())
		Expect(cfg.Certificates).To(BeEmpty())
		Expect(cfg.MinVersion).To(Equal(uint16(gotls.VersionTLS12)))
	})

	It("Should trust only a certificate authority", func(ctx SpecContext) {
		ca := create(ctx, nil)
		cfg := MustSucceed(tls.ClientConfig(
			ctx, tx, certs, trust(tls.CertificateAuthorityServerTrust{Certificate: ca}),
		))
		pool := x509.NewCertPool()
		Expect(pool.AppendCertsFromPEM([]byte(certPEM))).To(BeTrue())
		Expect(cfg.RootCAs.Equal(pool)).To(BeTrue())
	})

	It("Should accept any server certificate when validation is off", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(tls.ClientConfig(
			ctx, tx, certs, trust(tls.ValidationDisabledServerTrust{}),
		))
		Expect(cfg.InsecureSkipVerify).To(BeTrue())
	})

	It("Should present a client certificate", func(ctx SpecContext) {
		client := create(ctx, []byte(keyPEM))
		t := trust(tls.SystemRootsServerTrust{})
		t.ClientCertificate = &client
		cfg := MustSucceed(tls.ClientConfig(ctx, tx, certs, t))
		block, _ := pem.Decode([]byte(certPEM))
		Expect(cfg.Certificates).To(HaveLen(1))
		Expect(cfg.Certificates[0].Certificate).To(Equal([][]byte{block.Bytes}))
	})

	It("Should refuse a client certificate with no private key", func(
		ctx SpecContext,
	) {
		client := create(ctx, nil)
		t := trust(tls.SystemRootsServerTrust{})
		t.ClientCertificate = &client
		Expect(tls.ClientConfig(ctx, tx, certs, t)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("client_certificate")),
		))
	})

	It("Should return not found for a missing certificate authority", func(
		ctx SpecContext,
	) {
		Expect(tls.ClientConfig(
			ctx,
			tx,
			certs,
			trust(tls.CertificateAuthorityServerTrust{Certificate: uuid.New()}),
		)).Error().To(MatchError(query.ErrNotFound))
	})
})
