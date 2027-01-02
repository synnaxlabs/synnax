// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// SessionCookieParam is the request parameter a handler sets to ask the transport to
// set or clear the session cookie. Its value is a [SessionCookie]. Only the HTTP
// transport reads it.
const SessionCookieParam = "Synnax-Session-Cookie"

// SessionCookie asks the transport to set the session cookie for Lifetime, or to clear
// it when Lifetime is zero. An empty Token keeps the token the request carried.
type SessionCookie struct {
	// Token is the session token to put in the cookie.
	Token string
	// Lifetime is how long the browser keeps the cookie.
	Lifetime time.Duration
}

// Middleware authenticates the session token on every request and puts the session and
// its subject on the request for handlers to read. A unary request gives a session
// cookie it carried a fresh lifetime. A stream holds its session open for as long as
// it runs, and its context is cancelled with [auth.ErrSessionEnded] when the session
// ends, which the middleware then returns.
func Middleware(svc *auth.Service) freighter.Middleware {
	return freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		tk, err := tryParseToken(ctx.Params)
		if err != nil {
			return freighter.Context{}, err
		}
		session, err := svc.Authenticate(ctx, tk)
		if err != nil {
			return freighter.Context{}, err
		}
		freighter.Authenticated(ctx)
		ctx.Set(subjectKey, session.Subject)
		ctx.Set(sessionKey, session)
		if ctx.Variant != freighter.VariantStream {
			ctx.Set(SessionCookieParam, SessionCookie{Lifetime: svc.IdleTimeout()})
			return next(ctx)
		}
		return holdSession(ctx, next, svc, session.Key)
	})
}

func holdSession(
	ctx freighter.Context,
	next freighter.Next,
	svc *auth.Service,
	key auth.SessionKey,
) (freighter.Context, error) {
	ended, release, err := svc.Hold(ctx, key)
	if err != nil {
		return freighter.Context{}, err
	}
	defer release()
	streamCtx, cancel := context.WithCancelCause(ctx.Context)
	defer cancel(nil)
	go func() {
		select {
		case <-ended:
			cancel(auth.ErrSessionEnded)
		case <-streamCtx.Done():
		}
	}()
	ctx.Context = streamCtx
	oCtx, err := next(ctx)
	if cause := context.Cause(streamCtx); errors.Is(cause, auth.ErrSessionEnded) {
		return freighter.Context{}, cause
	}
	return oCtx, err
}

const tokenParamPrefix = "Bearer "

var (
	errInvalidAuthenticationParam = errors.Wrapf(
		auth.ErrAuth,
		"invalid authorization token. Format should be 'Authorization: %s<token>'",
		tokenParamPrefix,
	)
	errNoAuthenticationParam = errors.Wrapf(
		auth.ErrMissingCredentials,
		"no authentication token provided",
	)
)

func tryParseToken(params freighter.Params) (string, error) {
	tkParam, ok := params.Get("Authorization")
	if !ok {
		// gRPC sends a lowercase header
		tkParam, ok = params.Get("authorization")
		if !ok {
			return "", errNoAuthenticationParam
		}
	}
	tkStr, ok := tkParam.(string)
	if !ok {
		return "", errNoAuthenticationParam
	}
	if !strings.HasPrefix(tkStr, tokenParamPrefix) {
		return "", errInvalidAuthenticationParam
	}
	return strings.TrimPrefix(tkStr, tokenParamPrefix), nil
}

const (
	subjectKey = "Subject"
	sessionKey = "Session"
)

// GetSubject returns the subject of the request's session.
func GetSubject(ctx context.Context) resource.ID {
	s, ok := freighter.MDFromContext(ctx).Get(subjectKey)
	if !ok {
		zap.S().DPanic("[api] - no subject found in context")
		return user.ResourceID(uuid.Nil())
	}
	id, ok := s.(resource.ID)
	if !ok {
		panic(fmt.Sprintf("subject in context is a %T", s))
	}
	return id
}

// ResolveUser returns the user that requested names, or the caller when it is empty, in
// canonical form. It returns a validation error when the result is not a user.
func ResolveUser(ctx context.Context, requested resource.ID) (resource.ID, error) {
	subject := lo.Ternary(requested.IsZero(), GetSubject(ctx), requested)
	if subject.Type != resource.TypeUser {
		return resource.ID{}, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"must be a user, not a %s",
			subject.Type,
		), "subject")
	}
	key, err := user.KeyFromResourceID(subject)
	if err != nil {
		return resource.ID{}, err
	}
	return user.ResourceID(key), nil
}

// OriginOf returns where the login request came from. Client is the name the request
// gives, or its user agent when it gives none. The address comes from the connection
// alone: a caller can set X-Forwarded-For to any value, so the Core never reads it, and
// each login through a proxy has the address of the proxy.
func OriginOf(ctx context.Context, client string) auth.Origin {
	md := freighter.MDFromContext(ctx)
	origin := auth.Origin{Client: client}
	if origin.Client == "" {
		agent, ok := md.Get("User-Agent")
		if !ok {
			// gRPC sends a lowercase header
			agent, _ = md.Get("user-agent")
		}
		origin.Client, _ = agent.(string)
	}
	if addr, err := netip.ParseAddrPort(string(md.Remote)); err == nil {
		origin.Address = addr.Addr().Unmap().String()
	}
	return origin
}

// Deliver returns token, or with cookie set hands it to the transport through
// [SessionCookieParam] for the idle timeout of svc and returns an empty token.
func Deliver(ctx context.Context, svc *auth.Service, token string, cookie bool) string {
	if !cookie {
		return token
	}
	freighter.MDFromContext(ctx).Set(SessionCookieParam, SessionCookie{
		Token:    token,
		Lifetime: svc.IdleTimeout(),
	})
	return ""
}

// GetSession returns the request's session.
func GetSession(ctx context.Context) auth.Session {
	s, ok := freighter.MDFromContext(ctx).Get(sessionKey)
	if !ok {
		zap.S().DPanic("[api] - no session found in context")
		return auth.Session{}
	}
	session, ok := s.(auth.Session)
	if !ok {
		panic(fmt.Sprintf("session in context is a %T", s))
	}
	return session
}
