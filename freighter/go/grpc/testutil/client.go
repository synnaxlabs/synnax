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
	"io"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// passthroughScheme skips the DNS resolver of gRPC, which holds every address until a
// `_grpc_config` TXT query answers and so stalls the first RPC for the DNS timeout.
const passthroughScheme = "passthrough:///"

// Pool dials one client connection per address and keeps it until Close. Safe for
// concurrent use.
type Pool struct {
	opts  []grpc.DialOption
	mu    sync.Mutex
	conns map[address.Address]*grpc.ClientConn
}

// openPool returns a Pool that dials with opts.
func openPool(opts ...grpc.DialOption) *Pool {
	return &Pool{opts: opts, conns: make(map[address.Address]*grpc.ClientConn)}
}

// Acquire returns the connection to addr, and dials it on the first call.
func (p *Pool) Acquire(addr address.Address) (*grpc.ClientConn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.conns[addr]; ok {
		return c, nil
	}
	c, err := grpc.NewClient(passthroughScheme+addr.String(), p.opts...)
	if err != nil {
		return nil, err
	}
	p.conns[addr] = c
	return c, nil
}

// Close closes every connection of the pool.
func (p *Pool) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var err error
	for _, c := range p.conns {
		err = errors.Join(err, c.Close())
	}
	clear(p.conns)
	return err
}

func report() alamos.Report {
	return freighter.Reporter{
		Protocol:  "grpc",
		Encodings: []string{"protobuf"},
	}.Report()
}

// UnaryClient sends requests to a fgrpc.UnaryServer. The gRPC service must have one RPC
// method.
type UnaryClient[RQ, RQT, RS, RST freighter.Payload] struct {
	// RequestTranslator translates a request into a gRPC payload.
	RequestTranslator fgrpc.Translator[RQ, RQT]
	// ResponseTranslator translates a gRPC payload into a response.
	ResponseTranslator fgrpc.Translator[RS, RST]
	// Pool holds the connections that the client sends on.
	Pool *Pool
	// ServiceDesc names the gRPC service that requests target.
	ServiceDesc *grpc.ServiceDesc
	// Exec executes the gRPC request.
	Exec func(context.Context, grpc.ClientConnInterface, RQT) (RST, error)
	// Errors decodes the errors that the server returns.
	Errors *errors.Codec
	freighter.MiddlewareCollector
}

var _ freighter.UnaryClient[any, any] = (*UnaryClient[any, any, any, any])(nil)

// Report implements alamos.ReportProvider.
func (*UnaryClient[RQ, RQT, RS, RST]) Report() alamos.Report { return report() }

// Send implements freighter.UnaryClient.
func (u *UnaryClient[RQ, RQT, RS, RST]) Send(
	ctx context.Context,
	target address.Address,
	req RQ,
) (res RS, err error) {
	_, err = u.MiddlewareCollector.Exec(
		freighter.Context{
			Context:  ctx,
			Target:   address.Newf("%s.%s", target, u.ServiceDesc.ServiceName),
			Role:     freighter.RoleClient,
			Protocol: "grpc",
			Params:   make(freighter.Params),
			Variant:  freighter.VariantUnary,
		},
		freighter.FinalizerFunc(
			func(iCtx freighter.Context) (oCtx freighter.Context, err error) {
				iCtx = attachContext(iCtx)
				conn, err := u.Pool.Acquire(target)
				if err != nil {
					return oCtx, err
				}
				tReq, err := u.RequestTranslator.Forward(iCtx, req)
				if err != nil {
					return oCtx, err
				}
				tRes, err := u.Exec(iCtx, conn, tReq)
				oCtx = freighter.Context{
					Context:  iCtx.Context,
					Protocol: iCtx.Protocol,
					Target:   address.Address(u.ServiceDesc.ServiceName),
					Params:   make(freighter.Params),
					Role:     iCtx.Role,
				}
				if err != nil {
					return oCtx, translateError(u.Errors, err)
				}
				res, err = u.ResponseTranslator.Backward(iCtx, tRes)
				return oCtx, err
			},
		),
	)
	return res, err
}

// GRPCClientStream is the client end of a gRPC stream.
type GRPCClientStream[RQ, RS freighter.Payload] interface {
	Context() context.Context
	Send(msg RQ) error
	Recv() (RS, error)
	CloseSend() error
	Header() (metadata.MD, error)
}

// StreamClient opens streams to a fgrpc.StreamServer.
type StreamClient[RQ, RQT, RS, RST freighter.Payload] struct {
	// RequestTranslator translates a request into a gRPC payload.
	RequestTranslator fgrpc.Translator[RQ, RQT]
	// ResponseTranslator translates a gRPC payload into a response.
	ResponseTranslator fgrpc.Translator[RS, RST]
	// ServiceDesc names the gRPC service that streams target.
	ServiceDesc *grpc.ServiceDesc
	// Pool holds the connections that the client opens streams on.
	Pool *Pool
	// ClientFunc opens the gRPC stream on a connection.
	ClientFunc func(
		context.Context,
		grpc.ClientConnInterface,
	) (GRPCClientStream[RQT, RST], error)
	// Errors decodes the errors that the server sends.
	Errors *errors.Codec
	freighter.MiddlewareCollector
}

var _ freighter.StreamClient[any, any] = (*StreamClient[any, any, any, any])(nil)

// Report implements alamos.ReportProvider.
func (*StreamClient[RQ, RQT, RS, RST]) Report() alamos.Report { return report() }

// Stream implements freighter.StreamClient.
func (s *StreamClient[RQ, RQT, RS, RST]) Stream(
	ctx context.Context,
	target address.Address,
) (stream freighter.ClientStream[RQ, RS], _ error) {
	_, err := s.Exec(
		freighter.Context{
			Context:  ctx,
			Variant:  freighter.VariantStream,
			Role:     freighter.RoleClient,
			Target:   target,
			Protocol: "grpc",
			Params:   make(freighter.Params),
		},
		freighter.FinalizerFunc(
			func(ctx freighter.Context) (oCtx freighter.Context, err error) {
				ctx = attachContext(ctx)
				conn, err := s.Pool.Acquire(target)
				if err != nil {
					return oCtx, err
				}
				sCtx, cancel := context.WithCancel(ctx.Context)
				grpcClient, err := s.ClientFunc(sCtx, conn)
				oCtx = freighter.Context{
					Context:  ctx.Context,
					Role:     ctx.Role,
					Protocol: ctx.Protocol,
					Target:   target,
					Params:   make(freighter.Params),
					Variant:  ctx.Variant,
				}
				if err != nil {
					cancel()
					return oCtx, translateError(s.Errors, err)
				}
				md, hdrErr := grpcClient.Header()
				if hdrErr != nil {
					cancel()
					return oCtx, translateError(s.Errors, hdrErr)
				}
				if errVals := md.Get("error"); len(errVals) > 0 {
					cancel()
					return oCtx, s.Errors.Decode(errors.ParsePayload(errVals[0]))
				}
				stream = &clientStream[RQ, RQT, RS, RST]{
					requestTranslator:  s.RequestTranslator,
					responseTranslator: s.ResponseTranslator,
					internal:           grpcClient,
					cancel:             cancel,
					errs:               s.Errors,
				}
				return oCtx, nil
			},
		),
	)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

type clientStream[RQ, RQT, RS, RST freighter.Payload] struct {
	internal           GRPCClientStream[RQT, RST]
	requestTranslator  fgrpc.Translator[RQ, RQT]
	responseTranslator fgrpc.Translator[RS, RST]
	// cancel ends the stream's context once Receive reports the stream ended.
	cancel    context.CancelFunc
	errs      *errors.Codec
	closeSent bool
}

// Receive implements freighter.ClientStream.
func (c *clientStream[RQ, RQT, RS, RST]) Receive() (res RS, err error) {
	tRes, err := c.internal.Recv()
	if err != nil {
		c.cancel()
		return res, translateError(c.errs, err)
	}
	return c.responseTranslator.Backward(c.internal.Context(), tRes)
}

// Send implements freighter.ClientStream.
func (c *clientStream[RQ, RQT, RS, RST]) Send(req RQ) error {
	if c.closeSent {
		return freighter.ErrStreamClosed
	}
	tReq, err := c.requestTranslator.Forward(c.internal.Context(), req)
	if err != nil {
		return err
	}
	return translateError(c.errs, c.internal.Send(tReq))
}

// CloseSend implements freighter.ClientStream.
func (c *clientStream[RQ, RQT, RS, RST]) CloseSend() error {
	c.closeSent = true
	return translateError(c.errs, c.internal.CloseSend())
}

// attachContext sends the string params of ctx as gRPC metadata.
func attachContext(ctx freighter.Context) freighter.Context {
	var pairs []string
	for k, v := range ctx.Params {
		if vStr, ok := v.(string); ok {
			pairs = append(pairs, k, vStr)
		}
	}
	ctx.Context = metadata.AppendToOutgoingContext(ctx.Context, pairs...)
	return ctx
}

// translateError converts a gRPC status error into the error that the server sent.
func translateError(codec *errors.Codec, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, io.EOF) {
		return io.EOF
	}
	s := status.Convert(err)
	if s.Code() == codes.Canceled {
		return context.Canceled
	}
	if s.Code() == codes.DeadlineExceeded {
		return context.DeadlineExceeded
	}
	if decoded := codec.Decode(errors.ParsePayload(s.Message())); decoded != nil {
		return decoded
	}
	return errors.WithStackDepth(err, 1)
}
