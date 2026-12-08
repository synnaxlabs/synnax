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
	"net/http"

	ws "github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

var (
	_ freighter.StreamClient[any, struct{}] = (*streamClient[any, struct{}])(nil)
	_ freighter.ClientStream[any, struct{}] = (*clientStream[any, struct{}])(nil)
	_ config.Config[StreamClientConfig]     = StreamClientConfig{}
)

// StreamClientConfig configures a streaming HTTP client built by NewStreamClient.
type StreamClientConfig struct {
	// Codec is used for both encoding outgoing messages and decoding incoming messages
	// on the WebSocket connection. WebSockets negotiate a single codec at upgrade time,
	// so there is no per-direction split.
	//
	// [REQUIRED]
	Codec xhttp.Codec
	// Errors decodes the errors that the server sends.
	//
	// [REQUIRED]
	Errors *errors.Codec
}

// Validate implements config.Config.
func (c StreamClientConfig) Validate() error {
	v := validate.New("http.stream_client")
	v.NotNil("codec", c.Codec)
	v.NotNil("errors", c.Errors)
	return v.Error()
}

// Override implements config.Config.
func (c StreamClientConfig) Override(other StreamClientConfig) StreamClientConfig {
	c.Codec = override.Nil(c.Codec, other.Codec)
	c.Errors = override.Nil(c.Errors, other.Errors)
	return c
}

// NewStreamClient builds a freighter.StreamClient using the merged config (left to
// right) layered on top of the default config. Returns an error if the merged config
// fails to validate. The returned client opens a WebSocket connection per call to
// Stream.
func NewStreamClient[RQ, RS freighter.Payload](
	configs ...StreamClientConfig,
) (freighter.StreamClient[RQ, RS], error) {
	cfg, err := config.New(StreamClientConfig{}, configs...)
	if err != nil {
		return nil, err
	}
	return &streamClient[RQ, RS]{codec: cfg.Codec, errs: cfg.Errors}, nil
}

type streamClient[RQ, RS freighter.Payload] struct {
	alamos.Instrumentation
	codec  xhttp.Codec
	errs   *errors.Codec
	dialer ws.Dialer
	freighter.MiddlewareCollector
}

// Report describes the stream client's protocol and the single content type it
// negotiates at WebSocket upgrade time.
func (s *streamClient[RQ, RS]) Report() alamos.Report {
	return alamos.Report{
		"protocol":  streamProtocol,
		"encodings": []string{s.codec.ContentType()},
	}
}

func (s *streamClient[RQ, RS]) Stream(
	ctx context.Context,
	target address.Address,
) (freighter.ClientStream[RQ, RS], error) {
	var stream freighter.ClientStream[RQ, RS]
	_, err := s.Exec(
		freighter.Context{
			Context:  ctx,
			Target:   target,
			Protocol: streamProtocol,
			Params:   make(freighter.Params),
			Role:     freighter.RoleClient,
			Variant:  freighter.VariantStream,
		},
		freighter.FinalizerFunc(func(ctx freighter.Context) (freighter.Context, error) {
			ctx.Params[fiber.HeaderContentType] = s.codec.ContentType()
			conn, res, err := s.dialer.DialContext(
				ctx, "ws://"+target.String(), ctxToHeaders(ctx),
			)
			if err != nil {
				return freighter.Context{Target: target}, err
			}
			_, err = io.Copy(io.Discard, res.Body)
			if err = errors.Combine(err, res.Body.Close()); err != nil {
				err = errors.Combine(err, conn.Close())
				return freighter.Context{Target: target}, err
			}
			oCtx := parseResponseCtx(res, target, true)
			if res.StatusCode != fiber.StatusSwitchingProtocols {
				return oCtx, errors.New("[ws] - unable to upgrade connection")
			}
			core := newStreamCore[RS, RQ](
				streamCoreConfig{
					conn:            conn,
					codec:           s.codec,
					errs:            s.errs,
					Instrumentation: s.Instrumentation,
				},
				ctx.Done(),
			)
			msg, err := core.receiveRaw()
			if err == nil && msg.Type != WSMessageTypeOpen {
				err = s.errs.Decode(msg.Err)
			}
			if err != nil {
				return oCtx, errors.Combine(err, core.close())
			}
			stream = &clientStream[RQ, RS]{streamCore: core}
			return oCtx, nil
		}),
	)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func ctxToHeaders(ctx freighter.Context) http.Header {
	headers := make(http.Header, len(ctx.Params))
	for k, v := range ctx.Params {
		if vStr, ok := v.(string); ok {
			headers[k] = []string{vStr}
		}
	}
	return headers
}

type clientStream[RQ, RS freighter.Payload] struct {
	streamCore[RS, RQ]
	sendClosed bool
	closed     bool
}

// Send implements the freighter.ClientStream interface.
func (s *clientStream[RQ, RS]) Send(req RQ) error {
	if s.peerClosed() {
		return io.EOF
	}
	if s.sendClosed {
		return freighter.ErrStreamClosed
	}
	err := s.send(WSMessage[RQ]{Type: WSMessageTypeData, Payload: req})
	if err != nil {
		s.setPeerError(err)
	}
	return err
}

func (s *clientStream[RQ, RS]) Receive() (RS, error) {
	pld, err := s.streamCore.Receive()
	if err == nil || s.closed {
		return pld, err
	}
	s.closed = true
	return pld, errors.Combine(err, s.close())
}

// CloseSend implements the freighter.ClientStream interface.
func (s *clientStream[RQ, RS]) CloseSend() error {
	if s.peerClosed() || s.sendClosed {
		return nil
	}
	s.sendClosed = true
	return s.send(WSMessage[RQ]{Type: WSMessageTypeClose})
}
