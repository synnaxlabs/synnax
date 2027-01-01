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
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// carriedConn is a connection that another one carries.
type carriedConn struct {
	net.Conn
	carrier  net.Conn
	closeErr error
}

func (c carriedConn) NetConn() net.Conn { return c.carrier }

func (c carriedConn) Close() error { return errors.Combine(c.closeErr, c.Conn.Close()) }

// connections is a listener of the connections that a spec dials through it.
type connections struct {
	carrier net.Conn
	// closeErr is what Close of each connection dialed from now on returns.
	closeErr error
	given    chan net.Conn
	done     chan struct{}
	mu       sync.Mutex
	open     []net.Conn
	once     sync.Once
}

func newConnections(carrier net.Conn) *connections {
	return &connections{
		carrier: carrier,
		given:   make(chan net.Conn),
		done:    make(chan struct{}),
	}
}

// dial gives the server one end of a connection and returns the other.
func (c *connections) dial(ctx context.Context) (net.Conn, error) {
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	near, err := (&net.Dialer{}).DialContext(ctx, "tcp", lis.Addr().String())
	if err != nil {
		return nil, errors.Combine(err, lis.Close())
	}
	far, err := lis.Accept()
	if err := errors.Combine(err, lis.Close()); err != nil {
		return nil, errors.Combine(err, near.Close())
	}
	c.mu.Lock()
	c.open = append(c.open, far)
	c.mu.Unlock()
	select {
	case c.given <- carriedConn{Conn: far, carrier: c.carrier, closeErr: c.closeErr}:
		return near, nil
	case <-c.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *connections) Accept() (net.Conn, error) {
	select {
	case conn := <-c.given:
		return conn, nil
	case <-c.done:
		return nil, net.ErrClosed
	}
}

func (c *connections) Close() error {
	var err error
	c.once.Do(func() {
		close(c.done)
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, conn := range c.open {
			err = errors.Combine(err, errors.Skip(conn.Close(), net.ErrClosed))
		}
	})
	return err
}

func (*connections) Addr() net.Addr { return &net.TCPAddr{} }

var errAcceptFailed = errors.New("accept failed")

// failingListener gives no connection, because its Accept fails.
type failingListener struct{ *connections }

func (failingListener) Accept() (net.Conn, error) { return nil, errAcceptFailed }

// breakingListener gives no connection, and its Accept fails once broken closes.
type breakingListener struct {
	net.Listener
	broken chan struct{}
}

func (l breakingListener) Accept() (net.Conn, error) {
	<-l.broken
	return nil, errAcceptFailed
}

var _ = Describe("Connections", func() {
	var (
		router *fhttp.Router
		secure chan bool
	)
	BeforeEach(func() {
		router = MustSucceed(fhttp.NewRouter(
			fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
		))
		router.NewUnaryServer[int, int]("/api/basic").BindHandler(
			func(_ context.Context, req int) (int, error) { return req + 1, nil },
		)
		secure = make(chan bool, 1)
	})
	// open serves the router and gRPC, on a Core that uses TLS when tlsCfg is set. The
	// returned stop ends the run and closes the Server.
	open := func(
		lis net.Listener,
		tlsCfg *tls.Config,
	) (stop func(ctx context.Context)) {
		GinkgoHelper()
		router.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			secure <- ctx.Sec.TLS.Used
			if token, _ := ctx.Get("Authorization"); token != "Bearer key" {
				return ctx, errors.New("no login")
			}
			return next(ctx)
		}))
		StartRun(router.Run)
		_, stop = start(server.Config{
			Listeners: []server.Listener{
				{Address: loopbackAddress, TLS: tlsCfg, Loopback: true},
			},
			Security: server.SecurityConfig{Insecure: new(tlsCfg == nil)},
			Branches: []server.Branch{
				&server.GRPCBranch{Transports: []fgrpc.BindableTransport{
					healthTransport{Server: health.NewServer()},
				}},
				&server.SecureHTTPBranch{Router: router},
				server.NewHTTPRedirectBranch(),
			},
			Connections: lis,
		})
		return stop
	}
	// dialer returns a client that sends each request on a connection of lis.
	dialer := func(lis *connections, http2 bool) *http.Client {
		var protocols http.Protocols
		protocols.SetHTTP1(!http2)
		protocols.SetUnencryptedHTTP2(http2)
		t := &http.Transport{
			Protocols: &protocols,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return lis.dial(ctx)
			},
		}
		DeferCleanup(t.CloseIdleConnections)
		return &http.Client{Transport: t}
	}
	call := func(
		ctx context.Context,
		client *http.Client,
		login string,
	) httptestutil.Response {
		GinkgoHelper()
		req := MustSucceed(http.NewRequestWithContext(
			ctx, http.MethodPost, "http://core/api/basic", bytes.NewReader([]byte("1")),
		))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", login)
		return MustSucceed(httptestutil.Send(client.Do, req))
	}
	carrierTLS := func() net.Conn {
		near, far := net.Pipe()
		DeferCleanup(near.Close)
		return tls.Server(far, &tls.Config{})
	}

	// given opens a Server that takes the connections of the listener it returns.
	given := func(usesTLS bool) *connections {
		GinkgoHelper()
		if !usesTLS {
			lis := newConnections(nil)
			open(lis, nil)
			return lis
		}
		lis := newConnections(carrierTLS())
		open(lis, &tls.Config{})
		return lis
	}

	DescribeTable("Should serve HTTP like on a connection of a Listener",
		func(ctx SpecContext, usesTLS, http2 bool) {
			client := dialer(given(usesTLS), http2)
			res := call(ctx, client, "Bearer key")
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			var got int
			Expect(json.Unmarshal(res.Body, &got)).To(Succeed())
			Expect(got).To(Equal(2))
			Expect(secure).To(Receive(Equal(usesTLS)))

			Expect(call(ctx, client, "").StatusCode).To(Equal(http.StatusBadRequest))
			Expect(secure).To(Receive(Equal(usesTLS)))
		},
		Entry("HTTP/1 on a Core that uses TLS", true, false),
		Entry("HTTP/2 on a Core that uses TLS", true, true),
		Entry("HTTP/1 on a Core that does not", false, false),
	)

	DescribeTable("Should refuse gRPC, which gets no ConnContext",
		func(ctx SpecContext, usesTLS bool, code codes.Code) {
			lis := given(usesTLS)
			conn := MustSucceed(grpc.NewClient(
				"passthrough:///core",
				grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(
					func(ctx context.Context, _ string) (net.Conn, error) {
						return lis.dial(ctx)
					},
				),
			))
			DeferCleanup(conn.Close)
			Expect(healthpb.NewHealthClient(conn).
				Check(ctx, &healthpb.HealthCheckRequest{})).Error().
				To(WithTransform(status.Code, Equal(code)))
		},
		Entry("on a Core that uses TLS", true, codes.Unimplemented),
		Entry("on a Core that does not", false, codes.Unavailable),
	)

	It("Should close a connection without TLS on a Core that uses TLS", func(
		ctx SpecContext,
	) {
		plain, _ := net.Pipe()
		lis := newConnections(plain)
		open(lis, &tls.Config{})
		for range 2 {
			conn := MustSucceed(lis.dial(ctx))
			DeferCleanup(conn.Close)
			Expect(conn.SetReadDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
			Expect(conn.Read(make([]byte, 1))).Error().To(MatchError(io.EOF))
		}
		Expect(secure).ToNot(Receive())
	})

	It("Should finish the calls in flight when the Server closes", func(
		ctx SpecContext,
	) {
		entered := make(chan struct{})
		router.NewRawServer("/api/raw").BindHandler(
			func(w http.ResponseWriter, r *http.Request) error {
				close(entered)
				<-r.Context().Done()
				// The Server has begun to stop, and the call still gets its answer.
				_, err := io.WriteString(w, "finished")
				return err
			},
		)
		lis := newConnections(carrierTLS())
		stop := open(lis, &tls.Config{})
		req := MustSucceed(http.NewRequestWithContext(
			ctx, http.MethodGet, "http://core/api/raw", http.NoBody,
		))
		req.Header.Set("Authorization", "Bearer key")
		answers := make(chan string, 1)
		client := dialer(lis, false)
		go func() {
			defer GinkgoRecover()
			answers <- string(MustSucceed(httptestutil.Send(client.Do, req)).Body)
		}()
		Eventually(entered).Should(BeClosed())
		stop(ctx)
		Eventually(answers).Should(Receive(Equal("finished")))
	})

	It("Should close each late connection when the close of one fails", func(
		ctx SpecContext,
	) {
		entered, stopping := make(chan struct{}), make(chan struct{})
		finish := make(chan struct{})
		router.NewRawServer("/api/raw").BindHandler(
			func(_ http.ResponseWriter, r *http.Request) error {
				close(entered)
				<-r.Context().Done()
				close(stopping)
				<-finish
				return nil
			},
		)
		lis := newConnections(carrierTLS())
		stop := open(lis, &tls.Config{})
		inFlight := MustSucceed(lis.dial(ctx))
		DeferCleanup(inFlight.Close)
		MustSucceed(io.WriteString(inFlight, "GET /api/raw HTTP/1.1\r\nHost: core\r\n"+
			"Authorization: Bearer key\r\n\r\n"))
		Eventually(entered).Should(BeClosed())
		closed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(closed)
			stop(ctx)
		}()
		Eventually(stopping).Should(BeClosed())

		lis.closeErr = errors.New("the close failed")
		for range 2 {
			late := MustSucceed(lis.dial(ctx))
			DeferCleanup(late.Close)
			Expect(late.Read(make([]byte, 1))).Error().To(MatchError(io.EOF))
		}
		close(finish)
		Eventually(closed).Should(BeClosed())
	}, SpecTimeout(20*time.Second))

	It("Should serve a connection that was silent at first", func(ctx SpecContext) {
		conn := MustSucceed(given(false).dial(ctx))
		client := &http.Client{Transport: &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return conn, nil
			},
		}}
		DeferCleanup(client.CloseIdleConnections)
		By("Keeping it for longer than a request may take to send its header")
		Expect(conn.SetReadDeadline(time.Now().Add(6 * time.Second))).To(Succeed())
		Expect(conn.Read(make([]byte, 1))).Error().
			To(MatchError(os.ErrDeadlineExceeded))
		Expect(conn.SetReadDeadline(time.Time{})).To(Succeed())
		Expect(call(ctx, client, "Bearer key").StatusCode).To(Equal(http.StatusOK))
	}, SpecTimeout(20*time.Second))

	It("Should end every connection when the Server closes", func(ctx SpecContext) {
		entered := make(chan struct{})
		router.NewRawServer("/api/raw").BindHandler(
			func(w http.ResponseWriter, r *http.Request) error {
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					return err
				}
				close(entered)
				<-r.Context().Done()
				return conn.Close()
			},
		)
		lis := newConnections(carrierTLS())
		stop := open(lis, &tls.Config{})
		silent := MustSucceed(lis.dial(ctx))
		idle := dialer(lis, false)
		Expect(call(ctx, idle, "Bearer key").StatusCode).To(Equal(http.StatusOK))
		Expect(secure).To(Receive())
		upgraded := MustSucceed(lis.dial(ctx))
		MustSucceed(io.WriteString(upgraded, "GET /api/raw HTTP/1.1\r\nHost: core\r\n"+
			"Authorization: Bearer key\r\n\r\n"))
		Eventually(entered).Should(BeClosed())

		closed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(closed)
			stop(ctx)
		}()
		Eventually(closed, 5*time.Second).Should(BeClosed())
		for _, conn := range []net.Conn{silent, upgraded} {
			Expect(conn.Read(make([]byte, 1))).Error().To(MatchError(io.EOF))
			Expect(conn.Close()).To(Succeed())
		}
		Expect(lis.dial(ctx)).Error().To(MatchError(net.ErrClosed))
	})

	It("Should end the run when Accept fails", func(ctx SpecContext) {
		s := MustOpenContext(server.Open(ctx, server.Config{
			Listeners:   []server.Listener{{Address: loopbackAddress, Loopback: true}},
			Security:    server.SecurityConfig{Insecure: new(true)},
			Connections: failingListener{newConnections(nil)},
		}))
		Expect(s.Run(ctx)).To(MatchError(errAcceptFailed))
	}, SpecTimeout(10*time.Second))

	It("Should end every connection when another listener fails", func(
		ctx SpecContext,
	) {
		StartRun(router.Run)
		lis, broken := newConnections(nil), make(chan struct{})
		s := MustOpenContext(server.Open(ctx, server.Config{
			Listeners:   []server.Listener{{Address: loopbackAddress, Loopback: true}},
			Security:    server.SecurityConfig{Insecure: new(true)},
			Branches:    []server.Branch{&server.SecureHTTPBranch{Router: router}},
			Connections: lis,
			Listen: func(
				ctx context.Context,
				network, address string,
			) (net.Listener, error) {
				bound, err := (&net.ListenConfig{}).Listen(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return breakingListener{Listener: bound, broken: broken}, nil
			},
		}))
		ended := make(chan error, 1)
		go func() { ended <- s.Run(ctx) }()
		silent := MustSucceed(lis.dial(ctx))
		idle := dialer(lis, false)
		Expect(call(ctx, idle, "Bearer key").StatusCode).To(Equal(http.StatusOK))
		Consistently(ended, 100*time.Millisecond).ShouldNot(Receive())

		close(broken)
		Eventually(ended, 5*time.Second).Should(Receive(MatchError(errAcceptFailed)))
		Expect(s.Close(ctx)).To(Succeed())
		Expect(silent.Read(make([]byte, 1))).Error().To(MatchError(io.EOF))
		Expect(silent.Close()).To(Succeed())
		Expect(lis.dial(ctx)).Error().To(MatchError(net.ErrClosed))
	}, SpecTimeout(20*time.Second))

	It("Should close Connections on a Server that never ran", func(ctx SpecContext) {
		lis := newConnections(nil)
		s := MustSucceed(server.Open(ctx, server.Config{
			Listeners:   []server.Listener{{Address: loopbackAddress, Loopback: true}},
			Security:    server.SecurityConfig{Insecure: new(true)},
			Connections: lis,
		}))
		Expect(s.Close(ctx)).To(Succeed())
		Expect(lis.dial(ctx)).Error().To(MatchError(net.ErrClosed))
	})

	It("Should keep the Connections of an earlier config", func() {
		lis := newConnections(nil)
		cfg := server.Config{Connections: lis}
		Expect(cfg.Override(server.Config{}).Connections).To(BeIdenticalTo(lis))
		other := newConnections(nil)
		Expect(cfg.Override(server.Config{Connections: other}).Connections).
			To(BeIdenticalTo(other))
	})
})
