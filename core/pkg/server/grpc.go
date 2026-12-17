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
	"time"

	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/grpc"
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
)

// GRPCBranch is a Branch that serves gRPC traffic.
type GRPCBranch struct {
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
	g.server = grpc.NewServer(
		g.credentials(ctx),
		grpc.MaxConcurrentStreams(
			cmp.Or(g.MaxConcurrentStreams, defaultMaxConcurrentStreams),
		),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    cmp.Or(g.KeepaliveTime, defaultKeepaliveTime),
			Timeout: cmp.Or(g.KeepaliveTimeout, defaultKeepaliveTimeout),
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime: keepaliveMinTime,
		}),
		grpc.ChainUnaryInterceptor(
			fgrpc.RecoveryUnaryServerInterceptor(ctx.Instrumentation, ctx.FaultGuard),
		),
		grpc.ChainStreamInterceptor(
			fgrpc.RecoveryStreamServerInterceptor(ctx.Instrumentation, ctx.FaultGuard),
		),
	)
	for _, t := range g.Transports {
		t.BindTo(g.server)
	}
}

// Serve implements Branch.
func (g *GRPCBranch) Serve(ctx BranchContext) error {
	lis := ctx.Lis
	if *ctx.Security.Insecure {
		// The secure credentials need the connection of the multiplexer itself.
		lis = handshakeDrainListener{Listener: lis}
	}
	// Stop can land before this routine reaches Serve. gRPC then refuses to start and
	// closes the listener itself, which is a clean stop rather than a failure.
	return errors.Skip(g.server.Serve(lis), grpc.ErrServerStopped)
}

// Stop implements Branch.
func (g *GRPCBranch) Stop() {
	if g.server != nil {
		g.server.Stop()
	}
}

func (g *GRPCBranch) credentials(ctx BranchContext) grpc.ServerOption {
	if *ctx.Security.Insecure {
		return grpc.Creds(insecure.NewCredentials())
	}
	// If we're running in secure mode, use mux credentials that pass TLS handshake
	// information from the TLS multiplexer to the grpc server, which allows
	// our services that need mTLS to validate against it.
	return grpc.Creds(&fgrpc.MuxCredentials{Instrumentation: ctx.Instrumentation})
}
