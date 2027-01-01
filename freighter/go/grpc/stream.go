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
	"io"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type StreamServerCore[RQ, RQT, RS, RST freighter.Payload] struct {
	RequestTranslator  BackwardTranslator[RQ, RQT]
	ResponseTranslator ForwardTranslator[RS, RST]
	CreateTranslators  func() (BackwardTranslator[RQ, RQT], ForwardTranslator[RS, RST])
	ServiceDesc        *grpc.ServiceDesc
	handler            func(context.Context, freighter.ServerStream[RQ, RS]) error
	// Errors encodes the errors that the handler returns.
	Errors *errors.Codec
	freighter.MiddlewareCollector
	Internal bool
}

func (s *StreamServerCore[RQ, RQT, RS, RST]) Report() alamos.Report {
	return report()
}

func (s *StreamServerCore[RQ, RQT, RS, RST]) BindHandler(
	handler func(ctx context.Context, stream freighter.ServerStream[RQ, RS]) error,
) {
	s.handler = handler
}

func (s *StreamServerCore[RQ, RQT, RS, RST]) Handler(
	ctx context.Context, stream grpcServerStream[RQT, RST],
) error {
	attachedInitialMetaData := false
	oCtx, err := s.Exec(
		parseServerContext(ctx, s.ServiceDesc.ServiceName, freighter.VariantStream),
		freighter.FinalizerFunc(func(md freighter.Context) (freighter.Context, error) {
			attachedInitialMetaData = true
			if err := stream.SendHeader(metadata.Pairs()); err != nil {
				if md.Err() != nil {
					return md, s.handle(md, stream)
				}
				return md, err
			}
			return freighter.Context{
				Context:  md.Context,
				Protocol: md.Protocol,
				Params:   make(freighter.Params),
			}, s.handle(md, stream)
		}),
	)
	if !attachedInitialMetaData {
		if err := s.sendHeader(stream, oCtx, err); err != nil {
			return err
		}
	}
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	return s.Errors.Encode(err, s.Internal)
}

// handle runs the handler on stream, and ends the routines of the stream on return.
func (s *StreamServerCore[RQ, RQT, RS, RST]) handle(
	ctx context.Context,
	stream grpcServerStream[RQT, RST],
) error {
	done := make(chan struct{})
	defer close(done)
	return s.handler(ctx, s.adaptStream(stream, done))
}

func (s *StreamServerCore[RQ, RQT, RS, RST]) sendHeader(
	stream grpcServerStream[RQT, RST],
	oCtx freighter.Context,
	execErr error,
) error {
	md := metadata.Pairs()
	if execErr != nil {
		md.Append("error", s.Errors.Encode(execErr, s.Internal).Error())
	} else {
		for k, v := range oCtx.Params {
			if vStr, ok := v.(string); ok {
				md.Append(k, vStr)
			}
		}
	}
	return stream.SendHeader(md)
}

func (s *StreamServerCore[RQ, RQT, RS, RST]) adaptStream(
	stream grpcServerStream[RQT, RST],
	done <-chan struct{},
) freighter.ServerStream[RQ, RS] {
	var (
		requestTranslator  = s.RequestTranslator
		responseTranslator = s.ResponseTranslator
	)
	if s.CreateTranslators != nil {
		requestTranslator, responseTranslator = s.CreateTranslators()
	}
	return &serverStream[RQ, RQT, RS, RST]{
		done:               done,
		requestTranslator:  requestTranslator,
		responseTranslator: responseTranslator,
		internal:           stream,
		errs:               s.Errors,
	}
}

type serverStream[RQ, RQT, RS, RST freighter.Payload] struct {
	// done closes when the handler returns.
	done               <-chan struct{}
	internal           grpcServerStream[RQT, RST]
	requestTranslator  BackwardTranslator[RQ, RQT]
	responseTranslator ForwardTranslator[RS, RST]
	errs               *errors.Codec
	recvOnce           sync.Once
	recv               chan recvResult[RQT]
	// recvErr is returned again by every later Receive.
	recvErr  error
	sendOnce sync.Once
	// sendReq buffers one message. The loop is idle when a Send starts, so the handoff
	// never blocks.
	sendReq chan RST
	// sendRes buffers one result so the loop never blocks on a Send that gave up.
	sendRes chan error
	// sendErr is the cause of a Send that gave up on its result, which every later Send
	// returns again.
	sendErr error
}

func (s *serverStream[RQ, RQT, RS, RST]) sendLoop() {
	for {
		select {
		case msg := <-s.sendReq:
			s.sendRes <- s.internal.Send(msg)
		case <-s.done:
			return
		}
	}
}

type recvResult[RQT freighter.Payload] struct {
	msg RQT
	err error
}

func (s *serverStream[RQ, RQT, RS, RST]) receiveLoop() {
	defer close(s.recv)
	for {
		msg, err := s.internal.Recv()
		select {
		case s.recv <- recvResult[RQT]{msg: msg, err: err}:
		case <-s.done:
			return
		}
		if err != nil {
			return
		}
	}
}

// ended returns the error of a call that starts after the handler returned or after ctx
// ended, and nil when neither is the case.
func (s *serverStream[RQ, RQT, RS, RST]) ended(ctx context.Context) error {
	select {
	case <-s.done:
		return context.Canceled
	default:
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return nil
}

// Receive implements the freighter.ServerStream interface. It returns the cause of ctx
// when ctx ends before a message arrives, and context.Canceled after the handler
// returned.
func (s *serverStream[RQ, RQT, RS, RST]) Receive(
	ctx context.Context,
) (req RQ, err error) {
	if s.recvErr != nil {
		return req, s.recvErr
	}
	if err = s.ended(ctx); err != nil {
		return req, err
	}
	s.recvOnce.Do(func() {
		s.recv = make(chan recvResult[RQT])
		go s.receiveLoop()
	})
	select {
	case <-ctx.Done():
		return req, context.Cause(ctx)
	case r, ok := <-s.recv:
		if !ok {
			return req, context.Canceled
		}
		if r.err != nil {
			s.recvErr = translateGRPCError(s.errs, r.err)
			return req, s.recvErr
		}
		return s.requestTranslator.Backward(ctx, r.msg)
	}
}

// Send implements the freighter.ServerStream interface. It returns the cause of ctx
// when ctx ends before the transport accepts the message, and context.Canceled after
// the handler returned.
func (s *serverStream[RQ, RQT, RS, RST]) Send(ctx context.Context, res RS) error {
	if s.sendErr != nil {
		return s.sendErr
	}
	if err := s.ended(ctx); err != nil {
		return err
	}
	tRes, err := s.responseTranslator.Forward(ctx, res)
	if err != nil {
		return err
	}
	s.sendOnce.Do(func() {
		s.sendReq = make(chan RST, 1)
		s.sendRes = make(chan error, 1)
		go s.sendLoop()
	})
	s.sendReq <- tRes
	select {
	case err := <-s.sendRes:
		return translateGRPCError(s.errs, err)
	case <-s.done:
		return context.Canceled
	case <-ctx.Done():
		s.sendErr = context.Cause(ctx)
		return s.sendErr
	}
}

type grpcServerStream[RQ, RS freighter.Payload] interface {
	Context() context.Context
	Send(msg RS) error
	Recv() (RQ, error)
	RecvMsg(msg any) error
	SetHeader(md metadata.MD) error
	SendHeader(md metadata.MD) error
	SetTrailer(md metadata.MD)
}

func translateGRPCError(codec *errors.Codec, err error) error {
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
