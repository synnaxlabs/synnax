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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	v1 "github.com/synnaxlabs/freighter/grpc/v1"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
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

func newUnaryClient(pool *fgrpc.Pool) *fgrpc.UnaryClient[
	testutil.Request, *v1.Request,
	testutil.Response, *v1.Response,
] {
	return &fgrpc.UnaryClient[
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
		addr = StartServer(func(reg grpc.ServiceRegistrar, pool *fgrpc.Pool) {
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
