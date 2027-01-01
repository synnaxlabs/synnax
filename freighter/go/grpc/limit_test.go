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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	v1 "github.com/synnaxlabs/freighter/grpc/testutil/v1"
	"github.com/synnaxlabs/freighter/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

// smallRequest is a request with a limit of 256 bytes.
type smallRequest struct{ *v1.Request }

var _ fgrpc.SmallMessage = smallRequest{}

func (smallRequest) MessageSizeLimit() int { return 256 }

// bulkRequest is a request whose message string is its bulk field.
type bulkRequest struct{ *v1.Request }

var _ fgrpc.BulkMessage = bulkRequest{}

func (bulkRequest) BulkField() protowire.Number { return 2 }

var _ = Describe("LimitMessages", func() {
	const limit = 1 << 10
	options := func() []grpc.ServerOption {
		return append(fgrpc.LimitMessages(limit), grpc.MaxRecvMsgSize(4*limit))
	}
	connect := func(bind func(grpc.ServiceRegistrar)) *grpc.ClientConn {
		GinkgoHelper()
		var pool *Pool
		addr := StartServer(func(reg grpc.ServiceRegistrar, p *Pool) {
			bind(reg)
			pool = p
		}, options()...)
		return MustSucceed(pool.Acquire(addr))
	}
	// request returns an encoded request of size bytes. The size must be from 131 to
	// 16386, where the header of the string has 3 bytes.
	request := func(size int) []byte {
		b := protowire.AppendTag(nil, 2, protowire.BytesType)
		return protowire.AppendString(b, strings.Repeat("a", size-3))
	}
	tooLarge := func(err error) {
		GinkgoHelper()
		Expect(status.Code(err)).To(Equal(codes.ResourceExhausted))
		Expect(err).To(MatchError(ContainSubstring(
			"received message larger than max (1025 vs. 1024)",
		)))
	}

	It("Should limit the request of a unary server", func(ctx SpecContext) {
		received := make(chan int, 2)
		conn := connect(func(reg grpc.ServiceRegistrar) {
			server := newUnaryServer()
			server.BindHandler(func(
				_ context.Context,
				req testutil.Request,
			) (testutil.Response, error) {
				received <- len(req.Message)
				return testutil.Response{}, nil
			})
			server.BindTo(reg)
		})
		send := func(size int) error {
			return conn.Invoke(
				ctx,
				v1.TestUnaryService_Exec_FullMethodName,
				request(size),
				nil,
				grpc.ForceCodecV2(rawCodec{}),
			)
		}
		Expect(send(limit)).To(Succeed())
		Expect(received).To(Receive(Equal(limit - 3)))
		tooLarge(send(limit + 1))
		Expect(received).ToNot(Receive())
	})

	It("Should limit the decompressed size of a request", func(ctx SpecContext) {
		conn := connect(func(reg grpc.ServiceRegistrar) {
			server := newUnaryServer()
			server.BindHandler(func(
				context.Context,
				testutil.Request,
			) (testutil.Response, error) {
				return testutil.Response{}, nil
			})
			server.BindTo(reg)
		})
		send := func(size int) error {
			return conn.Invoke(
				ctx,
				v1.TestUnaryService_Exec_FullMethodName,
				request(size),
				nil,
				grpc.ForceCodecV2(rawCodec{}),
				grpc.UseCompressor(gzip.Name),
			)
		}
		Expect(send(limit)).To(Succeed())
		tooLarge(send(limit + 1))
	})

	It("Should limit each request of a stream server", func(ctx SpecContext) {
		conn := connect(func(reg grpc.ServiceRegistrar) {
			server := newStreamServer()
			server.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				for {
					req, err := stream.Receive(ctx)
					if err != nil {
						return err
					}
					if err = stream.Send(ctx, testutil.Response(req)); err != nil {
						return err
					}
				}
			})
			server.BindTo(reg)
		})
		stream := MustSucceed(v1.NewTestStreamServiceClient(conn).Exec(ctx))
		send := func(size int) {
			GinkgoHelper()
			Expect(stream.Send(
				&v1.Request{Message: strings.Repeat("a", size-3)},
			)).To(Succeed())
		}
		send(limit)
		Expect(MustSucceed(stream.Recv()).Message).To(HaveLen(limit - 3))
		send(limit + 1)
		_, err := stream.Recv()
		tooLarge(err)
	})

	DescribeTable("Should apply the limit that a message sets", func(
		ctx SpecContext, target any, req []byte, code codes.Code,
	) {
		conn := connect(func(reg grpc.ServiceRegistrar) {
			reg.RegisterService(&grpc.ServiceDesc{
				ServiceName: "test",
				HandlerType: (*any)(nil),
				// Without a flag, gRPC takes the method as unary and calls no stream
				// interceptor.
				Streams: []grpc.StreamDesc{{
					StreamName:    "Exec",
					ServerStreams: true,
					Handler: func(_ any, stream grpc.ServerStream) error {
						if err := stream.RecvMsg(target); err != nil {
							return err
						}
						return stream.SendMsg(&v1.Response{})
					},
				}},
			}, struct{}{})
		})
		err := conn.Invoke(ctx, "/test/Exec", req, nil, grpc.ForceCodecV2(rawCodec{}))
		Expect(status.Code(err)).To(Equal(code))
	},
		Entry("a small message at its limit",
			smallRequest{new(v1.Request)}, request(256), codes.OK),
		Entry("a small message over its limit",
			smallRequest{new(v1.Request)}, request(257), codes.ResourceExhausted),
		Entry("a bulk field over the limit",
			bulkRequest{new(v1.Request)}, request(2*limit), codes.OK),
		Entry("a bulk field over the largest message",
			bulkRequest{new(v1.Request)}, request(4*limit+1), codes.ResourceExhausted),
		Entry("other fields over the limit beside a bulk field",
			bulkRequest{new(v1.Request)},
			append(
				request(2*limit),
				[]byte(strings.Repeat("\x08\x01", limit/2+1))...,
			),
			codes.ResourceExhausted),
		Entry("a bulk message that ends in a tag",
			bulkRequest{new(v1.Request)},
			append(request(2*limit), 0x80), codes.Internal),
		Entry("a bulk message that ends in a bulk field",
			bulkRequest{new(v1.Request)},
			append(request(2*limit), 0x12, 0x05), codes.Internal),
		Entry("a bulk message that ends in another field",
			bulkRequest{new(v1.Request)},
			append(request(2*limit), 0x08), codes.Internal),
	)
})
