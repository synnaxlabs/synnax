// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package conn

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	"go.uber.org/zap"
)

const (
	// maxStreams is how many streams the other Core can hold open. Each open plot,
	// schematic, and unary call of a person holds one.
	maxStreams = 4096
	// maxUnread is how much of one stream waits for its reader.
	maxUnread = 256 << 10
	// maxUnreadTotal has room for each stream, so a reader that stops holds up no other
	// stream. maxTransit bounds what is on the way.
	maxUnreadTotal = 1 << 30
)

// Listener is a net.Listener whose connections come from other Cores. Each one is a
// plain connection of a server, except that it counts as TLS when TLS carries it.
type Listener struct {
	ins     alamos.Instrumentation
	streams chan net.Conn
	done    chan struct{}
	end     sync.Once
	// leaving closes when Leave begins.
	leaving chan struct{}
	leave   sync.Once
	// held is held for reading while a connection of Serve lives.
	held sync.RWMutex
}

var _ net.Listener = (*Listener)(nil)

// NewListener returns a Listener that is ready for Serve.
func NewListener(ins alamos.Instrumentation) *Listener {
	return &Listener{
		ins:     ins,
		streams: make(chan net.Conn),
		done:    make(chan struct{}),
		leaving: make(chan struct{}),
	}
}

// Serve accepts what the other Core opens over conn until conn or l ends, and returns
// why conn ended. The other Core must give its end of the connection to Caller.Use.
//
// A server that sets ConnContext of freighter/http serves each request on what within
// returns for its context.
func (l *Listener) Serve(
	conn *Conn,
	within func(context.Context) context.Context,
) error {
	// Each handler holds serving, which http.Server does not wait for.
	var serving sync.RWMutex
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serving.RLock()
			defer serving.RUnlock()
			if !conn.hasEnded() {
				l.serveStream(stream{carrier: conn, within: within}, w, r)
			}
		}),
		Protocols: onlyHTTP2(),
		HTTP2:     http2Config(),
		// A Conn takes no deadline. It ends on its own when the other Core is silent.
		ReadHeaderTimeout: maxAge,
	}
	accepted := make(chan struct{})
	l.held.RLock()
	select {
	case <-l.leaving:
		defer l.held.RUnlock()
		// An answer to a request would look like a Core that is on.
		conn.leave()
		return conn.wait()
	default:
	}
	go func() {
		defer close(accepted)
		defer l.held.RUnlock()
		select {
		case <-l.leaving:
			conn.leave()
		case <-l.done:
			conn.stop(net.ErrClosed)
		case <-conn.done:
		}
	}()
	err := srv.Serve(&single{conn: conn})
	<-accepted
	cause := conn.wait()
	// conn has ended, so a handler that starts later does nothing.
	serving.Lock()
	defer serving.Unlock()
	return errors.Combine(cause, errors.Skip(err, net.ErrClosed))
}

func (l *Listener) serveStream(s stream, w http.ResponseWriter, r *http.Request) {
	near, far := net.Pipe()
	s.Conn = near
	select {
	case l.streams <- s:
	case <-s.carrier.done:
		return
	}
	// The other Core waits for the head before it sends.
	out := flusher{ResponseWriter: w, ctl: http.NewResponseController(w)}
	if _, err := out.Write(nil); err != nil {
		logEnd(l.ins, errors.Combine(err, far.Close()))
		return
	}
	logEnd(l.ins, join(far, r.Body, out))
}

// Accept implements net.Listener.
func (l *Listener) Accept() (net.Conn, error) {
	select {
	case s := <-l.streams:
		return s, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Leave tells each other Core that this one shuts down, and ends the connections of
// Serve. The Caller.Use there returns ErrShutDown. Leave returns once the connections
// have ended, after about one second at most. A later Serve does the same at once.
func (l *Listener) Leave() {
	l.leave.Do(func() { close(l.leaving) })
	l.held.Lock()
	defer l.held.Unlock()
}

// IsLeaving reports whether Leave has begun.
func (l *Listener) IsLeaving() bool {
	select {
	case <-l.leaving:
		return true
	default:
		return false
	}
}

// Close implements net.Listener. It ends each connection of Serve, and does not tell
// the other Core why.
func (l *Listener) Close() error {
	l.end.Do(func() { close(l.done) })
	return nil
}

// Addr implements net.Listener.
func (*Listener) Addr() net.Addr { return &net.TCPAddr{} }

// single is a net.Listener of one connection.
type single struct {
	conn *Conn
	once sync.Once
}

// Accept implements net.Listener.
func (s *single) Accept() (conn net.Conn, err error) {
	s.once.Do(func() { conn = s.conn })
	if conn != nil {
		return conn, nil
	}
	<-s.conn.done
	return nil, net.ErrClosed
}

// Close implements net.Listener.
func (*single) Close() error { return nil }

// Addr implements net.Listener.
func (s *single) Addr() net.Addr { return s.conn.LocalAddr() }

// stream is one stream of a Conn as a connection of its own.
type stream struct {
	net.Conn
	carrier *Conn
	within  func(context.Context) context.Context
}

// Read implements net.Conn. It fails when the connection that carries s ended, so what
// came before never looks like a whole answer.
func (s stream) Read(p []byte) (int, error) {
	n, err := s.Conn.Read(p)
	if errors.Is(err, io.EOF) && s.carrier.hasEnded() {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

// NetConn returns the connection that carries s.
func (s stream) NetConn() net.Conn { return s.carrier }

// ConnContext returns the context of the requests on s.
func (s stream) ConnContext(ctx context.Context) context.Context {
	return s.within(ctx)
}

// LocalAddr implements net.Conn.
func (s stream) LocalAddr() net.Addr { return s.carrier.LocalAddr() }

// RemoteAddr implements net.Conn.
func (s stream) RemoteAddr() net.Addr { return s.carrier.RemoteAddr() }

// flusher sends each write at once.
type flusher struct {
	http.ResponseWriter
	ctl *http.ResponseController
}

// Write implements io.Writer.
func (f flusher) Write(p []byte) (int, error) {
	n, err := f.ResponseWriter.Write(p)
	return n, errors.Combine(err, f.ctl.Flush())
}

// Close ends the stream when its handler returns.
func (flusher) Close() error { return nil }

// join copies between a pipe and a stream, both ways, until one of them ends.
func join(pipe net.Conn, in io.ReadCloser, out io.WriteCloser) error {
	read := make(chan error, 1)
	go func() {
		_, err := io.Copy(pipe, in)
		read <- errors.Combine(err, pipe.Close())
	}()
	_, err := io.Copy(out, pipe)
	return errors.Join(err, out.Close(), pipe.Close(), in.Close(), <-read)
}

// logEnd logs why a stream ended. A client that goes away is a normal end too.
func logEnd(ins alamos.Instrumentation, err error) {
	if err != nil {
		ins.L.Debug("a stream of a link ended", zap.Error(err))
	}
}

// http2Config returns the limits of both ends of a connection.
func http2Config() *http.HTTP2Config {
	return &http.HTTP2Config{
		MaxConcurrentStreams:          maxStreams,
		MaxReceiveBufferPerStream:     maxUnread,
		MaxReceiveBufferPerConnection: maxUnreadTotal,
	}
}

func onlyHTTP2() *http.Protocols {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return p
}
