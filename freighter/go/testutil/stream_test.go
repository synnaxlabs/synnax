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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Stream", Ordered, Serial, func() {
	var (
		server *testutil.StreamServer[testutil.Request, testutil.Response]
		client *testutil.StreamClient[testutil.Request, testutil.Response]
	)

	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		server, client = testutil.NewStreamPair[testutil.Request, testutil.Response](
			11,
			11,
		)
	})

	testutil.StreamSuite(func() (
		freighter.StreamServer[testutil.Request, testutil.Response],
		freighter.StreamClient[testutil.Request, testutil.Response],
		address.Address,
	) {
		return server, client, "localhost:0"
	})

	It("Should release the handler when the client stops receiving", func(
		ctx SpecContext,
	) {
		ShouldNotLeakGoroutines()
		abandoned, dialer := testutil.NewStreamPair[testutil.Request, testutil.Response](
			1,
			1,
		)
		returned := make(chan struct{})
		abandoned.BindHandler(func(
			ctx context.Context,
			stream freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			defer close(returned)
			if err := stream.Send(ctx, testutil.Response{ID: 1}); err != nil {
				return err
			}
			return stream.Send(ctx, testutil.Response{ID: 2})
		})
		streamCtx, cancel := context.WithCancel(ctx)
		stream := MustSucceed(dialer.Stream(streamCtx, "localhost:0"))
		Expect(stream.Receive(ctx)).To(Equal(testutil.Response{ID: 1}))
		// The client leaves the second response in the buffer, so the closing error the
		// handler emits on return has nowhere to go until the client cancels.
		Eventually(returned).Should(BeClosed())
		cancel()
	})

	It("Should allow Send while Receive observes the closing error", func(
		ctx SpecContext,
	) {
		ShouldNotLeakGoroutines()
		failing, dialer := testutil.NewStreamPair[testutil.Request, testutil.Response]()
		failing.BindHandler(func(
			context.Context,
			freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			return errors.New("handler failed")
		})
		for range 50 {
			stream := MustSucceed(dialer.Stream(ctx, "localhost:0"))
			sent := make(chan error, 1)
			go func() {
				for {
					if err := stream.Send(ctx, testutil.Request{ID: 1}); err != nil {
						sent <- err
						return
					}
				}
			}()
			Expect(stream.Receive(ctx)).Error().To(MatchError("handler failed"))
			Eventually(sent).Should(Receive(MatchError(io.EOF)))
		}
	})

	It("Should pass the context from server middleware to the handler", func(
		ctx SpecContext,
	) {
		type key struct{}
		srv, dialer := testutil.NewStreamPair[testutil.Request, testutil.Response]()
		srv.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			ctx.Context = context.WithValue(ctx.Context, key{}, "value")
			return next(ctx)
		}))
		values := make(chan any, 1)
		srv.BindHandler(func(
			ctx context.Context,
			_ freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			values <- ctx.Value(key{})
			return nil
		})
		stream := MustSucceed(dialer.Stream(ctx, "localhost:0"))
		Eventually(values).Should(Receive(Equal("value")))
		Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
	})

	It("Should unblock a parked handler and tell the peer why when middleware cancels",
		func(ctx SpecContext) {
			srv, dialer := testutil.NewStreamPair[testutil.Request, testutil.Response]()
			errEnded := errors.New("session ended")
			endSession := make(chan struct{})
			srv.Use(testutil.CancelOnClose(endSession, errEnded))
			handlerEntered := make(chan error, 1)
			received := make(chan error, 1)
			srv.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				handlerEntered <- ctx.Err()
				_, err := stream.Receive(ctx)
				received <- err
				return err
			})
			stream := MustSucceed(dialer.Stream(ctx, "localhost:0"))
			Eventually(handlerEntered).Should(Receive(BeNil()))
			Consistently(received).ShouldNot(Receive())
			close(endSession)
			Eventually(received).Should(Receive(MatchError(context.Canceled)))
			Expect(stream.Receive(ctx)).Error().
				To(MatchError(ContainSubstring("session ended")))
		},
	)
})

// Go picks at random between the ready cases of a select, so a cancelled context and
// a ready channel case each win about half the time. Repeat the race so a regression
// cannot pass by luck.
const cancelRaceAttempts = 50

var _ = Describe("Context cancellation", func() {
	// openBlocked dials a stream whose handler parks until the stream context is
	// cancelled, so the spec drives every transition itself.
	openBlocked := func(
		ctx SpecContext,
		buffers ...int,
	) (freighter.ClientStream[testutil.Request, testutil.Response], context.CancelFunc) {
		GinkgoHelper()
		server, client := testutil.NewStreamPair[testutil.Request, testutil.Response](
			buffers...,
		)
		server.BindHandler(func(
			handlerCtx context.Context,
			_ freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			<-handlerCtx.Done()
			return nil
		})
		streamCtx, cancel := context.WithCancel(ctx)
		return MustSucceed(client.Stream(streamCtx, "localhost:0")), cancel
	}

	It(
		"Should return the context error from Receive instead of a buffered response",
		func(
			ctx SpecContext,
		) {
			receiveAfterCancel := func() {
				GinkgoHelper()
				server, client := testutil.NewStreamPair[testutil.Request, testutil.Response](
					1,
					1,
				)
				buffered := make(chan struct{})
				server.BindHandler(func(
					handlerCtx context.Context,
					stream freighter.ServerStream[testutil.Request, testutil.Response],
				) error {
					defer GinkgoRecover()
					Expect(stream.Send(ctx, testutil.Response{ID: 1})).To(Succeed())
					close(buffered)
					<-handlerCtx.Done()
					return nil
				})
				streamCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				stream := MustSucceed(client.Stream(streamCtx, "localhost:0"))
				// Send returns once the response sits in the buffer, so the buffered
				// response and the cancellation are both ready when Receive runs.
				Eventually(buffered).Should(BeClosed())
				cancel()
				Expect(stream.Receive(ctx)).Error().To(MatchError(context.Canceled))
			}
			for range cancelRaceAttempts {
				receiveAfterCancel()
			}
		},
	)

	It(
		"Should return the context error from Send instead of buffering the request",
		func(
			ctx SpecContext,
		) {
			for range cancelRaceAttempts {
				stream, cancel := openBlocked(ctx, 1, 1)
				cancel()
				Expect(
					stream.Send(ctx, testutil.Request{ID: 1}),
				).To(MatchError(context.Canceled))
			}
		},
	)

	It("Should return from CloseSend when the request buffer is full", func(
		ctx SpecContext,
	) {
		stream, cancel := openBlocked(ctx, 1, 1)
		Expect(stream.Send(ctx, testutil.Request{ID: 1})).To(Succeed())
		cancel()
		closed := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(closed)
			Expect(stream.CloseSend()).To(Succeed())
		}()
		Eventually(closed).Should(BeClosed())
	})
})

var _ = Describe("Receive", func() {
	type (
		rq = testutil.Request
		rs = testutil.Response
	)
	type streams struct {
		client *testutil.ClientStream[rq, rs]
		server *testutil.ServerStream[rq, rs]
	}

	It("Should return the context error when the context is already done", func(
		ctx SpecContext,
	) {
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		client, server := testutil.NewStreams[rq, rs](cancelCtx)
		Expect(server.Receive(ctx)).Error().To(MatchError(context.Canceled))
		Expect(client.Receive(ctx)).Error().To(MatchError(context.Canceled))
	})

	It("Should return the context error when the context ends while waiting", func(
		ctx SpecContext,
	) {
		cancelCtx, cancel := context.WithCancel(ctx)
		client, _ := testutil.NewStreams[rq, rs](cancelCtx)
		errs := make(chan error, 1)
		go func() {
			_, err := client.Receive(ctx)
			errs <- err
		}()
		Consistently(errs).WithTimeout(20 * time.Millisecond).ShouldNot(Receive())
		cancel()
		Eventually(errs).Should(Receive(MatchError(context.Canceled)))
	})

	Describe("Context of one call", func() {
		type call func(context.Context, streams) error
		var (
			serverSend call = func(ctx context.Context, s streams) error {
				return s.server.Send(ctx, rs{})
			}
			serverReceive call = func(ctx context.Context, s streams) error {
				_, err := s.server.Receive(ctx)
				return err
			}
			clientSend call = func(ctx context.Context, s streams) error {
				return s.client.Send(ctx, rq{})
			}
			clientReceive call = func(ctx context.Context, s streams) error {
				_, err := s.client.Receive(ctx)
				return err
			}
			entries = []TableEntry{
				Entry("server send", serverSend),
				Entry("server receive", serverReceive),
				Entry("client send", clientSend),
				Entry("client receive", clientReceive),
			}
		)
		DescribeTable(
			"Should fail a call whose context is done, and keep the stream open",
			func(ctx SpecContext, c call) {
				client, server := testutil.NewStreams[rq, rs](ctx, 1)
				callCtx, cancel := context.WithCancel(ctx)
				cancel()
				Expect(c(callCtx, streams{client: client, server: server})).
					To(MatchError(context.Canceled))
				Expect(client.Send(ctx, rq{ID: 1})).To(Succeed())
				Expect(server.Receive(ctx)).To(Equal(rq{ID: 1}))
			},
			entries,
		)
		DescribeTable("Should unblock a call when its context ends",
			func(ctx SpecContext, c call) {
				client, server := testutil.NewStreams[rq, rs](ctx, 0)
				callCtx, cancel := context.WithCancel(ctx)
				errs := make(chan error, 1)
				go func() {
					errs <- c(callCtx, streams{client: client, server: server})
				}()
				Consistently(errs).WithTimeout(20 * time.Millisecond).
					ShouldNot(Receive())
				cancel()
				Eventually(errs).Should(Receive(MatchError(context.Canceled)))
			},
			entries,
		)
	})

	It("Should return the same error on every Receive after the first", func(
		ctx SpecContext,
	) {
		client, server := testutil.NewStreams[rq, rs](ctx)
		Expect(client.CloseSend()).To(Succeed())
		Expect(server.Receive(ctx)).Error().To(MatchError(io.EOF))
		Expect(server.Receive(ctx)).Error().To(MatchError(io.EOF))
	})

	It("Should return ErrStreamClosed after the handler returns", func(
		ctx SpecContext,
	) {
		server, client := testutil.NewStreamPair[rq, rs]()
		handled := make(chan freighter.ServerStream[rq, rs], 1)
		server.BindHandler(func(
			_ context.Context,
			stream freighter.ServerStream[rq, rs],
		) error {
			handled <- stream
			return nil
		})
		stream := MustSucceed(client.Stream(ctx, "localhost:0"))
		Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
		Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
		var handlerStream freighter.ServerStream[rq, rs]
		Eventually(handled).Should(Receive(&handlerStream))
		Expect(handlerStream.Receive(ctx)).Error().
			To(MatchError(freighter.ErrStreamClosed))
	})
})
