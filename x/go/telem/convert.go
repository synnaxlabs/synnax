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
	"fmt"
	"math"
	"strings"
	"uuid"

	xmath "github.com/synnaxlabs/x/math"
	xslices "github.com/synnaxlabs/x/slices"
	"github.com/synnaxlabs/x/unsafe"
)

// OutOfRangeError is returned by Convert and ValueAs for a sample that a data type
// cannot hold.
type OutOfRangeError struct {
	// Value is the sample.
	Value any
	// From is the data type of the series that holds the sample.
	From DataType
	// To is the data type that cannot hold the sample.
	To DataType
}

// Error implements error.
func (e OutOfRangeError) Error() string {
	return fmt.Sprintf(
		"value %v of %s series is out of range of %s",
		e.Value,
		withArticle(e.From),
		e.To,
	)
}

// conversionError is the error of Convert and ValueAs when the samples of one data type
// do not convert to another.
type conversionError struct {
	// From is the data type of the series.
	From DataType
	// To is the data type that the series does not convert to.
	To DataType
}

// Error implements error.
func (e conversionError) Error() string {
	return fmt.Sprintf("cannot convert %s series to %s", withArticle(e.From), e.To)
}

// textError is the error of a text sample that is not the canonical text of a value of
// the data type it converts to.
type textError struct {
	// Value is the sample.
	Value string
	// From is the data type of the series that holds the sample.
	From DataType
	// To is the data type whose value the sample does not name.
	To DataType
}

func (e textError) Error() string {
	return fmt.Sprintf(
		"value %q of %s series is not %s",
		e.Value,
		withArticle(e.From),
		withArticle(e.To),
	)
}

// withArticle returns dt after the indefinite article of its name.
func withArticle(dt DataType) string {
	if strings.HasPrefix(string(dt), "int") {
		return "an " + string(dt)
	}
	return "a " + string(dt)
}

// Convert returns s with its samples converted to dt and every other field kept.
// Numbers and timestamps convert as a Go conversion does, with a float truncated toward
// zero for an integer type. A boolean is 1 or 0 as a number, and a number is true as a
// boolean unless it is 0. A uuid converts to a string as the canonical text of each
// value, and a string converts to a uuid by parsing that text. A string and JSON
// convert to each other as they are. It returns s when dt is its data type. It returns
// an OutOfRangeError when a sample is out of the range of dt or is a NaN for an integer
// type, an error that names a string sample that is not the canonical text of a uuid,
// and an error for any other pair of types that are not numbers, timestamps, or
// booleans.
func Convert(s Series, dt DataType) (Series, error) {
	if s.DataType == dt {
		return s, nil
	}
	if converted, ok, err := convertText(s, dt); ok {
		return converted, err
	}
	t, ok := targetOf(dt)
	if _, from := targetOf(s.DataType); !ok || !from {
		return Series{}, conversionError{From: s.DataType, To: dt}
	}
	var (
		data []byte
		err  error
	)
	switch s.DataType {
	case Uint8T, BooleanT:
		data, err = convertFrom[uint8](s.Data, s.DataType, t)
	case Uint16T:
		data, err = convertFrom[uint16](s.Data, s.DataType, t)
	case Uint32T:
		data, err = convertFrom[uint32](s.Data, s.DataType, t)
	case Uint64T:
		data, err = convertFrom[uint64](s.Data, s.DataType, t)
	case Int8T:
		data, err = convertFrom[int8](s.Data, s.DataType, t)
	case Int16T:
		data, err = convertFrom[int16](s.Data, s.DataType, t)
	case Int32T:
		data, err = convertFrom[int32](s.Data, s.DataType, t)
	case Int64T, TimestampT:
		data, err = convertFrom[int64](s.Data, s.DataType, t)
	case Float32T:
		data, err = convertFrom[float32](s.Data, s.DataType, t)
	case Float64T:
		data, err = convertFrom[float64](s.Data, s.DataType, t)
	case UUIDT, StringT, BytesT, JSONT, VideoT:
		fallthrough
	default:
		panic(fmt.Sprintf("telem: %s is not a number type", s.DataType))
	}
	if err != nil {
		return Series{}, err
	}
	s.DataType, s.Data = dt, data
	return s, nil
}

// Truncates reports whether Convert drops the fraction of a sample of from in to: from
// is a float type and to is an integer type or a timestamp.
func Truncates(from, to DataType) bool {
	if from != Float32T && from != Float64T {
		return false
	}
	t, ok := targetOf(to)
	return ok && (t.kind == 'u' || t.kind == 'i')
}

// AppendSaturated appends v to dst as one sample of the number type dt, converted as
// Convert converts it, but as the closest value that dt holds when v is out of its
// range. A NaN is 0 as an integer. It returns the extended buffer, and whether dt holds
// v. It panics when dt is not a number type.
func AppendSaturated(dst []byte, dt DataType, v float64) (data []byte, fits bool) {
	t, ok := targetOf(dt)
	if !ok || t.kind == 'b' {
		panic(fmt.Sprintf("telem: %s is not a number type", dt))
	}
	fits = t.holdsFloat(v)
	switch t.kind {
	case 'u':
		var u uint64
		if fits {
			u = uint64(v)
		} else if v > 0 {
			u = math.MaxUint64 >> (64 - t.bits)
		}
		return appendBits(dst, t.bits, u), fits
	case 'i':
		var i int64
		highest := int64(math.MaxInt64) >> (64 - t.bits)
		switch {
		case fits:
			i = int64(v)
		case v > 0:
			i = highest
		case v < 0:
			i = -highest - 1
		}
		return appendBits(dst, t.bits, uint64(i)), fits
	default:
		if t.bits == 64 {
			return appendBits(dst, 64, math.Float64bits(v)), true
		}
		if !fits {
			v = math.Copysign(math.MaxFloat32, v)
		}
		return appendBits(dst, 32, uint64(math.Float32bits(float32(v)))), fits
	}
}

// appendBits appends the low bits of v to dst, which holds a signed value that fits in
// two's complement.
func appendBits(dst []byte, bits int, v uint64) []byte {
	switch bits {
	case 64:
		return ByteOrder.AppendUint64(dst, v)
	case 32:
		return ByteOrder.AppendUint32(dst, uint32(v))
	case 16:
		return ByteOrder.AppendUint16(dst, uint16(v))
	default:
		return append(dst, byte(v))
	}
}

// ValueAs returns sample i of s as T, converted as Convert converts it, with no
// allocation. A negative i counts from the end. It returns the errors that Convert
// returns.
func ValueAs[T NumericSample](s Series, i int) (T, error) {
	dt := InferDataType[T]()
	if s.DataType == dt {
		// The data type fixes the density, so the read skips the lookup of it.
		data := unsafe.CastSlice[byte, T](s.Data)
		return data[xslices.ConvertNegativeIndex(i, len(data))], nil
	}
	t, ok := targetOf(dt)
	if !ok {
		return 0, conversionError{From: s.DataType, To: dt}
	}
	switch s.DataType {
	case Uint8T, BooleanT:
		return valueAs[uint8, T](s.ValueAt[uint8](i), s.DataType, t)
	case Uint16T:
		return valueAs[uint16, T](s.ValueAt[uint16](i), s.DataType, t)
	case Uint32T:
		return valueAs[uint32, T](s.ValueAt[uint32](i), s.DataType, t)
	case Uint64T:
		return valueAs[uint64, T](s.ValueAt[uint64](i), s.DataType, t)
	case Int8T:
		return valueAs[int8, T](s.ValueAt[int8](i), s.DataType, t)
	case Int16T:
		return valueAs[int16, T](s.ValueAt[int16](i), s.DataType, t)
	case Int32T:
		return valueAs[int32, T](s.ValueAt[int32](i), s.DataType, t)
	case Int64T, TimestampT:
		return valueAs[int64, T](s.ValueAt[int64](i), s.DataType, t)
	case Float32T:
		return valueAs[float32, T](s.ValueAt[float32](i), s.DataType, t)
	case Float64T:
		return valueAs[float64, T](s.ValueAt[float64](i), s.DataType, t)
	case UUIDT, StringT, BytesT, JSONT, VideoT:
		fallthrough
	default:
		return 0, conversionError{From: s.DataType, To: dt}
	}
}

// target is a type that numbers convert to: its kind ('u', 'i', 'f', or 'b' for a
// boolean), its bit width, and its data type.
type target struct {
	kind     byte
	bits     int
	dataType DataType
}

func targetOf(dt DataType) (target, bool) {
	switch dt {
	case Uint8T:
		return target{'u', 8, dt}, true
	case Uint16T:
		return target{'u', 16, dt}, true
	case Uint32T:
		return target{'u', 32, dt}, true
	case Uint64T:
		return target{'u', 64, dt}, true
	case Int8T:
		return target{'i', 8, dt}, true
	case Int16T:
		return target{'i', 16, dt}, true
	case Int32T:
		return target{'i', 32, dt}, true
	case Int64T, TimestampT:
		return target{'i', 64, dt}, true
	case Float32T:
		return target{'f', 32, dt}, true
	case Float64T:
		return target{'f', 64, dt}, true
	case BooleanT:
		return target{'b', 8, dt}, true
	case UUIDT, StringT, BytesT, JSONT, VideoT:
		fallthrough
	default:
		return target{}, false
	}
}

// kindOf returns the kind of the samples of a number type: 'u', 'i', or 'f'.
func kindOf(dt DataType) byte {
	switch dt {
	case Int8T, Int16T, Int32T, Int64T, TimestampT:
		return 'i'
	case Float32T, Float64T:
		return 'f'
	case Uint8T, Uint16T, Uint32T, Uint64T, BooleanT:
		return 'u'
	case UUIDT, StringT, BytesT, JSONT, VideoT:
		fallthrough
	default:
		panic(fmt.Sprintf("telem: %s is not a number type", dt))
	}
}

func (t target) holdsUint(u uint64) bool {
	switch t.kind {
	case 'u':
		return t.bits == 64 || u < 1<<t.bits
	case 'i':
		return u < 1<<(t.bits-1)
	default:
		return true
	}
}

func (t target) holdsInt(i int64) bool {
	switch t.kind {
	case 'u':
		return i >= 0 && t.holdsUint(uint64(i))
	case 'i':
		return t.bits == 64 || (i >= -(1<<(t.bits-1)) && i < 1<<(t.bits-1))
	default:
		return true
	}
}

func (t target) holdsFloat(f float64) bool {
	trunc := math.Trunc(f)
	switch t.kind {
	case 'u':
		return !math.IsNaN(f) && trunc >= 0 && trunc < math.Ldexp(1, t.bits)
	case 'i':
		limit := math.Ldexp(1, t.bits-1)
		return !math.IsNaN(f) && trunc >= -limit && trunc < limit
	case 'f':
		return t.bits == 64 || !xmath.OverflowsFloat32(f)
	default:
		return true
	}
}

// holds reports whether t holds v, a sample of a series of the data type from.
func holds[S NumericSample](t target, v S, from DataType) bool {
	switch kindOf(from) {
	case 'i':
		return t.holdsInt(int64(v))
	case 'f':
		return t.holdsFloat(float64(v))
	default:
		return t.holdsUint(uint64(v))
	}
}

func outOfRange[S NumericSample](v S, from DataType, t target) error {
	return OutOfRangeError{Value: v, From: from, To: t.dataType}
}

// ValueAsBool returns sample i of s as a boolean, converted as Convert converts it: a
// number is true when it is not zero. It reads with no allocation, and a negative i
// counts from the end. It returns an error for a series that holds no numbers.
func ValueAsBool(s Series, i int) (bool, error) {
	if s.DataType == BooleanT {
		return isTrue(s.ValueAt[uint8](i)), nil
	}
	v, err := ValueAs[float64](s, i)
	if err != nil {
		return false, conversionError{From: s.DataType, To: BooleanT}
	}
	return isTrue(v), nil
}

// uuidText returns string series data that holds the canonical text of each UUID in
// data.
func uuidText(data []byte) []byte {
	size := int(UUIDT.Density())
	b := make([]byte, 0, len(data)/size*(variableLengthPrefixSize+uuidTextSize))
	for i := 0; i+size <= len(data); i += size {
		b = ByteOrder.AppendUint32(b, uuidTextSize)
		b = appendUUIDText(b, data[i:i+size])
	}
	return b
}

// convertText converts s to dt when one is text and the other is text or a uuid. It
// reports false when s and dt are not such a pair.
func convertText(s Series, dt DataType) (Series, bool, error) {
	switch {
	case s.DataType == UUIDT && dt == StringT:
		s.DataType, s.Data = StringT, uuidText(s.Data)
	case isText(s.DataType) && isText(dt):
		s.DataType = dt
	case s.DataType == StringT && dt == UUIDT:
		data, err := uuidsOfText(s.Data)
		if err != nil {
			return Series{}, true, err
		}
		s.DataType, s.Data = UUIDT, data
	default:
		return s, false, nil
	}
	return s, true, nil
}

// isText reports whether dt holds length-prefixed text that reads as a string.
func isText(dt DataType) bool { return dt == StringT || dt == JSONT }

// uuidsOfText returns the uuid of each sample of data, the samples of a string series.
// It fails on a sample that is not the canonical text of a uuid.
func uuidsOfText(data []byte) ([]byte, error) {
	b := make(
		[]byte,
		0,
		len(data)/(variableLengthPrefixSize+uuidTextSize)*int(UUIDT.Density()),
	)
	for i := 0; i+variableLengthPrefixSize <= len(data); {
		n := int(ByteOrder.Uint32(data[i:]))
		i += variableLengthPrefixSize
		text := data[i : i+n]
		i += n
		var id uuid.UUID
		// Only the canonical text of a uuid is uuidTextSize long.
		if len(text) != uuidTextSize || id.UnmarshalText(text) != nil {
			return nil, textError{Value: string(text), From: StringT, To: UUIDT}
		}
		b = append(b, id[:]...)
	}
	return b, nil
}

func isTrue[S NumericSample](v S) bool { return v != 0 }

func valueAs[S, T NumericSample](v S, from DataType, t target) (T, error) {
	if !holds(t, v, from) {
		return 0, outOfRange(v, from, t)
	}
	return T(v), nil
}

func convertFrom[S NumericSample](
	data []byte,
	from DataType,
	t target,
) ([]byte, error) {
	src := unmarshalFixed[S](data)
	for _, v := range src {
		if !holds(t, v, from) {
			return nil, outOfRange(v, from, t)
		}
	}
	switch t.dataType {
	case Uint8T:
		return convertTo[S, uint8](src), nil
	case Uint16T:
		return convertTo[S, uint16](src), nil
	case Uint32T:
		return convertTo[S, uint32](src), nil
	case Uint64T:
		return convertTo[S, uint64](src), nil
	case Int8T:
		return convertTo[S, int8](src), nil
	case Int16T:
		return convertTo[S, int16](src), nil
	case Int32T:
		return convertTo[S, int32](src), nil
	case Int64T, TimestampT:
		return convertTo[S, int64](src), nil
	case Float32T:
		return convertTo[S, float32](src), nil
	case Float64T:
		return convertTo[S, float64](src), nil
	case BooleanT:
		dst := make([]byte, len(src))
		for i, v := range src {
			if isTrue(v) {
				dst[i] = 1
			}
		}
		return dst, nil
	case UUIDT, StringT, BytesT, JSONT, VideoT:
		fallthrough
	default:
		return nil, conversionError{From: from, To: t.dataType}
	}
}

func convertTo[S, T NumericSample](src []S) []byte {
	b := make([]byte, len(src)*int(InferDataType[T]().Density()))
	dst := unsafe.CastSlice[byte, T](b)
	for i, v := range src {
		dst[i] = T(v)
	}
	return b
}
