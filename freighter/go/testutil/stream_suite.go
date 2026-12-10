// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"io"
	"sync/atomic"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

type streamDeps = func() (
	freighter.StreamServer[Request, Response],
	freighter.StreamClient[Request, Response],
	address.Address,
)

type streamSpec = func(ctx ginkgo.SpecContext)

func StreamSuite(deps streamDeps) {
	ginkgo.Describe("Normal Operation", func() { normalStreamSpecs(deps) })
	ginkgo.Describe("Error Handling", func() { streamErrorSpecs(deps) })
	ginkgo.Describe("Middleware", func() { streamMiddlewareSpecs(deps) })
}

func normalStreamSpecs(deps streamDeps) {
	ginkgo.It(
		"Should exchange messages between a client and a server",
		exchangeEchoMessages(deps),
	)
	ginkgo.It(
		"Should allow the server to continue sending messages after CloseSend is called",
		sendAfterCloseSend(deps),
	)
	ginkgo.It(
		"Should exchange messages in excess of the write deadline",
		exchangeBeyondWriteDeadline(deps),
	)
}

func exchangeEchoMessages(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		closed := make(chan struct{})

		server.BindHandler(
			func(ctx context.Context, server freighter.ServerStream[Request, Response]) error {
				defer ginkgo.GinkgoRecover()
				defer close(closed)
				for {
					req, err := server.Receive()
					if err != nil {
						ginkgo.By(
							"Receiving a transport EOF error from the client",
						)
						gomega.Expect(err).To(gomega.MatchError(io.EOF))
						return err
					}
					if err := server.Send(
						Response{ID: req.ID + 1, Message: req.Message},
					); err != nil {
						return err
					}
				}
			},
		)

		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		ginkgo.By("Opening the stream to the target without error")
		stream := xtestutil.MustSucceed(client.Stream(cancelCtx, addr))

		ginkgo.By("Exchanging ten echo messages")
		for i := range 10 {
			gomega.Expect(stream.Send(Request{ID: i, Message: "Hello"})).
				To(gomega.Succeed())
			msg := xtestutil.MustSucceed(stream.Receive())
			gomega.Expect(msg.ID).To(gomega.Equal(i + 1))
			gomega.Expect(msg.Message).To(gomega.Equal("Hello"))
		}

		ginkgo.By(
			"Successfully letting the server know we're done sending messages",
		)
		gomega.Expect(stream.CloseSend()).To(gomega.Succeed())

		ginkgo.By("Receiving a io.EOF error from the server")
		gomega.Expect(stream.Receive()).
			Error().
			To(gomega.MatchError(io.EOF))
		gomega.Eventually(closed).Should(gomega.BeClosed())
	}
}

func sendAfterCloseSend(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		serverClosed := make(chan struct{})
		server.BindHandler(
			func(ctx context.Context, server freighter.ServerStream[Request, Response]) error {
				defer ginkgo.GinkgoRecover()
				defer close(serverClosed)
				gomega.Expect(server.Receive()).
					Error().
					To(gomega.MatchError(io.EOF))
				gomega.Expect(server.Send(Response{ID: 1, Message: "Hello"})).
					To(gomega.Succeed())
				return nil
			},
		)
		stream := xtestutil.MustSucceed(client.Stream(ctx, addr))
		gomega.Expect(stream.CloseSend()).To(gomega.Succeed())
		msg := xtestutil.MustSucceed(stream.Receive())
		gomega.Expect(msg.ID).To(gomega.Equal(1))
		gomega.Expect(msg.Message).To(gomega.Equal("Hello"))
		gomega.Expect(stream.Receive()).
			Error().
			To(gomega.MatchError(io.EOF))
		gomega.Eventually(serverClosed).Should(gomega.BeClosed())
	}
}

func exchangeBeyondWriteDeadline(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		serverClosed := make(chan struct{})
		server.BindHandler(
			func(ctx context.Context, server freighter.ServerStream[Request, Response]) error {
				defer ginkgo.GinkgoRecover()
				defer close(serverClosed)
				for {
					req, err := server.Receive()
					if err != nil {
						return err
					}
					time.Sleep(WriteDeadline * 5)
					if err := server.Send(
						Response{ID: req.ID + 1, Message: req.Message},
					); err != nil {
						return err
					}
				}
			},
		)

		stream := xtestutil.MustSucceed(client.Stream(ctx, addr))
		gomega.Expect(stream.Send(Request{ID: 1, Message: "Hello"})).
			To(gomega.Succeed())
		msg := xtestutil.MustSucceed(stream.Receive())
		gomega.Expect(msg.ID).To(gomega.Equal(2))
		gomega.Expect(msg.Message).To(gomega.Equal("Hello"))
		time.Sleep(WriteDeadline * 2)
		gomega.Expect(stream.Send(Request{ID: 1, Message: "Hello"})).
			To(gomega.Succeed())
		msg = xtestutil.MustSucceed(stream.Receive())
		gomega.Expect(msg.ID).To(gomega.Equal(2))
		gomega.Expect(msg.Message).To(gomega.Equal("Hello"))
		gomega.Expect(stream.CloseSend()).To(gomega.Succeed())
		gomega.Eventually(serverClosed).Should(gomega.BeClosed())
	}
}

func streamErrorSpecs(deps streamDeps) {
	ginkgo.Describe("Stream returns a non-nil error", func() {
		ginkgo.It("Should send the error to the client", sendHandlerError(deps))
		ginkgo.Specify(
			"If the client calls Send, it should return an EOF error",
			sendAfterHandlerError(deps),
		)
	})
	ginkgo.Describe("StreamClient cancels the context", func() {
		ginkgo.It(
			"Should propagate the context cancellation to both the server and the client",
			propagateCancellation(deps),
		)
	})
	ginkgo.Describe(
		"StreamClient attempts to send a message after calling close send",
		func() {
			ginkgo.It("Should return a StreamClosed error", sendAfterClientClose(deps))
		},
	)
	ginkgo.Describe(
		"StreamClient attempts to send a message after the server closes",
		func() {
			ginkgo.It("Should return a EOF error", sendAfterServerClose(deps))
		},
	)
}

// openFailedStream opens a stream to a handler that fails after its first receive, and
// checks that the client receives the error. The returned channel closes when the
// handler exits.
func openFailedStream(
	ctx context.Context,
	deps streamDeps,
) (freighter.ClientStream[Request, Response], <-chan struct{}) {
	ginkgo.GinkgoHelper()
	server, client, addr := deps()
	serverClosed := make(chan struct{})
	server.BindHandler(
		func(ctx context.Context, server freighter.ServerStream[Request, Response]) error {
			defer ginkgo.GinkgoRecover()
			defer close(serverClosed)
			gomega.Expect(server.Receive()).
				Error().
				ToNot(gomega.HaveOccurred())
			return errors.New("zero is not allowed!")
		},
	)
	stream := xtestutil.MustSucceed(client.Stream(ctx, addr))
	gomega.Expect(stream.Send(Request{ID: 0, Message: "Hello"})).
		To(gomega.Succeed())
	gomega.Expect(stream.Receive()).
		Error().
		To(gomega.MatchError(gomega.ContainSubstring("zero is not allowed!")))
	return stream, serverClosed
}

func sendHandlerError(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		_, serverClosed := openFailedStream(ctx, deps)
		gomega.Eventually(serverClosed).Should(gomega.BeClosed())
	}
}

func sendAfterHandlerError(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		stream, serverClosed := openFailedStream(ctx, deps)
		gomega.Expect(stream.Send(Request{ID: 0, Message: "Hello"})).
			To(gomega.MatchError(io.EOF))
		gomega.Eventually(serverClosed).Should(gomega.BeClosed())
	}
}

func propagateCancellation(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		serverClosed := bindReceiveError(server, context.Canceled)
		cancelCtx, cancel := context.WithCancel(ctx)
		stream := xtestutil.MustSucceed(client.Stream(cancelCtx, addr))
		cancel()
		gomega.Expect(stream.Receive()).
			Error().
			To(gomega.MatchError(context.Canceled))
		gomega.Eventually(serverClosed).Should(gomega.BeClosed())
	}
}

// bindReceiveError binds a handler that expects its first receive to fail with err,
// then returns. The returned channel closes when the handler exits.
func bindReceiveError(
	server freighter.StreamServer[Request, Response],
	err error,
) <-chan struct{} {
	closed := make(chan struct{})
	server.BindHandler(
		func(_ context.Context, server freighter.ServerStream[Request, Response]) error {
			defer close(closed)
			defer ginkgo.GinkgoRecover()
			gomega.Expect(server.Receive()).Error().To(gomega.MatchError(err))
			return nil
		},
	)
	return closed
}

func sendAfterClientClose(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		serverClosed := bindReceiveError(server, io.EOF)

		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		stream := xtestutil.MustSucceed(client.Stream(cancelCtx, addr))
		gomega.Expect(stream.CloseSend()).To(gomega.Succeed())
		gomega.Expect(stream.Send(Request{ID: 0, Message: "Hello"})).
			To(gomega.MatchError(freighter.ErrStreamClosed))
		gomega.Expect(stream.Receive()).
			Error().
			To(gomega.MatchError(io.EOF))
		gomega.Eventually(serverClosed).Should(gomega.BeClosed())
	}
}

func sendAfterServerClose(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		serverClosed := make(chan struct{})
		server.BindHandler(
			func(ctx context.Context, server freighter.ServerStream[Request, Response]) error {
				defer close(serverClosed)
				for i := range 10 {
					req := xtestutil.MustSucceed(server.Receive())
					gomega.Expect(server.Send(Response{
						ID:      req.ID + i,
						Message: req.Message,
					})).To(gomega.Succeed())
				}
				return nil
			},
		)
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream := xtestutil.MustSucceed(client.Stream(cancelCtx, addr))
		gomega.Eventually(func(g gomega.Gomega) {
			g.Expect(stream.Send(Request{ID: 0, Message: "Hello"})).
				To(gomega.MatchError(io.EOF))
		}).WithPolling(10 * time.Millisecond).Should(gomega.Succeed())
		gomega.Eventually(serverClosed).Should(gomega.BeClosed())
	}
}

func streamMiddlewareSpecs(deps streamDeps) {
	// Runs first, as a server middleware that a later spec adds outlives that spec.
	ginkgo.It(
		"Should let a client middleware set a param for the server",
		passClientParamToStreamServer(deps),
	)
	ginkgo.It(
		"Should correctly execute a middleware in the chain",
		executeMiddleware(deps),
	)
	ginkgo.It(
		"Should correctly propagate an error that arises in a middleware",
		propagateMiddlewareError(deps),
	)
	ginkgo.It(
		"Should return the error when a middleware rejects with a zero context",
		rejectWithZeroContext(deps),
	)
}

func passClientParamToStreamServer(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		var (
			clientCtx freighter.Context
			// the client outlives this spec, so the middleware must stop setting
			setting atomic.Bool
		)
		setting.Store(true)
		ginkgo.DeferCleanup(func() { setting.Store(false) })
		client.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			if !setting.Load() {
				return next(ctx)
			}
			clientCtx = ctx
			ctx.Set(clientParam, "abc")
			return next(ctx)
		}))
		server.BindHandler(func(
			ctx context.Context,
			stream freighter.ServerStream[Request, Response],
		) error {
			return stream.Send(
				Response{Message: getParam(freighter.MDFromContext(ctx))},
			)
		})
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream := xtestutil.MustSucceed(client.Stream(cancelCtx, addr))
		gomega.Expect(stream.Receive()).To(gomega.Equal(Response{Message: "abc"}))
		gomega.Expect(stream.CloseSend()).To(gomega.Succeed())
		gomega.Expect(clientCtx.Role).To(gomega.Equal(freighter.RoleClient))
		gomega.Expect(clientCtx.Variant).To(gomega.Equal(freighter.VariantStream))
	}
}

func executeMiddleware(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		serverClosed := bindReceiveError(server, io.EOF)
		c := 0
		server.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			c++
			oMd, err := next(ctx)
			c++
			return oMd, err
		}))
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream := xtestutil.MustSucceed(client.Stream(cancelCtx, addr))
		gomega.Expect(stream.CloseSend()).To(gomega.Succeed())
		gomega.Expect(stream.Receive()).
			Error().
			To(gomega.MatchError(io.EOF))
		gomega.Eventually(serverClosed).Should(gomega.BeClosed())
		gomega.Expect(c).To(gomega.Equal(2))
	}
}

func propagateMiddlewareError(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		bindReceiveError(server, io.EOF)
		server.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			return ctx, errors.New("middleware error")
		}))
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		gomega.Expect(client.Stream(cancelCtx, addr)).
			Error().
			To(gomega.MatchError(gomega.ContainSubstring("middleware error")))
	}
}

func rejectWithZeroContext(deps streamDeps) streamSpec {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		server.BindHandler(
			func(context.Context, freighter.ServerStream[Request, Response]) error {
				return nil
			},
		)
		// the server outlives this spec, so the middleware must stop rejecting
		var rejecting atomic.Bool
		rejecting.Store(true)
		ginkgo.DeferCleanup(func() { rejecting.Store(false) })
		server.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			if !rejecting.Load() {
				return next(ctx)
			}
			return freighter.Context{}, errors.New("middleware error")
		}))
		cancelCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		gomega.Expect(client.Stream(cancelCtx, addr)).
			Error().
			To(gomega.MatchError(gomega.ContainSubstring("middleware error")))
	}
}
