// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"context"
	"io"
	"net"

	"github.com/soheilhy/cmux"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/signal"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// PlainLoopbackHost returns the loopback address at which a program on this computer
// connects to l without TLS. ok is false when l has PlainLoopback unset, and when its
// host is one network address or name. The Core also accepts connections at 127.0.0.1
// for such a host, but on macOS and Windows another program can hold the port there,
// and only TLS tells the two apart.
func (l Listener) PlainLoopbackHost() (host string, ok bool) {
	if !l.PlainLoopback {
		return "", false
	}
	if l.includesLoopback() {
		return loopbackHost, true
	}
	if ip, ok := l.hostIP(); !ok || !ip.IsLoopback() {
		return "", false
	}
	return l.Address.Host, true
}

// servePlainLoopback takes from root each HTTP connection without TLS whose peer has a
// loopback address, and serves the Branches on them.
func (s *Server) servePlainLoopback(sCtx signal.Context, l Listener, root cmux.CMux) {
	mux := newMux(root.MatchWithWriters(
		fromLoopback(cmux.HTTP1Fast()),
		fromLoopback(cmux.HTTP2()),
	))
	s.startBranches(sCtx, s.Branches, l, mux, connKindNoHandshake)
	sCtx.Go(func(context.Context) error {
		return filterCloserError(mux.Serve())
	},
		signal.WithKey("plain_loopback_mux_"+xnet.HostPort(l.Address, 0)),
		signal.RecoverWithErrOnPanic(),
	)
}

// fromLoopback limits m to connections whose peer has a loopback address. It reads the
// address of the connection itself, because a client can write anything it sends.
func fromLoopback(m cmux.Matcher) cmux.MatchWriter {
	return func(w io.Writer, r io.Reader) bool {
		conn, ok := w.(net.Conn)
		if !ok {
			return false
		}
		addr, ok := conn.RemoteAddr().(*net.TCPAddr)
		return ok && addr.IP.IsLoopback() && m(r)
	}
}

// plainListener marks each connection that a Branch gets with NoHandshake set, so that
// plainCredentials can tell them from every other connection.
type plainListener struct{ net.Listener }

// Accept implements net.Listener.
func (l plainListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return plainConn{Conn: conn}, nil
}

type plainConn struct{ net.Conn }

// plainCredentials are the credentials of a gRPC server that serves TLS. They accept a
// connection without TLS only when plainListener marked it, and report it as one with
// no security. MuxCredentials refuses every other one.
type plainCredentials struct{ *fgrpc.MuxCredentials }

var _ credentials.TransportCredentials = plainCredentials{}

// ServerHandshake implements credentials.TransportCredentials.
func (c plainCredentials) ServerHandshake(
	conn net.Conn,
) (net.Conn, credentials.AuthInfo, error) {
	if plain, ok := conn.(plainConn); ok {
		return insecure.NewCredentials().ServerHandshake(plain)
	}
	return c.MuxCredentials.ServerHandshake(conn)
}

// Clone implements credentials.TransportCredentials.
func (c plainCredentials) Clone() credentials.TransportCredentials {
	return plainCredentials{MuxCredentials: &fgrpc.MuxCredentials{
		Instrumentation: c.Instrumentation,
	}}
}
