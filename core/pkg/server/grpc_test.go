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
	"context"
	"io"
	"net"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/server"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
)

// healthTransport serves the gRPC health service, whose Watch stream stays open.
type healthTransport struct{ *health.Server }

func (healthTransport) Use(...freighter.Middleware) {}

func (healthTransport) Report() alamos.Report { return nil }

func (t healthTransport) BindTo(reg grpc.ServiceRegistrar) {
	healthpb.RegisterHealthServer(reg, t.Server)
}

var _ = Describe("gRPC", func() {
	It("Should start a gRPC server", func() {
		b := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{{Address: "localhost:0"}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches:  []server.Branch{&server.GRPCBranch{}},
		}))
		Expect(b.Close()).To(Succeed())
	})

	It("Should hold a stream past MaxConcurrentStreams until one closes", func(
		ctx SpecContext,
	) {
		b := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{{Address: "localhost:0"}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.GRPCBranch{
				Transports: []fgrpc.BindableTransport{
					healthTransport{Server: health.NewServer()},
				},
				MaxConcurrentStreams: 1,
			}},
		}))
		DeferCleanup(b.Close)
		conn := MustSucceed(grpc.NewClient(
			b.Addresses()[0].String(),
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

	It("Should close a connection that stops answering pings", func() {
		b := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{{Address: "localhost:0"}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.GRPCBranch{
				KeepaliveTime:    time.Second,
				KeepaliveTimeout: 100 * time.Millisecond,
			}},
		}))
		DeferCleanup(b.Close)
		conn := MustSucceed(net.Dial("tcp", b.Addresses()[0].String()))
		DeferCleanup(conn.Close)
		// An HTTP/2 client preface and an empty SETTINGS frame, then silence: the
		// client reads the Core's pings but never acknowledges them.
		MustSucceed(conn.Write([]byte(
			"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x00\x04\x00\x00\x00\x00\x00",
		)))
		Expect(conn.SetReadDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
		closed := make(chan error, 1)
		go func() {
			_, err := io.Copy(io.Discard, conn)
			closed <- err
		}()
		Eventually(closed, 5*time.Second).Should(Receive(Succeed()))
	})
})

// The keepalive specs share one Core with the default keepalive settings, so their
// waits of 35 and 45 seconds overlap.
var _ = Describe("gRPC keepalive defaults", Ordered, ContinueOnFailure, func() {
	var (
		started   time.Time
		closed    chan error
		healthSrv *health.Server
		stream    healthpb.Health_WatchClient
	)

	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		healthSrv = health.NewServer()
		b := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{{Address: "localhost:0"}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.GRPCBranch{
				Transports: []fgrpc.BindableTransport{
					healthTransport{Server: healthSrv},
				},
			}},
		}))
		DeferCleanup(b.Close)
		silent := MustSucceed(net.Dial("tcp", b.Addresses()[0].String()))
		DeferCleanup(silent.Close)
		MustSucceed(silent.Write([]byte(
			"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x00\x04\x00\x00\x00\x00\x00",
		)))
		Expect(silent.SetReadDeadline(time.Now().Add(time.Minute))).To(Succeed())
		closed = make(chan error, 1)
		go func() {
			_, err := io.Copy(io.Discard, silent)
			closed <- err
		}()
		conn := MustSucceed(grpc.NewClient(
			b.Addresses()[0].String(),
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithKeepaliveParams(keepalive.ClientParameters{
				Time:    10 * time.Second,
				Timeout: 10 * time.Second,
			}),
		))
		DeferCleanup(conn.Close)
		watchCtx, cancel := context.WithCancel(context.Background())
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
		Consistently(closed, time.Until(started.Add(30*time.Second))).
			ShouldNot(Receive())
		Eventually(closed, 10*time.Second).Should(Receive(Succeed()))
	}, SpecTimeout(time.Minute))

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
