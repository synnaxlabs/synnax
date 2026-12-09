// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

var _ = Describe("HTTP/2", Ordered, func() {
	var (
		base    string
		anchors *x509.CertPool
		secure  chan bool
	)
	BeforeAll(func(ctx SpecContext) {
		fs := xfs.NewMem()
		testutil.GenerateCerts(fs)
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			FS:       fs,
			Insecure: new(false),
		}))
		ca := MustSucceed(cert.NewFactory(cert.FactoryConfig{
			FS:      fs,
			KeySize: testutil.SmallKeySize,
		}))
		src := MustSucceed(auto.NewSource(ca, "localhost:0"))
		l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
		anchors = certPool(MustSucceed(l.TrustAnchorsPEM()))
		router := MustSucceed(fhttp.NewRouter(
			ctx,
			fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
		))
		secure = make(chan bool, 200)
		router.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			secure <- ctx.Sec.TLS.Used
			return next(ctx)
		}))
		router.NewUnaryServer[int, int]("/api/basic").BindHandler(
			func(_ context.Context, req int) (int, error) { return req + 1, nil },
		)
		srv := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{
				{Address: "localhost:0", TLS: prov.TLSConfigFor(src)},
			},
			Security: server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.GRPCBranch{Transports: []fgrpc.BindableTransport{
					healthTransport{Server: health.NewServer()},
				}},
				&server.SecureHTTPBranch{Router: router},
			},
		}))
		DeferCleanup(srv.Close)
		base = "https://" + srv.Addresses()[0].String()
	})

	// post sends n calls through client and expects each to arrive over TLS on the
	// given HTTP major version.
	post := func(ctx context.Context, client *http.Client, n, proto int) {
		GinkgoHelper()
		for i := range n {
			req := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				base+"/api/basic",
				bytes.NewReader(MustSucceed(json.Marshal(i))),
			))
			req.Header.Set("Content-Type", "application/json")
			res := MustSucceed(client.Do(req))
			var got int
			Expect(json.UnmarshalRead(res.Body, &got)).To(Succeed())
			Expect(res.Body.Close()).To(Succeed())
			Expect(res.ProtoMajor).To(Equal(proto))
			Expect(got).To(Equal(i + 1))
			Expect(secure).To(Receive(BeTrue()))
		}
	}

	It(
		"Should serve calls over HTTP/2 to a client that offers h2",
		func(ctx SpecContext) {
			t := &http.Transport{
				TLSClientConfig:   &tls.Config{RootCAs: anchors},
				ForceAttemptHTTP2: true,
			}
			DeferCleanup(t.CloseIdleConnections)
			post(ctx, &http.Client{Transport: t}, 100, 2)
		},
	)

	It("Should serve HTTP/1.1 to a client that offers only http/1.1", func(
		ctx SpecContext,
	) {
		t := &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs:    anchors,
			NextProtos: []string{"http/1.1"},
		}}
		DeferCleanup(t.CloseIdleConnections)
		post(ctx, &http.Client{Transport: t}, 3, 1)
	})

	It("Should route a gRPC client by its content type", func(ctx SpecContext) {
		conn := MustSucceed(grpc.NewClient(
			base[len("https://"):],
			grpc.WithTransportCredentials(
				credentials.NewTLS(&tls.Config{RootCAs: anchors}),
			),
		))
		DeferCleanup(conn.Close)
		res := MustSucceed(
			healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{}),
		)
		Expect(res.Status).To(Equal(healthpb.HealthCheckResponse_SERVING))
	})
})
