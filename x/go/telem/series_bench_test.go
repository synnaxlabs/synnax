// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"encoding/json/v2"
	"fmt"
	"strconv"
	"testing"

	"github.com/synnaxlabs/x/telem"
)

// BenchmarkValueAt benchmarks the ValueAt function with the optimized CastSlice
// implementation.
func BenchmarkValueAt(b *testing.B) {
	series := telem.NewSeriesV(1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.0, 10.0)
	for i := 0; b.Loop(); i++ {
		_ = series.ValueAt[float64](i % 10)
	}
}

// BenchmarkSetValueAt benchmarks the SetValueAt function with the optimized CastSlice
// implementation.
func BenchmarkSetValueAt(b *testing.B) {
	series := telem.NewSeriesV(1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.0, 10.0)
	for i := 0; b.Loop(); i++ {
		series.SetValueAt(i%10, float64(i))
	}
}

// BenchmarkValueAtLargeSlice benchmarks ValueAt on a larger series.
func BenchmarkValueAtLargeSlice(b *testing.B) {
	data := make([]float64, 10000)
	for i := range data {
		data[i] = float64(i)
	}
	series := telem.NewSeriesV(data...)
	for i := 0; b.Loop(); i++ {
		_ = series.ValueAt[float64](i % 10000)
	}
}

// BenchmarkSetValueAtLargeSlice benchmarks SetValueAt on a larger series.
func BenchmarkSetValueAtLargeSlice(b *testing.B) {
	data := make([]float64, 10000)
	for i := range data {
		data[i] = float64(i)
	}
	series := telem.NewSeriesV(data...)
	for i := 0; b.Loop(); i++ {
		series.SetValueAt(i%10000, float64(i))
	}
}

func BenchmarkValidate(b *testing.B) {
	b.Run("FixedDensity", benchmarkValidateFixedDensity)
	b.Run("String", benchmarkValidateString)
	b.Run("JSON", benchmarkValidateJSON)
}

func benchmarkValidateFixedDensity(b *testing.B) {
	for _, size := range []int{10, 100, 1000, 10000} {
		b.Run(fmt.Sprintf("Float64/%d", size), func(b *testing.B) {
			data := make([]float64, size)
			for i := range data {
				data[i] = float64(i)
			}
			loopValidate(b, telem.NewSeriesV(data...))
		})
	}
}

func benchmarkValidateString(b *testing.B) {
	for _, size := range []int{10, 100, 1000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			data := make([]string, size)
			for i := range data {
				data[i] = fmt.Sprintf("sample-%d", i)
			}
			loopValidate(b, telem.NewSeriesV(data...))
		})
	}
}

func benchmarkValidateJSON(b *testing.B) {
	for _, size := range []int{10, 100, 1000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			data := make([][]byte, size)
			for i := range data {
				var err error
				data[i], err = json.Marshal(map[string]any{
					"key": fmt.Sprintf("value-%d", i),
					"num": i,
				})
				if err != nil {
					b.Fatal(err)
				}
			}
			s := telem.NewSeriesV(data...)
			s.DataType = telem.JSONT
			loopValidate(b, s)
		})
	}
}

func loopValidate(b *testing.B, s telem.Series) {
	b.Helper()
	for b.Loop() {
		if err := s.Validate(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReduceCut(b *testing.B) {
	data := make([]int64, 4096)
	for i := range data {
		data[i] = int64(i)
	}
	series := telem.NewSeries(data)
	for _, agg := range []telem.Aggregation{
		telem.AggregationMinMax,
		telem.AggregationAverage,
	} {
		b.Run(string(agg), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, _, _ = series.ReduceCut(agg, 16)
			}
		})
	}
}

func BenchmarkAppendSampleText(b *testing.B) {
	for _, s := range []telem.Series{
		telem.NewSeriesV[int8](-12),
		telem.NewSeriesV[int64](-1234567890123),
	} {
		b.Run(string(s.DataType), func(b *testing.B) {
			var dst []byte
			for b.Loop() {
				var err error
				if dst, err = telem.AppendSampleText(
					dst[:0],
					s.DataType,
					s.At(0),
				); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkDownsample(b *testing.B) {
	for _, dataType := range []telem.DataType{
		telem.Uint8T,
		telem.Int16T,
		telem.Float32T,
		telem.Float64T,
		telem.UUIDT,
	} {
		density := int(dataType.Density())
		for _, samples := range []int{10, 1000, 100000} {
			for _, factor := range []uint32{2, 10} {
				for _, offset := range []int{0, 1} {
					// One extra byte leaves the samples unaligned, as in a decoded
					// frame.
					data := make([]byte, samples*density+offset)[offset:]
					s := telem.Series{DataType: dataType, Data: data}
					b.Run(fmt.Sprintf(
						"%s/samples=%d/factor=%d/offset=%d",
						dataType, samples, factor, offset,
					), func(b *testing.B) {
						b.ReportAllocs()
						for b.Loop() {
							s.Downsample(factor)
						}
					})
				}
			}
		}
	}
}
