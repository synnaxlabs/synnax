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
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"go.uber.org/zap"
)

// serveConnections serves the connections of Connections on the Branches that a
// connection of a Listener can reach after its handshake. The multiplexer waits for
// each connection that has sent no request yet, and only Close of Connections ends one,
// so the run does not wait for the multiplexer. closeConnections does.
func (s *Server) serveConnections(sCtx signal.Context) {
	lis := &drainedListener{
		Listener: s.Connections,
		ins:      s.Instrumentation,
		conns:    make(chan net.Conn),
		done:     make(chan struct{}),
	}
	mux, kind := newMux(lis), connKindPlain
	if !*s.Security.Insecure {
		mux = newMux(tlsOnlyListener{Listener: lis, ins: s.Instrumentation})
		kind = connKindNoHandshake
	}
	branches := lo.Filter(s.Branches, func(b Branch, _ int) bool {
		return b.Routing().ServesConnections
	})
	s.startBranches(sCtx, branches, s.Listeners[0], mux, kind)
	given, cancel := signal.WithCancel(
		context.WithoutCancel(sCtx),
		signal.WithInstrumentation(s.Instrumentation),
	)
	s.given = given
	given.Go(func(context.Context) error {
		return filterCloserError(lis.serve())
	},
		signal.WithKey("connections"),
		signal.RecoverWithErrOnPanic(),
		signal.CancelOnFail(),
	)
	given.Go(func(context.Context) error {
		return filterCloserError(mux.Serve())
	},
		signal.WithKey("connections_mux"),
		signal.RecoverWithErrOnPanic(),
		signal.CancelOnFail(),
	)
	sCtx.Go(func(ctx context.Context) error {
		defer cancel()
		select {
		case <-ctx.Done():
			return lis.Close()
		case <-given.Done():
			// The run returns this failure, so Close must not return it again.
			err := given.Wait()
			s.given = nil
			return err
		}
	}, signal.WithKey("connections_run"), signal.CancelOnFail())
}

// closeConnections ends each connection that Connections gave, and waits until the
// Server takes no more of them.
func (s *Server) closeConnections() error {
	if s.Connections == nil {
		return nil
	}
	err := s.Connections.Close()
	if s.given != nil {
		err = errors.Combine(err, s.given.Wait())
	}
	return err
}

// drainedListener gives the Branches the connections of its Listener. Close of the
// Listener ends each connection, so Close of a Branch only ends Accept here, and the
// Branch can finish its calls.
type drainedListener struct {
	net.Listener
	ins   alamos.Instrumentation
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

// serve hands each connection to Accept until the Listener closes.
func (l *drainedListener) serve() error {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return errors.Combine(err, l.Close())
		}
		select {
		case l.conns <- conn:
		case <-l.done:
			if err := conn.Close(); err != nil {
				l.ins.L.Warn("failed to close a late connection", zap.Error(err))
			}
		}
	}
}

// Accept implements net.Listener.
func (l *drainedListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close implements net.Listener.
func (l *drainedListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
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
