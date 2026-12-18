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
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	v1 "github.com/synnaxlabs/freighter/grpc/v1"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

var errTranslate = errors.New("translate")

// identity translates a payload to itself, or fails when fail is set.
type identity[T any] struct{ fail bool }

func (t identity[T]) Forward(_ context.Context, v T) (T, error) {
	if t.fail {
		return v, errTranslate
	}
	return v, nil
}

func (identity[T]) Backward(_ context.Context, v T) (T, error) { return v, nil }

// fakeStream is a client stream whose results the spec sets.
type fakeStream struct {
	ctx       context.Context
	sent      []*v1.Request
	responses []*v1.Response
	recvErr   error
	sendErr   error
	closeErr  error
	header    metadata.MD
	headerErr error
}

var _ GRPCClientStream[*v1.Request, *v1.Response] = (*fakeStream)(nil)

func (f *fakeStream) Context() context.Context { return f.ctx }

func (f *fakeStream) Send(req *v1.Request) error {
	f.sent = append(f.sent, req)
	return f.sendErr
}

func (f *fakeStream) Recv() (*v1.Response, error) {
	if len(f.responses) == 0 {
		return nil, f.recvErr
	}
	res := f.responses[0]
	f.responses = f.responses[1:]
	return res, nil
}

func (f *fakeStream) CloseSend() error { return f.closeErr }

func (f *fakeStream) Header() (metadata.MD, error) { return f.header, f.headerErr }

type unaryServer struct {
	v1.UnimplementedTestUnaryServiceServer
	exec func(context.Context, *v1.Request) (*v1.Response, error)
}

func (s unaryServer) Exec(ctx context.Context, req *v1.Request) (*v1.Response, error) {
	return s.exec(ctx, req)
}

var codec = errors.NewCodec(freighter.ErrorProvider())

var _ = Describe("UnaryClient", func() {
	var (
		addr   address.Address
		pool   *Pool
		exec   func(context.Context, *v1.Request) (*v1.Response, error)
		client *UnaryClient[*v1.Request, *v1.Request, *v1.Response, *v1.Response]
	)
	BeforeEach(func() {
		addr = StartServer(func(reg grpc.ServiceRegistrar, p *Pool) {
			pool = p
			v1.RegisterTestUnaryServiceServer(reg, unaryServer{
				exec: func(ctx context.Context, req *v1.Request) (*v1.Response, error) {
					return exec(ctx, req)
				},
			})
		})
		client = &UnaryClient[*v1.Request, *v1.Request, *v1.Response, *v1.Response]{
			RequestTranslator:  identity[*v1.Request]{},
			ResponseTranslator: identity[*v1.Response]{},
			Pool:               pool,
			ServiceDesc:        &v1.TestUnaryService_ServiceDesc,
			Errors:             codec,
			Exec: func(
				ctx context.Context,
				conn grpc.ClientConnInterface,
				req *v1.Request,
			) (*v1.Response, error) {
				return v1.NewTestUnaryServiceClient(conn).Exec(ctx, req)
			},
		}
	})

	It("Should send the request and return the response", func(ctx SpecContext) {
		exec = func(_ context.Context, req *v1.Request) (*v1.Response, error) {
			return &v1.Response{Id: req.Id + 1}, nil
		}
		res := MustSucceed(client.Send(ctx, addr, &v1.Request{Id: 1}))
		Expect(res.Id).To(Equal(int32(2)))
	})

	It("Should send string params as gRPC metadata", func(ctx SpecContext) {
		var md metadata.MD
		exec = func(ctx context.Context, _ *v1.Request) (*v1.Response, error) {
			md, _ = metadata.FromIncomingContext(ctx)
			return &v1.Response{}, nil
		}
		client.Use(freighter.MiddlewareFunc(func(
			fCtx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			fCtx.Params["key"] = "value"
			fCtx.Params["skipped"] = 1
			return next(fCtx)
		}))
		MustSucceed(client.Send(ctx, addr, &v1.Request{}))
		Expect(md.Get("key")).To(Equal([]string{"value"}))
		Expect(md.Get("skipped")).To(BeEmpty())
	})

	It("Should return the error of the request translator", func(ctx SpecContext) {
		client.RequestTranslator = identity[*v1.Request]{fail: true}
		Expect(client.Send(ctx, addr, &v1.Request{})).Error().
			To(MatchError(errTranslate))
	})

	DescribeTable(
		"Should translate the status that the server returns",
		func(ctx SpecContext, err error, expected OmegaMatcher) {
			exec = func(context.Context, *v1.Request) (*v1.Response, error) {
				return nil, err
			}
			Expect(client.Send(ctx, addr, &v1.Request{})).Error().To(expected)
		},
		Entry(
			"canceled",
			status.Error(codes.Canceled, ""),
			MatchError(context.Canceled),
		),
		Entry(
			"deadline exceeded",
			status.Error(codes.DeadlineExceeded, ""),
			MatchError(context.DeadlineExceeded),
		),
		Entry(
			"encoded error",
			status.Error(
				codes.Unknown,
				codec.Encode(errors.New("boom"), false).Error(),
			),
			MatchError("boom"),
		),
	)

	It("Should report the gRPC protocol", func() {
		Expect(client.Report()).To(HaveKeyWithValue("protocol", "grpc"))
	})
})

var _ = Describe("StreamClient", func() {
	var (
		addr   address.Address
		fake   *fakeStream
		client *StreamClient[*v1.Request, *v1.Request, *v1.Response, *v1.Response]
	)
	BeforeEach(func() {
		var pool *Pool
		addr = StartServer(func(_ grpc.ServiceRegistrar, p *Pool) { pool = p })
		fake = &fakeStream{ctx: context.Background(), recvErr: io.EOF}
		client = &StreamClient[*v1.Request, *v1.Request, *v1.Response, *v1.Response]{
			RequestTranslator:  identity[*v1.Request]{},
			ResponseTranslator: identity[*v1.Response]{},
			Pool:               pool,
			ServiceDesc:        &v1.TestStreamService_ServiceDesc,
			Errors:             codec,
			ClientFunc: func(
				context.Context,
				grpc.ClientConnInterface,
			) (GRPCClientStream[*v1.Request, *v1.Response], error) {
				return fake, nil
			},
		}
	})

	It("Should send requests and receive responses", func(ctx SpecContext) {
		fake.responses = []*v1.Response{{Id: 2}}
		stream := MustSucceed(client.Stream(ctx, addr))
		Expect(stream.Send(&v1.Request{Id: 1})).To(Succeed())
		Expect(fake.sent).To(HaveLen(1))
		Expect(MustSucceed(stream.Receive()).Id).To(Equal(int32(2)))
		Expect(stream.CloseSend()).To(Succeed())
		Expect(stream.Receive()).Error().To(MatchError(io.EOF))
	})

	It("Should not send after CloseSend", func(ctx SpecContext) {
		stream := MustSucceed(client.Stream(ctx, addr))
		Expect(stream.CloseSend()).To(Succeed())
		Expect(stream.Send(&v1.Request{})).To(MatchError(freighter.ErrStreamClosed))
	})

	It("Should return the error of the request translator", func(ctx SpecContext) {
		client.RequestTranslator = identity[*v1.Request]{fail: true}
		stream := MustSucceed(client.Stream(ctx, addr))
		Expect(stream.Send(&v1.Request{})).To(MatchError(errTranslate))
	})

	It("Should return the error of the stream constructor", func(ctx SpecContext) {
		client.ClientFunc = func(
			context.Context,
			grpc.ClientConnInterface,
		) (GRPCClientStream[*v1.Request, *v1.Response], error) {
			return nil, status.Error(codes.Canceled, "")
		}
		Expect(client.Stream(ctx, addr)).Error().To(MatchError(context.Canceled))
	})

	It("Should return the error of the header", func(ctx SpecContext) {
		fake.headerErr = status.Error(codes.DeadlineExceeded, "")
		Expect(client.Stream(ctx, addr)).Error().
			To(MatchError(context.DeadlineExceeded))
	})

	It("Should return the error that the server sends in the header", func(
		ctx SpecContext,
	) {
		fake.header = metadata.Pairs(
			"error",
			codec.Encode(errors.New("boom"), false).Error(),
		)
		Expect(client.Stream(ctx, addr)).Error().To(MatchError("boom"))
	})

	It("Should report the gRPC protocol", func() {
		Expect(client.Report()).To(HaveKeyWithValue("protocol", "grpc"))
	})
})
