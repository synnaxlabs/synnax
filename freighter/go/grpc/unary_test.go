// Copyright 2026 Synnax Labs, Inc.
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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	v1 "github.com/synnaxlabs/freighter/grpc/testutil/v1"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/encoding/proto"
	"google.golang.org/grpc/mem"
	"google.golang.org/grpc/status"
)

func newUnaryServer() *fgrpc.UnaryServer[
	testutil.Request, *v1.Request,
	testutil.Response, *v1.Response,
] {
	return &fgrpc.UnaryServer[
		testutil.Request, *v1.Request,
		testutil.Response, *v1.Response,
	]{
		RequestTranslator:  requestBackwardTranslator{},
		ResponseTranslator: responseForwardTranslator{},
		ServiceDesc:        &v1.TestUnaryService_ServiceDesc,
		Errors:             errorCodec(),
		Internal:           true,
	}
}

func newUnaryClient(pool *Pool) *UnaryClient[
	testutil.Request, *v1.Request,
	testutil.Response, *v1.Response,
] {
	return &UnaryClient[
		testutil.Request, *v1.Request,
		testutil.Response, *v1.Response,
	]{
		RequestTranslator:  requestTranslator{},
		ResponseTranslator: responseTranslator{},
		Pool:               pool,
		ServiceDesc:        &v1.TestUnaryService_ServiceDesc,
		Errors:             errorCodec(),
		Exec: func(
			ctx context.Context,
			conn grpc.ClientConnInterface,
			req *v1.Request,
		) (*v1.Response, error) {
			return v1.NewTestUnaryServiceClient(conn).Exec(ctx, req)
		},
	}
}

var _ = Describe("Unary", Ordered, Serial, func() {
	var (
		server freighter.UnaryServer[testutil.Request, testutil.Response]
		client freighter.UnaryClient[testutil.Request, testutil.Response]
		addr   address.Address
	)

	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		addr = StartServer(func(reg grpc.ServiceRegistrar, pool *Pool) {
			uServer := newUnaryServer()
			uServer.BindTo(reg)
			server = uServer

			client = newUnaryClient(pool)
		})
	})

	testutil.UnarySuite(func() (
		freighter.UnaryServer[testutil.Request, testutil.Response],
		freighter.UnaryClient[testutil.Request, testutil.Response],
		address.Address,
	) {
		return server, client, addr
	})

	It("Should report the gRPC protocol and the protobuf encoding", func() {
		for _, rep := range []alamos.Report{server.Report(), client.Report()} {
			Expect(rep).To(Equal(alamos.Report{
				"protocol":  "grpc",
				"encodings": []string{"protobuf"},
			}))
		}
	})

	It("Should return context.Canceled when the caller cancels the context", func(
		ctx SpecContext,
	) {
		server.BindHandler(func(
			ctx context.Context,
			req testutil.Request,
		) (testutil.Response, error) {
			return testutil.Response{}, nil
		})
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		Expect(client.Send(cancelCtx, addr, testutil.Request{})).
			Error().
			To(MatchError(context.Canceled))
	})
	It("Should return context.DeadlineExceeded when the context times out", func(
		ctx SpecContext,
	) {
		// The server shares the client's deadline, so a handler that returns on it can
		// answer before the client sees the deadline.
		release := make(chan struct{})
		DeferCleanup(func() { close(release) })
		server.BindHandler(func(
			context.Context,
			testutil.Request,
		) (testutil.Response, error) {
			<-release
			return testutil.Response{}, nil
		})
		timeoutCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		Expect(client.Send(timeoutCtx, addr, testutil.Request{})).
			Error().
			To(MatchError(context.DeadlineExceeded))
	})
})

// countingCodec counts the messages that a server decodes.
type countingCodec struct {
	encoding.CodecV2
	decoded atomic.Int32
}

func (c *countingCodec) Unmarshal(data mem.BufferSlice, v any) error {
	c.decoded.Add(1)
	return c.CodecV2.Unmarshal(data, v)
}

// rawCodec sends the bytes of a message as they are.
type rawCodec struct{}

func (rawCodec) Name() string { return proto.Name }

func (rawCodec) Marshal(v any) (mem.BufferSlice, error) {
	b, ok := v.([]byte)
	if !ok {
		return nil, errors.Newf("message is %T, not bytes", v)
	}
	return mem.BufferSlice{mem.SliceBuffer(b)}, nil
}

func (rawCodec) Unmarshal(mem.BufferSlice, any) error { return nil }

var _ = Describe("Unary request", func() {
	var (
		server  *fgrpc.UnaryServer[testutil.Request, *v1.Request, testutil.Response, *v1.Response]
		decoder *countingCodec
		conn    *grpc.ClientConn
		methods chan string
	)

	BeforeEach(func() {
		server = newUnaryServer()
		server.BindHandler(func(
			_ context.Context,
			req testutil.Request,
		) (testutil.Response, error) {
			return testutil.Response(req), nil
		})
		decoder = &countingCodec{CodecV2: encoding.GetCodecV2(proto.Name)}
		methods = make(chan string, 2)
		var pool *Pool
		addr := StartServer(func(reg grpc.ServiceRegistrar, p *Pool) {
			server.BindTo(reg)
			pool = p
		},
			grpc.ForceServerCodecV2(decoder),
			grpc.MaxRecvMsgSize(1<<10),
			grpc.ChainUnaryInterceptor(func(
				ctx context.Context,
				req any,
				info *grpc.UnaryServerInfo,
				handler grpc.UnaryHandler,
			) (any, error) {
				methods <- info.FullMethod
				return handler(ctx, req)
			}),
		)
		conn = MustSucceed(pool.Acquire(addr))
	})

	It("Should decode the request once the middleware passes", func(ctx SpecContext) {
		before := make(chan int32, 1)
		server.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			before <- decoder.decoded.Load()
			return next(ctx)
		}))
		res := MustSucceed(v1.NewTestUnaryServiceClient(conn).Exec(
			ctx,
			&v1.Request{Id: 3, Message: "hello"},
		))
		Expect(res.Id).To(Equal(int32(3)))
		Expect(res.Message).To(Equal("hello"))
		Expect(before).To(Receive(BeZero()))
		Expect(decoder.decoded.Load()).To(Equal(int32(1)))
	})

	It("Should call the unary interceptor once with the full method", func(
		ctx SpecContext,
	) {
		MustSucceed(v1.NewTestUnaryServiceClient(conn).Exec(ctx, &v1.Request{Id: 1}))
		Expect(methods).To(Receive(Equal(v1.TestUnaryService_Exec_FullMethodName)))
		Expect(methods).ToNot(Receive())
	})

	It("Should stay a unary method of the server", func() {
		reg := grpc.NewServer()
		DeferCleanup(reg.Stop)
		server.BindTo(reg)
		service := v1.TestUnaryService_ServiceDesc.ServiceName
		Expect(reg.GetServiceInfo()[service].Methods).
			To(Equal([]grpc.MethodInfo{{Name: "Exec"}}))
	})

	DescribeTable("Should return the error of a middleware that refuses the request",
		func(ctx SpecContext, req []byte) {
			server.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				_ freighter.Next,
			) (freighter.Context, error) {
				return ctx, testutil.ErrCustom
			}))
			Expect(conn.Invoke(
				ctx,
				v1.TestUnaryService_Exec_FullMethodName,
				req,
				nil,
				grpc.ForceCodecV2(rawCodec{}),
			)).To(MatchError(ContainSubstring(testutil.ErrCustom.Error())))
			Expect(decoder.decoded.Load()).To(BeZero())
		},
		Entry("for a valid request", []byte{0x08, 0x01}),
		Entry("for a request over the size limit", make([]byte, 1<<10+1)),
		Entry("for a request that is not a protobuf message", []byte{0xff}),
	)

	DescribeTable("Should keep the status code of a request that it cannot decode",
		func(ctx SpecContext, req []byte, code codes.Code) {
			seen := make(chan error, 1)
			server.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				next freighter.Next,
			) (freighter.Context, error) {
				ctx, err := next(ctx)
				seen <- err
				return ctx, err
			}))
			err := conn.Invoke(
				ctx,
				v1.TestUnaryService_Exec_FullMethodName,
				req,
				nil,
				grpc.ForceCodecV2(rawCodec{}),
			)
			Expect(status.Code(err)).To(Equal(code))
			// gRPC answers the client before the middleware gets the error.
			Eventually(seen).Should(Receive(WithTransform(status.Code, Equal(code))))
		},
		Entry("over the size limit", make([]byte, 1<<10+1), codes.ResourceExhausted),
		Entry("not a protobuf message", []byte{0xff}, codes.Internal),
	)
})
