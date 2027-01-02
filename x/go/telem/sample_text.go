// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import (
	"encoding/base64"
	"encoding/hex"
	"math"
	"strconv"

	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	xstrconv "github.com/synnaxlabs/x/strconv"
)

// AppendSampleText appends the text form of sample to dst and returns the extended
// buffer. sample must hold exactly one sample of data type dt. A float takes the
// shortest text that parses back to the same value, in exponent notation below 1e-6 or
// from 1e21. Infinities are Infinity and -Infinity. Integers are decimal, booleans are
// 0 or 1, a UUID takes its canonical form, and BytesT is base64. StringT and JSONT are
// appended as is. It returns an error when dt has no text form.
func AppendSampleText(dst []byte, dt DataType, sample []byte) ([]byte, error) {
	switch dt {
	case Float64T:
		v := math.Float64frombits(ByteOrder.Uint64(sample))
		return xstrconv.AppendFloat(dst, v, 64), nil
	case Float32T:
		v := math.Float32frombits(ByteOrder.Uint32(sample))
		return xstrconv.AppendFloat(dst, float64(v), 32), nil
	case Int64T, TimestampT:
		return strconv.AppendInt(
			dst,
			xmath.Reinterpret[int64](ByteOrder.Uint64(sample)),
			10,
		), nil
	case Int32T:
		return strconv.AppendInt(
			dst,
			int64(xmath.Reinterpret[int32](ByteOrder.Uint32(sample))),
			10,
		), nil
	case Int16T:
		return strconv.AppendInt(
			dst,
			int64(xmath.Reinterpret[int16](ByteOrder.Uint16(sample))),
			10,
		), nil
	case Int8T:
		return strconv.AppendInt(
			dst,
			int64(xmath.Reinterpret[int8](sample[0])),
			10,
		), nil
	case Uint64T:
		return strconv.AppendUint(dst, ByteOrder.Uint64(sample), 10), nil
	case Uint32T:
		return strconv.AppendUint(dst, uint64(ByteOrder.Uint32(sample)), 10), nil
	case Uint16T:
		return strconv.AppendUint(dst, uint64(ByteOrder.Uint16(sample)), 10), nil
	case Uint8T, BooleanT:
		return strconv.AppendUint(dst, uint64(sample[0]), 10), nil
	case UUIDT:
		return appendUUIDText(dst, sample), nil
	case StringT, JSONT:
		return append(dst, sample...), nil
	case BytesT:
		return base64.StdEncoding.AppendEncode(dst, sample), nil
	case VideoT:
		fallthrough
	default:
		return nil, errors.Newf("data type %s has no text form", dt)
	}
}

// uuidTextSize is the size of the canonical text of a UUID.
const uuidTextSize = 36

// appendUUIDText appends the canonical text of the UUID in sample to dst.
func appendUUIDText(dst, sample []byte) []byte {
	dst = hex.AppendEncode(dst, sample[:4])
	dst = hex.AppendEncode(append(dst, '-'), sample[4:6])
	dst = hex.AppendEncode(append(dst, '-'), sample[6:8])
	dst = hex.AppendEncode(append(dst, '-'), sample[8:10])
	return hex.AppendEncode(append(dst, '-'), sample[10:16])
}
