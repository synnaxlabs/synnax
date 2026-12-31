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
