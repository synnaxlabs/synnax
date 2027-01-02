// Copyright 2027 Synnax Labs, Inc.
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
	// offset is what zero in the old unit is in the new unit.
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
		c.from, c.to, c.offset = from.Zero, to.Zero, shift
	}
	return c, true
}

// Identity reports whether c leaves every value as it is.
func (c Conversion) Identity() bool { return c == Conversion{up: 1, down: 1} }

// Between returns the conversion of values from the unit that the text from names to
// the unit that the text to names. It returns false when a text names no unit that
// Synnax knows, and when the two measure different quantities.
func Between(from, to string) (Conversion, bool) {
	f, okF := Find(from)
	t, okT := Find(to)
	if !okF || !okT {
		return Conversion{}, false
	}
	return NewConversion(f, t)
}

// Converts reports whether from and to name one unit, or two that values convert
// between. Text that names no unit that Synnax knows is one unit only with itself.
func Converts(from, to string) bool {
	if from = Normalize(from); from == Normalize(to) {
		return true
	}
	_, ok := Between(from, to)
	return ok
}

// As shares of a size: how far stray digits can move an answer, and half a step of a
// float32 sample, within which the sample can stand for the exact value.
const maxStray, halfStep32 = 1e-15, 0x1p-24

// value returns v in the new unit. halfStep is halfStep32 for a float32 sample, else 0.
// A whole answer has no stray digits: 4.1 bar is 410 kPa, and not 409.99999999999994.
func (c Conversion) value(v, halfStep float64) float64 {
	next := (v-c.from)*c.up/c.down + c.to
	whole := math.RoundToEven(next)
	stray := maxStray * (math.Abs(whole) + math.Abs(c.offset))
	if math.Abs(next-whole) <= stray+halfStep*math.Abs(whole-c.offset) {
		return whole
	}
	return next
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
	var halfStep float64
	if s.DataType == telem.Float32T {
		halfStep = halfStep32
	}
	var wide [128]float64 // Widening in blocks halves the time for float32.
	for i := range src {
		if i%len(wide) == 0 {
			for j, v := range src[i:min(i+len(wide), len(src))] {
				wide[j] = float64(v)
			}
		}
		dst[i] = T(c.value(wide[i%len(wide)], halfStep))
	}
	return s
}
