// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package msgpack

import (
	"bytes"
	"io"
	"math"
	"strconv"

	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
	"github.com/vmihailenco/msgpack/v5"
)

// Codec is a MessagePack implementation of http.Codec. It names struct fields as
// Marshal and Unmarshal do.
var Codec http.Codec = &codec{}

// structTag names a struct field that has no msgpack tag. Stored MessagePack used the
// same names as JSON.
const structTag = "json"

// Marshal encodes v as MessagePack. A struct field without a msgpack tag takes its name
// from its json tag.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encode(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Unmarshal decodes MessagePack data into v. A struct field without a msgpack tag
// takes its name from its json tag.
func Unmarshal(data []byte, v any) error { return decode(bytes.NewReader(data), v) }

func encode(w io.Writer, v any) error {
	enc := msgpack.GetEncoder()
	defer msgpack.PutEncoder(enc)
	enc.Reset(w)
	enc.SetCustomStructTag(structTag)
	return enc.Encode(v)
}

func decode(r io.Reader, v any) error {
	dec := msgpack.GetDecoder()
	defer msgpack.PutDecoder(dec)
	dec.Reset(r)
	dec.SetCustomStructTag(structTag)
	return dec.Decode(v)
}

type codec struct{}

func (*codec) ContentType() string { return "application/msgpack" }

func (*codec) Decode(data []byte, value any) error {
	if err := Unmarshal(data, value); err != nil {
		return encoding.SugarDecodingError(value, err)
	}
	return nil
}

func (*codec) DecodeStream(r io.Reader, value any) error {
	if err := decode(r, value); err != nil {
		return encoding.SugarDecodingError(value, err)
	}
	return nil
}

func (*codec) Encode(value any) ([]byte, error) {
	b, err := Marshal(value)
	if err != nil {
		return nil, encoding.SugarEncodingError(value, err)
	}
	return b, nil
}

func (*codec) EncodeStream(w io.Writer, value any) error {
	if err := encode(w, value); err != nil {
		return encoding.SugarEncodingError(value, err)
	}
	return nil
}

// UnmarshalUint32 decodes a MessagePack value into a uint32, handling type coercion
// from various numeric types, floats, and strings.
func UnmarshalUint32(dec *msgpack.Decoder) (uint32, error) {
	v, err := dec.DecodeInterface()
	if err != nil {
		return 0, err
	}
	switch val := v.(type) {
	case uint64:
		if val > math.MaxUint32 {
			return 0, errors.Newf("value %d exceeds uint32 max", val)
		}
		return uint32(val), nil
	case uint32:
		return val, nil
	case uint16:
		return uint32(val), nil
	case uint8:
		return uint32(val), nil
	case int64:
		return uint32FromInt(val)
	case int32:
		return uint32FromSmallInt(val)
	case int16:
		return uint32FromSmallInt(val)
	case int8:
		return uint32FromSmallInt(val)
	case int:
		return uint32FromInt(val)
	case float64:
		return uint32FromFloat(val)
	case float32:
		return uint32FromFloat(val)
	case string:
		n, err := strconv.ParseUint(val, 10, 32)
		return uint32(n), err
	default:
		return 0, errors.Newf("cannot unmarshal %T into uint32", v)
	}
}

func uint32FromSmallInt[T int8 | int16 | int32](val T) (uint32, error) {
	if val < 0 {
		return 0, errors.Newf("negative value %d cannot be converted to uint32", val)
	}
	return uint32(val), nil
}

func uint32FromInt[T int | int64](val T) (uint32, error) {
	if val < 0 || val > math.MaxUint32 {
		return 0, errors.Newf("value %d out of uint32 range", val)
	}
	return uint32(val), nil
}

func uint32FromFloat[T float32 | float64](val T) (uint32, error) {
	if val < 0 || val > math.MaxUint32 {
		return 0, errors.Newf("value %f out of uint32 range", val)
	}
	return uint32(val), nil
}

// UnmarshalUint64 decodes a MessagePack value into a uint64, handling type coercion
// from various numeric types, floats, and strings.
func UnmarshalUint64(dec *msgpack.Decoder) (uint64, error) {
	v, err := dec.DecodeInterface()
	if err != nil {
		return 0, err
	}
	switch val := v.(type) {
	case uint64:
		return val, nil
	case uint32:
		return uint64(val), nil
	case uint16:
		return uint64(val), nil
	case uint8:
		return uint64(val), nil
	case int64:
		return uint64FromInt(val)
	case int32:
		return uint64FromInt(val)
	case int16:
		return uint64FromInt(val)
	case int8:
		return uint64FromInt(val)
	case int:
		return uint64FromInt(val)
	case float64:
		return uint64FromFloat(val)
	case float32:
		return uint64FromFloat(val)
	case string:
		return strconv.ParseUint(val, 10, 64)
	default:
		return 0, errors.Newf("cannot unmarshal %T into uint64", v)
	}
}

func uint64FromInt[T int | int8 | int16 | int32 | int64](val T) (uint64, error) {
	if val < 0 {
		return 0, errors.Newf("negative value %d cannot be converted to uint64", val)
	}
	return uint64(val), nil
}

func uint64FromFloat[T float32 | float64](val T) (uint64, error) {
	if val < 0 {
		return 0, errors.Newf("negative value %f cannot be converted to uint64", val)
	}
	return uint64(val), nil
}
