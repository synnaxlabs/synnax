// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/synnaxlabs/alamos"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	xtime "github.com/synnaxlabs/x/time"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

const (
	defaultMaxConcurrentStreams = 1000
	// A silent connection closes 35 s after its last frame. Until then, the Core holds
	// the control subjects of its writers, so a Driver that lost its network waits that
	// long to write again.
	defaultKeepaliveTime    = 15 * time.Second
	defaultKeepaliveTimeout = 20 * time.Second
	// keepaliveMinTime is the shortest ping interval a client may use. A Driver pings
	// every 10 s to find a silent network loss in seconds, not minutes.
	keepaliveMinTime = 5 * time.Second
	// An HTTP device of the Driver takes responses of up to 16 MiB, so a frame with one
	// of them fits. The Driver splits a larger frame of several endpoints by its
	// MAX_MESSAGE_SIZE, which must not be more than this limit.
	defaultMessageSizeLimit = 32 << 20
	// defaultRequestSizeLimit is the limit that the HTTP router has for a request.
	defaultRequestSizeLimit = 4 << 20
	// loginReceiveTimeout is how long a request can take to arrive on a connection
	// where no caller has logged in. A request of defaultRequestSizeLimit arrives in
	// time on a link of 600 kbit/s.
	loginReceiveTimeout = time.Minute
	// loginTotalSize is how many bytes of requests in progress the connections where no
	// caller has logged in hold together.
	loginTotalSize = 64 << 20
	// loginConnSize is how many of those bytes one connection can always hold. A login
	// takes at most 64 KiB, and the headers of its connection fit in the rest.
	loginConnSize = 128 << 10
)

// GRPCBranch is a Branch that serves gRPC traffic.
type GRPCBranch struct {
	ins    alamos.Instrumentation
	server *grpc.Server
	// Transports is a list of bindable transports that the Branch will serve.
	Transports []fgrpc.BindableTransport
	// MaxConcurrentStreams is the most streams that one client connection can hold
	// open. A client waits to open a stream past it.
	//
	// [OPTIONAL] - Defaults to 1000.
	MaxConcurrentStreams uint32
	// KeepaliveTime is how long a connection can stay idle before the Core pings the
	// client.
	//
	// [OPTIONAL] - Defaults to 15 seconds.
	KeepaliveTime time.Duration
	// KeepaliveTimeout is how long the Core waits for a ping answer before it closes
	// the connection.
	//
	// [OPTIONAL] - Defaults to 20 seconds.
	KeepaliveTimeout time.Duration
	// MessageSizeLimit is the largest message in bytes that the Core reads from a
	// client. A larger message fails its call. Only a message with a bulk field, such
	// as a write of a frame, can be larger than RequestSizeLimit.
	//
	// [OPTIONAL] - Defaults to 32 MiB.
	MessageSizeLimit int
	// RequestSizeLimit is the largest message in bytes that the Core decodes, without
	// the bulk field of the message. A larger message fails its call.
	//
	// [OPTIONAL] - Defaults to 4 MiB.
	RequestSizeLimit int
	// Clock schedules the end of the time that a request has to arrive before a caller
	// logs in on its connection.
	//
	// [OPTIONAL] - Defaults to the clock of the system.
	Clock xtime.Clock
	// ShutdownTimeout bounds how long Stop waits for the calls in flight to return.
	//
	// [OPTIONAL] - Defaults to 10 seconds.
	ShutdownTimeout time.Duration
}

var _ Branch = (*GRPCBranch)(nil)

// Routing implements Branch.
func (g *GRPCBranch) Routing() BranchRouting {
	return BranchRouting{
		Policy: RoutingPolicyServeAlwaysPreferSecure,
		// A TLS client on an insecure Core reaches gRPC, which sends its SETTINGS at
		// once. The client reads them as a TLS record of the wrong version and reports
		// a Core without TLS. With the answer of net/http, some OpenSSL builds report a
		// record layer failure instead.
		SettingsMatchers: []SettingsMatcher{
			matchHTTP2ContentType("application/grpc"),
			matchTLSHandshake,
		},
	}
}

// Key implements Branch.
func (g *GRPCBranch) Key() string { return "grpc" }

// Init implements Branch.
func (g *GRPCBranch) Init(ctx BranchContext) {
	g.ins = ctx.Instrumentation
	limits := fgrpc.UnauthenticatedLimits{
		Clock:          cmp.Or(g.Clock, xtime.Real),
		ReceiveTimeout: loginReceiveTimeout,
		TotalSize:      loginTotalSize,
		ConnSize:       loginConnSize,
	}
	g.server = grpc.NewServer(slices.Concat(
		limits.ServerOptions(g.credentials(ctx)),
		[]grpc.ServerOption{
			grpc.WaitForHandlers(true),
			grpc.MaxConcurrentStreams(
				cmp.Or(g.MaxConcurrentStreams, defaultMaxConcurrentStreams),
			),
			grpc.MaxRecvMsgSize(cmp.Or(g.MessageSizeLimit, defaultMessageSizeLimit)),
			grpc.KeepaliveParams(keepalive.ServerParameters{
				Time:    cmp.Or(g.KeepaliveTime, defaultKeepaliveTime),
				Timeout: cmp.Or(g.KeepaliveTimeout, defaultKeepaliveTimeout),
			}),
			grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
				MinTime: keepaliveMinTime,
			}),
			grpc.ChainUnaryInterceptor(
				fgrpc.RecoveryUnaryServerInterceptor(
					ctx.Instrumentation,
					ctx.FaultGuard,
				),
			),
			grpc.ChainStreamInterceptor(
				fgrpc.RecoveryStreamServerInterceptor(
					ctx.Instrumentation,
					ctx.FaultGuard,
				),
			),
		},
		fgrpc.LimitMessages(cmp.Or(g.RequestSizeLimit, defaultRequestSizeLimit)),
	)...)
	for _, t := range g.Transports {
		t.BindTo(g.server)
	}
}

// Serve implements Branch.
func (g *GRPCBranch) Serve(_ context.Context, bc BranchContext) error {
	lis := bc.Lis
	if *bc.Security.Insecure {
		// The secure credentials need the connection of the multiplexer itself.
		lis = handshakeDrainListener{Listener: lis}
	} else if bc.PlainLoopback {
		lis = plainLoopbackListener{Listener: lis}
	}
	return g.server.Serve(lis)
}

// Stop implements Branch. It cancels the calls in flight and waits up to
// ShutdownTimeout for their handlers to return, so that the caller can close what the
// handlers use, such as the storage that a frame writer syncs as it closes.
func (g *GRPCBranch) Stop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(g.ShutdownTimeout, shutdownTimeout))
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		g.server.Stop()
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		g.ins.L.Warn(
			"stopped with grpc calls that did not return in time",
			zap.Error(ctx.Err()),
		)
	}
}

func (g *GRPCBranch) credentials(
	ctx BranchContext,
) credentials.TransportCredentials {
	if *ctx.Security.Insecure {
		return insecure.NewCredentials()
	}
	// If we're running in secure mode, use mux credentials that pass TLS handshake
	// information from the TLS multiplexer to the grpc server, which allows
	// our services that need mTLS to validate against it.
	return plainLoopbackCredentials{
		MuxCredentials: &fgrpc.MuxCredentials{Instrumentation: ctx.Instrumentation},
	}
}
