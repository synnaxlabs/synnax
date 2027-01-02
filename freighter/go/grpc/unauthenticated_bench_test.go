// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	v1 "github.com/synnaxlabs/freighter/grpc/testutil/v1"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/errors"
	xtime "github.com/synnaxlabs/x/time"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// BenchmarkUnauthenticatedLimits measures a small unary call over loopback, on a
// connection with and without an authenticated caller.
func BenchmarkUnauthenticatedLimits(b *testing.B) {
	limits := fgrpc.UnauthenticatedLimits{
		Clock:          xtime.Real,
		ReceiveTimeout: time.Minute,
		HeaderSize:     100 << 10,
		TotalSize:      64 << 20,
		ConnSize:       128 << 10,
	}
	options := map[string][]grpc.ServerOption{
		"off": {grpc.Creds(insecure.NewCredentials())},
		"on":  limits.ServerOptions(insecure.NewCredentials()),
	}
	for _, caller := range []string{"none", "authenticated"} {
		for _, state := range []string{"off", "on"} {
			b.Run("caller="+caller+"/limits="+state, func(b *testing.B) {
				benchmarkUnary(b, caller == "authenticated", options[state])
			})
		}
	}
}

func benchmarkUnary(b *testing.B, authenticate bool, opts []grpc.ServerOption) {
	b.Helper()
	handler := newUnaryServer()
	handler.Use(freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		if authenticate {
			freighter.Authenticated(ctx)
		}
		return next(ctx)
	}))
	handler.BindHandler(func(
		context.Context,
		testutil.Request,
	) (testutil.Response, error) {
		return testutil.Response{}, nil
	})
	server := grpc.NewServer(opts...)
	handler.BindTo(server)
	lis, err := new(net.ListenConfig).Listen(b.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(lis) }()
	defer func() {
		server.Stop()
		if err := errors.Skip(<-served, grpc.ErrServerStopped); err != nil {
			b.Error(err)
		}
	}()
	conn, err := grpc.NewClient(
		"passthrough:///"+lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			b.Error(err)
		}
	}()
	client := v1.NewTestUnaryServiceClient(conn)
	req := &v1.Request{Message: "hello"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err = client.Exec(b.Context(), req); err != nil {
			b.Fatal(err)
		}
	}
}
