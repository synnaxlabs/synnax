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
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	grpcauth "github.com/synnaxlabs/synnax/pkg/transport/grpc/auth"
	grpcconnectivity "github.com/synnaxlabs/synnax/pkg/transport/grpc/connectivity"
	grpcframer "github.com/synnaxlabs/synnax/pkg/transport/grpc/framer"
	. "github.com/synnaxlabs/x/testutil"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

var _ = Describe("Message limits", func() {
	const (
		requestLimit = 1 << 20
		smallLimit   = 64 << 10
	)
	var conn *ggrpc.ClientConn

	BeforeEach(func(ctx SpecContext) {
		conn = connect(ctx, fgrpc.LimitMessages(requestLimit)...)
	})

	It("Should limit a login to 64 KiB", func(ctx SpecContext) {
		client := grpcauth.NewAuthSessionCreateServiceClient(conn)
		send := func(size int) codes.Code {
			_, err := client.Exec(ctx, &grpcauth.SessionCreateRequest{
				Proof: &grpcauth.Proof{Username: strings.Repeat("a", size)},
			})
			return status.Code(err)
		}
		Expect(send(smallLimit - 16)).ToNot(Equal(codes.ResourceExhausted))
		Expect(send(smallLimit)).To(Equal(codes.ResourceExhausted))
	})

	It("Should limit a connectivity check to 64 KiB", func(ctx SpecContext) {
		client := grpcconnectivity.NewConnectivityServiceClient(conn)
		send := func(size int) error {
			_, err := client.Exec(ctx, &grpcconnectivity.CheckRequest{
				ReplayableHash: strings.Repeat("a", size),
			})
			return err
		}
		Expect(send(smallLimit - 16)).To(Succeed())
		Expect(status.Code(send(smallLimit))).To(Equal(codes.ResourceExhausted))
	})

	Describe("Frame writer", func() {
		// send opens a stream, sends req, and returns the error of the stream.
		send := func(ctx SpecContext, req *grpcframer.WriterRequest) error {
			GinkgoHelper()
			stream := MustSucceed(grpcframer.NewFrameWriterServiceClient(conn).Exec(
				metadata.AppendToOutgoingContext(
					ctx,
					"authorization", "Bearer "+rootToken,
				),
			))
			Expect(stream.Send(req)).To(Succeed())
			_, err := stream.Recv()
			return err
		}

		It("Should limit a request without its buffer", func(ctx SpecContext) {
			Expect(status.Code(send(ctx, &grpcframer.WriterRequest{
				Config: &grpcframer.WriterConfig{
					Keys: slices.Repeat([]uint32{1}, requestLimit),
				},
			}))).To(Equal(codes.ResourceExhausted))
		})

		It("Should not count the buffer of a request", func(ctx SpecContext) {
			// The codec gets the buffer, and refuses it because no open came before it.
			Expect(send(ctx, &grpcframer.WriterRequest{
				Buffer: make([]byte, 2*requestLimit),
			})).To(MatchError(ContainSubstring("before the codec had keys")))
		})
	})
})
