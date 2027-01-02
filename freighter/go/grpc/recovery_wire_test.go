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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	"github.com/synnaxlabs/freighter/recovery"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/fault"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
)

// A negative request ID instructs the wire-test handlers to panic, exercising the
// recovery interceptors without a dedicated control channel.
const panicID = -1

var _ = Describe("Recovery (wire)", Ordered, Serial, func() {
	var (
		unaryClient  freighter.UnaryClient[testutil.Request, testutil.Response]
		streamClient freighter.StreamClient[testutil.Request, testutil.Response]
		addr         address.Address
	)

	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		ins := alamos.Instrumentation{}
		addr = StartServer(
			func(reg grpc.ServiceRegistrar, pool *Pool) {
				uServer := newUnaryServer()
				uServer.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						if req.ID == panicID {
							panic("boom in unary handler")
						}
						return testutil.Response(req), nil
					},
				)
				uServer.BindTo(reg)

				sServer := newStreamServer()
				sServer.BindHandler(func(
					ctx context.Context,
					server freighter.ServerStream[testutil.Request, testutil.Response],
				) error {
					req, err := server.Receive(ctx)
					if err != nil {
						return err
					}
					if req.ID == panicID {
						panic("boom in stream handler")
					}
					return server.Send(ctx,
						testutil.Response{ID: req.ID + 1, Message: req.Message},
					)
				})
				sServer.BindTo(reg)

				unaryClient = newUnaryClient(pool)
				streamClient = newStreamClient(pool)
			},
			grpc.ChainUnaryInterceptor(
				fgrpc.RecoveryUnaryServerInterceptor(ins, fault.Guard{}),
			),
			grpc.ChainStreamInterceptor(
				fgrpc.RecoveryStreamServerInterceptor(ins, fault.Guard{}),
			),
		)
	})

	It("should contain a unary handler panic and keep serving", func(ctx SpecContext) {
		By("surfacing the panic to the client as a generic error")
		Expect(unaryClient.Send(ctx, addr, testutil.Request{ID: panicID})).
			Error().To(MatchError(ContainSubstring(recovery.ErrPanic.Error())))

		By("continuing to serve subsequent requests")
		Expect(
			MustSucceed(
				unaryClient.Send(ctx, addr, testutil.Request{ID: 7, Message: "ok"}),
			),
		).
			To(Equal(testutil.Response{ID: 7, Message: "ok"}))
	})

	It("should contain a stream handler panic and keep serving", func(ctx SpecContext) {
		By("surfacing the panic on the panicking stream")
		panicStream := MustSucceed(streamClient.Stream(ctx, addr))
		Expect(panicStream.Send(ctx, testutil.Request{ID: panicID})).To(Succeed())
		Expect(panicStream.Receive(ctx)).
			Error().To(MatchError(ContainSubstring(recovery.ErrPanic.Error())))

		By("continuing to serve new streams")
		okStream := MustSucceed(streamClient.Stream(ctx, addr))
		Expect(okStream.Send(ctx, testutil.Request{ID: 5, Message: "ok"})).To(Succeed())
		Expect(MustSucceed(okStream.Receive(ctx))).
			To(Equal(testutil.Response{ID: 6, Message: "ok"}))
	})
})
