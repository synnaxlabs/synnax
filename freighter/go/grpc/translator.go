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

	"github.com/synnaxlabs/freighter"
	"google.golang.org/protobuf/types/known/emptypb"
)

// Translator is an entity that can translate payloads from one type to another. It is
// mainly used to create separation between protobuf types and application internal
// types.
type Translator[I, O freighter.Payload] interface {
	ForwardTranslator[I, O]
	BackwardTranslator[I, O]
}

// ForwardTranslator translates application internal payloads into transportable ones.
// A server needs one only for its responses.
type ForwardTranslator[I, O freighter.Payload] interface {
	// Forward translates the given input into a transportable output.
	Forward(ctx context.Context, in I) (O, error)
}

// BackwardTranslator translates transportable payloads into application internal
// ones. A server needs one only for its requests.
type BackwardTranslator[I, O freighter.Payload] interface {
	// Backward translates the given output into an application internal input.
	Backward(ctx context.Context, out O) (I, error)
}

// EmptyTranslator is a translator for an empty gRPC request.
type EmptyTranslator struct{}

var _ Translator[struct{}, *emptypb.Empty] = EmptyTranslator{}

// Forward implements Translator.
func (EmptyTranslator) Forward(context.Context, struct{}) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

// Backward implements Translator.
func (EmptyTranslator) Backward(context.Context, *emptypb.Empty) (struct{}, error) {
	return struct{}{}, nil
}

// DropTranslator forwards a response that the gRPC client does not read as an empty
// message.
type DropTranslator[T freighter.Payload] struct{}

// Forward implements ForwardTranslator.
func (DropTranslator[T]) Forward(context.Context, T) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

// ForwardFunc is a ForwardTranslator that calls a function that needs no context.
type ForwardFunc[I, O freighter.Payload] func(in I) (O, error)

var _ ForwardTranslator[struct{}, *emptypb.Empty] = ForwardFunc[struct{}, *emptypb.Empty](
	nil,
)

// Forward implements ForwardTranslator.
func (f ForwardFunc[I, O]) Forward(_ context.Context, in I) (O, error) { return f(in) }

// BackwardFunc is a BackwardTranslator that calls a function that needs no context.
type BackwardFunc[I, O freighter.Payload] func(out O) (I, error)

var _ BackwardTranslator[struct{}, *emptypb.Empty] = BackwardFunc[struct{}, *emptypb.Empty](
	nil,
)

// Backward implements BackwardTranslator.
func (f BackwardFunc[I, O]) Backward(_ context.Context, out O) (I, error) {
	return f(out)
}
