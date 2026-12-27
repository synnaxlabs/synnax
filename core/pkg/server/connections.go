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
	"net"

	"github.com/synnaxlabs/alamos"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/x/signal"
	"go.uber.org/zap"
)

// serveConnections serves the connections of Connections on the Branches that a
// connection of a Listener can reach after its handshake.
func (s *Server) serveConnections(sCtx signal.Context) {
	lis := &sharedListener{Listener: s.Connections}
	s.listeners = append(s.listeners, lis)
	mux, kind := newMux(lis), connKindPlain
	if !*s.Security.Insecure {
		mux = newMux(tlsOnlyListener{Listener: lis, ins: s.Instrumentation})
		kind = connKindNoHandshake
	}
	s.startBranches(sCtx, s.Listeners[0], mux, kind)
	sCtx.Go(func(context.Context) error {
		return filterCloserError(mux.Serve())
	}, signal.WithKey("connections_mux"), signal.RecoverWithErrOnPanic())
}

// tlsOnlyListener closes each connection that no TLS connection carries.
type tlsOnlyListener struct {
	net.Listener
	ins alamos.Instrumentation
}

// Accept implements net.Listener.
func (l tlsOnlyListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if _, ok := fhttp.TLSConn(conn); ok {
			return conn, nil
		}
		l.ins.L.Warn(
			"closed a connection without TLS, because this Core serves its API only "+
				"over TLS",
			zap.Stringer("peer", conn.RemoteAddr()),
			zap.NamedError("close_error", conn.Close()),
		)
	}
}
