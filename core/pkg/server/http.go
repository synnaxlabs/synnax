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
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"strings"
	"time"

	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/alamos"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/x/telem"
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
	// ReadTimeout bounds the read of a request, counted from its first byte on HTTP/1.1
	// and from its headers on HTTP/2. A handler that reads its body to the end has no
	// time limit after that.
	//
	// [OPTIONAL] - Defaults to 10 seconds.
	ReadTimeout time.Duration
	// ShutdownTimeout bounds how long Stop waits for the requests in flight before it
	// closes their connections.
	//
	// [OPTIONAL] - Defaults to 10 seconds.
	ShutdownTimeout time.Duration
	// HSTSMaxAge is how long a browser refuses to connect to the host of the Core
	// without TLS or with a certificate that it does not trust. The branch sends it
	// only on a connection that uses TLS.
	//
	// [OPTIONAL] - Defaults to zero, which sends no Strict-Transport-Security header.
	HSTSMaxAge time.Duration
	ins        alamos.Instrumentation
	handler    http.Handler
	protocols  http.Protocols
	servers    httpServers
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
	readTimeout       = 10 * time.Second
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
	b.handler = setSecurityHeaders(allowAnyOrigin(mux), b.HSTSMaxAge)
	// The TLS multiplexer hands net/http a decrypted connection, so it serves HTTP/2 on
	// TLS as unencrypted HTTP/2.
	b.protocols.SetHTTP1(true)
	b.protocols.SetUnencryptedHTTP2(ctx.TLS != nil)
}

// Serve implements Branch.
func (b *SecureHTTPBranch) Serve(ctx context.Context, bc BranchContext) error {
	srv := &http.Server{
		Protocols: &b.protocols,
		Handler:   b.handler,
		// net/http clears the read deadline of an HTTP/1.1 connection once the body
		// reaches EOF, and an HTTP/2 read timer that fires after the body ends does
		// nothing, so the timeout never cancels a long handler.
		ReadTimeout:       cmp.Or(b.ReadTimeout, readTimeout),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ConnContext:       fhttp.ConnContext,
	}
	b.servers.add(srv)
	return srv.Serve(bc.Lis)
}

// Stop implements Branch. It waits up to ShutdownTimeout for the requests in flight to
// finish, and then closes their connections. The caller ends the Run of Router after
// Stop, so that the streams drain first.
func (b *SecureHTTPBranch) Stop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(b.ShutdownTimeout, shutdownTimeout))
	defer cancel()
	b.servers.shutdown(ctx, b.ins)
}

func bindPprof(mux *http.ServeMux) {
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
}

// setReferrerPolicy keeps the address of the Core, which can name an internal host,
// from
// the sites that a page links to.
func setReferrerPolicy(h http.Header) { h.Set("Referrer-Policy", "same-origin") }

// setSecurityHeaders sets Referrer-Policy on each response of next. When hstsMaxAge is
// not zero, it also sets Strict-Transport-Security on each response over TLS.
func setSecurityHeaders(next http.Handler, hstsMaxAge time.Duration) http.Handler {
	hsts := fmt.Sprintf("max-age=%d", int64(hstsMaxAge.Seconds()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setReferrerPolicy(w.Header())
		if hstsMaxAge != 0 && fhttp.UsesTLS(r) {
			w.Header().Set("Strict-Transport-Security", hsts)
		}
		next.ServeHTTP(w, r)
	})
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
