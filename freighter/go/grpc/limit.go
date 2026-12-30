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
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/encoding/proto"
	"google.golang.org/grpc/mem"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

// SmallMessage is a message with a size limit below the limit of the server.
type SmallMessage interface {
	// MessageSizeLimit returns the largest encoded size of the message in bytes.
	MessageSizeLimit() int
}

// BulkMessage is a message with one bytes field that the size limit of the server does
// not count. Such a field takes no more memory once it is decoded.
type BulkMessage interface {
	// BulkField returns the number of the bytes field.
	BulkField() protowire.Number
}

// LimitMessages returns the options of a server that rejects a message over limit bytes
// with codes.ResourceExhausted before it decodes the message. A SmallMessage lowers the
// limit, and a BulkMessage does not count its bulk field. grpc.MaxRecvMsgSize still
// bounds the whole message, so it must be at least limit. The limit covers every
// stream,
// and the unary methods of UnaryServer.
func LimitMessages(limit int) []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.ForceServerCodecV2(limitCodec{CodecV2: encoding.GetCodecV2(proto.Name)}),
		grpc.ChainUnaryInterceptor(func(
			ctx context.Context,
			req any,
			_ *grpc.UnaryServerInfo,
			handler grpc.UnaryHandler,
		) (any, error) {
			return handler(context.WithValue(ctx, limitKey{}, limit), req)
		}),
		grpc.ChainStreamInterceptor(func(
			srv any,
			stream grpc.ServerStream,
			_ *grpc.StreamServerInfo,
			handler grpc.StreamHandler,
		) error {
			s := &limitStream{ServerStream: stream, limit: limit}
			err := handler(srv, s)
			// A handler returns its own form of the error, without the status code.
			if limitErr := s.err.Load(); limitErr != nil {
				return limitErr.Err()
			}
			return err
		}),
	}
}

// limitKey is the context key of the limit of a unary call.
type limitKey struct{}

// limitDecode returns decode with the limit that LimitMessages set for the call, or
// decode itself when there is none.
func limitDecode(ctx context.Context, decode func(any) error) func(any) error {
	limit, ok := ctx.Value(limitKey{}).(int)
	if !ok {
		return decode
	}
	return func(msg any) error {
		tooLarge, err := decodeLimited(msg, limit, decode)
		if err != nil {
			return err
		}
		return tooLarge.Err()
	}
}

// limitedMessage is the target of a decode that checks the size of the message.
type limitedMessage struct {
	msg   any
	limit int
	// size is the size that counts against limit.
	size int
}

// decodeLimited decodes msg through decode. The status is not nil when the message is
// over its limit.
func decodeLimited(
	msg any,
	limit int,
	decode func(any) error,
) (*status.Status, error) {
	m := limitedMessage{msg: msg, limit: limit}
	if small, ok := msg.(SmallMessage); ok {
		m.limit = min(m.limit, small.MessageSizeLimit())
	}
	if err := decode(&m); err != nil {
		return nil, err
	}
	if m.size <= m.limit {
		return nil, nil
	}
	return status.Newf(
		codes.ResourceExhausted,
		"received message larger than max (%d vs. %d)",
		m.size,
		m.limit,
	), nil
}

// limitStream checks the size of each message that it receives.
type limitStream struct {
	grpc.ServerStream
	limit int
	// err is the status of the message that was over its limit.
	err atomic.Pointer[status.Status]
}

// RecvMsg implements grpc.ServerStream.
func (s *limitStream) RecvMsg(msg any) error {
	tooLarge, err := decodeLimited(msg, s.limit, s.ServerStream.RecvMsg)
	if err != nil {
		return err
	}
	if tooLarge != nil {
		s.err.Store(tooLarge)
	}
	return tooLarge.Err()
}

// limitCodec decodes a limitedMessage only when its size is within the limit.
type limitCodec struct{ encoding.CodecV2 }

// Unmarshal implements encoding.CodecV2. It returns no error for a message over the
// limit, since gRPC would send the error with codes.Internal. decodeLimited reports it.
func (c limitCodec) Unmarshal(data mem.BufferSlice, v any) error {
	m, ok := v.(*limitedMessage)
	if !ok {
		return c.CodecV2.Unmarshal(data, v)
	}
	m.size = data.Len()
	if m.size <= m.limit {
		return c.CodecV2.Unmarshal(data, m.msg)
	}
	bulk, ok := m.msg.(BulkMessage)
	if !ok {
		return nil
	}
	buf := data.MaterializeToBuffer(mem.DefaultBufferPool())
	defer buf.Free()
	m.size -= bulkSize(buf.ReadOnlyData(), bulk.BulkField())
	if m.size > m.limit {
		return nil
	}
	return c.CodecV2.Unmarshal(mem.BufferSlice{buf}, m.msg)
}

// bulkSize returns the bytes that the values of field take in the message b. It stops
// at the first byte that is not valid, which then fails the decode.
func bulkSize(b []byte, field protowire.Number) int {
	size := 0
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return size
		}
		b = b[n:]
		if num == field && typ == protowire.BytesType {
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return size
			}
			size += len(v)
			b = b[n:]
			continue
		}
		if n = protowire.ConsumeFieldValue(num, typ, b); n < 0 {
			return size
		}
		b = b[n:]
	}
	return size
}
