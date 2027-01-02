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
	"io"
	"net"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	v1 "github.com/synnaxlabs/freighter/grpc/testutil/v1"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
)

// http2Preface is the client preface and an empty SETTINGS frame.
const http2Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x00\x04\x00\x00\x00\x00\x00"

// passthrough skips the DNS resolver of gRPC, which holds the first call until a TXT
// query for the host answers or times out.
const passthrough = "passthrough:///"

// grpcRequest is the client preface and the headers of a gRPC call, with no message.
func grpcRequest(method string) []byte {
	GinkgoHelper()
	var block bytes.Buffer
	enc := hpack.NewEncoder(&block)
	for _, f := range []hpack.HeaderField{
		{Name: ":method", Value: "POST"},
		{Name: ":scheme", Value: "http"},
		{Name: ":path", Value: method},
		{Name: ":authority", Value: "localhost"},
		{Name: "content-type", Value: "application/grpc"},
		{Name: "te", Value: "trailers"},
	} {
		Expect(enc.WriteField(f)).To(Succeed())
	}
	var frames bytes.Buffer
	Expect(http2.NewFramer(&frames, nil).WriteHeaders(http2.HeadersFrameParam{
		StreamID:      1,
		BlockFragment: block.Bytes(),
		EndHeaders:    true,
	})).To(Succeed())
	return append([]byte(http2Preface), frames.Bytes()...)
}

// requestTranslator reads the message of a request.
type requestTranslator struct{}

// Backward implements fgrpc.BackwardTranslator.
func (requestTranslator) Backward(_ context.Context, req *v1.Request) (string, error) {
	return req.Message, nil
}

// responseTranslator writes the message of a response.
type responseTranslator struct{}

// Forward implements fgrpc.ForwardTranslator.
func (responseTranslator) Forward(_ context.Context, msg string) (*v1.Response, error) {
	return &v1.Response{Message: msg}, nil
}

// healthTransport serves the gRPC health service, whose Watch stream stays open.
type healthTransport struct{ *health.Server }

func (healthTransport) Use(...freighter.Middleware) {}

func (healthTransport) Report() alamos.Report { return nil }

func (t healthTransport) BindTo(reg grpc.ServiceRegistrar) {
	healthpb.RegisterHealthServer(reg, t.Server)
}

// lingeringTransport serves a health service whose Watch closes canceled once its
// context ends, and then returns only once release closes.
type lingeringTransport struct {
	healthpb.UnimplementedHealthServer
	canceled, release chan struct{}
}

func (*lingeringTransport) Use(...freighter.Middleware) {}

func (*lingeringTransport) Report() alamos.Report { return nil }

func (t *lingeringTransport) BindTo(reg grpc.ServiceRegistrar) {
	healthpb.RegisterHealthServer(reg, t)
}

func (t *lingeringTransport) Watch(
	_ *healthpb.HealthCheckRequest,
	stream healthpb.Health_WatchServer,
) error {
	if err := stream.Send(&healthpb.HealthCheckResponse{}); err != nil {
		return err
	}
	<-stream.Context().Done()
	close(t.canceled)
	<-t.release
	return stream.Context().Err()
}

var _ = Describe("gRPC", func() {
	It("Should start a gRPC server", func(ctx SpecContext) {
		_, stop := start(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches:  []server.Branch{&server.GRPCBranch{}},
		})
		stop(ctx)
	})

	It("Should hold a stream past MaxConcurrentStreams until one closes", func(
		ctx SpecContext,
	) {
		b := run(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.GRPCBranch{
				Transports: []fgrpc.BindableTransport{
					healthTransport{Server: health.NewServer()},
				},
				MaxConcurrentStreams: 1,
			}},
		})
		conn := MustSucceed(grpc.NewClient(
			passthrough+xnet.HostPort(b.Addresses()[0], 0),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		DeferCleanup(conn.Close)
		client := healthpb.NewHealthClient(conn)
		watch := func(ctx context.Context) error {
			stream, err := client.Watch(ctx, &healthpb.HealthCheckRequest{})
			if err != nil {
				return err
			}
			_, err = stream.Recv()
			return err
		}
		firstCtx, cancelFirst := context.WithCancel(ctx)
		DeferCleanup(cancelFirst)
		Expect(watch(firstCtx)).To(Succeed())
		secondCtx, cancelSecond := context.WithTimeout(ctx, 200*time.Millisecond)
		DeferCleanup(cancelSecond)
		Expect(watch(secondCtx)).
			To(MatchError(ContainSubstring("code = DeadlineExceeded")))
		cancelFirst()
		Expect(watch(ctx)).To(Succeed())
	})

	DescribeTable("Should fail only a call whose message is over the size limit", func(
		ctx SpecContext, branch server.GRPCBranch, limit int,
	) {
		branch.Transports = []fgrpc.BindableTransport{
			healthTransport{Server: health.NewServer()},
		}
		b := run(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches:  []server.Branch{&branch},
		})
		conn := MustSucceed(grpc.NewClient(
			passthrough+xnet.HostPort(b.Addresses()[0], 0),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		DeferCleanup(conn.Close)
		client := healthpb.NewHealthClient(conn)
		// The message also holds a few bytes for the tag and length of the string.
		check := func(size int) error {
			_, err := client.Check(ctx, &healthpb.HealthCheckRequest{
				Service: strings.Repeat("a", size),
			})
			return err
		}
		// The health server answers a service that it does not know with NotFound.
		Expect(check(limit - 16)).To(MatchError(ContainSubstring("code = NotFound")))
		Expect(check(limit)).
			To(MatchError(ContainSubstring("code = ResourceExhausted")))
		Expect(check(1)).To(MatchError(ContainSubstring("code = NotFound")))
	},
		Entry("by default, at 32 MiB", server.GRPCBranch{}, 32<<20),
		Entry("when set", server.GRPCBranch{MessageSizeLimit: 1 << 10}, 1<<10),
	)

	It("Should limit the headers of a call to 100 kB", func(ctx SpecContext) {
		b := run(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.GRPCBranch{
				Transports: []fgrpc.BindableTransport{
					healthTransport{Server: health.NewServer()},
				},
			}},
		})
		conn := MustSucceed(grpc.NewClient(
			passthrough+xnet.HostPort(b.Addresses()[0], 0),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		DeferCleanup(conn.Close)
		client := healthpb.NewHealthClient(conn)
		check := func(size int) error {
			_, err := client.Check(
				metadata.AppendToOutgoingContext(ctx, "key", strings.Repeat("a", size)),
				&healthpb.HealthCheckRequest{},
			)
			return err
		}
		Expect(check(99_000)).To(Succeed())
		// The Core tells the client the limit, so the client does not send the call.
		Expect(check(100_000)).To(MatchError(ContainSubstring("100000 bytes")))
	})

	DescribeTable("Should limit a request below the size limit of a message", func(
		ctx SpecContext, branch server.GRPCBranch, limit int,
	) {
		unary := &fgrpc.UnaryServer[string, *v1.Request, string, *v1.Response]{
			RequestTranslator:  requestTranslator{},
			ResponseTranslator: responseTranslator{},
			ServiceDesc:        &v1.TestUnaryService_ServiceDesc,
			Errors:             errors.NewCodec(),
		}
		unary.BindHandler(func(context.Context, string) (string, error) {
			return "", nil
		})
		branch.Transports = []fgrpc.BindableTransport{unary}
		b := run(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches:  []server.Branch{&branch},
		})
		conn := MustSucceed(grpc.NewClient(
			passthrough+xnet.HostPort(b.Addresses()[0], 0),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		DeferCleanup(conn.Close)
		client := v1.NewTestUnaryServiceClient(conn)
		send := func(size int) error {
			_, err := client.Exec(ctx, &v1.Request{Message: strings.Repeat("a", size)})
			return err
		}
		Expect(send(limit - 16)).To(Succeed())
		Expect(send(limit)).
			To(MatchError(ContainSubstring("code = ResourceExhausted")))
	},
		Entry("by default, at 4 MiB", server.GRPCBranch{}, 4<<20),
		Entry("when set", server.GRPCBranch{RequestSizeLimit: 1 << 10}, 1<<10),
	)

	Describe("Close with a call in flight", func() {
		var transport *lingeringTransport
		// open serves transport, opens a call on it, and ends the run.
		open := func(ctx context.Context, timeout time.Duration) *server.Server {
			GinkgoHelper()
			transport = &lingeringTransport{
				canceled: make(chan struct{}),
				release:  make(chan struct{}),
			}
			b := MustOpenContext(server.Open(ctx, server.Config{
				Listeners: []server.Listener{{Address: localhost}},
				Security:  server.SecurityConfig{Insecure: new(true)},
				Branches: []server.Branch{&server.GRPCBranch{
					Transports:      []fgrpc.BindableTransport{transport},
					ShutdownTimeout: timeout,
				}},
			}))
			stopRun := StartRun(b.Run)
			conn := MustSucceed(grpc.NewClient(
				passthrough+xnet.HostPort(b.Addresses()[0], 0),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			))
			DeferCleanup(conn.Close)
			stream := MustSucceed(
				healthpb.NewHealthClient(conn).
					Watch(ctx, &healthpb.HealthCheckRequest{}),
			)
			MustSucceed(stream.Recv())
			stopRun()
			return b
		}
		// startClose starts to close b and waits until the call is canceled. It returns
		// a channel that receives the result of the close.
		startClose := func(ctx context.Context, b *server.Server) chan error {
			GinkgoHelper()
			closed := make(chan error, 1)
			go func() { closed <- b.Close(ctx) }()
			Eventually(transport.canceled).Should(BeClosed())
			return closed
		}

		It("Should return only once the handler returns", func(ctx SpecContext) {
			closed := startClose(ctx, open(ctx, 0))
			Consistently(closed, 250*time.Millisecond).ShouldNot(Receive())
			close(transport.release)
			Eventually(closed).Should(Receive(Succeed()))
		})

		It("Should not wait past ShutdownTimeout for the handler", func(
			ctx SpecContext,
		) {
			closed := startClose(ctx, open(ctx, 50*time.Millisecond))
			DeferCleanup(func() { close(transport.release) })
			Eventually(closed).Should(Receive(Succeed()))
		})

		It("Should not wait past the end of its context for the handler", func(
			ctx SpecContext,
		) {
			b := open(ctx, time.Hour)
			DeferCleanup(func() { close(transport.release) })
			closeCtx, cancel := context.WithCancel(ctx)
			closed := startClose(closeCtx, b)
			Expect(closed).ToNot(Receive())
			cancel()
			Eventually(closed).Should(Receive(Succeed()))
		})
	})

	It("Should close a connection that stops answering pings", func() {
		b := run(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.GRPCBranch{
				KeepaliveTime:    time.Second,
				KeepaliveTimeout: 100 * time.Millisecond,
			}},
		})
		conn := MustSucceed(net.Dial("tcp", xnet.HostPort(b.Addresses()[0], 0)))
		DeferCleanup(conn.Close)
		// The headers of a gRPC call, then silence: the client reads the Core's pings
		// but never acknowledges them.
		MustSucceed(conn.Write(grpcRequest(healthpb.Health_Watch_FullMethodName)))
		Expect(conn.SetReadDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
		closed := make(chan error, 1)
		go func() {
			_, err := io.Copy(io.Discard, conn)
			closed <- err
		}()
		Eventually(closed, 5*time.Second).Should(Receive(Succeed()))
	})

	It("Should end a request with no session that takes over 10 s to arrive", func(
		ctx SpecContext,
	) {
		clock := timetestutil.NewClock(time.Unix(0, 0))
		b := run(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.GRPCBranch{
				Transports: []fgrpc.BindableTransport{
					healthTransport{Server: health.NewServer()},
				},
				Clock: clock,
			}},
		})
		conn := MustSucceed(net.Dial("tcp", xnet.HostPort(b.Addresses()[0], 0)))
		DeferCleanup(conn.Close)
		deadline, _ := ctx.Deadline()
		Expect(conn.SetDeadline(deadline)).To(Succeed())
		MustSucceed(conn.Write(grpcRequest(healthpb.Health_Check_FullMethodName)))
		Eventually(clock.Pending).Should(Equal(1))
		clock.Advance(10 * time.Second)
		framer := http2.NewFramer(io.Discard, conn)
		framer.ReadMetaHeaders = hpack.NewDecoder(4<<10, nil)
		var fields []hpack.HeaderField
		for fields == nil {
			if h, ok := MustSucceed(framer.ReadFrame()).(*http2.MetaHeadersFrame); ok {
				fields = h.Fields
			}
		}
		Expect(fields).To(ContainElement(
			hpack.HeaderField{Name: "grpc-status", Value: "4"},
		))
	})
})

// The keepalive specs share one Core with the default keepalive settings, so their
// waits of 35 and 45 seconds overlap.
var _ = Describe("gRPC keepalive defaults", Ordered, ContinueOnFailure, func() {
	type silentConn struct {
		opened time.Time
		closed chan time.Time
	}
	var (
		started      time.Time
		silent       silentConn
		unmatched    silentConn
		secureSilent silentConn
		healthSrv    *health.Server
		stream       healthpb.Health_WatchClient
	)
	// openSilent opens a connection that writes b, and reads until the Core closes it.
	openSilent := func(addr string, b []byte) silentConn {
		GinkgoHelper()
		conn := MustSucceed(net.Dial("tcp", addr))
		DeferCleanup(conn.Close)
		MustSucceed(conn.Write(b))
		opened := time.Now()
		Expect(conn.SetReadDeadline(opened.Add(time.Minute))).To(Succeed())
		closed := make(chan time.Time, 1)
		go func() {
			defer GinkgoRecover()
			MustSucceed(io.Copy(io.Discard, conn))
			closed <- time.Now()
		}()
		return silentConn{opened: opened, closed: closed}
	}
	// openSilentTLS opens a TLS connection that writes b, and reads until the Core
	// closes it.
	openSilentTLS := func(addr string, anchors *x509.CertPool, b []byte) silentConn {
		GinkgoHelper()
		conn := MustSucceed(tls.Dial("tcp", addr, &tls.Config{
			RootCAs:    anchors,
			NextProtos: []string{"h2"},
		}))
		DeferCleanup(conn.Close)
		MustSucceed(conn.Write(b))
		opened := time.Now()
		Expect(conn.SetReadDeadline(opened.Add(time.Minute))).To(Succeed())
		closed := make(chan time.Time, 1)
		go func() {
			defer GinkgoRecover()
			Expect(io.Copy(io.Discard, conn)).Error().
				To(Or(Succeed(), Not(MatchError(os.ErrDeadlineExceeded))))
			closed <- time.Now()
		}()
		return silentConn{opened: opened, closed: closed}
	}
	// expectClosedAt35s expects the connection to close 35 seconds after it opened.
	expectClosedAt35s := func(conn silentConn) {
		GinkgoHelper()
		var at time.Time
		Eventually(conn.closed, time.Until(conn.opened.Add(45*time.Second))).
			Should(Receive(&at))
		Expect(at).To(BeTemporally("~", conn.opened.Add(35*time.Second), 5*time.Second))
	}

	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		healthSrv = health.NewServer()
		b := run(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.GRPCBranch{
				Transports: []fgrpc.BindableTransport{
					healthTransport{Server: healthSrv},
				},
			}},
		})
		silent = openSilent(
			xnet.HostPort(b.Addresses()[0], 0),
			grpcRequest(healthpb.Health_Watch_FullMethodName),
		)
		unmatched = openSilent(xnet.HostPort(b.Addresses()[0], 0), []byte(http2Preface))
		secureAddr, anchors := serveSecure(
			&server.GRPCBranch{},
			&server.SecureHTTPBranch{},
		)
		secureSilent = openSilentTLS(secureAddr, anchors, []byte(http2Preface))
		conn := MustSucceed(grpc.NewClient(
			passthrough+xnet.HostPort(b.Addresses()[0], 0),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithKeepaliveParams(keepalive.ClientParameters{
				Time:    10 * time.Second,
				Timeout: 10 * time.Second,
			}),
		))
		DeferCleanup(conn.Close)
		watchCtx, cancel := context.WithCancel(GinkgoT().Context())
		DeferCleanup(cancel)
		stream = MustSucceed(
			healthpb.NewHealthClient(conn).
				Watch(watchCtx, &healthpb.HealthCheckRequest{}),
		)
		MustSucceed(stream.Recv())
		started = time.Now()
	})

	It("Should close a silent connection 35 seconds after its last frame", func(
		SpecContext,
	) {
		// The Core pings after 15 s with no frame, and closes 20 s later.
		expectClosedAt35s(silent)
	}, SpecTimeout(time.Minute))

	It("Should close a connection that sends no headers 35 seconds after it opens",
		func(SpecContext) {
			expectClosedAt35s(unmatched)
		},
		SpecTimeout(time.Minute),
	)

	It(
		"Should close a TLS connection that sends no headers 35 seconds after it opens",
		func(SpecContext) {
			expectClosedAt35s(secureSilent)
		},
		SpecTimeout(time.Minute),
	)

	It("Should keep a stream open while its client pings every 10 seconds", func(
		SpecContext,
	) {
		// A Core that refuses these pings closes the connection at the fourth of them.
		time.Sleep(time.Until(started.Add(45 * time.Second)))
		healthSrv.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
		Expect(MustSucceed(stream.Recv()).Status).
			To(Equal(healthpb.HealthCheckResponse_NOT_SERVING))
	}, SpecTimeout(time.Minute))
})
