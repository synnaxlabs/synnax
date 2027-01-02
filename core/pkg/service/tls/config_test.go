// Copyright 2027 Synnax Labs, Inc.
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
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing/fstest"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ClientConfig", func() {
	var (
		tx       gorp.Tx
		certs    *certificate.Service
		coreRack rack.Key
		certPEM  string
		keyPEM   string
		otherKey string
	)
	BeforeEach(func(ctx SpecContext) {
		certPEM, keyPEM = certtestutil.NewPair()
		_, otherKey = certtestutil.NewPair()
		var db *gorp.DB
		db, _, certs, coreRack = openCertificates(ctx, secret.ServiceConfig{
			Folder: fstest.MapFS{"other.pem": {Data: []byte(otherKey)}},
		})
		tx = DeferClose(db.OpenTx())
	})
	create := func(ctx context.Context, privateKey []byte) certificate.Key {
		GinkgoHelper()
		c := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: "Broker"},
			Pem:  certPEM,
		}}
		Expect(certs.NewWriter(tx).Create(ctx, &c, privateKey)).To(Succeed())
		return c.Base().Key
	}
	// createFile creates a file certificate of the Core's rack whose file holds chain,
	// with the private key file keyFile.
	createFile := func(
		ctx context.Context,
		chain string,
		keyFile *string,
	) certificate.Key {
		GinkgoHelper()
		path := filepath.Join(GinkgoT().TempDir(), "cert.pem")
		Expect(os.WriteFile(path, []byte(chain), 0o600)).To(Succeed())
		c := certificate.Certificate{Variant: certificate.FileCertificate{
			Base:           certificate.Base{Name: "Broker"},
			Path:           path,
			PrivateKeyFile: keyFile,
			Rack:           coreRack,
		}}
		Expect(certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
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

	It("Should refuse a certificate authority that holds no valid certificate", func(
		ctx SpecContext,
	) {
		ca := createFile(
			ctx,
			"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n",
			nil,
		)
		Expect(tls.ClientConfig(
			ctx, tx, certs, trust(tls.CertificateAuthorityServerTrust{Certificate: ca}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"server_trust.certificate: is damaged or of a type that the Core cannot "+
					"use. Copy the whole certificate again, or use a different one.",
			)),
		))
	})

	It("Should refuse a client certificate whose private key is of another pair", func(
		ctx SpecContext,
	) {
		client := createFile(ctx, certPEM, new("other.pem"))
		t := trust(tls.SystemRootsServerTrust{})
		t.ClientCertificate = &client
		Expect(tls.ClientConfig(ctx, tx, certs, t)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("client_certificate: ")),
		))
	})

	It("Should negotiate a hybrid post-quantum key exchange with a TLS 1.3 server",
		func(ctx SpecContext) {
			server := httptest.NewUnstartedServer(http.NotFoundHandler())
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			server.TLS = &gotls.Config{}
			curves := RecordCurves(server.TLS)
			server.StartTLS()
			DeferCleanup(server.Close)
			cfg := MustSucceed(tls.ClientConfig(
				ctx, tx, certs, trust(tls.ValidationDisabledServerTrust{}),
			))
			conn := DeferClose(MustSucceed(
				gotls.Dial("tcp", server.Listener.Addr().String(), cfg),
			))
			Expect(conn.ConnectionState().CurveID).To(Equal(gotls.X25519MLKEM768))
			Eventually(curves).Should(Equal([]gotls.CurveID{gotls.X25519MLKEM768}))
		},
	)

	It("Should offer TLS 1.2 and 1.3 and the default groups of Go", func(
		ctx SpecContext,
	) {
		hellos := make(chan *gotls.ClientHelloInfo, 1)
		server := httptest.NewUnstartedServer(http.NotFoundHandler())
		server.Config.ErrorLog = log.New(io.Discard, "", 0)
		server.TLS = &gotls.Config{
			GetConfigForClient: func(hello *gotls.ClientHelloInfo) (*gotls.Config, error) {
				hellos <- hello
				return nil, nil
			},
		}
		server.StartTLS()
		DeferCleanup(server.Close)
		cfg := MustSucceed(tls.ClientConfig(
			ctx, tx, certs, trust(tls.ValidationDisabledServerTrust{}),
		))
		DeferClose(MustSucceed(
			gotls.Dial("tcp", server.Listener.Addr().String(), cfg),
		))
		var hello *gotls.ClientHelloInfo
		Eventually(hellos).Should(Receive(&hello))
		Expect(hello.SupportedVersions).To(Equal([]uint16{
			gotls.VersionTLS13,
			gotls.VersionTLS12,
		}))
		Expect(hello.SupportedCurves).To(Equal([]gotls.CurveID{
			gotls.X25519MLKEM768,
			gotls.SecP256r1MLKEM768,
			gotls.SecP384r1MLKEM1024,
			gotls.CurveP384,
			gotls.CurveP521,
			gotls.X25519,
			gotls.CurveP256,
		}))
	})

	It("Should connect to a server that accepts only TLS 1.2", func(ctx SpecContext) {
		server := httptest.NewUnstartedServer(http.NotFoundHandler())
		server.TLS = &gotls.Config{MaxVersion: gotls.VersionTLS12}
		server.StartTLS()
		DeferCleanup(server.Close)
		cfg := MustSucceed(tls.ClientConfig(
			ctx, tx, certs, trust(tls.ValidationDisabledServerTrust{}),
		))
		conn := DeferClose(MustSucceed(
			gotls.Dial("tcp", server.Listener.Addr().String(), cfg),
		))
		Expect(conn.ConnectionState().Version).To(Equal(uint16(gotls.VersionTLS12)))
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
