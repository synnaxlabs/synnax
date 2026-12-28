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
	"io"
	"net"
	"net/http"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/net/http2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// otherPeer is an address of another computer.
var otherPeer = &net.TCPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 50000}

// peerListener is a listener whose clients all connect from otherPeer.
type peerListener struct{ net.Listener }

func (l peerListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return peerConn{Conn: conn}, nil
}

type peerConn struct{ net.Conn }

func (peerConn) RemoteAddr() net.Addr { return otherPeer }

func listenForOtherPeer(
	ctx context.Context,
	network, addr string,
) (net.Listener, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return peerListener{Listener: l}, nil
}

// peerTransport serves a health check that sends whether its caller used TLS.
type peerTransport struct {
	healthpb.UnimplementedHealthServer
	secure chan<- bool
}

func (peerTransport) Use(...freighter.Middleware) {}

func (peerTransport) Report() alamos.Report { return nil }

func (t peerTransport) BindTo(reg grpc.ServiceRegistrar) {
	healthpb.RegisterHealthServer(reg, t)
}

func (t peerTransport) Check(
	ctx context.Context,
	_ *healthpb.HealthCheckRequest,
) (*healthpb.HealthCheckResponse, error) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil, errors.New("the call has no peer")
	}
	_, secure := p.AuthInfo.(credentials.TLSInfo)
	t.secure <- secure
	return &healthpb.HealthCheckResponse{
		Status: healthpb.HealthCheckResponse_SERVING,
	}, nil
}

// unavailable reports whether err is the error of a gRPC call that found no server.
func unavailable(err error) bool { return status.Code(err) == codes.Unavailable }

var _ = Describe("PlainLoopback", func() {
	var (
		secure  chan bool
		anchors *x509.CertPool
	)
	BeforeEach(func() { secure = make(chan bool, 10) })

	DescribeTable("PlainLoopbackHost",
		func(host, want string) {
			l := server.Listener{
				Address:       xnet.Address{Host: host, Port: new(uint16(9090))},
				PlainLoopback: true,
			}
			Expect(MustBeOK(l.PlainLoopbackHost())).To(Equal(want))
			l.PlainLoopback = false
			got, ok := l.PlainLoopbackHost()
			Expect(ok).To(BeFalse())
			Expect(got).To(BeEmpty())
		},
		Entry("localhost", "localhost", "127.0.0.1"),
		Entry("no host", "", "127.0.0.1"),
		Entry("every IPv4 interface", "0.0.0.0", "127.0.0.1"),
		Entry("every interface", "::", "127.0.0.1"),
		Entry("an IPv4 loopback address", "127.0.0.1", "127.0.0.1"),
		Entry("the IPv6 loopback address", "::1", "::1"),
	)

	DescribeTable("PlainLoopbackHost of a host on a network",
		func(host string) {
			got, ok := server.Listener{
				Address:       xnet.Address{Host: host, Port: new(uint16(9090))},
				PlainLoopback: true,
			}.PlainLoopbackHost()
			Expect(ok).To(BeFalse())
			Expect(got).To(BeEmpty())
		},
		Entry("an address", "192.0.2.10"),
		Entry("a name", "test-cell-2"),
	)

	type listenFunc = func(
		ctx context.Context, network, address string,
	) (net.Listener, error)

	// serve serves the branches of a Core on listeners, and returns the port of each.
	// Only the first one has PlainLoopback set.
	serve := func(
		listen listenFunc,
		listeners ...server.Listener,
	) []string {
		GinkgoHelper()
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
		src := MustSucceed(auto.NewSource(auto.Config{CA: ca, Host: "localhost"}))
		loader := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
		anchors = certPool(MustSucceed(loader.TrustAnchorsPEM()))
		for i := range listeners {
			listeners[i].TLS = prov.TLSConfigFor(src)
			listeners[i].PlainLoopback = i == 0
		}
		router := MustSucceed(fhttp.NewRouter(
			fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
		))
		router.NewUnaryServer[int, int]("/api/basic").BindHandler(
			func(_ context.Context, req int) (int, error) { return req + 1, nil },
		)
		router.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			secure <- ctx.Sec.TLS.Used
			return next(ctx)
		}))
		srv := run(server.Config{
			Listeners: listeners,
			Security:  server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.GRPCBranch{
					Transports: []fgrpc.BindableTransport{
						peerTransport{secure: secure},
					},
				},
				&server.SecureHTTPBranch{Router: router},
				server.NewHTTPRedirectBranch(),
			},
			Listen: listen,
		})
		ports := make([]string, len(listeners))
		for i, a := range srv.Addresses() {
			ports[i] = port(a)
		}
		return ports
	}
	everyInterface := server.Listener{Address: localhost}
	onlyLoopback := server.Listener{Address: loopbackAddress, Loopback: true}

	// client returns a client that speaks only the given HTTP major version and does
	// not follow redirects.
	client := func(major int) *http.Client {
		var protocols http.Protocols
		protocols.SetHTTP1(major == 1)
		protocols.SetHTTP2(major == 2)
		protocols.SetUnencryptedHTTP2(major == 2)
		t := &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: anchors, ServerName: "localhost"},
			Protocols:       &protocols,
		}
		DeferCleanup(t.CloseIdleConnections)
		return &http.Client{
			Transport: t,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	request := func(ctx context.Context, url string) *http.Request {
		GinkgoHelper()
		req := MustSucceed(http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			url+"/api/basic",
			bytes.NewReader(MustSucceed(json.Marshal(1))),
		))
		req.Header.Set("Content-Type", "application/json")
		return req
	}
	// forward sets the headers of a proxy that claims TLS on this computer. A client
	// can write each of them itself, so none of them can count.
	forward := func(req *http.Request) {
		req.Header.Set("Forwarded", "for=127.0.0.1;host=localhost;proto=https")
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Real-IP", "127.0.0.1")
	}
	// expectHTTP calls the Core at url and expects an answer from its API on the given
	// HTTP major version, and that the Core knows whether the call used TLS.
	expectHTTP := func(
		ctx context.Context,
		url string,
		major int,
		usesTLS bool,
		changes ...func(*http.Request),
	) {
		GinkgoHelper()
		req := request(ctx, url)
		for _, change := range changes {
			change(req)
		}
		res := MustSucceed(httptestutil.Send(client(major).Do, req))
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		Expect(res.ProtoMajor).To(Equal(major))
		var got int
		Expect(json.Unmarshal(res.Body, &got)).To(Succeed())
		Expect(got).To(Equal(2))
		Expect(secure).To(Receive(Equal(usesTLS)))
	}
	check := func(
		ctx context.Context,
		target string,
		creds credentials.TransportCredentials,
	) (*healthpb.HealthCheckResponse, error) {
		GinkgoHelper()
		conn := MustSucceed(grpc.NewClient(
			passthrough+target,
			grpc.WithTransportCredentials(creds),
		))
		DeferCleanup(conn.Close)
		return healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	}
	expectGRPC := func(ctx context.Context, target string, usesTLS bool) {
		GinkgoHelper()
		creds := insecure.NewCredentials()
		if usesTLS {
			creds = credentials.NewTLS(
				&tls.Config{RootCAs: anchors, ServerName: "localhost"},
			)
		}
		res := MustSucceed(check(ctx, target, creds))
		Expect(res.Status).To(Equal(healthpb.HealthCheckResponse_SERVING))
		Expect(secure).To(Receive(Equal(usesTLS)))
	}
	expectTLS := func(ctx context.Context, target string) {
		GinkgoHelper()
		expectHTTP(ctx, "https://"+target, 1, true)
		expectHTTP(ctx, "https://"+target, 2, true)
		expectGRPC(ctx, target, true)
	}
	// expectNoPlain expects that the Core at target redirects plain HTTP/1 to TLS, and
	// closes a plain HTTP/2 connection with no answer.
	expectNoPlain := func(ctx context.Context, target string) {
		GinkgoHelper()
		req := request(ctx, "http://"+target)
		forward(req)
		req.Host = "127.0.0.1"
		res := MustSucceed(httptestutil.Send(client(1).Do, req))
		Expect(res.StatusCode).To(Equal(http.StatusMovedPermanently))
		Expect(res.Header.Get("Location")).To(HavePrefix("https://"))

		conn := MustSucceed(net.Dial("tcp", target))
		DeferCleanup(conn.Close)
		Expect(conn.SetDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
		MustSucceed(io.WriteString(
			conn,
			http2.ClientPreface+frame(http2.FrameSettings, 0, 0, "")+getHeaders(),
		))
		// An OS resets a connection that closes with unread data, each with its own
		// error, so only a timeout says that the Core kept it.
		answer, err := io.ReadAll(conn)
		Expect(errors.Is(err, os.ErrDeadlineExceeded)).To(BeFalse())
		Expect(answer).To(BeEmpty())

		Expect(check(ctx, target, insecure.NewCredentials())).Error().
			To(MatchError(unavailable, "is unavailable"))
		Expect(secure).ToNot(Receive())
	}

	Describe("A client on this computer", func() {
		var target string
		BeforeEach(func() {
			target = net.JoinHostPort("127.0.0.1", serve(nil, onlyLoopback)[0])
		})
		It("Should reach the Core with plain HTTP/1", func(ctx SpecContext) {
			expectHTTP(ctx, "http://"+target, 1, false)
		})
		It("Should reach the Core with plain HTTP/2", func(ctx SpecContext) {
			expectHTTP(ctx, "http://"+target, 2, false)
		})
		It("Should reach the Core with plain gRPC", func(ctx SpecContext) {
			expectGRPC(ctx, target, false)
		})
		It("Should reach the Core with TLS", func(ctx SpecContext) {
			expectTLS(ctx, target)
		})
		It("Should not count the TLS of a proxy", func(ctx SpecContext) {
			expectHTTP(ctx, "http://"+target, 1, false, forward)
			expectHTTP(ctx, "http://"+target, 2, false, forward)
		})
	})

	It("Should serve plain connections on the IPv6 loopback interface", func(
		ctx SpecContext,
	) {
		skipWithoutIPv6()
		rec := &listenRecorder{}
		serve(rec.listen, server.Listener{Address: localhost, Loopback: true})
		target := rec.bound[1].Addr().String()
		expectHTTP(ctx, "http://"+target, 1, false)
		expectGRPC(ctx, target, false)
		expectTLS(ctx, target)
	})

	Describe("A client on another computer", func() {
		It("Should reach the Core only with TLS", func(ctx SpecContext) {
			target := net.JoinHostPort(
				"127.0.0.1",
				serve(listenForOtherPeer, onlyLoopback)[0],
			)
			expectNoPlain(ctx, target)
			expectTLS(ctx, target)
		})
		It("Should count a client that uses a network address of this computer", func(
			ctx SpecContext,
		) {
			external := externalIPv4()
			if external == "" {
				Skip("no non-loopback IPv4 interface")
			}
			corePort := serve(nil, everyInterface)[0]
			target := net.JoinHostPort(external, corePort)
			expectNoPlain(ctx, target)
			expectTLS(ctx, target)
			expectHTTP(ctx, "http://"+net.JoinHostPort("127.0.0.1", corePort), 1, false)
		})
	})

	Describe("The gRPC branch of a Core that uses TLS", func() {
		// serveBranch hands the branch the connections of a multiplexer that has no
		// TLS, and returns its address.
		serveBranch := func(ctx context.Context, plainLoopback bool) string {
			GinkgoHelper()
			branch := &server.GRPCBranch{Transports: []fgrpc.BindableTransport{
				peerTransport{secure: secure},
			}}
			bc := server.BranchContext{
				Security:      server.SecurityConfig{Insecure: new(false)},
				PlainLoopback: plainLoopback,
			}
			branch.Init(bc)
			lis := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
			mux := cmux.New(lis)
			bc.Lis = mux.Match(cmux.Any())
			served, muxed := make(chan error, 1), make(chan error, 1)
			go func() { served <- branch.Serve(ctx, bc) }()
			go func() { muxed <- mux.Serve() }()
			DeferCleanup(func(ctx SpecContext) {
				branch.Stop(ctx)
				Expect(errors.Skip(lis.Close(), net.ErrClosed)).To(Succeed())
				Eventually(served).Should(Receive(BeNil()))
				Eventually(muxed).Should(Receive(MatchError(net.ErrClosed)))
			})
			return lis.Addr().String()
		}
		It("Should refuse a connection without TLS from any other source", func(
			ctx SpecContext,
		) {
			target := serveBranch(ctx, false)
			Expect(check(ctx, target, insecure.NewCredentials())).Error().
				To(MatchError(unavailable, "is unavailable"))
			Expect(secure).ToNot(Receive())
		})
		It("Should accept one that the Core takes from a loopback address", func(
			ctx SpecContext,
		) {
			expectGRPC(ctx, serveBranch(ctx, true), false)
		})
	})

	It("Should serve only TLS on a Listener that does not have it", func(
		ctx SpecContext,
	) {
		ports := serve(nil, onlyLoopback, onlyLoopback)
		plain, encrypted := net.JoinHostPort("127.0.0.1", ports[0]),
			net.JoinHostPort("127.0.0.1", ports[1])
		expectHTTP(ctx, "http://"+plain, 1, false)
		expectNoPlain(ctx, encrypted)
		expectTLS(ctx, encrypted)
	})
})
