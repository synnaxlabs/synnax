// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package http provides HTTP and WebSocket transports for Freighter: the unary and
// streaming servers that the TypeScript and Python clients talk to.
package http

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"strings"

	"github.com/samber/lo"
	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
)

const (
	unaryProtocol      = "http"
	streamProtocol     = "websocket"
	freighterCtxPrefix = "freighterctx"
	subprotocol        = "synnax.v1"
	// authSubprotocolPrefix marks the subprotocol entry that holds the session token
	// of a client that cannot set headers, such as a browser.
	authSubprotocolPrefix = "synnax.token."
)

const (
	headerAccept               = "Accept"
	headerAcceptEncoding       = "Accept-Encoding"
	headerAuthorization        = "Authorization"
	headerContentEncoding      = "Content-Encoding"
	headerContentLength        = "Content-Length"
	headerContentType          = "Content-Type"
	headerCookie               = "Cookie"
	headerHost                 = "Host"
	headerOrigin               = "Origin"
	headerProxyAuthorization   = "Proxy-Authorization"
	headerSecWebSocketProtocol = "Sec-WebSocket-Protocol"
	headerUnencrypted          = "Synnax-Unencrypted"
)

// holdsCredential reports whether the header with the canonical name key carries a
// credential. A URL ends up in the logs of proxies, so a query param never sets one.
func holdsCredential(key string) bool {
	return key == headerAuthorization ||
		key == headerCookie ||
		key == headerProxyAuthorization
}

func subprotocolToken(header string) (string, bool) {
	for entry := range strings.SplitSeq(header, ",") {
		if token, ok := strings.CutPrefix(
			strings.TrimSpace(entry),
			authSubprotocolPrefix,
		); ok {
			return token, true
		}
	}
	return "", false
}

// DropCredentials removes from r each place where a client can put its session token:
// the Authorization and Cookie headers, a WebSocket subprotocol, and a query param.
func DropCredentials(r *http.Request) {
	r.Header.Del(headerAuthorization)
	r.Header.Del(headerCookie)
	var kept []string
	for _, header := range r.Header.Values(headerSecWebSocketProtocol) {
		for entry := range strings.SplitSeq(header, ",") {
			entry = strings.TrimSpace(entry)
			if !strings.HasPrefix(entry, authSubprotocolPrefix) {
				kept = append(kept, entry)
			}
		}
	}
	r.Header.Del(headerSecWebSocketProtocol)
	if len(kept) > 0 {
		r.Header.Set(headerSecWebSocketProtocol, strings.Join(kept, ", "))
	}
	query := r.URL.Query()
	for param := range query {
		name, ok := strings.CutPrefix(param, freighterCtxPrefix)
		name = http.CanonicalHeaderKey(name)
		if ok && (name == headerAuthorization || name == headerCookie) {
			query.Del(param)
		}
	}
	r.URL.RawQuery = query.Encode()
}

// parseRequest builds the server context of a request that net/http serves. The caller
// sets its Context.
func parseRequest(
	r *http.Request,
	target address.Address,
	stream bool,
) freighter.Context {
	ctx := freighter.Context{
		Protocol: lo.Ternary(stream, streamProtocol, unaryProtocol),
		Target:   target,
		Remote:   address.Address(r.RemoteAddr),
		Sec:      requestSecurityInfo(r),
		Role:     freighter.RoleServer,
		Variant:  lo.Ternary(stream, freighter.VariantStream, freighter.VariantUnary),
		Params:   make(freighter.Params, len(r.Header)+2),
	}
	for k, v := range r.Header {
		// The subprotocol header can hold the session token, so it never becomes a
		// param that middleware could log or echo.
		if len(v) > 0 && !strings.EqualFold(k, headerSecWebSocketProtocol) {
			ctx.Params[k] = v[0]
		}
	}
	// net/http moves the Host header, and the authority of HTTP/2 and HTTP/3, to Host.
	if r.Host != "" {
		ctx.Params[headerHost] = r.Host
	}
	// HTTP/2 and HTTP/3 split cookies into one field each.
	if cookies := r.Header.Values(headerCookie); len(cookies) > 1 {
		ctx.Params[headerCookie] = strings.Join(cookies, "; ")
	}
	// A page picks its query string but not every header, so a query param never
	// replaces a header the request carries, and never sets one that only the browser
	// can.
	if r.URL.RawQuery != "" {
		for k, v := range r.URL.Query() {
			name, ok := strings.CutPrefix(k, freighterCtxPrefix)
			if !ok || len(v) == 0 || setByBrowser(name) {
				continue
			}
			header := http.CanonicalHeaderKey(name)
			if holdsCredential(header) {
				continue
			}
			if _, set := ctx.Params[header]; !set {
				ctx.Params[name] = v[len(v)-1]
			}
		}
	}
	if stream {
		header := r.Header.Get(headerSecWebSocketProtocol)
		if token, ok := subprotocolToken(header); ok {
			ctx.Params[headerAuthorization] = "Bearer " + token
		}
	}
	return ctx
}

// setByBrowser reports whether name is a header that says which page sent a request.
func setByBrowser(name string) bool {
	name = http.CanonicalHeaderKey(name)
	return name == headerOrigin || strings.HasPrefix(name, "Sec-Fetch-")
}

// MarkUnencrypted marks r, which a server passes on, as a request that its client sent
// without TLS. The next server then takes r for one without TLS on any connection. The
// mark can only take trust away, so a client gains nothing when it sets the mark.
func MarkUnencrypted(r *http.Request) { r.Header.Set(headerUnencrypted, "true") }

// requestSecurityInfo reads the TLS state of the connection that carries r. It returns
// none when r has the mark of MarkUnencrypted.
func requestSecurityInfo(r *http.Request) freighter.SecurityInfo {
	var info freighter.SecurityInfo
	if _, marked := r.Header[headerUnencrypted]; marked {
		return info
	}
	if r.TLS != nil {
		info.TLS.Used = true
		info.TLS.ConnectionState = *r.TLS
	} else if conn, ok := r.Context().Value(tlsConnKey{}).(*tls.Conn); ok {
		info.TLS.Used = true
		info.TLS.ConnectionState = conn.ConnectionState()
	}
	return info
}

// UsesTLS returns true if the client sent r over TLS, on each connection that r took to
// this server. A server behind a cmux listener needs ConnContext for it, and one that
// passes requests on needs MarkUnencrypted.
func UsesTLS(r *http.Request) bool { return requestSecurityInfo(r).TLS.Used }

type tlsConnKey struct{}

// ConnContext is an http.Server ConnContext that keeps the TLS connection under a
// connection that a cmux listener accepts. net/http sets no TLS state on a request
// whose connection it did not open with TLS itself, so without it a handler behind the
// multiplexer cannot tell that the request came over TLS. It also unwraps a connection
// that has a NetConn method, as *tls.Conn does. The first connection that has a
// ConnContext method of its own then adds to the context of its requests.
func ConnContext(ctx context.Context, conn net.Conn) context.Context {
	if c, ok := TLSConn(conn); ok {
		ctx = context.WithValue(ctx, tlsConnKey{}, c)
	}
	if c, ok := connUnder[interface {
		ConnContext(ctx context.Context) context.Context
	}](conn); ok {
		ctx = c.ConnContext(ctx)
	}
	return ctx
}

// TLSConn returns the TLS connection under conn, which ConnContext keeps, or false when
// there is none.
func TLSConn(conn net.Conn) (*tls.Conn, bool) { return connUnder[*tls.Conn](conn) }

// connUnder returns the first T in the chain of connections that starts with conn.
func connUnder[T any](conn net.Conn) (T, bool) {
	for {
		if found, ok := conn.(T); ok {
			return found, true
		}
		switch c := conn.(type) {
		case *cmux.MuxConn:
			conn = c.Conn
		case interface{ NetConn() net.Conn }:
			conn = c.NetConn()
		default:
			var none T
			return none, false
		}
	}
}

// setResponseHeaders copies the string params of ctx into h. A string slice param
// becomes one header line per string.
func setResponseHeaders(h http.Header, ctx freighter.Context) {
	for k, v := range ctx.Params {
		switch v := v.(type) {
		case string:
			h.Set(k, v)
		case []string:
			h.Del(k)
			for _, line := range v {
				h.Add(k, line)
			}
		}
	}
}
