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
	"bytes"
	"context"
	"io"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"go.uber.org/zap"
)

// WSMessageType is used to differentiate between the different types of messages used
// to implement the WebSocket stream transport.
type WSMessageType string

const (
	// WSMessageTypeData is used for normal data movement between the ClientStream and
	// ServerStream implementations.
	WSMessageTypeData WSMessageType = "data"
	// WSMessageTypeClose is used to signal the end of the stream. We need to use this
	// instead of the regular WebSocket Close message because the 'reason' can't have
	// more than 123 bytes.
	WSMessageTypeClose WSMessageType = "close"
	// WSMessageTypeOpen is used to acknowledge the successful opening of the stream. We
	// need to do this to correctly handle the case where middleware returns an error
	// early. We can't just use the regular HTTP request/response cycle because
	// JavaScript implementations of WebSocket don't allow for accessing the response
	// body.
	WSMessageTypeOpen WSMessageType = "open"
)

// WSMessage wraps a user payload with additional information needed for the WebSocket
// transport to correctly implement the Stream interface. Namely, we need a custom close
// WSMessage type to correctly encode and transfer information about a closure error
// across the socket.
type WSMessage[P freighter.Payload] struct {
	// Payload is the user payload to send if the WSMessage type is WSMessageTypeData.
	Payload P `json:"payload"`
	// Err is the error payload to send if the WSMessage type is WSMessageTypeClose.
	Err errors.Payload `json:"error"`
	// Type represents the type of WSMessage being sent. One of WSMessageTypeData,
	// WSMessageTypeClose, or WSMessageTypeOpen.
	Type WSMessageType `json:"type"`
}

const (
	contextCancelledCloseCode = websocket.CloseGoingAway
	closeReadWriteDeadline    = 500 * time.Millisecond
)

func newStreamCore[RQ, RS freighter.Payload](
	cfg streamCoreConfig,
	serverShutdownSig <-chan struct{},
) streamCore[RQ, RS] {
	c := streamCore[RQ, RS]{
		peerMu:             &sync.Mutex{},
		readMu:             &sync.Mutex{},
		serverShutdownSig:  serverShutdownSig,
		normalShutdownSig:  make(chan struct{}),
		successfulShutdown: make(chan struct{}),
		streamCoreConfig:   cfg,
	}
	go c.listenForContextCancellation()
	return c
}

type streamCoreConfig struct {
	codec encoding.Codec
	errs  *errors.Codec
	conn  *websocket.Conn
	alamos.Instrumentation
	writeDeadline time.Duration
	// forced closes when a server middleware ends the handler's context with a cause.
	forced <-chan struct{}
	cause  func() error
}

// streamCore reads and writes the messages of a server stream.
type streamCore[I, O freighter.Payload] struct {
	// peerMu guards peerCloseErr, which Send and Receive can touch from different
	// goroutines.
	peerMu       *sync.Mutex
	peerCloseErr error
	// readMu lets one goroutine read the connection at a time. A handler can return
	// while a Receive that it started still reads, and the close then drains the
	// connection.
	readMu             *sync.Mutex
	serverShutdownSig  <-chan struct{}
	normalShutdownSig  chan struct{}
	successfulShutdown chan struct{}
	streamCoreConfig
}

func (c *streamCore[I, O]) peerError() error {
	c.peerMu.Lock()
	defer c.peerMu.Unlock()
	return c.peerCloseErr
}

// setPeerError stores err unless a peer error is already set.
func (c *streamCore[I, O]) setPeerError(err error) {
	c.peerMu.Lock()
	defer c.peerMu.Unlock()
	if c.peerCloseErr == nil {
		c.peerCloseErr = err
	}
}

func (c *streamCore[I, O]) setWriteDeadline() error {
	if c.writeDeadline <= 0 {
		return nil
	}
	return c.conn.SetWriteDeadline(time.Now().Add(c.writeDeadline))
}

// encode returns msg, encoded whole, in a buffer that releaseBuffer takes back. A codec
// can write part of a message before it fails, and the peer would read that part as a
// message, or join it to the next one.
func (c *streamCore[I, O]) encode(msg WSMessage[O]) (*bytes.Buffer, error) {
	buf := takeBuffer()
	if err := c.codec.EncodeStream(buf, msg); err != nil {
		releaseBuffer(buf)
		return nil, err
	}
	return buf, nil
}

// receiveRaw reads the next message. It returns readErr when the connection fails, and
// decodeErr when the message arrives whole but does not decode.
func (c *streamCore[I, O]) receiveRaw() (msg WSMessage[I], decodeErr, readErr error) {
	_, r, readErr := c.conn.NextReader()
	if readErr != nil {
		return msg, nil, readErr
	}
	cr := &connReader{Reader: r}
	if err := c.codec.DecodeStream(cr, &msg); err != nil {
		if cr.err != nil {
			return WSMessage[I]{}, nil, cr.err
		}
		// A decoder returns io.EOF for an empty message, which callers would take for
		// a clean end of the stream.
		if errors.Is(err, io.EOF) {
			err = errors.Newf("incomplete stream message: %s", err.Error())
		}
		return WSMessage[I]{}, err, nil
	}
	return msg, nil, nil
}

// connReader keeps the error of a failed read, so that a codec error that a broken
// connection causes is not taken for a message that does not decode.
type connReader struct {
	io.Reader
	err error
}

func (r *connReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func (c *streamCore[I, O]) Receive() (I, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if err := c.peerError(); err != nil {
		var i I
		return i, err
	}
	msg, decodeErr, err := c.receiveRaw()
	if decodeErr != nil {
		var i I
		c.setPeerError(decodeErr)
		return i, c.peerError()
	}
	if err != nil {
		var peerErr error
		cause := c.forcedCause()
		switch {
		case cause != nil:
			peerErr = cause
		case websocket.IsCloseError(
			err,
			websocket.CloseNormalClosure,
			websocket.CloseNoStatusReceived,
			websocket.CloseAbnormalClosure,
		):
			peerErr = io.EOF
		case websocket.IsCloseError(err, contextCancelledCloseCode):
			peerErr = context.Canceled
		default:
			peerErr = freighter.ErrStreamClosed
		}
		peerErr = errors.WithStack(peerErr)
		var i I
		c.setPeerError(peerErr)
		return i, c.peerError()
	}
	if msg.Type == WSMessageTypeClose {
		peerErr := c.errs.Decode(msg.Err)
		if peerErr == nil {
			peerErr = io.EOF
		}
		c.setPeerError(peerErr)
		return msg.Payload, c.peerError()
	}
	return msg.Payload, nil
}

func (c *streamCore[I, O]) close() error {
	close(c.normalShutdownSig)
	<-c.successfulShutdown
	return c.conn.Close()
}

func (c *streamCore[I, O]) forcedCause() error {
	cause := c.cause()
	if cause == nil || errors.Is(cause, context.Canceled) {
		return nil
	}
	return cause
}

// listenForContextCancellation is a goroutine that listens for the context to be
// canceled and shuts down the stream forcefully if it is. We need this as the WebSocket
// implementation itself doesn't support context cancellation.
func (c *streamCore[I, O]) listenForContextCancellation() {
	defer close(c.successfulShutdown)
	select {
	case <-c.normalShutdownSig:
		return
	case <-c.serverShutdownSig:
		if err := c.conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(contextCancelledCloseCode, ""),
			time.Now().Add(closeReadWriteDeadline),
		); err != nil && !errors.Is(err, websocket.ErrCloseSent) {
			c.L.Error("error sending close message: %v \n", zap.Error(err))
		}
		// A peer that never answers the close message blocks the reader forever, and
		// the server's shutdown with it.
		if err := c.conn.SetReadDeadline(
			time.Now().Add(closeReadWriteDeadline),
		); err != nil {
			c.L.Error("error setting close read deadline", zap.Error(err))
		}
	case <-c.forced:
		// no close frame: the handler returns and the normal close sends the cause
		if err := c.conn.SetReadDeadline(time.Now()); err != nil {
			c.L.Error("error setting forced read deadline", zap.Error(err))
		}
	}
}
