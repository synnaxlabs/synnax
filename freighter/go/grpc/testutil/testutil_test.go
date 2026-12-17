// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	v1 "github.com/synnaxlabs/freighter/grpc/v1"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/stats"
)

// connRecorder records whether the server has begun serving a connection.
type connRecorder struct{ began *atomic.Bool }

func (connRecorder) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}

func (connRecorder) HandleRPC(context.Context, stats.RPCStats) {}

func (connRecorder) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

func (r connRecorder) HandleConn(_ context.Context, s stats.ConnStats) {
	if _, ok := s.(*stats.ConnBegin); ok {
		r.began.Store(true)
	}
}

type echoServer struct {
	v1.UnimplementedTestUnaryServiceServer
}

func (echoServer) Exec(_ context.Context, req *v1.Request) (*v1.Response, error) {
	return &v1.Response{Id: req.Id + 1, Message: req.Message}, nil
}

var _ = Describe("StartServer", func() {
	It("Should expose the address it listens on", func() {
		addr := StartServer(func(grpc.ServiceRegistrar, *fgrpc.Pool) {})
		Expect(addr).To(HavePrefix("127.0.0.1:"))
	})

	It("Should invoke bind with a usable registrar and pool", func() {
		var (
			gotReg  grpc.ServiceRegistrar
			gotPool *fgrpc.Pool
		)
		StartServer(func(reg grpc.ServiceRegistrar, pool *fgrpc.Pool) {
			gotReg, gotPool = reg, pool
		})
		Expect(gotReg).ToNot(BeNil())
		Expect(gotPool).ToNot(BeNil())
	})

	It(
		"Should serve registered services reachable through the pool",
		func(ctx SpecContext) {
			var pool *fgrpc.Pool
			addr := StartServer(func(reg grpc.ServiceRegistrar, p *fgrpc.Pool) {
				pool = p
				v1.RegisterTestUnaryServiceServer(reg, echoServer{})
			})
			conn := MustSucceed(pool.Acquire(addr))
			res := MustSucceed(v1.NewTestUnaryServiceClient(conn).Exec(
				ctx,
				&v1.Request{Id: 41, Message: "hello"},
			))
			Expect(res.Id).To(Equal(int32(42)))
			Expect(res.Message).To(Equal("hello"))
		},
	)

	It(
		"Should forward server options to the underlying gRPC server",
		func(ctx SpecContext) {
			var (
				intercepted atomic.Bool
				pool        *fgrpc.Pool
			)
			addr := StartServer(
				func(reg grpc.ServiceRegistrar, p *fgrpc.Pool) {
					pool = p
					v1.RegisterTestUnaryServiceServer(reg, echoServer{})
				},
				grpc.ChainUnaryInterceptor(func(
					ctx context.Context,
					req any,
					_ *grpc.UnaryServerInfo,
					handler grpc.UnaryHandler,
				) (any, error) {
					intercepted.Store(true)
					return handler(ctx, req)
				}),
			)
			conn := MustSucceed(pool.Acquire(addr))
			MustSucceed(
				v1.NewTestUnaryServiceClient(conn).Exec(ctx, &v1.Request{Id: 1}),
			)
			Expect(intercepted.Load()).To(BeTrue())
		},
	)

	It("Should wait for the server to begin serving the connection", func() {
		var began atomic.Bool
		StartServer(
			func(grpc.ServiceRegistrar, *fgrpc.Pool) {},
			grpc.StatsHandler(connRecorder{began: &began}),
		)
		Expect(began.Load()).To(BeTrue())
	})
})

var _ = Describe("Connect", func() {
	It("Should return a connection to the registered services", func(ctx SpecContext) {
		conn := Connect(func(reg grpc.ServiceRegistrar) {
			v1.RegisterTestUnaryServiceServer(reg, echoServer{})
		})
		res := MustSucceed(v1.NewTestUnaryServiceClient(conn).Exec(
			ctx,
			&v1.Request{Id: 41, Message: "hello"},
		))
		Expect(res.Id).To(Equal(int32(42)))
	})
})
