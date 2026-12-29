// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"
	"io"
	nethttp "net/http"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"

	ws "github.com/gorilla/websocket"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// additionalCodec pairs a content type with a constructor that returns a fresh
// encoding.Codec instance per connection. Per-connection construction matters for
// stateful codecs (e.g. the streaming framer codec, which tracks channel keys for the
// active stream). Content type comes from registration, not from the codec — stateful
// codecs don't need to carry it on every instance.
type additionalCodec struct {
	contentType string
	new         func(context.Context) encoding.Codec
}

// streamServerOptions configures a streaming HTTP server. Stream handlers can register
// stateful codecs whose state lives for the duration of a single WebSocket connection;
// per-request construction is supported.
type streamServerOptions struct {
	// additionalCodecs are the codecs the server can negotiate, matched by content type
	// in order. JSON is registered first. Each connection gets a fresh codec from the
	// registered factory.
	additionalCodecs []additionalCodec
}

// StreamServerOption configures a streaming HTTP server.
type StreamServerOption func(*streamServerOptions)

// WithAdditionalCodec registers a stream-server codec for the given content type. The
// constructor is invoked once per matching connection so the codec may be stateful and
// hold per-stream state. It receives the context of the connection. The factory returns
// an encoding.Codec because the content type is supplied here at registration —
// stateful codecs don't need a ContentType method on every instance.
func WithAdditionalCodec(
	contentType string,
	newCodec func(context.Context) encoding.Codec,
) StreamServerOption {
	return func(o *streamServerOptions) {
		o.additionalCodecs = append(o.additionalCodecs, additionalCodec{
			contentType: contentType,
			new:         newCodec,
		})
	}
}

func withCodec(c http.Codec) StreamServerOption {
	return WithAdditionalCodec(
		c.ContentType(),
		func(context.Context) encoding.Codec { return c },
	)
}

func newStreamServerOptions(opts []StreamServerOption) streamServerOptions {
	so := streamServerOptions{}
	withCodec(json.Codec)(&so)
	for _, opt := range opts {
		opt(&so)
	}
	return so
}

type streamServer[RQ, RS freighter.Payload] struct {
	alamos.Instrumentation
	router *Router
	streamServerOptions
	errs    *errors.Codec
	handler func(context.Context, freighter.ServerStream[RQ, RS]) error
	path    string
	freighter.MiddlewareCollector
	writeDeadline    time.Duration
	messageSizeLimit int64
	partSize         int
}

// Report describes the stream server's protocol and the content types it can negotiate
// at WebSocket upgrade time. Content types come from the codecs registered via
// WithAdditionalCodec.
func (s *streamServer[RQ, RS]) Report() alamos.Report {
	encs := lo.Map(s.additionalCodecs, func(ac additionalCodec, _ int) string {
		return ac.contentType
	})
	return alamos.Report{
		"protocol":  streamProtocol,
		"encodings": encs,
	}
}

func (s *streamServer[RQ, RS]) resolveStreamCodec(
	contentType string,
) (func(context.Context) encoding.Codec, bool) {
	for _, ac := range s.additionalCodecs {
		if ac.contentType == contentType {
			return ac.new, true
		}
	}
	return nil, false
}

func (s *streamServer[RQ, RS]) BindHandler(
	handler func(context.Context, freighter.ServerStream[RQ, RS]) error,
) {
	s.handler = handler
}

// upgrader accepts a WebSocket from any origin. A browser that sends a session cookie
// from another origin fails the session cookie middleware.
var upgrader = ws.Upgrader{
	Subprotocols: []string{subprotocol},
	CheckOrigin:  func(*nethttp.Request) bool { return true },
}

// ServeHTTP implements http.Handler. It upgrades the request to a WebSocket, hands the
// stream to Run, and returns when the stream ends.
func (s *streamServer[RQ, RS]) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !ws.IsWebSocketUpgrade(r) {
		w.WriteHeader(nethttp.StatusUpgradeRequired)
		return
	}
	iCtx := parseRequest(r, address.Address(s.path), true)
	// A browser cannot set headers on a WebSocket, so it sends the content type as a
	// query param.
	contentType, _ := iCtx.GetDefault(headerContentType, "").(string)
	newCodec, ok := s.resolveStreamCodec(contentType)
	if !ok {
		w.WriteHeader(nethttp.StatusUnsupportedMediaType)
		return
	}
	// Upgrade answers a handshake that it refuses.
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.L.Debug("failed to upgrade stream", zap.Error(err))
		return
	}
	if err = s.router.serveStream(r.Context().Done(), func(ctx context.Context) {
		fCtx := iCtx
		fCtx.Context = streamContext{Context: ctx, request: r.Context()}
		s.handleSocket(fCtx, newCodec, conn)
	}); err != nil {
		s.refuse(r.Context(), newCodec, conn, err)
	}
}

// streamContext ends as its Context does. It also has the values of the request that
// opened the stream, such as those of ConnContext.
type streamContext struct {
	context.Context
	request context.Context
}

// Value implements context.Context.
func (c streamContext) Value(key any) any {
	if v := c.Context.Value(key); v != nil {
		return v
	}
	return c.request.Value(key)
}

// refuse closes the WebSocket of a stream that Run did not take, and sends err to the
// peer.
func (s *streamServer[RQ, RS]) refuse(
	ctx context.Context,
	newCodec func(context.Context) encoding.Codec,
	c *ws.Conn,
	err error,
) {
	stream := s.newStream(newCodec(ctx), c, nil, func() error { return nil }, nil)
	s.closeStream(stream, err)
}

func (s *streamServer[RQ, RS]) newStream(
	codec encoding.Codec,
	c *ws.Conn,
	forced <-chan struct{},
	cause func() error,
	done <-chan struct{},
) *serverStream[RQ, RS] {
	c.SetReadLimit(s.messageSizeLimit)
	return &serverStream[RQ, RS]{streamCore: newStreamCore[RQ, RS](
		streamCoreConfig{
			writeDeadline: s.writeDeadline,
			conn:          c,
			codec:         codec,
			errs:          s.errs,
			forced:        forced,
			cause:         cause,
		},
		done,
	)}
}

// closeStream closes stream with err, and logs an error that an abrupt close by the
// peer does not explain.
func (s *streamServer[RQ, RS]) closeStream(stream *serverStream[RQ, RS], err error) {
	// These errors occur when the client abruptly closes the connection (e.g. reloading
	// web pages, closing the app). They're not anomalous.
	if err := errors.Skip(
		stream.close(err),
		ws.ErrCloseSent,
		syscall.EPIPE,
		syscall.ECONNRESET,
	); err != nil {
		s.L.Error("error closing connection", zap.Error(err))
	}
}

func (s *streamServer[RQ, RS]) handleSocket(
	ctx freighter.Context,
	newCodec func(context.Context) encoding.Codec,
	c *ws.Conn,
) {
	var (
		forced     = make(chan struct{})
		exited     = make(chan struct{})
		handlerCtx context.Context
	)
	defer close(exited)
	stream := s.newStream(newCodec(ctx), c, forced, func() error {
		if handlerCtx == nil {
			return nil
		}
		return context.Cause(handlerCtx)
	}, ctx.Done())
	_, handlerErr := s.Exec(
		ctx,
		freighter.FinalizerFunc(func(ctx freighter.Context) (freighter.Context, error) {
			oCtx := ctx
			oCtx.Params = make(freighter.Params)
			handlerCtx = ctx.Context
			go watchForcedEnd(ctx.Context, forced, exited)
			interval, err := parseKeepAlive(ctx.Params)
			if err != nil {
				return oCtx, err
			}
			// A keep-alive before the open ack tells the client that this server
			// sends them, so the client can start its deadline. Only a client that
			// asks for keep-alives can join parts.
			if interval > 0 {
				stream.parts = partWriter{size: s.partSize, send: stream.sendPart}
				if err = stream.sendKeepAlive(); err != nil {
					return oCtx, err
				}
			}
			if err = stream.send(WSMessage[RS]{Type: WSMessageTypeOpen}); err != nil {
				return oCtx, err
			}
			defer stream.keepAlive(interval)()
			return oCtx, s.handler(ctx, stream)
		}),
	)
	s.closeStream(stream, handlerErr)
}

// watchForcedEnd ignores a plain cancellation.
func watchForcedEnd(
	ctx context.Context,
	forced chan<- struct{},
	exited <-chan struct{},
) {
	select {
	case <-ctx.Done():
		if cause := context.Cause(
			ctx,
		); cause != nil &&
			!errors.Is(cause, context.Canceled) {
			close(forced)
		}
	case <-exited:
	}
}

// keepAliveParam is the request parameter in which a client asks for keep-alive
// messages, as an interval in nanoseconds. Zero or no parameter asks for none.
const keepAliveParam = "keep_alive"

// minKeepAlive keeps a client from making the server send at a high rate.
const minKeepAlive = time.Second

// keepAlivePrefix starts a keep-alive, which goes out as a text frame. Every other
// message is a binary frame, so a client can tell a keep-alive apart without decoding
// it. The elapsed field is the nanoseconds since the first keep-alive of the stream, on
// a monotonic clock, so the client can age a keep-alive that it receives late.
const keepAlivePrefix = `{"type":"keep_alive","elapsed":`

func parseKeepAlive(params freighter.Params) (time.Duration, error) {
	raw, ok := params.Get(keepAliveParam)
	if !ok {
		return 0, nil
	}
	str, isString := raw.(string)
	ns, err := strconv.ParseInt(str, 10, 64)
	v := validate.New()
	if v.Ternary(
		keepAliveParam,
		!isString || err != nil,
		"must be an integer of nanoseconds",
	) {
		return 0, v.Error()
	}
	interval := time.Duration(ns)
	if interval != 0 && v.GreaterThanEq(keepAliveParam, interval, minKeepAlive) {
		return 0, v.Error()
	}
	return interval, nil
}

// partMarker goes out as a text frame before each part of a message but the last. It
// says that the next binary frame is a part, and that more parts follow it.
var partMarker = []byte(`{"type":"part"}`)

// partWriter buffers what it is written into parts of at most size bytes, and passes
// each full part to send when more bytes follow it.
type partWriter struct {
	send func(part []byte) error
	buf  []byte
	size int
}

func (w *partWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if len(w.buf) == w.size {
			if err := w.send(w.buf); err != nil {
				return n - len(p), err
			}
			w.buf = w.buf[:0]
		}
		k := min(len(p), w.size-len(w.buf))
		w.buf = append(w.buf, p[:k]...)
		p = p[k:]
	}
	return n, nil
}

type serverStream[RQ, RS freighter.Payload] struct {
	// start is when the first keep-alive went out.
	start time.Time
	streamCore[RQ, RS]
	// parts holds the part of a message that has not gone out yet. It is guarded by
	// sendMu.
	parts partWriter
	// sendMu keeps a message whole: the handler sends one message at a time.
	sendMu sync.Mutex
	// mu serializes writes from the handler and the keep-alive ticker. A keep-alive can
	// go out between the parts of a message.
	mu sync.Mutex
}

func (s *serverStream[RQ, RS]) send(msg WSMessage[RS]) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if s.parts.size == 0 {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.streamCore.send(msg)
	}
	s.parts.buf = s.parts.buf[:0]
	if err := s.codec.EncodeStream(&s.parts, msg); err != nil {
		return err
	}
	return s.writeFrame(s.parts.buf, false)
}

func (s *serverStream[RQ, RS]) sendPart(part []byte) error {
	return s.writeFrame(part, true)
}

func (s *serverStream[RQ, RS]) writeFrame(data []byte, marked bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.setWriteDeadline(); err != nil {
		return err
	}
	if marked {
		if err := s.conn.WriteMessage(ws.TextMessage, partMarker); err != nil {
			return err
		}
	}
	return s.conn.WriteMessage(ws.BinaryMessage, data)
}

func (s *serverStream[RQ, RS]) sendKeepAlive() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.setWriteDeadline(); err != nil {
		return err
	}
	now := time.Now()
	if s.start.IsZero() {
		s.start = now
	}
	msg := strconv.AppendInt([]byte(keepAlivePrefix), int64(now.Sub(s.start)), 10)
	return s.conn.WriteMessage(ws.TextMessage, append(msg, '}'))
}

// keepAlive sends a keep-alive every interval until the returned function is called.
// The returned function waits for the last send to finish.
func (s *serverStream[RQ, RS]) keepAlive(interval time.Duration) (stop func()) {
	if interval == 0 {
		return func() {}
	}
	var (
		done   = make(chan struct{})
		exited = make(chan struct{})
	)
	go func() {
		defer close(exited)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := s.sendKeepAlive(); err != nil {
					// Ends a handler blocked in Receive. The connection keeps the write
					// error for its next Send.
					err = errors.Combine(err, s.conn.SetReadDeadline(time.Now()))
					s.L.Debug("stopped sending keep-alives", zap.Error(err))
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}

// Send implements the freighter.ServerStream interface.
func (s *serverStream[RQ, RS]) Send(res RS) error {
	err := s.send(WSMessage[RS]{Payload: res, Type: WSMessageTypeData})
	if errors.IsAny(err, ws.ErrCloseSent, syscall.EPIPE, syscall.ECONNRESET) {
		return freighter.ErrStreamClosed
	}
	return err
}

func (s *serverStream[RQ, RS]) close(err error) (closeErr error) {
	defer func() {
		closeErr = errors.Combine(closeErr, s.streamCore.close())
	}()
	if err == nil {
		err = io.EOF
	}
	closeCode := contextCancelledCloseCode
	if !errors.Is(err, context.Canceled) {
		closeCode = ws.CloseNormalClosure
		if err = s.send(WSMessage[RS]{
			Type: WSMessageTypeClose,
			Err:  s.errs.Encode(err, false),
		}); err != nil {
			return err
		}
	}

	s.setPeerError(freighter.ErrStreamClosed)

	// Tell the client we're closing the connection. Make sure to include a write
	// deadline here in-case the client is stuck.
	if err = s.conn.WriteControl(
		ws.CloseMessage,
		ws.FormatCloseMessage(closeCode, ""),
		time.Now().Add(closeReadWriteDeadline),
	); err != nil {
		return err
	}

	// Again, make sure a stuck client doesn't cause problems with shutdown.
	if err = s.conn.SetReadDeadline(
		time.Now().Add(closeReadWriteDeadline),
	); err != nil {
		return err
	}

	// Wait until the client acknowledges the closure. The read deadline ends a Receive
	// that still holds the lock.
	s.readMu.Lock()
	defer s.readMu.Unlock()
	for {
		if _, _, err = s.conn.NextReader(); err != nil {
			if !ws.IsCloseError(err, ws.CloseNormalClosure, ws.CloseGoingAway) &&
				!errors.Is(err, os.ErrDeadlineExceeded) {
				s.L.Error(
					"expected normal closure, received error instead",
					zap.Error(err),
				)
			}
			break
		}
	}
	return nil
}
