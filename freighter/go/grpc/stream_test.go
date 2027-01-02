// Copyright 2027 Synnax Labs, Inc.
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
	"io"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gleak"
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
	"google.golang.org/grpc/metadata"
)

type streamServer struct {
	fgrpc.StreamServerCore[
		testutil.Request, *v1.Request,
		testutil.Response, *v1.Response,
	]
}

func (s *streamServer) Exec(
	stream v1.TestStreamService_ExecServer,
) error {
	return s.Handler(stream.Context(), stream)
}

func (s *streamServer) BindTo(reg grpc.ServiceRegistrar) {
	v1.RegisterTestStreamServiceServer(reg, s)
}

func newStreamServer() *streamServer {
	return &streamServer{
		RequestTranslator:  requestBackwardTranslator{},
		ResponseTranslator: responseForwardTranslator{},
		ServiceDesc:        &v1.TestStreamService_ServiceDesc,
		Errors:             errorCodec(),
		Internal:           true,
	}
}

func newStreamClient(pool *Pool) *StreamClient[
	testutil.Request, *v1.Request,
	testutil.Response, *v1.Response,
] {
	return &StreamClient[
		testutil.Request, *v1.Request,
		testutil.Response, *v1.Response,
	]{
		RequestTranslator:  requestTranslator{},
		ResponseTranslator: responseTranslator{},
		Pool:               pool,
		ServiceDesc:        &v1.TestStreamService_ServiceDesc,
		Errors:             errorCodec(),
		ClientFunc: func(
			ctx context.Context,
			conn grpc.ClientConnInterface,
		) (GRPCClientStream[*v1.Request, *v1.Response], error) {
			return v1.NewTestStreamServiceClient(conn).Exec(ctx)
		},
	}
}

func startPair() (
	freighter.StreamServer[testutil.Request, testutil.Response],
	freighter.StreamClient[testutil.Request, testutil.Response],
	address.Address,
) {
	GinkgoHelper()
	var (
		server freighter.StreamServer[testutil.Request, testutil.Response]
		client freighter.StreamClient[testutil.Request, testutil.Response]
	)
	addr := StartServer(func(reg grpc.ServiceRegistrar, pool *Pool) {
		sServer := newStreamServer()
		sServer.BindTo(reg)
		server = &sServer.StreamServerCore

		client = newStreamClient(pool)
	})
	return server, client, addr
}

type serverStream = freighter.ServerStream[testutil.Request, testutil.Response]

// heldStream is a discardStream whose Send and Recv close entered, then block until
// release closes. It takes one call.
type heldStream struct {
	discardStream
	entered, release chan struct{}
}

func (s heldStream) Send(*v1.Response) error {
	close(s.entered)
	<-s.release
	return nil
}

func (s heldStream) Recv() (*v1.Request, error) {
	close(s.entered)
	<-s.release
	return nil, io.EOF
}

// headerlessStream is a discardStream that calls leave and fails when the server sends
// its header.
type headerlessStream struct {
	discardStream
	leave func()
}

func (s headerlessStream) SendHeader(metadata.MD) error {
	s.leave()
	return io.ErrClosedPipe
}

var _ = Describe("Stream", Ordered, Serial, func() {
	var (
		server freighter.StreamServer[testutil.Request, testutil.Response]
		client freighter.StreamClient[testutil.Request, testutil.Response]
		addr   address.Address
	)

	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		server, client, addr = startPair()
	})

	testutil.StreamSuite(func() (
		freighter.StreamServer[testutil.Request, testutil.Response],
		freighter.StreamClient[testutil.Request, testutil.Response],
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

	It("Should return EOF on every receive after the client closes its send side",
		func(ctx SpecContext) {
			server, client, addr := startPair()
			errs := make(chan error, 2)
			server.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				_, err := stream.Receive(ctx)
				errs <- err
				_, err = stream.Receive(ctx)
				errs <- err
				return nil
			})
			stream := MustSucceed(client.Stream(ctx, addr))
			Expect(stream.CloseSend()).To(Succeed())
			Eventually(errs).Should(Receive(MatchError(io.EOF)))
			Eventually(errs).Should(Receive(MatchError(io.EOF)))
			Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
		},
	)

	It(
		"Should unblock a parked handler and tell the peer why when middleware cancels",
		func(ctx SpecContext) {
			server, client, addr := startPair()
			errEnded := errors.New("session ended")
			endSession := make(chan struct{})
			server.Use(testutil.CancelOnClose(endSession, errEnded))
			handlerEntered := make(chan struct{})
			received := make(chan error, 1)
			server.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				close(handlerEntered)
				_, err := stream.Receive(ctx)
				received <- err
				return err
			})
			stream := MustSucceed(client.Stream(ctx, addr))
			Eventually(handlerEntered).Should(BeClosed())
			close(endSession)
			Eventually(received).Should(Receive(MatchError(errEnded)))
			Expect(stream.Receive(ctx)).Error().
				To(MatchError(ContainSubstring("session ended")))
		},
	)

	It(
		"Should unblock a handler stuck sending to a peer that stopped reading",
		func(ctx SpecContext) {
			server, client, addr := startPair()
			errEnded := errors.New("session ended")
			endSession := make(chan struct{})
			server.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				next freighter.Next,
			) (freighter.Context, error) {
				dCtx, cancel := context.WithCancelCause(ctx.Context)
				defer cancel(nil)
				go func() {
					select {
					case <-endSession:
						cancel(errEnded)
					case <-dCtx.Done():
					}
				}()
				ctx.Context = dCtx
				return next(ctx)
			}))
			var (
				sent     atomic.Int64
				lastSend atomic.Int64
				sendErr  = make(chan error, 1)
				payload  = strings.Repeat("x", 256*1024)
			)
			server.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				for {
					if err := stream.Send(ctx,
						testutil.Response{Message: payload},
					); err != nil {
						sendErr <- err
						return err
					}
					sent.Add(1)
					lastSend.Store(time.Now().UnixNano())
				}
			})
			stream := MustSucceed(client.Stream(ctx, addr))
			Eventually(func() bool {
				last := lastSend.Load()
				return sent.Load() > 0 &&
					time.Since(time.Unix(0, last)) > 250*time.Millisecond
			}).WithTimeout(10 * time.Second).Should(BeTrue())
			close(endSession)
			Eventually(sendErr).Should(Receive(MatchError(errEnded)))
			Expect(stream.CloseSend()).To(Succeed())
		},
	)

	It("Should keep the stream open when the context of a Receive ends", func(
		ctx SpecContext,
	) {
		server, client, addr := startPair()
		errGaveUp := errors.New("gave up")
		gaveUp := make(chan error, 1)
		server.BindHandler(func(
			ctx context.Context,
			stream freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			callCtx, cancel := context.WithCancelCause(ctx)
			cancel(errGaveUp)
			_, err := stream.Receive(callCtx)
			gaveUp <- err
			req, err := stream.Receive(ctx)
			if err != nil {
				return err
			}
			return stream.Send(ctx, testutil.Response(req))
		})
		stream := MustSucceed(client.Stream(ctx, addr))
		Eventually(gaveUp).Should(Receive(MatchError(errGaveUp)))
		Expect(stream.Send(ctx, testutil.Request{ID: 3})).To(Succeed())
		Expect(stream.Receive(ctx)).To(Equal(testutil.Response{ID: 3}))
	})

	It("Should fail every Send after one whose context ended in flight", func(
		ctx SpecContext,
	) {
		server, client, addr := startPair()
		var (
			errGaveUp = errors.New("gave up")
			sendErrs  = make(chan error, 2)
			payload   = strings.Repeat("x", 256*1024)
		)
		server.BindHandler(func(
			ctx context.Context,
			stream freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			send := func() error {
				callCtx, cancel := context.WithTimeoutCause(
					ctx,
					100*time.Millisecond,
					errGaveUp,
				)
				defer cancel()
				return stream.Send(callCtx, testutil.Response{Message: payload})
			}
			// The client never reads, so flow control blocks a Send in the end.
			err := send()
			for err == nil {
				err = send()
			}
			sendErrs <- err
			sendErrs <- stream.Send(ctx, testutil.Response{ID: 1})
			return nil
		})
		MustSucceed(client.Stream(ctx, addr))
		Eventually(sendErrs).Should(Receive(MatchError(errGaveUp)))
		Eventually(sendErrs).Should(Receive(MatchError(errGaveUp)))
	})

	It("Should return context.Canceled after the handler returns", func(
		ctx SpecContext,
	) {
		server, client, addr := startPair()
		kept := make(
			chan freighter.ServerStream[testutil.Request, testutil.Response],
			1,
		)
		server.BindHandler(func(
			_ context.Context,
			stream freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			kept <- stream
			return nil
		})
		stream := MustSucceed(client.Stream(ctx, addr))
		Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
		var ended freighter.ServerStream[testutil.Request, testutil.Response]
		Expect(kept).To(Receive(&ended))
		Expect(ended.Receive(ctx)).Error().To(MatchError(context.Canceled))
		Expect(ended.Send(ctx, testutil.Response{})).To(MatchError(context.Canceled))
	})

	DescribeTable("Should end a call in flight when the handler returns",
		func(ctx SpecContext, call func(context.Context, serverStream) error) {
			held := heldStream{
				ctx:     ctx,
				entered: make(chan struct{}),
				release: make(chan struct{}),
			}
			DeferCleanup(func() { close(held.release) })
			callErr := make(chan error, 1)
			server := newStreamServer()
			server.BindHandler(func(_ context.Context, stream serverStream) error {
				go func() { callErr <- call(ctx, stream) }()
				<-held.entered
				return nil
			})
			Expect(server.Handler(ctx, held)).To(Succeed())
			Eventually(callErr).Should(Receive(MatchError(context.Canceled)))
		},
		Entry("Send", func(ctx context.Context, stream serverStream) error {
			return stream.Send(ctx, testutil.Response{ID: 1})
		}),
		Entry("Receive", func(ctx context.Context, stream serverStream) error {
			_, err := stream.Receive(ctx)
			return err
		}),
	)

	It("Should run the handler when the client leaves before the header", func(
		ctx SpecContext,
	) {
		errLeft := errors.New("client left")
		leftCtx, cancel := context.WithCancelCause(ctx)
		server := newStreamServer()
		var receiveErr error
		server.BindHandler(func(ctx context.Context, stream serverStream) error {
			_, receiveErr = stream.Receive(ctx)
			return nil
		})
		Expect(server.Handler(
			leftCtx,
			headerlessStream{leave: func() { cancel(errLeft) }},
		)).To(Succeed())
		Expect(receiveErr).To(MatchError(errLeft))
	})

	It("Should release the stream when a server middleware rejects it", func() {
		server, client, addr := startPair()
		server.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			_ freighter.Next,
		) (freighter.Context, error) {
			return ctx, errors.New("rejected")
		}))
		before := gleak.Goroutines()
		// A context that never ends, so only the client can release the stream.
		Expect(client.Stream(context.Background(), addr)).
			Error().
			To(MatchError(ContainSubstring("rejected")))
		Eventually(gleak.Goroutines).ShouldNot(gleak.HaveLeaked(before))
	})

	It("Should return context.DeadlineExceeded when the context times out", func(
		ctx SpecContext,
	) {
		server, client, addr := startPair()
		// The server shares the client's deadline, so a handler that returns on it can
		// close the stream before the client sees the deadline.
		release := make(chan struct{})
		DeferCleanup(func() { close(release) })
		server.BindHandler(func(
			context.Context,
			freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			<-release
			return nil
		})
		timeoutCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		stream := MustSucceed(client.Stream(timeoutCtx, addr))
		Expect(stream.Receive(ctx)).Error().To(MatchError(context.DeadlineExceeded))
	})

	It("Should return context.Canceled when cancelled before opening", func(
		ctx SpecContext,
	) {
		server, client, addr := startPair()
		server.BindHandler(func(
			ctx context.Context,
			_ freighter.ServerStream[testutil.Request, testutil.Response],
		) error {
			<-ctx.Done()
			return nil
		})
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		Expect(client.Stream(cancelCtx, addr)).Error().To(MatchError(context.Canceled))
	})
})
