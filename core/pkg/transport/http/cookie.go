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
	"fmt"
	"net"
	nethttp "net/http"
	"net/url"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	svcauth "github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/errors"
)

// sessionCookiePrefix starts the name of the cookie that carries a browser client's
// session token. The port the browser reached the Core on ends the name, since cookies
// do not separate Cores that share a host. The Core sets it HttpOnly, so page scripts
// never read it. Browsers send it to every port on the host, so a browser-served Core
// needs a hostname it does not share with untrusted services.
const sessionCookiePrefix = "synnax-session-"

func sessionCookieName(host string, tls bool) string {
	_, port, err := net.SplitHostPort(host)
	if err != nil || port == "" {
		port = lo.Ternary(tls, "443", "80")
	}
	return sessionCookiePrefix + port
}

// apiBase starts the path of every route.
const apiBase = "/api/v1"

// route is a unary server that knows the path of its route below apiBase.
type route[RQ, RS freighter.Payload] struct {
	freighter.UnaryServer[RQ, RS]
	path string
}

// largeRoute is a route that takes requests over the limit of the router.
type largeRoute[RQ, RS freighter.Payload] struct {
	freighter.UnaryServer[RQ, RS]
	route bind.LargeRoute
}

// LargeRoute returns the path of the route below apiBase and its size limit.
func (r *largeRoute[RQ, RS]) LargeRoute() bind.LargeRoute { return r.route }

func largeUnary[RQ, RS freighter.Payload](
	router *http.Router,
	path string,
	large *http.LargeRequests,
) freighter.UnaryServer[RQ, RS] {
	return &largeRoute[RQ, RS]{
		UnaryServer: unary[RQ, RS](router, path, http.WithLargeRequests(large)),
		route: bind.LargeRoute{
			Path:      strings.TrimPrefix(path, apiBase),
			SizeLimit: large.SizeLimit(),
		},
	}
}

// Route returns the path of the route below apiBase.
func (r *route[RQ, RS]) Route() string { return r.path }

func unary[RQ, RS freighter.Payload](
	router *http.Router,
	path string,
	opts ...http.UnaryServerOption,
) freighter.UnaryServer[RQ, RS] {
	s := router.NewUnaryServer[RQ, RS](path, opts...)
	return &route[RQ, RS]{UnaryServer: s, path: strings.TrimPrefix(path, apiBase)}
}

func stream[RQ, RS freighter.Payload](
	router *http.Router,
	path string,
	opts ...http.StreamServerOption,
) freighter.StreamServer[RQ, RS] {
	return router.NewStreamServer[RQ, RS](path, opts...)
}

// sessionCookieMiddleware refreshes or clears the cookie only for a client that sent
// one. A token it reads from the cookie never reaches the Authorization header of the
// response, even when a later middleware fails and returns the request context. It
// refuses a cookie sent from a page on another origin with [svcauth.ErrAccessDenied].
func sessionCookieMiddleware() freighter.Middleware {
	return freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		// Request headers and query parameters become params, so a client could set
		// the value a handler leaves for this middleware.
		delete(ctx.Params, auth.SessionCookieParam)
		var host string
		if h, ok := ctx.GetDefault("Host", "").(string); ok {
			host = h
		}
		name := sessionCookieName(host, ctx.Sec.TLS.Used)
		fromCookie := sessionCookieValue(ctx.Params, name)
		// Earlier Cores could not see TLS under the multiplexer, so a secure Core on
		// the default port named its cookie after port 80. Read that cookie, then move
		// the session to the current name.
		legacyName := sessionCookieName(host, false)
		legacy := ctx.Sec.TLS.Used && legacyName != name &&
			sessionCookieValue(ctx.Params, legacyName) != ""
		if legacy && fromCookie == "" {
			fromCookie = sessionCookieValue(ctx.Params, legacyName)
		}
		_, hasHeader := ctx.Get("Authorization")
		injected := !hasHeader && fromCookie != ""
		if injected {
			if err := checkCookieOrigin(ctx, host); err != nil {
				return freighter.Context{}, err
			}
			ctx.Set("Authorization", "Bearer "+fromCookie)
		}
		oCtx, err := next(ctx)
		if injected {
			delete(oCtx.Params, "Authorization")
		}
		v, ok := ctx.Get(auth.SessionCookieParam)
		if !ok {
			return oCtx, err
		}
		cookie, ok := v.(auth.SessionCookie)
		if !ok {
			panic(fmt.Sprintf("session cookie param is a %T", v))
		}
		if cookie.Token == "" {
			cookie.Token = fromCookie
		}
		if cookie.Token == "" {
			return oCtx, err
		}
		if oCtx.Params == nil {
			oCtx.Params = make(freighter.Params)
		}
		lines := []string{sessionCookieHeader(name, cookie, ctx.Sec.TLS.Used)}
		if legacy {
			lines = append(
				lines,
				sessionCookieHeader(legacyName, auth.SessionCookie{}, true),
			)
		}
		oCtx.Set("Set-Cookie", lines)
		return oCtx, err
	})
}

// checkCookieOrigin returns [svcauth.ErrAccessDenied] when a page on an origin other
// than host sent the request of ctx, or when a page could have sent it and nothing says
// which. Browsers send Origin on every WebSocket upgrade and POST, but they can leave
// it out of a GET, which only a raw call can be. Sec-Fetch-Site then tells, but only a
// Core with TLS or on localhost gets it, so a page of any other Core makes a raw call
// as a POST.
func checkCookieOrigin(ctx freighter.Context, host string) error {
	origin, _ := ctx.GetDefault("Origin", "").(string)
	if origin == "" {
		site, _ := ctx.GetDefault("Sec-Fetch-Site", "").(string)
		// The value none is a person who opens the address, not a page.
		if site == "same-origin" || site == "none" ||
			(site == "" && ctx.Protocol != http.RawProtocol) {
			return nil
		}
		return errors.Wrap(
			svcauth.ErrAccessDenied,
			"session cookie sent with no sign that a page of this Core sent it",
		)
	}
	if !sameOrigin(origin, host) {
		return errors.Wrapf(
			svcauth.ErrAccessDenied,
			"session cookie sent from origin %q to host %q; a reverse proxy "+
				"must forward the Host header the browser sent",
			origin,
			host,
		)
	}
	return nil
}

// sameOrigin reports whether origin is the Core's own host and port. The origin's
// scheme gives the default port for a side that omits one. The Core's own scheme is not
// compared, so a proxy that ends TLS keeps working. A proxy must forward the Host
// header the browser sent.
func sameOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	var port string
	switch u.Scheme {
	case "http":
		port = "80"
	case "https":
		port = "443"
	default:
		return false
	}
	return strings.EqualFold(withPort(u.Host, port), withPort(host, port))
}

func withPort(host, port string) string {
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), port)
}

func sessionCookieValue(params freighter.Params, name string) string {
	raw, ok := params.Get("Cookie")
	if !ok {
		return ""
	}
	line, ok := raw.(string)
	if !ok {
		return ""
	}
	// A request skips each cookie that does not parse, but ParseCookie fails on one, so
	// a cookie that another service on the host set would hide the session.
	r := nethttp.Request{Header: nethttp.Header{"Cookie": {line}}}
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// sessionCookieHeader clears the cookie for a zero lifetime.
func sessionCookieHeader(name string, cookie auth.SessionCookie, secure bool) string {
	c := nethttp.Cookie{
		Name:     name,
		Value:    cookie.Token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: nethttp.SameSiteStrictMode,
		MaxAge:   int(cookie.Lifetime / time.Second),
	}
	if cookie.Lifetime == 0 {
		c.Value = ""
		c.MaxAge = -1
	}
	return c.String()
}
