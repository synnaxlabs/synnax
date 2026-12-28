// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package conn_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"net"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

func dialConfig(address string) conn.DialConfig {
	return conn.DialConfig{
		Address: address,
		URL:     "/connect",
		Errors:  errors.NewCodec(validate.ErrorProvider()),
	}
}

// dialTLSConfig returns the configuration that reaches srv and trusts its certificate.
func dialTLSConfig(srv *httptest.Server) conn.DialConfig {
	cfg := dialConfig(srv.Listener.Addr().String())
	cfg.TLS = &tls.Config{RootCAs: x509.NewCertPool()}
	cfg.TLS.RootCAs.AddCert(srv.Certificate())
	return cfg
}

// serveUpgrade answers the first connection with an upgrade and then calls next.
func serveUpgrade(next func(net.Conn)) (address string) {
	GinkgoHelper()
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			defer GinkgoRecover()
			c, _ := MustSucceed2(http.NewResponseController(w).Hijack())
			DeferCleanup(c.Close)
			Expect(c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\n" +
				"Connection: Upgrade\r\nUpgrade: synnax-link\r\n\r\n"))).ToNot(BeZero())
			next(c)
		},
	))
	DeferCleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// serve starts a server and returns its address.
func serve(handler http.HandlerFunc) string {
	GinkgoHelper()
	srv := httptest.NewServer(handler)
	DeferCleanup(srv.Close)
	return srv.Listener.Addr().String()
}

var _ = Describe("Dial", func() {
	It("Should send the header and the query to the route", func(ctx SpecContext) {
		requests := make(chan *http.Request, 1)
		cfg := dialConfig(serve(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			requests <- r
			Expect(MustSucceed(conn.Accept(w, r, xtime.Uptime)).Close()).To(Succeed())
		}))
		cfg.URL += "?kind=calls"
		cfg.Header = http.Header{"Authorization": {"Bearer key"}}
		Expect(MustSucceed(conn.Dial(ctx, cfg)).Close()).To(Succeed())
		var got *http.Request
		Eventually(requests).Should(Receive(&got))
		Expect(got.URL.String()).To(Equal("/connect?kind=calls"))
		Expect(got.Header.Get("Authorization")).To(Equal("Bearer key"))
		Expect(cfg.Header).To(HaveLen(1))
	})

	It("Should connect over TLS to a server that prefers HTTP/2", func(
		ctx SpecContext,
	) {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				Expect(
					MustSucceed(conn.Accept(w, r, xtime.Uptime)).Close(),
				).To(Succeed())
			},
		))
		srv.EnableHTTP2 = true
		srv.StartTLS()
		DeferCleanup(srv.Close)
		cfg := dialTLSConfig(srv)
		dialed := MustSucceed(conn.Dial(ctx, cfg))
		Expect(dialed.NetConn()).To(BeAssignableToTypeOf(new(tls.Conn)))
		Expect(dialed.Close()).To(Succeed())
	})

	It("Should return the error with which the other Core refuses", func(
		ctx SpecContext,
	) {
		codec := errors.NewCodec(validate.ErrorProvider())
		address := serve(func(w http.ResponseWriter, _ *http.Request) {
			defer GinkgoRecover()
			w.WriteHeader(http.StatusBadRequest)
			Expect(json.MarshalWrite(w, codec.Encode(
				validate.Errorf("no link answers this user"), false,
			))).To(Succeed())
		})
		Expect(conn.Dial(ctx, dialConfig(address))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("no link answers this user")),
		))
	})

	It("Should name the status of an answer that is no error of a Core", func(
		ctx SpecContext,
	) {
		address := serve(http.NotFound)
		Expect(conn.Dial(ctx, dialConfig(address))).Error().
			To(MatchError(ContainSubstring("404 Not Found")))
	})

	It("Should stop when its context ends before the answer", func(ctx SpecContext) {
		asked, release := make(chan struct{}), make(chan struct{})
		address := serve(func(http.ResponseWriter, *http.Request) {
			close(asked)
			<-release
		})
		DeferCleanup(func() { close(release) })
		dialCtx, cancel := context.WithCancel(ctx)
		go func() {
			<-asked
			cancel()
		}()
		Expect(conn.Dial(dialCtx, dialConfig(address))).Error().
			To(MatchError(context.Canceled))
	})

	DescribeTable("Should refuse a configuration without a required field",
		func(ctx SpecContext, unset func(*conn.DialConfig), field string) {
			cfg := dialConfig("127.0.0.1:1")
			unset(&cfg)
			Expect(conn.Dial(ctx, cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation), MatchError(ContainSubstring(field)),
			))
		},
		Entry("address", func(c *conn.DialConfig) { c.Address = "" }, "address"),
		Entry("url", func(c *conn.DialConfig) { c.URL = "" }, "url"),
		Entry("errors", func(c *conn.DialConfig) { c.Errors = nil }, "errors"),
	)
})

var _ = Describe("Accept", func() {
	It("Should refuse a request that asks for another protocol", func() {
		r := httptest.NewRequest(http.MethodGet, "/connect", http.NoBody)
		r.Header.Set("Upgrade", "websocket")
		w := &httptest.ResponseRecorder{Body: new(bytes.Buffer)}
		Expect(conn.Accept(w, r, xtime.Uptime)).Error().To(SatisfyAll(
			MatchError(
				validate.ErrValidation,
			),
			MatchError(ContainSubstring("upgrade: must be")),
		))
	})

	It("Should fail when the server cannot give its connection away", func() {
		r := httptest.NewRequest(http.MethodGet, "/connect", http.NoBody)
		r.Header.Set("Upgrade", "synnax-link")
		Expect(conn.Accept(httptest.NewRecorder(), r, xtime.Uptime)).Error().
			To(MatchError(http.ErrNotSupported))
	})
})
