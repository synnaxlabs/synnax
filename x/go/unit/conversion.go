// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit

import (
	"math"

	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// Conversion turns values in one unit into another unit. The zero value is not valid:
// make one with NewConversion.
type Conversion struct {
	// up and down are the ratio of the two sizes. One number for both would add stray
	// digits to a round answer, such as 3 ft in inches.
	up, down float64
	// from and to are the zeros of the two units, or 0 when the ratio alone converts.
	from, to float64
	// offset is how far apart the two zeros are, in the new unit.
	offset float64
}

// NewConversion returns the conversion of values in the unit from into the unit to. It
// returns false when the two measure different quantities, such as psi and psig.
func NewConversion(from, to Unit) (Conversion, bool) {
	if from.Kind != to.Kind {
		return Conversion{}, false
	}
	c := Conversion{up: from.Factor * to.Divisor, down: from.Divisor * to.Factor}
	if c.up == c.down {
		c.up, c.down = 1, 1
	}
	// To take 273.15 off a few nanokelvins and add it again would lose them, so units
	// with one zero convert by the ratio alone.
	shift := to.Zero - from.Zero*c.up/c.down
	if math.Abs(shift) > 1e-12*math.Abs(to.Zero) {
		c.from, c.to, c.offset = from.Zero, to.Zero, math.Abs(shift)
	}
	return c, true
}

// Converts reports whether from and to name one unit, or two that values convert
// between. Text that names no unit that Synnax knows is one unit only with itself.
func Converts(from, to string) bool {
	if from = Normalize(from); from == Normalize(to) {
		return true
	}
	f, okF := Find(from)
	t, okT := Find(to)
	if !okF || !okT {
		return false
	}
	_, ok := NewConversion(f, t)
	return ok
}

// maxStray is how far stray digits can move an answer, as a share of its size. Over each
// pair of units, they moved no round answer by more than 4e-16.
const maxStray = 1e-15

// raw returns v in the new unit, with stray digits.
func (c Conversion) raw(v float64) float64 {
	return (v-c.from)*c.up/c.down + c.to
}

// value returns v in the new unit. An answer that is a whole number has no stray digits,
// so 4.1 bar is 410 kPa, and not 409.99999999999994, which an integer cuts to 409.
func (c Conversion) value(v float64) float64 {
	next := c.raw(v)
	whole := math.RoundToEven(next)
	if math.Abs(next-whole) <= maxStray*(math.Abs(whole)+c.offset) {
		return whole
	}
	return next
}

// value32 does what value does for a float32 sample, which is only near a number such as
// 4.2. The answer is the whole number when that one is the same sample in the old unit.
func (c Conversion) value32(v float32) float32 {
	next := c.raw(float64(v))
	whole := math.RoundToEven(next)
	if float32((whole-c.to)*c.down/c.up+c.from) == v {
		return float32(whole)
	}
	return float32(next)
}

// Measures reports whether samples of dt can have a unit. Every number type can. Text,
// a boolean, and a timestamp measure nothing.
func Measures(dt telem.DataType) bool {
	switch dt {
	case telem.Float32T, telem.Float64T, telem.Int8T, telem.Int16T, telem.Int32T,
		telem.Int64T, telem.Uint8T, telem.Uint16T, telem.Uint32T, telem.Uint64T:
		return true
	case telem.BooleanT, telem.TimestampT, telem.UUIDT, telem.StringT, telem.BytesT,
		telem.JSONT, telem.VideoT:
		fallthrough
	default:
		return false
	}
}

// Series returns s with its samples in the new unit, in a new buffer. A float32 series
// stays float32, and any other number type becomes float64, so no fraction is lost. A
// series of a type that Measures refuses comes back as it is. It does not change
// s.Unit.
func (c Conversion) Series(s telem.Series) telem.Series {
	switch s.DataType {
	case telem.Float32T:
		return convert[float32, float32](c, s)
	case telem.Float64T:
		return convert[float64, float64](c, s)
	case telem.Int8T:
		return convert[int8, float64](c, s)
	case telem.Int16T:
		return convert[int16, float64](c, s)
	case telem.Int32T:
		return convert[int32, float64](c, s)
	case telem.Int64T:
		return convert[int64, float64](c, s)
	case telem.Uint8T:
		return convert[uint8, float64](c, s)
	case telem.Uint16T:
		return convert[uint16, float64](c, s)
	case telem.Uint32T:
		return convert[uint32, float64](c, s)
	case telem.Uint64T:
		return convert[uint64, float64](c, s)
	case telem.BooleanT, telem.TimestampT, telem.UUIDT, telem.StringT, telem.BytesT,
		telem.JSONT, telem.VideoT:
		fallthrough
	default:
		return s
	}
}

// convert returns s, which holds samples of type S, converted to samples of type T.
func convert[S telem.NumericSample, T float32 | float64](
	c Conversion,
	s telem.Series,
) telem.Series {
	src := unsafe.CastSlice[byte, S](s.Data)
	s.DataType = telem.InferDataType[T]()
	s.Data = make([]byte, len(src)*int(s.DataType.Density()))
	dst := unsafe.CastSlice[byte, T](s.Data)
	isFloat32 := s.DataType == telem.Float32T
	for i, v := range src {
		if isFloat32 {
			dst[i] = T(c.value32(float32(v)))
		} else {
			dst[i] = T(c.value(float64(v)))
		}
	}
	return s
}
