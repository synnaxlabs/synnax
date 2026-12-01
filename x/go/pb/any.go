// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pb converts between protobuf messages and Go values. Generated protobuf
// translators use it to pack JSON values, narrow integers, check enums, and reject
// unknown fields.
package pb

import (
	"encoding/json/v2"

	"github.com/synnaxlabs/x/errors"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

// AnyFromPBAny converts *anypb.Any to any. It handles JSON values of every type
// (structpb.Value), JSON objects sent by peers on releases before value packing
// (structpb.Struct), and typed protos. For typed protos, it uses protojson to convert
// to a JSON-compatible map keyed by the field names its schema declares.
func AnyFromPBAny(a *anypb.Any) (any, error) {
	if a == nil {
		return nil, nil
	}

	v := &structpb.Value{}
	if err := a.UnmarshalTo(v); err == nil {
		return v.AsInterface(), nil
	}

	s := &structpb.Struct{}
	if err := a.UnmarshalTo(s); err == nil {
		return s.AsMap(), nil
	}

	// For typed protos, unmarshal using the type registry and convert to JSON
	msg, err := anypb.UnmarshalNew(a, proto.UnmarshalOptions{})
	if errors.Is(err, protoregistry.NotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	// Convert the proto message to JSON
	jsonBytes, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(msg)
	if err != nil {
		return nil, err
	}

	// Parse JSON into a map
	var result map[string]any
	if err := json.Unmarshal(jsonBytes, &result); err != nil {
		return nil, err
	}

	return result, nil
}

// AnyToPBAny converts any to *anypb.Any. It wraps JSON values of every type in a
// structpb.Value, passes through proto.Message and *anypb.Any directly, and falls back
// to JSON marshaling for types structpb does not accept directly.
func AnyToPBAny(v any) (*anypb.Any, error) {
	if v == nil {
		return nil, nil
	}

	// If it's already *anypb.Any, return it directly
	if a, ok := v.(*anypb.Any); ok {
		return a, nil
	}

	// If it's a proto.Message, pack it directly
	if pm, ok := v.(proto.Message); ok {
		return anypb.New(pm)
	}

	val, err := structpb.NewValue(v)
	if err != nil {
		jsonBytes, marshalErr := json.Marshal(v)
		if marshalErr != nil {
			return nil, marshalErr
		}
		var decoded any
		if err := json.Unmarshal(jsonBytes, &decoded); err != nil {
			return nil, err
		}
		if val, err = structpb.NewValue(decoded); err != nil {
			return nil, err
		}
	}
	return anypb.New(val)
}

// ToAny packs the JSON encoding of v into an *anypb.Any that holds a structpb.Value.
// The JSON keys are the names in v's json tags, which FromAny and every client read.
func ToAny[T any](v T) (*anypb.Any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var val structpb.Value
	if err = protojson.Unmarshal(b, &val); err != nil {
		return nil, err
	}
	return anypb.New(&val)
}

// FromAny decodes the JSON value in a into a T through T's json tags. It accepts a
// structpb.Value, or the structpb.Struct that peers on releases before value packing
// send. A nil a decodes to the zero T.
func FromAny[T any](a *anypb.Any) (T, error) {
	var v T
	if a == nil {
		return v, nil
	}
	var msg proto.Message = &structpb.Value{}
	if err := a.UnmarshalTo(msg); err != nil {
		msg = &structpb.Struct{}
		if err = a.UnmarshalTo(msg); err != nil {
			return v, errors.Wrapf(err, "failed to unpack Any of type %s", a.TypeUrl)
		}
	}
	b, err := protojson.Marshal(msg)
	if err != nil {
		return v, err
	}
	if err = json.Unmarshal(b, &v); err != nil {
		var zero T
		return zero, err
	}
	return v, nil
}

// NilToPBAny converts the value of a nil type argument to *anypb.Any. A nil type
// argument holds no value, so it returns nil.
func NilToPBAny(struct{}) (*anypb.Any, error) { return nil, nil }

// NilFromPBAny converts *anypb.Any to the value of a nil type argument. A nil type
// argument holds no value, so it ignores a.
func NilFromPBAny(*anypb.Any) (struct{}, error) { return struct{}{}, nil }
