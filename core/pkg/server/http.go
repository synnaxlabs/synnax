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
	"cmp"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/alamos"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// SecureHTTPBranch is a Branch that serves HTTP requests behind a TLS multiplexer in
// secure mode. It sends requests under /api/ to Router and every other request to
// Fallback.
type SecureHTTPBranch struct {
	// Router serves the API.
	Router *fhttp.Router
	// Fallback serves every request outside /api/, such as the Console. A nil Fallback
	// answers 404.
	Fallback http.Handler
	// BodyReadTimeout bounds the read of a request body, counted from when its handler
	// starts. The rest of the handler has no time limit.
	//
	// [OPTIONAL] - Defaults to 5 seconds.
	BodyReadTimeout time.Duration
	// ShutdownTimeout bounds how long Stop waits for the requests in flight before it
	// closes their connections.
	//
	// [OPTIONAL] - Defaults to 10 seconds.
	ShutdownTimeout time.Duration
	ins             alamos.Instrumentation
	server          *http.Server
	// endRequests cancels the context of each request in flight when the branch stops.
	endRequests context.CancelFunc
	stopOnce    sync.Once
}

var _ Branch = (*SecureHTTPBranch)(nil)

// Routing implements Branch.
func (*SecureHTTPBranch) Routing() BranchRouting {
	return BranchRouting{
		Policy:   RoutingPolicyServeAlwaysPreferSecure,
		Matchers: []cmux.Matcher{cmux.Any()},
	}
}

// Key implements Branch.
func (*SecureHTTPBranch) Key() string { return "http" }

// The limits that the HTTP server sets on each connection.
const (
	maxHeaderBytes    = int(100 * telem.Kilobyte)
	readHeaderTimeout = 5 * time.Second
	bodyReadTimeout   = 5 * time.Second
	shutdownTimeout   = 10 * time.Second
	// A client that reuses a keep-alive connection as the Core closes it for idleness
	// loses the request, so this must outlast the 30s connectivity poll that keeps a
	// client's connection warm.
	idleTimeout = 2 * time.Minute
)

// Init implements Branch.
func (b *SecureHTTPBranch) Init(ctx BranchContext) {
	b.ins = ctx.Instrumentation
	mux := http.NewServeMux()
	if b.Router != nil {
		mux.Handle("/api/", b.Router)
	}
	if b.Fallback != nil {
		mux.Handle("/", b.Fallback)
	}
	if ctx.Debug {
		bindPprof(mux)
	}
	base, cancel := context.WithCancel(context.Background())
	b.endRequests = cancel
	// The TLS multiplexer hands net/http a decrypted connection, so it serves HTTP/2 on
	// TLS as unencrypted HTTP/2.
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(ctx.TLS != nil)
	b.server = &http.Server{
		Protocols: &protocols,
		Handler: b.boundBodyRead(
			cmp.Or(b.BodyReadTimeout, bodyReadTimeout),
			allowAnyOrigin(mux),
		),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		BaseContext:       func(net.Listener) context.Context { return base },
		ConnContext:       fhttp.ConnContext,
	}
}

// Serve implements Branch.
func (b *SecureHTTPBranch) Serve(ctx BranchContext) error {
	return errors.Skip(b.server.Serve(ctx.Lis), http.ErrServerClosed)
}

// Stop implements Branch. It cancels the requests in flight, waits up to
// ShutdownTimeout for them to finish, and then ends the open streams.
func (b *SecureHTTPBranch) Stop() {
	if b.server == nil {
		return
	}
	b.stopOnce.Do(func() {
		b.endRequests()
		ctx, cancel := context.WithTimeout(
			context.Background(),
			cmp.Or(b.ShutdownTimeout, shutdownTimeout),
		)
		defer cancel()
		if err := b.server.Shutdown(ctx); err != nil {
			b.ins.L.Warn(
				"closing http connections that did not finish in time",
				zap.Error(err),
			)
			if err := b.server.Close(); err != nil {
				b.ins.L.Error("failed to close http server", zap.Error(err))
			}
		}
		if b.Router != nil {
			b.Router.Stop()
		}
	})
}

func bindPprof(mux *http.ServeMux) {
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
}

// boundBodyRead gives the body of each request timeout to arrive. net/http's
// ReadTimeout cannot do this: its deadline stays on the connection after the body is
// read, and when it passes, it cancels the context of a handler that is still running.
// So the deadline here ends once the body reaches EOF. A body that the handler does not
// read keeps the deadline while net/http discards it. On HTTP/2, a timer closes the
// body
// instead: each stream deadline costs a round trip through the serve loop of its
// connection.
func (b *SecureHTTPBranch) boundBodyRead(
	timeout time.Duration,
	next http.Handler,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)
			return
		}
		if r.ProtoMajor >= 2 {
			body := &timedBody{ReadCloser: r.Body, ins: b.ins}
			body.timer = time.AfterFunc(timeout, body.expire)
			defer body.timer.Stop()
			r.Body = body
			next.ServeHTTP(w, r)
			return
		}
		rc := http.NewResponseController(w)
		if err := rc.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			b.ins.L.Warn("failed to bound the read of a request body", zap.Error(err))
			next.ServeHTTP(w, r)
			return
		}
		r.Body = &deadlineBody{
			ReadCloser: r.Body,
			clear: func() {
				if err := rc.SetReadDeadline(time.Time{}); err != nil {
					b.ins.L.Warn("failed to clear a read deadline", zap.Error(err))
				}
			},
		}
		next.ServeHTTP(w, r)
	})
}

// deadlineBody clears the read deadline of its connection once the body reaches EOF.
type deadlineBody struct {
	io.ReadCloser
	clear     func()
	clearOnce sync.Once
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		b.clearOnce.Do(b.clear)
	}
	return n, err
}

// timedBody fails a read with os.ErrDeadlineExceeded once its timer closes it, and
// stops its timer once the body reaches EOF.
type timedBody struct {
	io.ReadCloser
	ins     alamos.Instrumentation
	timer   *time.Timer
	expired atomic.Bool
}

func (b *timedBody) expire() {
	b.expired.Store(true)
	if err := b.ReadCloser.Close(); err != nil {
		b.ins.L.Warn("failed to close a request body that timed out", zap.Error(err))
	}
}

func (b *timedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && b.expired.Load() {
		return n, os.ErrDeadlineExceeded
	}
	if errors.Is(err, io.EOF) {
		b.timer.Stop()
	}
	return n, err
}

// corsMethods are the methods that a preflight request may ask for.
const corsMethods = "GET, POST, HEAD, PUT, DELETE, PATCH"

// allowAnyOrigin lets a page on any origin call the Core. It answers a preflight
// request itself and adds Access-Control-Allow-Origin to every other response.
func allowAnyOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		preflight := r.Method == http.MethodOptions &&
			r.Header.Get("Origin") != "" &&
			r.Header.Get("Access-Control-Request-Method") != ""
		if !preflight {
			if r.Method != http.MethodOptions {
				h.Set("Access-Control-Allow-Origin", "*")
			}
			next.ServeHTTP(w, r)
			return
		}
		h.Add("Vary", "Access-Control-Request-Method")
		h.Add("Vary", "Access-Control-Request-Headers")
		h.Add("Vary", "Origin")
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", corsMethods)
		requested := strings.Join(
			r.Header.Values("Access-Control-Request-Headers"),
			", ",
		)
		if requested != "" {
			h.Set("Access-Control-Allow-Headers", requested)
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
