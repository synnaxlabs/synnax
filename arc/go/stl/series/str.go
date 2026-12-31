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
	"context"
	"slices"

	"github.com/synnaxlabs/arc/stl/strings"
	xslices "github.com/synnaxlabs/x/slices"
	"github.com/synnaxlabs/x/telem"
	"github.com/tetratelabs/wazero"
)

// ReplaceString returns a copy of the str series ser with value as the sample at index
// i, where a negative index counts from the end. It panics when i is outside ser.
func ReplaceString(ser telem.Series, i int, value string) telem.Series {
	head, rest := ser.SplitAt(int64(xslices.ConvertNegativeIndex(i, int(ser.Len()))))
	_, rest = rest.SplitAt(1)
	ser.Data = slices.Concat(
		head.Data, telem.MarshalVariableSample([]byte(value)), rest.Data,
	)
	return ser
}

// bindStr registers the series operations valid on a str series: allocation, element
// access, concatenation, and equality. A str value crosses as a handle of strs.
func bindStr(
	builder wazero.HostModuleBuilder,
	s *ProgramState,
	strs *strings.ProgramState,
) wazero.HostModuleBuilder {
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, length uint32) uint32 {
			return s.Store(telem.NewSeries(make([]string, length)))
		}).Export("create_empty_str")
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, handle, index, value uint32) uint32 {
			if str, ok := strs.Get(value); ok {
				s.SetString(handle, index, str)
			}
			return handle
		}).Export("set_element_str")
	builder = builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, handle, index uint32) uint32 {
			if ser, ok := s.Get(handle); ok {
				return strs.Create(string(ser.At(MustIndex(ser, index))))
			}
			return 0
		}).Export("index_str")
	builder = bindSeriesBinary(builder, s, "series_add_str", "addition", nil, addStr)
	builder = bindSeriesBinary(
		builder, s, "compare_eq_str", "comparison", new(telem.BooleanT), equalStr,
	)
	builder = bindSeriesBinary(
		builder, s, "compare_ne_str", "comparison", new(telem.BooleanT), notEqualStr,
	)
	for _, o := range []scalarOp[string]{
		{"element_add_str", func(ser telem.Series, v string, out *telem.Series) {
			s.checkRoom(int64(ser.Size()) + ser.Len()*int64(len(v)))
			mapStr(ser, out, func(sample string) string { return sample + v })
		}, nil},
		{"compare_eq_scalar_str", equalScalarStr, new(telem.BooleanT)},
		{"compare_ne_scalar_str", notEqualScalarStr, new(telem.BooleanT)},
	} {
		builder = builder.NewFunctionBuilder().
			WithFunc(func(_ context.Context, handle, scalar uint32) uint32 {
				v, ok := strs.Get(scalar)
				if !ok {
					return 0
				}
				return applyScalarOp(s, o, handle, v)
			}).Export(o.name)
	}
	prepend := scalarOp[string]{
		fn: func(ser telem.Series, v string, out *telem.Series) {
			s.checkRoom(int64(ser.Size()) + ser.Len()*int64(len(v)))
			mapStr(ser, out, func(sample string) string { return v + sample })
		},
	}
	return builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, scalar, handle uint32) uint32 {
			v, ok := strs.Get(scalar)
			if !ok {
				return 0
			}
			return applyScalarOp(s, prepend, handle, v)
		}).Export("element_radd_str")
}

// mapStr sets the data of out to fn of each sample of the str series ser.
func mapStr[T string | bool](ser telem.Series, out *telem.Series, fn func(string) T) {
	samples := ser.Unmarshal[string]()
	mapped := make([]T, len(samples))
	for i, sample := range samples {
		mapped[i] = fn(sample)
	}
	out.Data = telem.NewSeries(mapped).Data
}

// zipStr sets the data of out to fn of each pair of samples of the str series a and b,
// which have one length.
func zipStr[T string | bool](
	a, b telem.Series,
	out *telem.Series,
	fn func(a, b string) T,
) {
	left, right := a.Unmarshal[string](), b.Unmarshal[string]()
	zipped := make([]T, len(left))
	for i := range left {
		zipped[i] = fn(left[i], right[i])
	}
	out.Data = telem.NewSeries(zipped).Data
}

func addStr(a, b telem.Series, out *telem.Series) {
	zipStr(a, b, out, func(a, b string) string { return a + b })
}

func equalStr(a, b telem.Series, out *telem.Series) {
	zipStr(a, b, out, func(a, b string) bool { return a == b })
}

func notEqualStr(a, b telem.Series, out *telem.Series) {
	zipStr(a, b, out, func(a, b string) bool { return a != b })
}

func equalScalarStr(ser telem.Series, v string, out *telem.Series) {
	mapStr(ser, out, func(sample string) bool { return sample == v })
}

func notEqualScalarStr(ser telem.Series, v string, out *telem.Series) {
	mapStr(ser, out, func(sample string) bool { return sample != v })
}
