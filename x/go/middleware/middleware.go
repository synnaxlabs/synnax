// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package middleware chains handlers that act on a request before it executes and on
// the response after. Freighter transports use it.
package middleware

// Middleware is a function that can act on a request of type I, pass it on to the next
// middleware, and process a response of type O.
type Middleware[I, O any] interface {
	// Exec executes the middleware on req. Call next to pass req to the next
	// middleware in the chain.
	Exec(req I, next func(req I) (O, error)) (O, error)
}

// Finalizer is the final middleware in a chain, and is expected to execute the request.
type Finalizer[I, O any] interface {
	// Finalize is a special middleware that is executed after the middleware chain has
	// completed. It receives the request that the last middleware passed on.
	Finalize(in I) (O, error)
}

// Chain is a chain of middleware that can be executed sequentially.
type Chain[I, O any] []Middleware[I, O]

// Exec executes the middleware chain sequentially given a value. The first middleware
// will be the first to receive the incoming, and the last to receive the outgoing
// value.
func (c Chain[I, O]) Exec(in I, finalizer Finalizer[I, O]) (O, error) {
	if len(c) == 0 {
		return finalizer.Finalize(in)
	}
	r := &run[I, O]{chain: c, finalizer: finalizer}
	r.nextFn = r.next
	return r.next(in)
}

// run holds the position of one execution of a chain, so that the chain allocates
// once for the run and once for its next function.
type run[I, O any] struct {
	chain     Chain[I, O]
	finalizer Finalizer[I, O]
	nextFn    func(I) (O, error)
	i         int
}

func (r *run[I, O]) next(in I) (O, error) {
	if r.i == len(r.chain) {
		return r.finalizer.Finalize(in)
	}
	m := r.chain[r.i]
	r.i++
	return m.Exec(in, r.nextFn)
}
