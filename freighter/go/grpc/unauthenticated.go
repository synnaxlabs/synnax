// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
	xtime "github.com/synnaxlabs/x/time"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/tap"
)

// UnauthenticatedLimits bounds what the connections with no authenticated caller hold
// in a server. A connection leaves the limits for good when a middleware calls
// freighter.Authenticated on one of its requests.
type UnauthenticatedLimits struct {
	// Clock schedules the end of ReceiveTimeout.
	Clock xtime.Clock
	// ReceiveTimeout bounds how long a request to a UnaryServer takes to arrive,
	// counted from its headers. A slower request fails with DeadlineExceeded. The
	// middleware runs first, so the request of an authenticated caller has no such
	// bound.
	ReceiveTimeout time.Duration
	// TotalSize is how many bytes of requests in progress all the connections hold
	// together. Past it, the server closes each connection that receives more than
	// ConnSize.
	TotalSize int64
	// ConnSize is how many bytes a connection can always hold, so that a small request,
	// such as a login, gets through when the others hold TotalSize.
	ConnSize int64
}

// ServerOptions returns the options that apply the limits to a server that uses creds.
// They set the credentials and the tap handle of the server.
func (l UnauthenticatedLimits) ServerOptions(
	creds credentials.TransportCredentials,
) []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.Creds(limitCredentials{
			TransportCredentials: creds,
			budget:               &budget{limits: l},
		}),
		grpc.InTapHandle(beginRequest),
		grpc.ChainStreamInterceptor(func(
			srv any,
			stream grpc.ServerStream,
			_ *grpc.StreamServerInfo,
			handler grpc.StreamHandler,
		) error {
			// The middleware runs before the server reads a message of a stream.
			r, ok := stream.Context().Value(limitedRequestKey{}).(*limitedRequest)
			if ok && r.detach() {
				r.end()
			}
			return handler(srv, stream)
		}),
	}
}

// budget counts the bytes that the connections with no authenticated caller hold.
type budget struct {
	limits UnauthenticatedLimits
	held   atomic.Int64
}

// limitCredentials puts each connection that it accepts under budget.
type limitCredentials struct {
	credentials.TransportCredentials
	budget *budget
}

// ServerHandshake implements credentials.TransportCredentials.
func (c limitCredentials) ServerHandshake(
	conn net.Conn,
) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := c.TransportCredentials.ServerHandshake(conn)
	if err != nil {
		return nil, nil, err
	}
	return &limitedConn{Conn: conn, budget: c.budget}, info, nil
}

var errConnSize = errors.New(
	"connection with no authenticated caller held too much of its requests",
)

// limitedConn counts the bytes of its requests in progress until a caller
// authenticates.
type limitedConn struct {
	net.Conn
	budget *budget
	// free is set when a caller authenticates or the connection closes.
	free atomic.Bool
	// mu guards the fields below and each change of free.
	mu       sync.Mutex
	requests int
	held     int64
}

// limitedAddr gives the tap handle, which sees only the peer of a request, the
// connection of the request.
type limitedAddr struct {
	net.Addr
	conn *limitedConn
}

// RemoteAddr implements net.Conn.
func (c *limitedConn) RemoteAddr() net.Addr {
	return limitedAddr{Addr: c.Conn.RemoteAddr(), conn: c}
}

// Read implements net.Conn.
func (c *limitedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.free.Load() || c.hold(int64(n)) {
		return n, err
	}
	return 0, errConnSize
}

// Close implements net.Conn.
func (c *limitedConn) Close() error {
	c.release()
	return c.Conn.Close()
}

// hold counts n more bytes. It returns false when the connection must close.
func (c *limitedConn) hold(n int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.free.Load() {
		return true
	}
	if c.requests == 0 {
		c.drop()
	}
	c.held += n
	limits := c.budget.limits
	return c.budget.held.Add(n) <= limits.TotalSize || c.held <= limits.ConnSize
}

// drop stops counting the bytes held so far. The caller holds mu.
func (c *limitedConn) drop() {
	c.budget.held.Add(-c.held)
	c.held = 0
}

// release ends the limits of the connection.
func (c *limitedConn) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.free.Store(true)
	c.drop()
}

type limitedRequestKey struct{}

// limitedRequest is the context of a request on a limitedConn.
type limitedRequest struct {
	context.Context
	conn *limitedConn
	// timer ends the request if it does not arrive in time.
	timer xtime.Timer
	// detach stops the call of end when the request ends. It returns false when end
	// was already called.
	detach func() bool
}

// beginRequest puts a request under the limits of its connection.
func beginRequest(ctx context.Context, _ *tap.Info) (context.Context, error) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return ctx, nil
	}
	addr, ok := p.Addr.(limitedAddr)
	if !ok || addr.conn.free.Load() {
		return ctx, nil
	}
	c := addr.conn
	c.mu.Lock()
	c.requests++
	c.mu.Unlock()
	ctx, cancel := context.WithCancelCause(ctx)
	r := &limitedRequest{Context: ctx, conn: c}
	limits := c.budget.limits
	r.timer = limits.Clock.RunAt(
		limits.Clock.Now().Add(limits.ReceiveTimeout),
		func() { cancel(context.DeadlineExceeded) },
	)
	r.detach = context.AfterFunc(ctx, r.end)
	return freighter.WithOnAuthenticated(r, r.authenticated), nil
}

// authenticated ends the limits of the request and of its connection.
func (r *limitedRequest) authenticated() {
	r.conn.release()
	r.timer.Stop()
}

// received ends the time that the unary request of ctx has to arrive.
func received(ctx context.Context) {
	if r, ok := ctx.Value(limitedRequestKey{}).(*limitedRequest); ok {
		r.timer.Stop()
	}
}

// end stops counting the request.
func (r *limitedRequest) end() {
	r.timer.Stop()
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()
	if r.conn.requests--; r.conn.requests == 0 {
		r.conn.drop()
	}
}

// Value implements context.Context.
func (r *limitedRequest) Value(key any) any {
	if _, ok := key.(limitedRequestKey); ok {
		return r
	}
	return r.Context.Value(key)
}

// Err implements context.Context. gRPC picks the status of the request from it.
func (r *limitedRequest) Err() error {
	err := r.Context.Err()
	if err != nil && errors.Is(context.Cause(r.Context), context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return err
}
