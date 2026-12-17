// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package http binds the HTTP endpoints of the Freighter integration server. The
// TypeScript and Python Freighter clients run their specs against this server.
package http

import (
	"context"
	"encoding/json/v2"
	"io"
	nethttp "net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// Server serves the integration endpoints.
type Server struct {
	*nethttp.ServeMux
	router *http.Router
}

// Run runs the streams of the Server until ctx ends, and then ends them and waits for
// their handlers to return.
func (s *Server) Run(ctx context.Context) error { return s.router.Run(ctx) }

// New returns a Server for the integration endpoints. Run runs its streams.
func New(life context.Context) (*Server, error) {
	router, err := http.NewRouter(life, http.RouterConfig{
		Instrumentation: testutil.Instrumentation("freighter-integration"),
		Errors: errors.NewCodec(
			freighter.ErrorProvider(),
			errorProvider(),
		),
		StreamWriteDeadline: 50 * time.Millisecond,
	})
	if err != nil {
		return nil, err
	}
	bindStreamServers(router)
	bindUnaryServers(router)
	bindMiddlewareServers(router)

	timeouts := newSeen()
	streamSlamMessagesServer := router.NewStreamServer[message, message](
		"/stream/slamMessages",
	)
	streamSlamMessagesServer.BindHandler(streamSlamMessages(timeouts))
	slamMessagesTimeoutCheck := router.NewUnaryServer[message, message](
		"/unary/slamMessagesTimeoutCheck",
	)
	slamMessagesTimeoutCheck.BindHandler(slamMessagesTimeoutCheckHandler(timeouts))

	streamEventuallyResponseWithMessageServer := router.NewStreamServer[message, message](
		"/stream/eventuallyResponseWithMessage",
	)
	streamEventuallyResponseWithMessageServer.BindHandler(
		streamEventuallyResponseWithMessage,
	)

	// Uncompressed, so the body leaves the server before the encoder fails.
	unaryTruncatedServer := router.NewUnaryServer[message, message](
		"/unary/truncated",
		http.WithResponseEncoders(truncatingEncoder{}),
		http.WithStreamingResponse(),
	)
	unaryTruncatedServer.BindHandler(
		func(_ context.Context, req message) (message, error) { return req, nil },
	)

	mux := nethttp.NewServeMux()
	mux.Handle("/", router)
	bindRawRoutes(mux)
	return &Server{ServeMux: mux, router: router}, nil
}

func bindStreamServers(router *http.Router) {
	echoServer := router.NewStreamServer[message, message]("/stream/echo")
	echoServer.BindHandler(streamEcho)

	streamSendMessageAfterClientCloseServer := router.NewStreamServer[message, message](
		"/stream/sendMessageAfterClientClose",
	)
	streamSendMessageAfterClientCloseServer.BindHandler(
		streamSendMessageAfterClientClose,
	)

	streamReceiveAndExitWithErrServer := router.NewStreamServer[message, message](
		"/stream/receiveAndExitWithErr",
	)
	streamReceiveAndExitWithErrServer.BindHandler(streamReceiveAndExitWithErr)

	streamImmediatelyExitWithErrServer := router.NewStreamServer[message, message](
		"/stream/immediatelyExitWithErr",
	)
	streamImmediatelyExitWithErrServer.BindHandler(streamImmediatelyExitWithErr)

	streamImmediatelyExitNominallyServer := router.NewStreamServer[message, message](
		"/stream/immediatelyExitNominally",
	)
	streamImmediatelyExitNominallyServer.BindHandler(streamImmediatelyExitNominally)

	streamRespondWithTenMessagesServer := router.NewStreamServer[message, message](
		"/stream/respondWithTenMessages",
	)
	streamRespondWithTenMessagesServer.BindHandler(streamRespondWithTenMessages)
}

func bindUnaryServers(router *http.Router) {
	unaryGetEchoServer := router.NewUnaryServer[message, message]("/unary/echo")
	unaryGetEchoServer.BindHandler(unaryEcho)

	unaryParamEchoServer := router.NewUnaryServer[message, message]("/unary/paramEcho")
	unaryParamEchoServer.BindHandler(unaryParamEcho)
}

func bindMiddlewareServers(router *http.Router) {
	unaryMiddlewareCheckServer := router.NewUnaryServer[message, message](
		"/unary/middlewareCheck",
	)
	unaryMiddlewareCheckServer.BindHandler(unaryEcho)
	unaryMiddlewareCheckServer.Use(freighter.MiddlewareFunc(checkMiddleware))

	streamMiddlewareCheckServer := router.NewStreamServer[message, message](
		"/stream/middlewareCheck",
	)
	streamMiddlewareCheckServer.BindHandler(streamEcho)
	streamMiddlewareCheckServer.Use(freighter.MiddlewareFunc(checkMiddleware))
}

func bindRawRoutes(mux *nethttp.ServeMux) {
	// Bound as a raw route rather than a Freighter unary server because Freighter
	// maps every handler error to 400, and this endpoint needs to return 503 to model a
	// transient, retryable transport failure (a 400 validation error would not, and
	// must not, be retried).
	flaky := flakyUnavailable(newSeen())
	mux.Handle("POST /unary/flakyUnavailable", flaky)
	mux.Handle("POST /unary/flakyUnavailable/{$}", flaky)

	// Bound as a raw route so it can return a 200 with an empty body, which a Freighter
	// unary server never produces. Clients must reject an empty successful response.
	empty := func(w nethttp.ResponseWriter, _ *nethttp.Request) {
		w.WriteHeader(nethttp.StatusOK)
	}
	mux.HandleFunc("POST /unary/emptyResponse", empty)
	mux.HandleFunc("POST /unary/emptyResponse/{$}", empty)
}

// truncatingEncoder writes the message once per unit of its ID, then fails. It lets
// clients verify that they reject a streamed body the server cuts short.
type truncatingEncoder struct{}

func (truncatingEncoder) ContentType() string { return "application/x-truncated" }

func (truncatingEncoder) Encode(any) ([]byte, error) {
	return nil, errors.New("truncating encoder only streams")
}

func (truncatingEncoder) EncodeStream(w io.Writer, v any) error {
	msg, ok := v.(message)
	if !ok {
		return errors.Newf("truncating encoder cannot encode %T", v)
	}
	for range msg.ID {
		if _, err := w.Write([]byte(msg.Message)); err != nil {
			return err
		}
	}
	return errors.New("truncating encoder failed partway")
}

func checkMiddleware(
	ctx freighter.Context,
	next freighter.Next,
) (freighter.Context, error) {
	if ctx.Params["Test"] != "test" {
		return ctx, testError{Message: "test param not found", Code: 1}
	}
	return next(ctx)
}

func unaryEcho(_ context.Context, req message) (message, error) {
	req.ID++
	return req, nil
}

// unaryParamEcho echoes the request params named in req.Message (comma-separated) back
// sorted and joined by "|", with absent params echoed as empty strings. Values are
// sorted so the response is deterministic regardless of the order the keys are
// requested in. Lets clients verify which out-of-band request params reached the
// handler and with what values.
func unaryParamEcho(ctx context.Context, req message) (message, error) {
	keys := strings.Split(req.Message, ",")
	values := make([]string, len(keys))
	for i, k := range keys {
		if v, ok := freighter.MDFromContext(ctx).Get(k); ok {
			if s, ok := v.(string); ok {
				values[i] = s
			}
		}
	}
	slices.Sort(values)
	return message{Message: strings.Join(values, "|")}, nil
}

// seen records the messages that a handler has seen, across requests.
type seen struct {
	mu       sync.Mutex
	messages set.Set[string]
}

func newSeen() *seen { return &seen{messages: set.New[string]()} }

// add records msg and returns true if it was not recorded yet.
func (s *seen) add(msg string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.messages.Contains(msg) {
		return false
	}
	s.messages.Add(msg)
	return true
}

func (s *seen) contains(msg string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messages.Contains(msg)
}

// flakyUnavailable responds with 503 Service Unavailable the first time it sees a given
// message, then echoes nominally on every subsequent request for that message. A 503
// models a transient transport failure that a retry policy is meant to recover from
// (unlike a validation error), so it lets clients exercise retry behavior
// deterministically: a caller that retries recovers on the second attempt, while a
// caller that does not retry surfaces the 503.
func flakyUnavailable(flaky *seen) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, r *nethttp.Request) {
		var req message
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if flaky.add(req.Message) {
			w.WriteHeader(nethttp.StatusServiceUnavailable)
			write(w, []byte(
				`{"type":"integration.error","data":"1,transient unavailable"}`,
			))
			return
		}
		req.ID++
		body, err := json.Marshal(req)
		if err != nil {
			nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
			return
		}
		write(w, body)
	}
}

func write(w io.Writer, body []byte) {
	if _, err := w.Write(body); err != nil {
		zap.S().Debugw("failed to write response", "error", err)
	}
}

func streamEcho(_ context.Context, stream serverStream) error {
	for {
		msg, err := stream.Receive()
		if err != nil {
			return err
		}
		msg.ID++
		if err := stream.Send(msg); err != nil {
			return err
		}
	}
}

func streamRespondWithTenMessages(_ context.Context, stream serverStream) error {
	for i := range 10 {
		if err := stream.Send(message{Message: "hello", ID: i}); err != nil {
			return err
		}
	}
	return nil
}

func streamSlamMessages(
	timeouts *seen,
) func(context.Context, serverStream) error {
	return func(_ context.Context, stream serverStream) error {
		msg, err := stream.Receive()
		if err != nil {
			return err
		}
		for i := range 1_000_000 {
			if err := stream.Send(message{Message: "hello", ID: i}); err != nil {
				timeouts.add(msg.Message)
				return err
			}
		}
		return nil
	}
}

// streamEventuallyResponseWithMessage answers only after the client sends a second
// message, so the client controls when the answer arrives.
func streamEventuallyResponseWithMessage(_ context.Context, stream serverStream) error {
	for range 2 {
		if _, err := stream.Receive(); err != nil {
			return err
		}
	}
	return stream.Send(message{Message: "hello", ID: 1})
}

func slamMessagesTimeoutCheckHandler(
	timeouts *seen,
) func(context.Context, message) (message, error) {
	return func(_ context.Context, msg message) (message, error) {
		if timeouts.contains(msg.Message) {
			return message{Message: "timeout"}, nil
		}
		return message{Message: "success"}, nil
	}
}

func streamSendMessageAfterClientClose(_ context.Context, stream serverStream) error {
	for {
		msg, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return stream.Send(message{Message: "Close Acknowledged"})
		}
		if err != nil {
			return err
		}
		zap.S().Warnw("server received unexpected message", "msg", msg)
	}
}

func streamReceiveAndExitWithErr(_ context.Context, stream serverStream) error {
	_, err := stream.Receive()
	if err != nil {
		return err
	}
	return testError{Code: 1, Message: "unexpected error"}
}

func streamImmediatelyExitWithErr(context.Context, serverStream) error {
	return testError{Code: 1, Message: "unexpected error"}
}

func streamImmediatelyExitNominally(context.Context, serverStream) error { return nil }
