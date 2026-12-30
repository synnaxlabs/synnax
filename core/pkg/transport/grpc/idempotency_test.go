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
	"net"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc"
	grpcauth "github.com/synnaxlabs/synnax/pkg/transport/grpc/auth"
	grpcframer "github.com/synnaxlabs/synnax/pkg/transport/grpc/framer"
	. "github.com/synnaxlabs/x/testutil"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

var _ = Describe("Idempotency keys", func() {
	var conn *ggrpc.ClientConn

	BeforeEach(func(ctx SpecContext) {
		lis := MustSucceed(new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0"))
		server := ggrpc.NewServer()
		fgrpc.CompoundBindableTransport(grpc.Bind(apiLayer, 1<<20)).BindTo(server)
		served := make(chan error, 1)
		go func() { served <- server.Serve(lis) }()
		DeferCleanup(func() {
			server.Stop()
			Eventually(served).Should(Receive(BeNil()))
		})
		conn = MustSucceed(ggrpc.NewClient(
			lis.Addr().String(),
			ggrpc.WithTransportCredentials(insecure.NewCredentials()),
		))
		DeferCleanup(conn.Close)
	})

	keyed := func(ctx context.Context) context.Context {
		return metadata.AppendToOutgoingContext(
			ctx,
			"authorization", "Bearer "+rootToken,
			"idempotency-key", `"key"`,
		)
	}

	It("Should reject a key on a unary route that is not a create", func(
		ctx SpecContext,
	) {
		client := grpcauth.NewAuthAPIKeyRetrieveServiceClient(conn)
		Expect(client.Exec(keyed(ctx), &grpcauth.APIKeyRetrieveRequest{})).Error().
			To(MatchError(ContainSubstring("does not accept an Idempotency-Key")))
	})

	It("Should reject a key on a stream", func(ctx SpecContext) {
		client := grpcframer.NewFrameStreamerServiceClient(conn)
		stream := MustSucceed(client.Exec(keyed(ctx)))
		Expect(stream.Recv()).Error().
			To(MatchError(ContainSubstring("does not accept an Idempotency-Key")))
	})
})
