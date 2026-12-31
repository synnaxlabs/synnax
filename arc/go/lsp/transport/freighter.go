// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package transport serves the Arc LSP over a Freighter stream. The Core uses it to
// give clients an Arc language server.
package transport

import (
	"context"
	"io"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/arc/lsp"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xlsp "github.com/synnaxlabs/x/lsp"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.lsp.dev/jsonrpc2"
)

type JSONRPCMessage struct {
	Content string `json:"content"`
}

const DefaultMaxContentLength = 10 * 1024 * 1024 // 10MB

var errContentLengthExceeded = errors.New(
	"[transport] - content length exceeded maximum allowed size",
)

// streamAdapter wraps a Freighter stream to implement jsonrpc2.Stream. Each Freighter
// message carries one fully-encoded JSON-RPC envelope in Content. jsonrpc2 v1 requires
// Write to be safe for concurrent use (unlike v0.10, which serialized writes in the
// Conn), so writeMu serializes Send: the underlying freighter/websocket stream panics
// on concurrent writes. Reads run on the Conn's single read goroutine.
type streamAdapter struct {
	stream           freighter.ServerStream[JSONRPCMessage, JSONRPCMessage]
	closed           atomic.Bool
	maxContentLength int
	// writeMu serializes concurrent Write callers (handler responses racing async
	// diagnostic/semantic-token notifications).
	writeMu sync.Mutex
	// ready gates the first Read until the server's client dispatcher has been wired
	// via SetClient, so an eager client cannot trigger a notification handler that
	// publishes diagnostics before the client is set.
	ready chan struct{}
}

var _ jsonrpc2.Stream = (*streamAdapter)(nil)

func (s *streamAdapter) Read(ctx context.Context) (jsonrpc2.Message, int64, error) {
	select {
	case <-s.ready:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	if s.closed.Load() {
		return nil, 0, io.EOF
	}
	msg, err := s.stream.Receive(ctx)
	if err != nil {
		return nil, 0, err
	}
	if len(msg.Content) > s.maxContentLength {
		return nil, 0, errContentLengthExceeded
	}
	decoded, err := jsonrpc2.DecodeMessage([]byte(msg.Content))
	if err != nil {
		return nil, 0, err
	}
	return decoded, int64(len(msg.Content)), nil
}

func (s *streamAdapter) Write(
	ctx context.Context,
	msg jsonrpc2.Message,
) (int64, error) {
	if s.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	data, err := jsonrpc2.EncodeMessage(msg)
	if err != nil {
		return 0, err
	}
	if len(data) > s.maxContentLength {
		return 0, errContentLengthExceeded
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	// Re-check under the lock: a Write that passed the early check while Close held
	// the mutex must not reach the fenced stream.
	if s.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	if err := s.stream.Send(ctx, JSONRPCMessage{Content: string(data)}); err != nil {
		return 0, err
	}
	return int64(len(data)), nil
}

// Close fences the stream: it waits for an in-flight Send to drain and fails every
// later Write before it reaches the stream. Freighter streams are single-writer, so
// no notification may touch the stream once the handler starts its own teardown
// writes.
func (s *streamAdapter) Close() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.closed.Store(true)
	return nil
}

type Config struct {
	// Server is the LSP server that handles the messages of Stream.
	//
	// [REQUIRED]
	Server *lsp.Server
	// Stream is the Freighter stream that carries the JSON-RPC messages.
	//
	// [REQUIRED]
	Stream freighter.ServerStream[JSONRPCMessage, JSONRPCMessage]
	// MaxContentLength is the largest message in bytes that the transport reads or
	// writes.
	//
	// [OPTIONAL] - Defaults to 10 MiB.
	MaxContentLength int
}

var _ config.Config[Config] = (*Config)(nil)

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("server", c.Server)
	v.NotNil("stream", c.Stream)
	v.Positive("max_content_length", c.MaxContentLength)
	return v.Error()
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Stream = override.Nil(c.Stream, other.Stream)
	c.Server = override.Nil(c.Server, other.Server)
	c.MaxContentLength = override.Numeric(c.MaxContentLength, other.MaxContentLength)
	return c
}

// errConnClosed is the cause of a Server run that ends with its connection.
var errConnClosed = errors.New("lsp connection closed")

// ServeFreighter serves cfg.Server over cfg.Stream until the connection ends. It runs
// the Server for the life of the connection.
func ServeFreighter(ctx context.Context, cfgs ...Config) (err error) {
	cfg, err := config.New(Config{MaxContentLength: DefaultMaxContentLength}, cfgs...)
	if err != nil {
		return err
	}
	adapter := &streamAdapter{
		stream:           cfg.Stream,
		maxContentLength: cfg.MaxContentLength,
		ready:            make(chan struct{}),
	}
	conn, client := xlsp.NewConn(ctx, cfg.Server, adapter)
	defer func() {
		err = errors.Combine(err, conn.Close())
	}()
	cfg.Server.SetClient(client)
	runCtx, stop := context.WithCancelCause(ctx)
	runErr := make(chan error, 1)
	go func() { runErr <- cfg.Server.Run(runCtx) }()
	close(adapter.ready)
	<-conn.Done()
	// No analysis publishes after Run returns.
	stop(errConnClosed)
	err = <-runErr
	// Fence the adapter before returning: Freighter writes its own close frames
	// after the handler exits, and a republish notification still in flight would
	// race them on the WebSocket. Shutdown then stops the external change observer
	// and drains the republish goroutine, whose writes now fail fast at the fence.
	err = errors.Combine(errors.Combine(err, conn.Err()), adapter.Close())
	return errors.Combine(err, cfg.Server.Shutdown(ctx))
}
