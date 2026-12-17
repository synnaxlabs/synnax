// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package http provides HTTP and WebSocket transports for Freighter. It includes both
// unary and streaming servers (use in production for communicating with the TypeScript
// and Python clients) and unary and streaming clients for testing.
package http

import (
	"context"
	"crypto/tls"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
)

// BindableTransport is a freighter.Transport that knows how to register its routes on a
// fiber.App. The Router and any individual server registered through it satisfy this
// interface.
type BindableTransport interface {
	freighter.Transport
	// BindTo registers the transport's HTTP and WebSocket routes on the given
	// fiber.App.
	BindTo(app *fiber.App)
}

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
	headerSecWebSocketProtocol = "Sec-WebSocket-Protocol"
)

func parseQueryString(ctx fiber.Ctx) map[string]string {
	data := make(map[string]string)
	for key, val := range ctx.RequestCtx().QueryArgs().All() {
		k := string(key)
		v := string(val)
		data[k] = v
	}
	return data
}

func parseSecurityInfo(ctx fiber.Ctx) freighter.SecurityInfo {
	var info freighter.SecurityInfo
	if ctx.RequestCtx().IsTLS() {
		info.TLS.Used = true
		conn, ok := ctx.RequestCtx().Conn().(*tls.Conn)
		if !ok {
			panic("TLS request does not run on a TLS connection")
		}
		info.TLS.ConnectionState = conn.ConnectionState()
	}
	return info
}

func parseRequestCtx(
	ctx context.Context,
	fiberCtx fiber.Ctx,
	target address.Address,
	stream bool,
) freighter.Context {
	freighterCtx := freighter.Context{
		Context:  ctx,
		Protocol: lo.Ternary(stream, streamProtocol, unaryProtocol),
		Target:   target,
		Remote:   address.Address(fiberCtx.RequestCtx().RemoteAddr().String()),
		Sec:      parseSecurityInfo(fiberCtx),
		Role:     freighter.RoleServer,
		Variant:  lo.Ternary(stream, freighter.VariantStream, freighter.VariantUnary),
	}
	headers := fiberCtx.GetReqHeaders()
	freighterCtx.Params = make(freighter.Params, len(headers)+1)
	for k, v := range headers {
		// The subprotocol header can hold the session token, so it never becomes a
		// param that middleware could log or echo.
		if len(v) > 0 && !strings.EqualFold(k, fiber.HeaderSecWebSocketProtocol) {
			freighterCtx.Params[k] = v[0]
		}
	}
	// fasthttp parses cookies out of the header list, so the Cookie header is read back
	// on its own for middleware that authenticates by cookie.
	if cookies := fiberCtx.Get(fiber.HeaderCookie); cookies != "" {
		freighterCtx.Params[fiber.HeaderCookie] = cookies
	}
	// A page picks its query string but not every header, such as Origin, so a query
	// param never replaces a header the request carries.
	for k, v := range parseQueryString(fiberCtx) {
		if name, ok := strings.CutPrefix(k, freighterCtxPrefix); ok &&
			fiberCtx.Get(name) == "" {
			freighterCtx.Params[name] = v
		}
	}
	if stream {
		header := fiberCtx.Get(fiber.HeaderSecWebSocketProtocol)
		if token, ok := subprotocolToken(header); ok {
			freighterCtx.Params[fiber.HeaderAuthorization] = "Bearer " + token
		}
	}
	return freighterCtx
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

// parseRequest builds the server context of a request that net/http serves. It reads
// the same params from the request as parseRequestCtx.
func parseRequest(
	r *http.Request,
	target address.Address,
	stream bool,
) freighter.Context {
	ctx := freighter.Context{
		Context:  r.Context(),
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
	// A page picks its query string but not every header, such as Origin, so a query
	// param never replaces a header the request carries.
	if r.URL.RawQuery != "" {
		for k, v := range r.URL.Query() {
			name, ok := strings.CutPrefix(k, freighterCtxPrefix)
			if !ok || len(v) == 0 {
				continue
			}
			if _, set := ctx.Params[http.CanonicalHeaderKey(name)]; !set {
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

// requestSecurityInfo reads the TLS state of the connection that carries r.
func requestSecurityInfo(r *http.Request) freighter.SecurityInfo {
	var info freighter.SecurityInfo
	if r.TLS != nil {
		info.TLS.Used = true
		info.TLS.ConnectionState = *r.TLS
	}
	return info
}

// setResponseHeaders copies the string params of ctx into h.
func setResponseHeaders(h http.Header, ctx freighter.Context) {
	for k, v := range ctx.Params {
		if vStr, ok := v.(string); ok {
			h.Set(k, vStr)
		}
	}
}

func setRequestCtx(req *http.Request, ctx freighter.Context) {
	for k, v := range ctx.Params {
		if vStr, ok := v.(string); ok {
			req.Header.Set(k, vStr)
		}
	}
}

func setResponseCtx(fiberCtx fiber.Ctx, freighterCtx freighter.Context) {
	for k, v := range freighterCtx.Params {
		if vStr, ok := v.(string); ok {
			fiberCtx.Set(k, vStr)
		}
	}
}

func parseResponseCtx(
	res *http.Response,
	target address.Address,
	stream bool,
) freighter.Context {
	ctx := freighter.Context{
		Role:     freighter.RoleClient,
		Variant:  lo.Ternary(stream, freighter.VariantStream, freighter.VariantUnary),
		Protocol: lo.Ternary(stream, streamProtocol, unaryProtocol),
		Target:   target,
		Params: lo.Ternary(
			len(res.Header) > 0,
			make(freighter.Params, len(res.Header)),
			nil,
		),
	}
	for k, v := range res.Header {
		if len(v) > 0 {
			ctx.Params[k] = v[0]
		}
	}
	return ctx
}
