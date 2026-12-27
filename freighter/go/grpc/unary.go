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

// BindTo implements the BindableTransport interface.
func (u *UnaryServer[RQ, RQT, RS, RST]) BindTo(reg grpc.ServiceRegistrar) {
	reg.RegisterService(u.ServiceDesc, u)
}

// Exec implements the gRPC service interface.
func (u *UnaryServer[RQ, RQT, RS, RST]) Exec(
	ctx context.Context,
	tReq RQT,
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
