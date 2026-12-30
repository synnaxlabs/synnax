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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ws "github.com/gorilla/websocket"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
	"go.uber.org/zap"
)

// Stream opens the stream route at path, whose messages codec encodes, or returns the
// error with which the server refuses it. An empty token sends no login.
//
// The stream holds its connection until Receive returns an error or ctx ends. Receive
// returns io.EOF only when the server ended the stream without an error. It returns an
// error that wraps freighter.ErrStreamClosed when the connection ended before that, and
// the error of ctx once ctx ended. One goroutine can send while another one receives.
func (c *Client) Stream[RQ, RS freighter.Payload](
	ctx context.Context,
	path, token string,
	codec http.Codec,
) (freighter.ClientStream[RQ, RS], error) {
	header := nethttp.Header{headerContentType: {codec.ContentType()}}
	if token != "" {
		header.Set(headerAuthorization, "Bearer "+token)
	}
	dialer := ws.Dialer{
		NetDialContext: c.cfg.Dial, Subprotocols: []string{subprotocol},
	}
	conn, res, err := dialer.DialContext(
		ctx, "ws"+strings.TrimPrefix(c.cfg.URL, "http")+path, header,
	)
	if res != nil {
		_, drainErr := io.Copy(io.Discard, res.Body)
		err = errors.Combine(err, errors.Combine(drainErr, res.Body.Close()))
	}
	if errors.Is(err, ws.ErrBadHandshake) {
		return nil, errors.Newf("the server answered %s", res.Status)
	}
	if err != nil {
		return nil, err
	}
	s := &clientStream[RQ, RS]{ctx: ctx, core: streamCore[RS, RQ]{
		streamCoreConfig: streamCoreConfig{
			Instrumentation: c.cfg.Instrumentation,
			codec:           codec,
			errs:            c.cfg.Errors,
			conn:            conn,
		},
	}}
	s.release = context.AfterFunc(ctx, func() { s.end(ws.CloseGoingAway) })
	msg, err := s.receive()
	if err != nil {
		return nil, err
	}
	if msg.Type != WSMessageTypeOpen {
		s.end(ws.CloseProtocolError)
		return nil, errors.Newf("the server opened a stream with %q", msg.Type)
	}
	return s, nil
}

// clientStream is the client end of a stream.
type clientStream[RQ, RS freighter.Payload] struct {
	ctx  context.Context
	core streamCore[RS, RQ]
	// err is what ended the stream. Only Receive uses it.
	err error
	// release stops the watch of ctx.
	release func() bool
	once    sync.Once
	ended   atomic.Bool
	// closed is true after CloseSend. Only the sender uses it.
	closed bool
}

// Send implements freighter.ClientStream.
func (s *clientStream[RQ, RS]) Send(req RQ) error {
	if s.closed {
		return freighter.ErrStreamClosed
	}
	return s.send(WSMessage[RQ]{Type: WSMessageTypeData, Payload: req})
}

// CloseSend implements freighter.ClientStream.
func (s *clientStream[RQ, RS]) CloseSend() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.send(WSMessage[RQ]{Type: WSMessageTypeClose})
}

func (s *clientStream[RQ, RS]) send(msg WSMessage[RQ]) error {
	buf, err := s.core.encode(msg)
	if err != nil {
		return err
	}
	defer releaseBuffer(buf)
	err = s.core.conn.WriteMessage(ws.BinaryMessage, buf.Bytes())
	if err != nil && s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	if err != nil && s.ended.Load() {
		return io.EOF
	}
	return err
}

// Receive implements freighter.ClientStream.
func (s *clientStream[RQ, RS]) Receive() (RS, error) {
	msg, err := s.receive()
	return msg.Payload, err
}

// receive returns the next message, or what ended the stream. It ends the connection
// with the stream.
func (s *clientStream[RQ, RS]) receive() (msg WSMessage[RS], err error) {
	if s.err != nil {
		return msg, s.err
	}
	msg, decodeErr, readErr := s.core.receiveRaw()
	switch {
	case s.ctx.Err() != nil:
		s.err = s.ctx.Err()
	case readErr != nil:
		s.err = errors.Wrap(freighter.ErrStreamClosed, readErr.Error())
	case decodeErr != nil:
		s.err = decodeErr
	case msg.Type == WSMessageTypeClose:
		if s.err = s.core.errs.Decode(msg.Err); s.err == nil {
			s.err = io.EOF
		}
	default:
		return msg, nil
	}
	s.release()
	s.end(ws.CloseNormalClosure)
	return WSMessage[RS]{}, s.err
}

// end tells the server why the stream ends, if it still listens, and closes the
// connection.
func (s *clientStream[RQ, RS]) end(code int) {
	s.once.Do(func() {
		s.ended.Store(true)
		// The connection can be gone, which is why the stream ends.
		if err := errors.Join(
			s.core.conn.WriteControl(
				ws.CloseMessage,
				ws.FormatCloseMessage(code, ""),
				time.Now().Add(closeReadWriteDeadline),
			),
			s.core.conn.Close(),
		); err != nil {
			s.core.L.Debug("failed to close a stream", zap.Error(err))
		}
	})
}
