// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package freighter

import (
	"context"
	"fmt"

	"github.com/synnaxlabs/x/middleware"
)

type (
	// Middleware is an interface that can be implemented to intercept and modify
	// requests either to a server (client side) or from a client (server side).
	Middleware = middleware.Middleware[Context, Context]
	// Next is a function that is called to continue the middleware chain.
	Next = func(Context) (Context, error)
)

// MDFromContext returns the Freighter metadata from the given context. It panics if ctx
// is not a Context.
func MDFromContext(ctx context.Context) Context {
	md, ok := ctx.(Context)
	if !ok {
		panic(fmt.Sprintf("%T is not a freighter.Context", ctx))
	}
	return md
}

// MiddlewareCollector is a chain of middleware that runs in sequence.
type MiddlewareCollector struct {
	middleware.Chain[Context, Context]
}

// Exec runs the chain on fCtx. The call to next of the last middleware calls
// finalizer, so a middleware that returns without calling next skips it.
func (mc *MiddlewareCollector) Exec(
	fCtx Context,
	finalizer middleware.Finalizer[Context, Context],
) (Context, error) {
	return mc.Chain.Exec(fCtx, FinalizerFunc(func(md Context) (Context, error) {
		return finalizer.Finalize(md)
	}))
}

// Use adds the given middleware to the end of the chain.
func (mc *MiddlewareCollector) Use(
	m ...Middleware,
) {
	mc.Chain = append(mc.Chain, m...)
}

// MiddlewareFunc is a utility type so that functions can implement Middleware.
type MiddlewareFunc func(Context, Next) (Context, error)

var _ Middleware = MiddlewareFunc(nil)

// Exec implements Middleware.
func (m MiddlewareFunc) Exec(fCtx Context, next Next) (Context, error) {
	return m(fCtx, next)
}

// FinalizerFunc is a utility type so that functions can implement middleware.Finalizer.
type FinalizerFunc func(Context) (Context, error)

// Finalize implements middleware.Finalizer.
func (f FinalizerFunc) Finalize(req Context) (Context, error) {
	return f(req)
}

func UseOnAll(middleware []Middleware, transports ...Transport) {
	for _, t := range transports {
		t.Use(middleware...)
	}
}
