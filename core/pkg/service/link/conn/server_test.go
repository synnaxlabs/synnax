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
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

type healthTransport struct{ *health.Server }

func (healthTransport) Use(...freighter.Middleware) {}

func (healthTransport) Report() alamos.Report { return nil }

func (t healthTransport) BindTo(reg grpc.ServiceRegistrar) {
	healthpb.RegisterHealthServer(reg, t.Server)
}

// peerStream is one stream of a link at a peer that is not our Caller.
type peerStream struct {
	net.Conn
	in  io.ReadCloser
	out io.WriteCloser
}

func (s peerStream) Read(p []byte) (int, error)  { return s.in.Read(p) }
func (s peerStream) Write(p []byte) (int, error) { return s.out.Write(p) }

func (s peerStream) Close() error                   { return errors.Join(s.out.Close(), s.in.Close()) }
func (peerStream) SetDeadline(time.Time) error      { return nil }
func (peerStream) SetReadDeadline(time.Time) error  { return nil }
func (peerStream) SetWriteDeadline(time.Time) error { return nil }

func http2Only() *http.Protocols {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return p
}

// A stream of a link must take a small write while its other end does not read. An
// HTTP/2 client writes its first frames before it reads, and the server answers them
// before it has read them all.
var _ = Describe("Listener of a Server", func() {
	// dial opens a stream of a link to a Core that uses TLS.
	var dial func(context.Context) (net.Conn, error)
	BeforeEach(func(ctx SpecContext) {
		conns := make(chan *conn.Conn, 1)
		carrier := httptest.NewTLSServer(http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				conns <- MustSucceed(conn.Accept(w, r, xtime.Uptime))
			},
		))
		DeferCleanup(carrier.Close)
		serving := DeferClose(MustSucceed(conn.Dial(ctx, dialTLSConfig(carrier))))
		var calling *conn.Conn
		Eventually(conns).Should(Receive(&calling))
		DeferClose(calling)

		router := MustSucceed(fhttp.NewRouter(
			fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
		))
		router.NewUnaryServer[int, int]("/api/next").BindHandler(
			func(_ context.Context, req int) (int, error) { return req + 1, nil },
		)
		StartRun(router.Run)
		lis := conn.NewListener(Instrumentation("listener"))
		served := make(chan error, 1)
		DeferCleanup(func() { Eventually(served).Should(Receive()) })
		srv := MustOpenContext(server.Open(ctx, server.Config{
			Listeners: []server.Listener{{
				Address:  xnet.Address{Host: "127.0.0.1", Port: new(uint16(0))},
				TLS:      &tls.Config{},
				Loopback: true,
			}},
			Security: server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				&server.GRPCBranch{Transports: []fgrpc.BindableTransport{
					healthTransport{Server: health.NewServer()},
				}},
				&server.SecureHTTPBranch{Router: router},
			},
			Connections: lis,
		}))
		StartRun(srv.Run)
		go func() { served <- lis.Serve(serving, unchanged) }()

		streams := &http.Transport{
			Protocols: http2Only(),
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return calling, nil
			},
		}
		DeferCleanup(streams.CloseIdleConnections)
		dial = func(context.Context) (net.Conn, error) {
			body, out := io.Pipe()
			req, err := http.NewRequest(http.MethodPost, "http://core/", body)
			if err != nil {
				return nil, err
			}
			in, answer := io.Pipe()
			opened := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				res, err := streams.RoundTrip(req)
				opened <- err
				if err != nil {
					return
				}
				_, err = io.Copy(answer, res.Body)
				err = errors.Combine(err, res.Body.Close())
				Expect(answer.CloseWithError(err)).To(Succeed())
			}()
			if err := <-opened; err != nil {
				return nil, err
			}
			return peerStream{Conn: calling, in: in, out: out}, nil
		}
	})

	It("Should serve an HTTP/2 client", func(ctx SpecContext) {
		client := &http.Transport{
			Protocols: http2Only(),
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dial(ctx)
			},
		}
		DeferCleanup(client.CloseIdleConnections)
		next := func() (string, error) {
			req, err := http.NewRequestWithContext(
				ctx, http.MethodPost, "http://core/api/next", strings.NewReader("1"),
			)
			if err != nil {
				return "", err
			}
			req.Header.Set("Content-Type", "application/json")
			res, err := client.RoundTrip(req)
			if err != nil {
				return "", err
			}
			answer, err := io.ReadAll(res.Body)
			return string(answer), errors.Combine(err, res.Body.Close())
		}
		Expect(next()).To(MatchJSON("2"))
	}, NodeTimeout(20*time.Second))

	It("Should refuse a gRPC client", func(ctx SpecContext) {
		client := MustOpen(grpc.NewClient(
			"passthrough:///core",
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(
				func(ctx context.Context, _ string) (net.Conn, error) {
					return dial(ctx)
				},
			),
		))
		Expect(healthpb.NewHealthClient(client).
			Check(ctx, &healthpb.HealthCheckRequest{})).Error().
			To(WithTransform(status.Code, Equal(codes.Unimplemented)))
	}, NodeTimeout(20*time.Second))
})
