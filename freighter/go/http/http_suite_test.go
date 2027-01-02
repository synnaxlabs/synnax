// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = ShouldNotLeakGoroutinesPerSpec()

func errorCodec() *errors.Codec {
	return errors.NewCodec(freighter.ErrorProvider(), testutil.ErrorProvider())
}

// serve serves h on a new listener and returns the server and the address it bound to.
// The server shuts down when the enclosing scope ends. Shutdown cancels the context of
// each request in flight, as the Core does.
func serve(h http.Handler, keepAlives bool) (*http.Server, address.Address) {
	GinkgoHelper()
	lis := MustSucceed(net.Listen("tcp", "localhost:0"))
	base, cancel := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return base },
	}
	srv.RegisterOnShutdown(cancel)
	srv.SetKeepAlivesEnabled(keepAlives)
	done := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(done)
		Expect(errors.Skip(srv.Serve(lis), http.ErrServerClosed)).To(Succeed())
	}()
	DeferCleanup(func(ctx SpecContext) {
		Expect(srv.Shutdown(ctx)).To(Succeed())
		Eventually(done).Should(BeClosed())
		cancel()
	})
	return srv, address.Address(lis.Addr().String())
}

// serveRouter runs router and serves it. Run ends after the server shuts down.
func serveRouter(router *fhttp.Router) address.Address {
	GinkgoHelper()
	StartRun(router.Run)
	_, addr := serve(router, true)
	return addr
}

// plainUnaryClient drives a unary server with plain net/http requests. It runs its
// middleware around each request, sends the string params as headers, and returns the
// response headers as params.
type plainUnaryClient struct {
	freighter.MiddlewareCollector
	encoder  xhttp.Encoder
	decoders []xhttp.Decoder
}

var _ freighter.UnaryClient[testutil.Request, testutil.Response] = (*plainUnaryClient)(
	nil,
)

// newUnaryClient returns a client that encodes requests with encoder and decodes
// responses with the first of decoders that matches their Content-Type. With no
// decoders, it decodes JSON.
func newUnaryClient(
	encoder xhttp.Encoder,
	decoders ...xhttp.Decoder,
) *plainUnaryClient {
	if len(decoders) == 0 {
		decoders = []xhttp.Decoder{json.Codec}
	}
	return &plainUnaryClient{encoder: encoder, decoders: decoders}
}

func (*plainUnaryClient) Report() alamos.Report { return alamos.Report{} }

func (c *plainUnaryClient) Send(
	ctx context.Context,
	target address.Address,
	req testutil.Request,
) (testutil.Response, error) {
	var res testutil.Response
	_, err := c.Exec(
		freighter.Context{
			Context:  ctx,
			Protocol: "http",
			Target:   target,
			Params:   make(freighter.Params),
			Role:     freighter.RoleClient,
			Variant:  freighter.VariantUnary,
		},
		freighter.FinalizerFunc(func(
			fCtx freighter.Context,
		) (_ freighter.Context, err error) {
			body, err := c.encoder.Encode(req)
			if err != nil {
				return fCtx, err
			}
			httpReq, err := http.NewRequestWithContext(
				fCtx,
				http.MethodPost,
				"http://"+target.String(),
				bytes.NewReader(body),
			)
			if err != nil {
				return fCtx, err
			}
			setHeaders(httpReq.Header, fCtx.Params)
			httpReq.Header.Set("Content-Type", c.encoder.ContentType())
			for _, d := range c.decoders {
				httpReq.Header.Add("Accept", d.ContentType())
			}
			// No idle connection outlives the spec.
			httpReq.Close = true
			httpRes, err := http.DefaultClient.Do(httpReq)
			if err != nil {
				return fCtx, err
			}
			defer func() { err = errors.Combine(err, httpRes.Body.Close()) }()
			oCtx := responseContext(httpRes, target, freighter.VariantUnary)
			decoder, err := c.decoder(httpRes.Header.Get("Content-Type"))
			if err != nil {
				return oCtx, err
			}
			if httpRes.StatusCode < 200 || httpRes.StatusCode >= 300 {
				var pld errors.Payload
				if err = decoder.DecodeStream(httpRes.Body, &pld); err != nil {
					return oCtx, err
				}
				return oCtx, errorCodec().Decode(pld)
			}
			return oCtx, decoder.DecodeStream(httpRes.Body, &res)
		}),
	)
	return res, err
}

func (c *plainUnaryClient) decoder(contentType string) (xhttp.Decoder, error) {
	for _, d := range c.decoders {
		if d.ContentType() == contentType {
			return d, nil
		}
	}
	return nil, errors.Newf("no decoder for response content type %q", contentType)
}

// plainStreamClient drives a stream server over a plain WebSocket connection with JSON
// messages.
type plainStreamClient struct{ freighter.MiddlewareCollector }

var _ freighter.StreamClient[testutil.Request, testutil.Response] = (*plainStreamClient)(
	nil,
)

func (*plainStreamClient) Report() alamos.Report { return alamos.Report{} }

func (c *plainStreamClient) Stream(
	ctx context.Context,
	target address.Address,
) (freighter.ClientStream[testutil.Request, testutil.Response], error) {
	var stream *clientStream
	_, err := c.Exec(
		freighter.Context{
			Context:  ctx,
			Protocol: "websocket",
			Target:   target,
			Params:   make(freighter.Params),
			Role:     freighter.RoleClient,
			Variant:  freighter.VariantStream,
		},
		freighter.FinalizerFunc(func(
			fCtx freighter.Context,
		) (freighter.Context, error) {
			header := http.Header{}
			setHeaders(header, fCtx.Params)
			header.Set("Content-Type", json.Codec.ContentType())
			conn, res, err := (&ws.Dialer{}).DialContext(
				fCtx,
				"ws://"+target.String(),
				header,
			)
			if err != nil {
				return fCtx, err
			}
			_, err = io.Copy(io.Discard, res.Body)
			if err = errors.Combine(err, res.Body.Close()); err != nil {
				return fCtx, errors.Combine(err, conn.Close())
			}
			oCtx := responseContext(res, target, freighter.VariantStream)
			s := newClientStream(ctx, conn)
			msg, err := s.read()
			if err == nil && msg.Type != fhttp.WSMessageTypeOpen {
				err = errorCodec().Decode(msg.Err)
			}
			if err != nil {
				return oCtx, errors.Combine(err, s.close())
			}
			stream = s
			return oCtx, nil
		}),
	)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

// clientStream is the client end of a WebSocket stream. When its context ends, it
// sends the close code that the server reads as a canceled stream.
type clientStream struct {
	conn       *ws.Conn
	mu         sync.Mutex
	peerErr    error
	sendClosed bool
	closeOnce  sync.Once
	done       chan struct{}
	stopped    chan struct{}
	// cancelErr holds the error of closing the stream when its context ends. It is
	// set before stopped closes.
	cancelErr error
}

func newClientStream(ctx context.Context, conn *ws.Conn) *clientStream {
	s := &clientStream{
		conn:    conn,
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go func() {
		defer close(s.stopped)
		select {
		case <-s.done:
		case <-ctx.Done():
			deadline := time.Now().Add(500 * time.Millisecond)
			err := conn.WriteControl(
				ws.CloseMessage,
				ws.FormatCloseMessage(ws.CloseGoingAway, ""),
				deadline,
			)
			s.cancelErr = errors.Combine(
				errors.Skip(err, ws.ErrCloseSent),
				conn.SetReadDeadline(deadline),
			)
		}
	}()
	return s
}

func (s *clientStream) peerError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peerErr
}

func (s *clientStream) setPeerError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peerErr == nil {
		s.peerErr = err
	}
}

func (s *clientStream) write(msg fhttp.WSMessage[testutil.Request]) error {
	b, err := json.Codec.Encode(msg)
	if err != nil {
		return err
	}
	return s.conn.WriteMessage(ws.BinaryMessage, b)
}

func (s *clientStream) read() (fhttp.WSMessage[testutil.Response], error) {
	var msg fhttp.WSMessage[testutil.Response]
	_, b, err := s.conn.ReadMessage()
	if err != nil {
		return msg, err
	}
	err = json.Codec.Decode(b, &msg)
	return msg, err
}

func (s *clientStream) Send(_ context.Context, req testutil.Request) error {
	if s.peerClosed() {
		return io.EOF
	}
	if s.sendClosed {
		return freighter.ErrStreamClosed
	}
	err := s.write(fhttp.WSMessage[testutil.Request]{
		Type:    fhttp.WSMessageTypeData,
		Payload: req,
	})
	if err != nil {
		s.setPeerError(err)
	}
	return err
}

func (s *clientStream) Receive(context.Context) (testutil.Response, error) {
	if err := s.peerError(); err != nil {
		return testutil.Response{}, err
	}
	msg, err := s.read()
	if err != nil {
		switch {
		case ws.IsCloseError(
			err,
			ws.CloseNormalClosure,
			ws.CloseNoStatusReceived,
			ws.CloseAbnormalClosure,
		):
			err = io.EOF
		case ws.IsCloseError(err, ws.CloseGoingAway):
			err = context.Canceled
		default:
			err = freighter.ErrStreamClosed
		}
		s.setPeerError(err)
		return testutil.Response{}, errors.Combine(s.peerError(), s.close())
	}
	if msg.Type == fhttp.WSMessageTypeClose {
		peerErr := errorCodec().Decode(msg.Err)
		if peerErr == nil {
			peerErr = io.EOF
		}
		s.setPeerError(peerErr)
		return msg.Payload, errors.Combine(s.peerError(), s.close())
	}
	return msg.Payload, nil
}

func (s *clientStream) peerClosed() bool { return s.peerError() != nil }

func (s *clientStream) CloseSend() error {
	if s.peerClosed() || s.sendClosed {
		return nil
	}
	s.sendClosed = true
	return s.write(fhttp.WSMessage[testutil.Request]{Type: fhttp.WSMessageTypeClose})
}

// close stops the context watcher and closes the connection once.
func (s *clientStream) close() error {
	var err error
	s.closeOnce.Do(func() {
		close(s.done)
		<-s.stopped
		err = errors.Combine(s.cancelErr, s.conn.Close())
	})
	return err
}

func setHeaders(h http.Header, params freighter.Params) {
	for k, v := range params {
		if str, ok := v.(string); ok {
			h.Set(k, str)
		}
	}
}

func responseContext(
	res *http.Response,
	target address.Address,
	variant freighter.Variant,
) freighter.Context {
	ctx := freighter.Context{
		Role:    freighter.RoleClient,
		Variant: variant,
		Target:  target,
		Params:  make(freighter.Params, len(res.Header)),
	}
	for k, v := range res.Header {
		if len(v) > 0 {
			ctx.Params[k] = v[0]
		}
	}
	return ctx
}

func TestHTTP(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "HTTP Suite", SuiteConfig())
}
