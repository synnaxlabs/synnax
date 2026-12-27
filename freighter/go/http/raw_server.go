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
	"bufio"
	"context"
	"net"
	nethttp "net/http"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
)

// RawProtocol is the Protocol of the context of a call to a RawServer.
const RawProtocol = "raw"

// RawHandler reads a request and writes the response itself. The context of r is the
// freighter.Context of the call. It ends when the client goes away, and when the router
// stops, so a handler that hijacks its connection must watch it.
//
// The client gets an error that the handler returns before it writes in the form of an
// error of a unary call. An error after that cuts the response off, so that the client
// does not take it for a complete one. A panic with http.ErrAbortHandler does the same.
type RawHandler func(w nethttp.ResponseWriter, r *nethttp.Request) error

// RawServer serves one route with a RawHandler, behind the same middleware as a unary
// or stream server. The middleware sees each request as a stream, because it can last
// as long as one.
//
// The StreamWriteDeadline of the router bounds each write and each flush of a response,
// so a client that stops reading ends the call, and a long response has no limit as a
// whole. RequestSizeLimit does not hold: the handler bounds what it reads. No limit
// holds for a connection that the handler hijacks.
type RawServer struct {
	freighter.MiddlewareCollector
	ins     alamos.Instrumentation
	router  *Router
	errs    *errors.Codec
	handler RawHandler
}

var (
	_ freighter.Transport = (*RawServer)(nil)
	_ nethttp.Handler     = (*RawServer)(nil)
)

// NewRawServer registers a server for the requests that match pattern, which has the
// form of a net/http.ServeMux pattern, such as "GET /files/{name}" or
// "/files/{path...}". The mux decodes what a wildcard matches, so a handler that passes
// the path on reads it from r.URL.EscapedPath. Run runs the handler, so a request waits
// until Run starts. The caller attaches the handler with BindHandler.
func (r *Router) NewRawServer(pattern string) *RawServer {
	s := &RawServer{ins: r.cfg.Instrumentation, router: r, errs: r.cfg.Errors}
	r.register(pattern, s)
	return s
}

// Report implements freighter.Transport.
func (*RawServer) Report() alamos.Report {
	return alamos.Report{"protocol": RawProtocol}
}

// BindHandler sets the handler of the route.
func (s *RawServer) BindHandler(handler RawHandler) { s.handler = handler }

// errAborted is the error of a handler that panics with http.ErrAbortHandler.
var errAborted = errors.New("the handler cut its response off")

// ServeHTTP implements http.Handler.
func (s *RawServer) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) {
	call := &rawCall{server: s, r: r, w: &rawResponse{
		ResponseWriter: w,
		deadline:       s.router.cfg.StreamWriteDeadline,
	}}
	err := s.router.serveStream(r.Context().Done(), call.run)
	if err == nil {
		err = call.err
	}
	if err == nil {
		return
	}
	if call.w.started || errors.Is(err, errAborted) {
		panic(nethttp.ErrAbortHandler)
	}
	discardBody(s.ins, r, call.handling)
	writeError(s.ins, s.errs, w, r, err)
}

// rawCall is one request to a RawServer, and the finalizer of its middleware.
type rawCall struct {
	server *RawServer
	w      *rawResponse
	r      *nethttp.Request
	err    error
	// handling is true once the handler starts.
	handling bool
}

// run serves the request until it ends or ctx does.
func (c *rawCall) run(ctx context.Context) {
	fCtx := parseRequest(c.r, address.Address(c.r.URL.Path), true)
	fCtx.Protocol = RawProtocol
	// The context of the request holds the connection, which ctx does not.
	reqCtx, cancel := context.WithCancel(c.r.Context())
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	fCtx.Context = reqCtx
	_, c.err = c.server.Exec(fCtx, c)
}

// Finalize implements middleware.Finalizer.
func (c *rawCall) Finalize(ctx freighter.Context) (oCtx freighter.Context, err error) {
	// The recovery middleware would report this panic as a fault of the handler.
	defer func() {
		switch p := recover(); p {
		case nil:
		case nethttp.ErrAbortHandler:
			err = errAborted
		default:
			panic(p)
		}
	}()
	c.handling = true
	oCtx = freighter.Context{Protocol: ctx.Protocol, Params: make(freighter.Params)}
	return oCtx, c.server.handler(c.w, c.r.WithContext(ctx))
}

// rawResponse records whether the handler started its response, and bounds each write.
type rawResponse struct {
	nethttp.ResponseWriter
	deadline time.Duration
	started  bool
}

// Unwrap returns the writer under w, for http.ResponseController.
func (w *rawResponse) Unwrap() nethttp.ResponseWriter { return w.ResponseWriter }

// WriteHeader implements http.ResponseWriter.
func (w *rawResponse) WriteHeader(code int) {
	// Every other 1xx code comes before the header of the response.
	if code >= nethttp.StatusOK || code == nethttp.StatusSwitchingProtocols {
		w.started = true
	}
	w.ResponseWriter.WriteHeader(code)
}

// start marks the response as started and gives the next write its deadline. net/http
// clears the deadline after the request.
func (w *rawResponse) start() error {
	w.started = true
	return errors.Skip(
		nethttp.NewResponseController(w.ResponseWriter).
			SetWriteDeadline(time.Now().Add(w.deadline)),
		nethttp.ErrNotSupported,
	)
}

// Write implements http.ResponseWriter.
func (w *rawResponse) Write(p []byte) (int, error) {
	if err := w.start(); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(p)
}

// FlushError sends what the handler wrote, for http.ResponseController.
func (w *rawResponse) FlushError() error {
	if err := w.start(); err != nil {
		return err
	}
	return nethttp.NewResponseController(w.ResponseWriter).Flush()
}

// Hijack implements http.Hijacker.
func (w *rawResponse) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := nethttp.NewResponseController(w.ResponseWriter).Hijack()
	w.started = w.started || err == nil
	return conn, rw, err
}
