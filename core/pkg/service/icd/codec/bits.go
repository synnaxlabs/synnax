// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec

import (
	"math"
	"strconv"

	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/validate"
)

// encoding is how the raw bits of a binary field hold its value.
type encoding uint8

const (
	encodingUnsigned encoding = iota
	encodingSigned
	encodingFloat32
	encodingFloat64
)

// encodingOf returns how the raw bits of f hold its value. It returns an error wrapping
// validate.ErrValidation when f is a float field that is not 32 or 64 bits.
func encodingOf(f icd.BinaryField) (encoding, error) {
	switch f.Variant.(type) {
	case icd.UnsignedBinaryField:
		return encodingUnsigned, nil
	case icd.IntegerBinaryField:
		return encodingSigned, nil
	case icd.FloatBinaryField:
		switch n := f.Base().BitLength; n {
		case 32:
			return encodingFloat32, nil
		case 64:
			return encodingFloat64, nil
		default:
			return 0, errors.Wrapf(
				validate.ErrValidation,
				"a float field must be 32 or 64 bits, not %d",
				n,
			)
		}
	default:
		panic(errors.Newf("codec: unknown binary field %T", f.Variant))
	}
}

// kind returns the payload kind of the values of a field of encoding e.
func (e encoding) kind() payload.Kind {
	switch e {
	case encodingSigned:
		return payload.KindInteger
	case encodingUnsigned:
		return payload.KindUnsigned
	case encodingFloat32, encodingFloat64:
		return payload.KindFloat
	default:
		panic(errors.Newf("codec: unknown encoding %d", e))
	}
}

// value returns raw, the bits of a field of encoding e, as a number before the field's
// scale and offset.
func (e encoding) value(raw uint64) float64 {
	switch e {
	case encodingUnsigned:
		return float64(raw)
	case encodingSigned:
		return float64(int64(raw))
	case encodingFloat32:
		return float64(math.Float32frombits(uint32(raw)))
	case encodingFloat64:
		return math.Float64frombits(raw)
	default:
		panic(errors.Newf("codec: unknown encoding %d", e))
	}
}

// defaultRaw returns the raw bits of the default of f, of encoding e, and false when f
// has none. It returns an error wrapping validate.ErrValidation when the default
// overflows float32 or is out of range for the field's bits.
func defaultRaw(f icd.BinaryField, e encoding) (uint64, bool, error) {
	n := f.Base().BitLength
	outOfRange := func(v string) error {
		return errors.Wrapf(
			validate.ErrValidation, "%s is out of range for %d bits", v, n,
		)
	}
	switch v := f.Variant.(type) {
	case icd.FloatBinaryField:
		if v.Default == nil {
			return 0, false, nil
		}
		d := float64(*v.Default)
		if e == encodingFloat64 {
			return math.Float64bits(d), true, nil
		}
		if math.Abs(d) > math.MaxFloat32 {
			return 0, false, errors.Wrapf(
				validate.ErrValidation,
				"%s overflows float32",
				strconv.FormatFloat(d, 'g', -1, 64),
			)
		}
		return uint64(math.Float32bits(float32(d))), true, nil
	case icd.IntegerBinaryField:
		if v.Default == nil {
			return 0, false, nil
		}
		i, shift := int64(*v.Default), 64-n
		if i<<shift>>shift != i {
			return 0, false, outOfRange(strconv.FormatInt(i, 10))
		}
		return uint64(i), true, nil
	case icd.UnsignedBinaryField:
		if v.Default == nil {
			return 0, false, nil
		}
		u := uint64(*v.Default)
		if n < 64 && u>>n != 0 {
			return 0, false, outOfRange(strconv.FormatUint(u, 10))
		}
		return u, true, nil
	default:
		panic(errors.Newf("codec: unknown binary field %T", f.Variant))
	}
}
