// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package series

import (
	"cmp"
	"context"
	"math"
	"unsafe"

	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	xtypes "github.com/synnaxlabs/x/types"
	xunsafe "github.com/synnaxlabs/x/unsafe"
	"github.com/tetratelabs/wazero"
)

// integer is an integer type that a series can hold.
type integer interface {
	xtypes.SizedSignedInteger | xtypes.SizedUnsignedInteger
}

// unitOrder orders two integers of type T in two units of one dimension. It never
// converts a value to a number that T cannot hold.
type unitOrder[T integer] struct {
	// factor converts the larger unit to the smaller one.
	factor float64
	// whole is true for a whole factor. multiplier is then the factor in T, and lower
	// and upper are the bounds of the values that it can multiply.
	whole                    bool
	multiplier, lower, upper T
	// first and past are the range of T as [first, past), for a factor that is not
	// whole.
	first, past float64
	// least and most are the bounds of T.
	least, most T
}

func newUnitOrder[T integer](factor float64) unitOrder[T] {
	o := unitOrder[T]{factor: factor, whole: factor == math.Trunc(factor)}
	o.least, o.most = types.ScaleBounds[T](1)
	if o.whole {
		o.lower, o.upper = types.ScaleBounds[T](factor)
		if factor < 0x1p64 {
			o.multiplier = T(uint64(factor))
		}
		return o
	}
	bits := 8 * int(unsafe.Sizeof(o.lower))
	if ^T(0) > 0 {
		o.past = math.Ldexp(1, bits)
		return o
	}
	o.past = math.Ldexp(1, bits-1)
	o.first = -o.past
	return o
}

// compare returns -1, 0, or 1 for a value in the larger unit that is less than, equal
// to, or greater than a value in the smaller unit.
func (o *unitOrder[T]) compare(larger, smaller T) int8 {
	if o.whole {
		if larger > o.upper {
			return 1
		}
		if larger < o.lower {
			return -1
		}
		return int8(cmp.Compare(larger*o.multiplier, smaller))
	}
	scaled := math.Trunc(float64(larger) * o.factor)
	if scaled >= o.past {
		return 1
	}
	if scaled < o.first {
		return -1
	}
	return int8(cmp.Compare(T(scaled), smaller))
}

// convert returns v in the smaller unit, or the bound of T that it is past. fits is
// false for a value that is past a bound.
func (o *unitOrder[T]) convert(v T) (converted T, fits bool) {
	if o.whole {
		if v > o.upper {
			return o.most, false
		}
		if v < o.lower {
			return o.least, false
		}
		return v * o.multiplier, true
	}
	scaled := math.Trunc(float64(v) * o.factor)
	if scaled >= o.past {
		return o.most, false
	}
	if scaled < o.first {
		return o.least, false
	}
	return T(scaled), true
}

// bindBounded registers the conversion of an integer series to a smaller unit. An
// element that does not fit stops at the bounds of its type.
func bindBounded[T integer](
	builder wazero.HostModuleBuilder,
	s *ProgramState,
	suffix string,
) wazero.HostModuleBuilder {
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, handle uint32, factor float64) uint32 {
			ser, ok := s.Get(handle)
			if !ok {
				return 0
			}
			var (
				order  = newUnitOrder[T](factor)
				data   = make([]byte, len(ser.Data))
				out    = xunsafe.CastSlice[byte, T](data)
				allFit = true
			)
			for i, v := range xunsafe.CastSlice[byte, T](ser.Data) {
				converted, fits := order.convert(v)
				out[i], allFit = converted, allFit && fits
			}
			if !allFit {
				s.SetUnitOverflow()
			}
			return s.Store(telem.Series{DataType: ser.DataType, Data: data})
		}).Export("convert_" + suffix)
}

// orderSamples returns an i8 series of n samples that holds the order of each left
// value against its right value. A step of 0 repeats the first value of a side. At most
// one factor is not 1.
func orderSamples[T integer](
	n int,
	left, right []T,
	leftStep, rightStep int,
	leftFactor, rightFactor float64,
) telem.Series {
	sign := int8(1)
	if rightFactor != 1 {
		left, right = right, left
		leftStep, rightStep = rightStep, leftStep
		leftFactor, sign = rightFactor, -1
	}
	order := newUnitOrder[T](leftFactor)
	data := make([]byte, n)
	out := xunsafe.CastSlice[byte, int8](data)
	for i := range out {
		out[i] = sign * order.compare(left[i*leftStep], right[i*rightStep])
	}
	return telem.Series{DataType: telem.Int8T, Data: data}
}

// bindOrder registers the order of an integer series against a series or a scalar in
// another unit. Each side has the factor that converts it to the smaller unit.
func bindOrder[T integer, W wasmValue](
	builder wazero.HostModuleBuilder,
	s *ProgramState,
	suffix string,
) wazero.HostModuleBuilder {
	builder = builder.NewFunctionBuilder().
		WithFunc(func(
			_ context.Context,
			h1, h2 uint32,
			leftFactor, rightFactor float64,
		) uint32 {
			s1, ok1 := s.Get(h1)
			s2, ok2 := s.Get(h2)
			if !ok1 || !ok2 {
				return 0
			}
			if s1.Len() != s2.Len() {
				panic("arc panic: series length mismatch in comparison")
			}
			return s.Store(orderSamples(
				int(s1.Len()),
				xunsafe.CastSlice[byte, T](s1.Data),
				xunsafe.CastSlice[byte, T](s2.Data),
				1, 1, leftFactor, rightFactor,
			))
		}).Export("order_" + suffix)
	return builder.NewFunctionBuilder().
		WithFunc(func(
			_ context.Context,
			handle uint32,
			scalar W,
			leftFactor, rightFactor float64,
		) uint32 {
			ser, ok := s.Get(handle)
			if !ok {
				return 0
			}
			return s.Store(orderSamples(
				int(ser.Len()),
				xunsafe.CastSlice[byte, T](ser.Data),
				[]T{T(scalar)},
				1, 0, leftFactor, rightFactor,
			))
		}).Export("order_scalar_" + suffix)
}

// unitOperand is one side of a calculation with integers of type T in two units.
type unitOperand[T integer] struct {
	samples []T
	// step is 0 for a scalar, which is the only sample.
	step int
	// factor converts a sample to the smaller unit. bits is the low 64 bits of a whole
	// factor.
	factor float64
	whole  bool
	bits   uint64
}

func newUnitOperand[T integer](samples []T, step int, factor float64) unitOperand[T] {
	return unitOperand[T]{
		samples: samples,
		step:    step,
		factor:  factor,
		whole:   factor == math.Trunc(factor),
		bits:    lowBits(factor),
	}
}

// lowBits returns the low 64 bits, in two's complement, of the whole number in v. It
// ignores a fraction.
func lowBits(v float64) uint64 {
	if math.Abs(v) < 1<<63 {
		return uint64(int64(v))
	}
	if v = math.Mod(v, 1<<64); v < 0 {
		return -uint64(-v)
	}
	return uint64(v)
}

// at returns the sample i in the smaller unit: its low 64 bits, and a value near it.
func (o *unitOperand[T]) at(i int) (bits uint64, near float64) {
	v := o.samples[i*o.step]
	near = float64(v) * o.factor
	if o.whole {
		return uint64(v) * o.bits, near
	}
	near = math.Trunc(near)
	return lowBits(near), near
}

// calculateSamples returns the n results of op, which is '+', '-', or '*'. A result
// that does not fit stops at the bounds of T, and fits is then false.
//
// A result is exact when its low 64 bits are near its f64 value, because a wrapped one
// is at least 2^64 away. That is more than the error of the f64.
func calculateSamples[T integer](
	op byte,
	n int,
	left, right unitOperand[T],
) (data []byte, fits bool) {
	least, most := types.ScaleBounds[T](1)
	middle, unsigned := 0.0, uint64(most) == math.MaxUint64
	if unsigned {
		middle = 1 << 63
	}
	data = make([]byte, n*int(unsafe.Sizeof(least)))
	fits = true
	out := xunsafe.CastSlice[byte, T](data)
	for i := range out {
		bits, near := left.at(i)
		rightBits, rightNear := right.at(i)
		switch op {
		case '+':
			bits, near = bits+rightBits, near+rightNear
		case '-':
			bits, near = bits-rightBits, near-rightNear
		default:
			bits, near = bits*rightBits, near*rightNear
		}
		wrapped := float64(int64(bits))
		if unsigned {
			wrapped = float64(bits)
		}
		result := T(bits)
		if math.Abs(near-wrapped) >= 1<<63 || uint64(result) != bits {
			result, fits = most, false
			if near < middle {
				result = least
			}
		}
		out[i] = result
	}
	return data, fits
}

// calculation is the host side of one operator for an integer series and a series or a
// scalar in another unit. Each side has the factor that converts it to the smaller
// unit. A scalar is an i64.
type calculation[T integer] struct {
	state *ProgramState
	name  string
	op    byte
}

func (c calculation[T]) store(ser telem.Series, left, right unitOperand[T]) uint32 {
	data, fits := calculateSamples(c.op, int(ser.Len()), left, right)
	if !fits {
		c.state.SetUnitOverflow()
	}
	return c.state.Store(telem.Series{DataType: ser.DataType, Data: data})
}

func (c calculation[T]) twoSeries(
	_ context.Context,
	h1, h2 uint32,
	leftFactor, rightFactor float64,
) uint32 {
	s1, ok1 := c.state.Get(h1)
	s2, ok2 := c.state.Get(h2)
	if !ok1 || !ok2 {
		return 0
	}
	if s1.Len() != s2.Len() {
		panic("arc panic: series length mismatch in " + c.name)
	}
	return c.store(
		s1,
		newUnitOperand(xunsafe.CastSlice[byte, T](s1.Data), 1, leftFactor),
		newUnitOperand(xunsafe.CastSlice[byte, T](s2.Data), 1, rightFactor),
	)
}

func (c calculation[T]) scalarRight(
	_ context.Context,
	handle uint32,
	scalar uint64,
	leftFactor, rightFactor float64,
) uint32 {
	ser, ok := c.state.Get(handle)
	if !ok {
		return 0
	}
	return c.store(
		ser,
		newUnitOperand(xunsafe.CastSlice[byte, T](ser.Data), 1, leftFactor),
		newUnitOperand([]T{T(scalar)}, 0, rightFactor),
	)
}

func (c calculation[T]) scalarLeft(
	_ context.Context,
	scalar uint64,
	handle uint32,
	leftFactor, rightFactor float64,
) uint32 {
	ser, ok := c.state.Get(handle)
	if !ok {
		return 0
	}
	return c.store(
		ser,
		newUnitOperand([]T{T(scalar)}, 0, leftFactor),
		newUnitOperand(xunsafe.CastSlice[byte, T](ser.Data), 1, rightFactor),
	)
}

// bindCalculation registers each operator of calculation.
func bindCalculation[T integer](
	builder wazero.HostModuleBuilder,
	s *ProgramState,
	suffix string,
) wazero.HostModuleBuilder {
	for _, entry := range []struct {
		function string
		calculation[T]
	}{
		{"add_", calculation[T]{state: s, op: '+', name: "addition"}},
		{"sub_", calculation[T]{state: s, op: '-', name: "subtraction"}},
		{"mul_", calculation[T]{state: s, op: '*', name: "multiplication"}},
	} {
		builder = builder.
			NewFunctionBuilder().WithFunc(entry.twoSeries).
			Export("unit_series_" + entry.function + suffix).
			NewFunctionBuilder().WithFunc(entry.scalarRight).
			Export("unit_element_" + entry.function + suffix).
			NewFunctionBuilder().WithFunc(entry.scalarLeft).
			Export("unit_element_r" + entry.function + suffix)
	}
	return builder
}

// bindWiden registers the conversions of a series of T, of type dt, to an i64 series
// and back. An i64 that T cannot hold wraps.
func bindWiden[T i32Scalar](
	builder wazero.HostModuleBuilder,
	s *ProgramState,
	suffix string,
	dt telem.DataType,
) wazero.HostModuleBuilder {
	builder = bindConvert[T, int64](builder, s, "widen_"+suffix, telem.Int64T)
	return bindConvert[int64, T](builder, s, "narrow_"+suffix, dt)
}

func bindConvert[From, To integer](
	builder wazero.HostModuleBuilder,
	s *ProgramState,
	name string,
	dt telem.DataType,
) wazero.HostModuleBuilder {
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, handle uint32) uint32 {
			ser, ok := s.Get(handle)
			if !ok {
				return 0
			}
			result := telem.MakeSeries(dt, int(ser.Len()))
			out := xunsafe.CastSlice[byte, To](result.Data)
			for i, v := range xunsafe.CastSlice[byte, From](ser.Data) {
				out[i] = To(v)
			}
			return s.Store(result)
		}).Export(name)
}
