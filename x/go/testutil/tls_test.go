// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("RecordCurves", func() {
	var (
		server *httptest.Server
		curves func() []tls.CurveID
	)
	BeforeEach(func() {
		server = httptest.NewUnstartedServer(http.NotFoundHandler())
		server.Config.ErrorLog = log.New(io.Discard, "", 0)
		server.TLS = &tls.Config{}
		curves = RecordCurves(server.TLS)
		server.StartTLS()
		DeferCleanup(server.Close)
	})
	// trusting returns a client config that trusts the certificate of the server.
	trusting := func() *tls.Config {
		roots := x509.NewCertPool()
		roots.AddCert(server.Certificate())
		return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	}
	dial := func(ctx context.Context, cfg *tls.Config) (net.Conn, error) {
		dialer := tls.Dialer{Config: cfg}
		return dialer.DialContext(ctx, "tcp", server.Listener.Addr().String())
	}

	It("Should accept only TLS 1.3", func() {
		Expect(server.TLS.MinVersion).To(Equal(uint16(tls.VersionTLS13)))
	})

	It("Should record the hybrid post-quantum group of a default client", func(
		ctx SpecContext,
	) {
		DeferClose(MustSucceed(dial(ctx, trusting())))
		Eventually(curves).Should(Equal([]tls.CurveID{tls.X25519MLKEM768}))
	})

	It("Should record the group that the client prefers", func(ctx SpecContext) {
		cfg := trusting()
		cfg.CurvePreferences = []tls.CurveID{tls.X25519}
		DeferClose(MustSucceed(dial(ctx, cfg)))
		Eventually(curves).Should(Equal([]tls.CurveID{tls.X25519}))
	})

	It("Should record the group of a client that rejects the certificate", func(
		ctx SpecContext,
	) {
		Expect(dial(ctx, &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    x509.NewCertPool(),
		})).Error().To(MatchError(ContainSubstring("certificate")))
		Eventually(curves).Should(Equal([]tls.CurveID{tls.X25519MLKEM768}))
	})

	It("Should refuse a client that allows only TLS 1.2", func(ctx SpecContext) {
		cfg := trusting()
		cfg.MaxVersion = tls.VersionTLS12
		Expect(dial(ctx, cfg)).Error().
			To(MatchError(ContainSubstring("protocol version")))
		Consistently(curves).Should(BeEmpty())
	})

	It("Should call the VerifyConnection that the config already has", func() {
		errRefused := errors.New("refused")
		var verified tls.CurveID
		cfg := &tls.Config{VerifyConnection: func(cs tls.ConnectionState) error {
			verified = cs.CurveID
			return errRefused
		}}
		recorded := RecordCurves(cfg)
		Expect(cfg.VerifyConnection(tls.ConnectionState{
			CurveID: tls.X25519MLKEM768,
		})).To(MatchError(errRefused))
		Expect(verified).To(Equal(tls.X25519MLKEM768))
		Expect(recorded()).To(Equal([]tls.CurveID{tls.X25519MLKEM768}))
	})
})
