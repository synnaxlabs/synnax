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

// isBrowserSetHeader reports whether a browser sets the header itself. A page chooses
// its query string but not these headers, so middleware can trust them and a query
// param never replaces one.
func isBrowserSetHeader(name string) bool {
	return strings.EqualFold(name, fiber.HeaderHost) ||
		strings.EqualFold(name, fiber.HeaderOrigin) ||
		strings.EqualFold(name, fiber.HeaderCookie)
}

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
	for k, v := range parseQueryString(fiberCtx) {
		if name, ok := strings.CutPrefix(k, freighterCtxPrefix); ok &&
			!isBrowserSetHeader(name) {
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
