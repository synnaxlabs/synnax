// Copyright 2026 Synnax Labs, Inc.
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

// BindTo implements BindableTransport. It registers each method of the service as a
// stream of one request and one response, which is the same on the wire. gRPC decodes
// the request of a unary method before it calls any handler, and a stream handler
// receives the request itself, so the middleware runs first.
func (u *UnaryServer[RQ, RQT, RS, RST]) BindTo(reg grpc.ServiceRegistrar) {
	desc := *u.ServiceDesc
	desc.Methods = nil
	desc.Streams = slices.Clone(desc.Streams)
	for _, m := range u.ServiceDesc.Methods {
		desc.Streams = append(desc.Streams, grpc.StreamDesc{
			StreamName: m.MethodName,
			Handler:    u.streamHandler(m.Handler),
		})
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

// streamHandler returns a handler that receives the request of its stream through
// decode, the generated handler of the unary method, once the middleware passes.
func (u *UnaryServer[RQ, RQT, RS, RST]) streamHandler(
	decode grpc.MethodHandler,
) grpc.StreamHandler {
	return func(_ any, stream grpc.ServerStream) error {
		ctx := stream.Context()
		res, err := u.exec(ctx, func() (RQT, error) {
			var c requestCapture[RQT, RST]
			_, err := decode(&c, ctx, stream.RecvMsg, nil)
			return c.req, err
		})
		if err != nil {
			return err
		}
		return stream.SendMsg(res)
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

// exec runs the middleware, and then the handler for the request that receive returns.
func (u *UnaryServer[RQ, RQT, RS, RST]) exec(
	ctx context.Context,
	receive func() (RQT, error),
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
			tReq, err := receive()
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
