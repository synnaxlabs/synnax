// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package freighter

import (
	"context"

	"github.com/synnaxlabs/x/address"
)

// StreamClient is the client side interface of a transport that asynchronously streams
// a series of requests and responses between a client and server.
type StreamClient[RQ, RS Payload] interface {
	Transport
	// Stream opens a stream to the target server using the given context. If
	// the stream cannot be opened (ex. the server cannot be reached), Stream
	// will return an error. For the semantics of stream operation, see the
	// ClientStream interface.
	Stream(ctx context.Context, target address.Address) (ClientStream[RQ, RS], error)
}

// StreamServer is the server side interface of a transport that asynchronously streams
// a series of requests and responses between a client and server.
type StreamServer[RQ, RS Payload] interface {
	Transport
	// BindHandler is called by the server to handle a request from the client. If
	// the context is cancelled, the server is expected to discard unprocessed
	// requests, free resources related to the stream, and return an error to
	// the caller (ideally this error should wrap a context error in some form).
	//
	// Transient errors (errors that may be fatal to a request, but not to the stream)
	// should be returned as part of the response itself. This is typically in the
	// form of an 'Details' struct field in the response type RS.
	//
	// Fatal errors (errors that prevent the server from processing any future requests)
	// should be returned from the handle function itself (handler). If the handle
	// function returns nil, the server will close the stream, returning a final io.EOF
	// error to the client. If the handle function returns an error, the server will
	// close the stream and return the error to the client.
	//
	// For details on the semantics of the handle function, see the ServerStream
	// interface.
	BindHandler(handler func(ctx context.Context, server ServerStream[RQ, RS]) error)
}

// ClientStream is a client side stream. ClientStream differs from ServerStream in that
// the client has an explicit CloseSend method to let the server know that it is done
// sending messages.
type ClientStream[RQ, RS Payload] interface {
	// StreamReceiver - Receive blocks until a message is received from the
	// server or the stream is closed.
	//
	// Failure Behavior:
	//
	// 1. If the server closed the stream -> If the server closed the
	// stream with a nil error, returns io.EOF. Otherwise, returns
	// the error the server closed with.
	//
	// 2. If the client called CloseSend -> Has no effect on the behavior of Receive.
	//
	// 3. If the context is cancelled by either the client or server -> Returns
	// the context error.
	//
	// 4. If the transport fails -> Returns the error that caused the transport
	// to fail.
	//
	// Repeated calls to Receive will immediately return the same error
	// the stream closed with. The end of the context of one call does not close the
	// stream, so a later call can return a message.
	StreamReceiver[RS]
	// StreamSenderCloser -
	//
	// Send sends a message to the server. Send is non-blocking,
	// meaning that the message is not guaranteed to be received by the server even if
	// send returns.
	//
	// Failure Behavior:
	//
	// 1. If the server closed the stream -> Returns a io.EOF error
	// regardless of the error the server exited with (even a nil error).
	// The caller can discover the error by calling Receive.
	//
	// 2. If the client called CloseSend -> Returns a freighter.ErrStreamClosed error.
	//
	// 3. If the transport fails -> Returns the error that caused the transport
	// to fail.
	//
	// If the client continues to call Send after receiving an error, Send will continue
	// to return the same error. This excludes a call whose context ended before the
	// transport took the message.
	//
	// CloseSend lets the server know it's time to shut down. If the client attempts to
	// call Send after CloseSend, Send will return ErrStreamClosed. The client is free
	// to continue receiving messages from the server after calling CloseSend.
	StreamSenderCloser[RQ]
}

// ServerStream is the server side interface of Stream freighter. ServerStream
// is provided to the caller within a Stream handle. As a result, ServerStream
// provides no `Close` method to the caller.
type ServerStream[RQ, RS Payload] interface {
	// StreamReceiver - Receive blocks until a message is received from the
	// client or the stream closes.
	//
	// Failure Behavior:
	//
	// 1. If the client called CloseSend -> Returns a io.EOF error.
	//
	// 2. If the server handler has returned -> This is most likely a programming
	// error where a separate goroutine is writing to the stream after the handler
	// returns. In this case, the server will return a context.Canceled error.
	//
	// 3. If the transport fails -> Returns the error that caused the transport
	// to fail.
	//
	// Repeated calls to Receive will immediately return the same error. The end of the
	// context of one call does not close the stream, so a later call can return a
	// message.
	StreamReceiver[RQ]
	// StreamSender - Send sends a message to the client. Send is non-blocking, meaning
	// the message is not guaranteed to be delivered even if Send returns.
	//
	// Failure Behavior:
	//
	// 1. If the client called CloseSend -> Has no effect on the behavior of Send.
	//
	// 2. If the server handler has returned -> This is most likely a programming error
	// where a separate goroutine is writing to the stream after the handler returns. In
	// this case, the server will return either a context.Canceled or
	// freighter.ErrStreamClosed error.
	//
	// 3. If the transport fails -> Returns the error that caused the transport
	// to fail.
	//
	// Repeated calls to Send will immediately return the same error. This excludes a
	// call whose context ended before the transport took the message.
	StreamSender[RS]
}

// StreamReceiver is an entity that can receive payloads.
type StreamReceiver[P Payload] interface {
	// Receive returns the next payload. ctx bounds the work of this call, such as the
	// translation of the payload. The end of ctx does not end the stream, and a
	// transport that cannot stop a read ignores it.
	Receive(ctx context.Context) (P, error)
}

// StreamSender is an entity that can send payloads.
type StreamSender[P Payload] interface {
	// Send sends payload. ctx bounds the work of this call, such as the translation of
	// the payload. A Send that ctx interrupts can end the sending side of the stream.
	Send(ctx context.Context, payload P) error
}

// StreamSenderCloser is a type that can send messages as well as close the
// sending end of a stream.
type StreamSenderCloser[P Payload] interface {
	StreamSender[P]
	CloseSend() error
}

// SenderNopCloser wraps a StreamSender so that it can satisfy the StreamSenderCloser
// interface. This lets a ServerStream's StreamSender be used with client side code.
type SenderNopCloser[P Payload] struct{ StreamSender[P] }

// CloseSend implements the StreamSenderCloser interface.
func (SenderNopCloser[P]) CloseSend() error { return nil }
