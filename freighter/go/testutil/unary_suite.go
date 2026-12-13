// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"net"
	"strings"
	"sync/atomic"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

type unaryDeps = func() (
	freighter.UnaryServer[Request, Response],
	freighter.UnaryClient[Request, Response],
	address.Address,
)

func UnarySuite(deps unaryDeps) {
	ginkgo.Describe("Normal Operation", func() {
		ginkgo.It("should send a request", func(ctx ginkgo.SpecContext) {
			server, client, addr := deps()
			server.BindHandler(
				func(ctx context.Context, req Request) (Response, error) {
					return Response(req), nil
				},
			)
			res := xtestutil.MustSucceed(
				client.Send(ctx, addr, Request{ID: 1, Message: "hello"}),
			)
			gomega.Expect(res).To(gomega.Equal(Response{ID: 1, Message: "hello"}))
		})
	})

	ginkgo.Describe("Details Handling", func() {
		ginkgo.It(
			"Should correctly return a custom error to the client",
			func(ctx ginkgo.SpecContext) {
				server, client, addr := deps()
				server.BindHandler(
					func(ctx context.Context, req Request) (Response, error) {
						return Response{}, ErrCustom
					},
				)
				gomega.Expect(client.Send(ctx, addr, Request{ID: 1, Message: "hello"})).
					Error().
					To(gomega.MatchError(ErrCustom))
			},
		)
	})

	ginkgo.Describe("Middleware", func() { unaryMiddlewareSpecs(deps) })
}

func unaryMiddlewareSpecs(deps unaryDeps) {
	ginkgo.It(
		"Should send the request under the context a client middleware passes on",
		sendUnderClientMiddlewareContext(deps),
	)
	ginkgo.It("Should correctly call the middleware", callUnaryMiddleware(deps))
	ginkgo.It(
		"Should give the middleware the client's address",
		passRemoteToUnaryMiddleware(deps),
	)
	ginkgo.It(
		"Should return the error when a middleware rejects with a zero context",
		rejectUnaryWithZeroContext(deps),
	)
	ginkgo.It(
		"Should let a client middleware set a param for the server",
		passClientParamToUnaryServer(deps),
	)
}

func passClientParamToUnaryServer(deps unaryDeps) func(ctx ginkgo.SpecContext) {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		clientCtx := useClientParam(client)
		server.BindHandler(
			func(ctx context.Context, _ Request) (Response, error) {
				return Response{Message: getParam(freighter.MDFromContext(ctx))}, nil
			},
		)
		gomega.Expect(client.Send(ctx, addr, Request{ID: 1})).
			To(gomega.Equal(Response{Message: "abc"}))
		gomega.Expect(clientCtx().Role).To(gomega.Equal(freighter.RoleClient))
		gomega.Expect(clientCtx().Variant).To(gomega.Equal(freighter.VariantUnary))
	}
}

// useClientParam makes a client middleware set clientParam to "abc" until the spec
// ends. The returned function returns the context that the middleware last saw.
func useClientParam(client freighter.Transport) func() freighter.Context {
	var (
		clientCtx freighter.Context
		// the client outlives this spec, so the middleware must stop setting
		setting atomic.Bool
	)
	setting.Store(true)
	ginkgo.DeferCleanup(func() { setting.Store(false) })
	client.Use(freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		if !setting.Load() {
			return next(ctx)
		}
		clientCtx = ctx
		ctx.Set(clientParam, "abc")
		return next(ctx)
	}))
	return func() freighter.Context { return clientCtx }
}

// rejectWithZeroContextUntilCleanup makes a server middleware return a zero context and
// err until the spec ends.
func rejectWithZeroContextUntilCleanup(server freighter.Transport, err error) {
	// the server outlives this spec, so the middleware must stop rejecting
	var rejecting atomic.Bool
	rejecting.Store(true)
	ginkgo.DeferCleanup(func() { rejecting.Store(false) })
	server.Use(freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		if !rejecting.Load() {
			return next(ctx)
		}
		return freighter.Context{}, err
	}))
}

// clientParam is set by a client middleware. A transport may change the case of a param
// key on the wire, so getParam matches it in any case.
const clientParam = "X-Client-Param"

func getParam(ctx freighter.Context) string {
	for k, v := range ctx.Params {
		if strings.EqualFold(k, clientParam) {
			s, _ := v.(string)
			return s
		}
	}
	return ""
}

func callUnaryMiddleware(deps unaryDeps) func(ctx ginkgo.SpecContext) {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		c := 0
		server.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			c++
			oMd, err := next(ctx)
			c++
			return oMd, err
		}))
		server.BindHandler(
			func(ctx context.Context, req Request) (Response, error) {
				return Response{}, nil
			},
		)
		gomega.Expect(client.Send(
			ctx,
			addr,
			Request{ID: 1, Message: "hello"},
		)).Error().ToNot(gomega.HaveOccurred())
		gomega.Expect(c).To(gomega.Equal(2))
	}
}

func passRemoteToUnaryMiddleware(deps unaryDeps) func(ctx ginkgo.SpecContext) {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		var remote address.Address
		server.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			remote = ctx.Remote
			return next(ctx)
		}))
		server.BindHandler(
			func(ctx context.Context, req Request) (Response, error) {
				return Response{ID: req.ID}, nil
			},
		)
		gomega.Expect(client.Send(ctx, addr, Request{ID: 1})).
			To(gomega.Equal(Response{ID: 1}))
		host, _ := xtestutil.MustSucceed2(net.SplitHostPort(string(remote)))
		ip := net.ParseIP(host)
		gomega.Expect(ip).ToNot(gomega.BeNil())
		gomega.Expect(ip.IsLoopback()).To(gomega.BeTrue())
	}
}

func rejectUnaryWithZeroContext(deps unaryDeps) func(ctx ginkgo.SpecContext) {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		server.BindHandler(
			func(ctx context.Context, req Request) (Response, error) {
				return Response{}, nil
			},
		)
		rejectWithZeroContextUntilCleanup(server, ErrCustom)
		gomega.Expect(client.Send(ctx, addr, Request{ID: 1})).Error().
			To(gomega.MatchError(ErrCustom))
	}
}

func sendUnderClientMiddlewareContext(deps unaryDeps) func(ctx ginkgo.SpecContext) {
	return func(ctx ginkgo.SpecContext) {
		server, client, addr := deps()
		server.BindHandler(
			func(ctx context.Context, req Request) (Response, error) {
				return Response{ID: req.ID}, nil
			},
		)
		// the client outlives this spec, so the middleware must stop cancelling
		var cancelling atomic.Bool
		cancelling.Store(true)
		ginkgo.DeferCleanup(func() { cancelling.Store(false) })
		client.Use(freighter.MiddlewareFunc(func(
			ctx freighter.Context,
			next freighter.Next,
		) (freighter.Context, error) {
			if !cancelling.Load() {
				return next(ctx)
			}
			cCtx, cancel := context.WithCancel(ctx.Context)
			cancel()
			ctx.Context = cCtx
			return next(ctx)
		}))
		gomega.Expect(client.Send(ctx, addr, Request{ID: 1})).Error().
			To(gomega.MatchError(context.Canceled))
	}
}
