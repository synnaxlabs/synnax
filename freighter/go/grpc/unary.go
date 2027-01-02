// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc

import (
	"context"
	"fmt"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/grpc"
)

var _ freighter.UnaryServer[any, any] = (*UnaryServer[any, any, any, any])(nil)

type UnaryServer[RQ, RQT, RS, RST freighter.Payload] struct {
	// RequestTranslator translates the given gRPC request into a Go type. See
	// BackwardTranslator for more information.
	RequestTranslator BackwardTranslator[RQ, RQT]
	// ResponseTranslator translates the given Go response into a gRPC payload.
	// See ForwardTranslator for more information.
	ResponseTranslator ForwardTranslator[RS, RST]
	// ServiceDesc is the gRPC service description that the transport will use to bind
	// to a gRPC service registrar.
	ServiceDesc *grpc.ServiceDesc
	handler     func(context.Context, RQ) (RS, error)
	// Errors encodes the errors that the handler returns.
	Errors *errors.Codec
	freighter.MiddlewareCollector
	// Internal indicates whether the service is for go-to-go communication only,
	// allowing for more advanced error encoding that propagates stack traces, causes,
	// etc.
	Internal bool
}

func (*UnaryServer[RQ, RQT, RS, RST]) Report() alamos.Report {
	return report()
}

// BindTo implements BindableTransport. The handler that protoc generates for a method
// decodes the request first, so BindTo registers a handler that decodes it after the
// middleware passes.
func (u *UnaryServer[RQ, RQT, RS, RST]) BindTo(reg grpc.ServiceRegistrar) {
	desc := *u.ServiceDesc
	desc.Methods = slices.Clone(desc.Methods)
	for i, m := range desc.Methods {
		desc.Methods[i].Handler = u.methodHandler(
			fmt.Sprintf("/%s/%s", desc.ServiceName, m.MethodName),
			m.Handler,
		)
	}
	reg.RegisterService(&desc, u)
}

// requestCapture is a server whose Exec keeps the request that a generated method
// handler decodes.
type requestCapture[RQT, RST freighter.Payload] struct{ req RQT }

// Exec keeps req.
func (c *requestCapture[RQT, RST]) Exec(_ context.Context, req RQT) (RST, error) {
	c.req = req
	var zero RST
	return zero, nil
}

// methodHandler returns a handler that decodes the request through generated, the
// generated handler of the method, once the middleware passes. The interceptor of the
// server wraps the whole call, so it gets a nil request.
func (u *UnaryServer[RQ, RQT, RS, RST]) methodHandler(
	fullMethod string,
	generated grpc.MethodHandler,
) grpc.MethodHandler {
	return func(
		srv any,
		ctx context.Context,
		decode func(any) error,
		interceptor grpc.UnaryServerInterceptor,
	) (any, error) {
		handle := func(ctx context.Context, _ any) (any, error) {
			var decodeErr error
			res, err := u.exec(ctx, func() (RQT, error) {
				var c requestCapture[RQT, RST]
				_, decodeErr = generated(&c, ctx, limitDecode(ctx, decode), nil)
				received(ctx)
				return c.req, decodeErr
			})
			// The error of a decode has a gRPC status, which Errors does not keep.
			if decodeErr != nil {
				return nil, decodeErr
			}
			return res, err
		}
		if interceptor == nil {
			return handle(ctx, nil)
		}
		info := &grpc.UnaryServerInfo{Server: srv, FullMethod: fullMethod}
		return interceptor(ctx, nil, info, handle)
	}
}

// Exec runs the middleware and the handler for tReq. It implements the generated server
// interface of the service.
func (u *UnaryServer[RQ, RQT, RS, RST]) Exec(
	ctx context.Context,
	tReq RQT,
) (RST, error) {
	return u.exec(ctx, func() (RQT, error) { return tReq, nil })
}

// exec runs the middleware, and then the handler for the request that decode returns.
func (u *UnaryServer[RQ, RQT, RS, RST]) exec(
	ctx context.Context,
	decode func() (RQT, error),
) (tRes RST, err error) {
	_, err = u.MiddlewareCollector.Exec(
		parseServerContext(ctx, u.ServiceDesc.ServiceName, freighter.VariantUnary),
		freighter.FinalizerFunc(func(ctx freighter.Context) (freighter.Context, error) {
			oCtx := freighter.Context{
				Context:  ctx.Context,
				Protocol: protocol,
				Target:   ctx.Target,
				Params:   ctx.Params,
				Role:     freighter.RoleServer,
				Variant:  freighter.VariantUnary,
			}
			if u.handler == nil {
				return oCtx, errors.New("[freighter] - no handler registered")
			}
			tReq, err := decode()
			if err != nil {
				return oCtx, err
			}
			req, err := u.RequestTranslator.Backward(ctx, tReq)
			if err != nil {
				return oCtx, err
			}
			res, err := u.handler(ctx, req)
			if err != nil {
				return oCtx, err
			}
			tRes, err = u.ResponseTranslator.Forward(ctx, res)
			return oCtx, err
		},
		),
	)
	if err != nil {
		var zero RST
		return zero, u.Errors.Encode(err, u.Internal)
	}
	return tRes, nil
}

func (u *UnaryServer[RQ, RQT, RS, RST]) BindHandler(
	handler freighter.UnaryHandler[RQ, RS],
) {
	u.handler = handler
}
