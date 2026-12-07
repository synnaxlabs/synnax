// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package op_test

import (
	"testing"
	"unsafe"

	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/telem/op"
)

var sizes = []int{100, 1000, 10000, 100000, 1000000}

// benchBinary benchmarks f on an lhs of start, start+1, ... and an rhs one larger at
// each index, writing to an output of O, at each of sizes.
func benchBinary[T, O telem.NumericSample](
	b *testing.B,
	start T,
	f func(lhs, rhs telem.Series, output *telem.Series),
) {
	b.Helper()
	for _, size := range sizes {
		b.Run(string(rune(size)), func(b *testing.B) {
			a := make([]T, size)
			bData := make([]T, size)
			for i := range a {
				a[i] = T(i) + start
				bData[i] = T(i) + start + 1
			}
			aSeries := telem.NewSeriesV(a...)
			bSeries := telem.NewSeriesV(bData...)
			outSeries := telem.NewSeriesV(make([]O, size)...)
			b.ReportAllocs()
			b.ResetTimer()
			b.SetBytes(int64(size) * int64(unsafe.Sizeof(start)))
			for range b.N {
				f(aSeries, bSeries, &outSeries)
			}
		})
	}
}

func BenchmarkGreaterThanF32(b *testing.B) {
	benchBinary[float32, uint8](b, 0, op.GreaterThanF32)
}

func BenchmarkGreaterThanF64(b *testing.B) {
	benchBinary[float64, uint8](b, 0, op.GreaterThanF64)
}

func BenchmarkGreaterThanI32(b *testing.B) {
	benchBinary[int32, uint8](b, 0, op.GreaterThanI32)
}

func BenchmarkGreaterThanI64(b *testing.B) {
	benchBinary[int64, uint8](b, 0, op.GreaterThanI64)
}

func BenchmarkAddF32(b *testing.B) { benchBinary[float32, float32](b, 0, op.AddF32) }

func BenchmarkAddF64(b *testing.B) { benchBinary[float64, float64](b, 0, op.AddF64) }

func BenchmarkMultiplyF32(b *testing.B) {
	benchBinary[float32, float32](b, 0, op.MultiplyF32)
}

func BenchmarkMultiplyF64(b *testing.B) {
	benchBinary[float64, float64](b, 0, op.MultiplyF64)
}

func BenchmarkDivideF32(
	b *testing.B,
) {
	benchBinary[float32, float32](b, 1, op.DivideF32)
}

func BenchmarkDivideF64(
	b *testing.B,
) {
	benchBinary[float64, float64](b, 1, op.DivideF64)
}
