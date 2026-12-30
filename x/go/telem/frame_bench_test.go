// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"fmt"
	"testing"

	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// filterCases size a frame and the key list a caller demands from it. Frames of 100
// entries or fewer exercise the mask path, larger ones the copy path. A demand longer
// than the frame is the common relay shape: one writer sends a few channels to a
// subscriber that reads many.
var filterCases = []struct {
	name     string
	total    int
	demanded int
}{
	{name: "10Frame/5Demanded", total: 10, demanded: 5},
	{name: "10Frame/100Demanded", total: 10, demanded: 100},
	{name: "25Frame/25Demanded", total: 25, demanded: 25},
	{name: "50Frame/50Demanded", total: 50, demanded: 50},
	{name: "100Frame/50Demanded", total: 100, demanded: 50},
	{name: "100Frame/500Demanded", total: 100, demanded: 500},
	{name: "500Frame/50Demanded", total: 500, demanded: 50},
	{name: "500Frame/500Demanded", total: 500, demanded: 500},
}

// newFilterFrame builds a frame of total series and the key list a caller demands from
// it. Demanded keys the frame does not carry are interleaved with the ones it does, so
// a match lands at an average position in the list instead of at its front.
func newFilterFrame(total, demanded int) (telem.Frame[int32], []int32) {
	keys := make([]int32, total)
	series := make([]telem.Series, total)
	for i := range keys {
		keys[i] = int32(i)
		series[i] = telem.NewSeriesV(float64(i))
	}
	var (
		demandedKeys = make([]int32, demanded)
		present      = min(demanded, total)
		stride       = demanded / present
		absent       = int32(total)
	)
	for i := range demandedKeys {
		if i%stride == 0 && i/stride < present {
			demandedKeys[i] = keys[(i/stride)*(total/present)]
		} else {
			demandedKeys[i] = absent
			absent++
		}
	}
	return telem.MultiFrame(keys, series), demandedKeys
}

// BenchmarkKeepKeys benchmarks filtering a frame against a pre-built key set.
func BenchmarkKeepKeys(b *testing.B) {
	for _, c := range filterCases {
		fr, demandedKeys := newFilterFrame(c.total, c.demanded)
		keys := set.New(demandedKeys...)
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				_ = fr.KeepKeys(keys)
			}
		})
	}
}

// BenchmarkEncodeJSON measures encoding a frame unmasked and after KeepKeys has masked
// it.
func BenchmarkEncodeJSON(b *testing.B) {
	for _, c := range []struct {
		name            string
		total, demanded int
	}{
		{"10Frame/5Demanded", 10, 5},
		{"100Frame/50Demanded", 100, 50},
	} {
		frame, demanded := newFilterFrame(c.total, c.demanded)
		masked := frame.KeepKeys(set.New(demanded...))
		b.Run("unmasked/"+c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := json.Codec.Encode(frame); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("masked/"+c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := json.Codec.Encode(masked); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkExtend extends an empty frame by a number of two-entry frames, one call per
// frame, the shape of a loop that accumulates frames as they arrive.
func BenchmarkExtend(b *testing.B) {
	for _, count := range []int{10, 100, 1_000, 10_000} {
		parts := make([]telem.Frame[int32], count)
		for i := range parts {
			parts[i] = telem.MultiFrame(
				[]int32{int32(2 * i), int32(2*i + 1)},
				[]telem.Series{
					telem.NewSeriesV[float32](1),
					telem.NewSeriesV[float32](2),
				},
			)
		}
		b.Run(fmt.Sprintf("frames=%d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var fr telem.Frame[int32]
				for _, part := range parts {
					fr = fr.Extend(part)
				}
			}
		})
	}
}

// newKeyFrame returns a frame of total series, keyed 0 to total - 1.
func newKeyFrame(total int) telem.Frame[int32] {
	keys := make([]int32, total)
	series := make([]telem.Series, total)
	for i := range keys {
		keys[i] = int32(i)
		series[i] = telem.NewSeriesV(float64(i))
	}
	return telem.MultiFrame(keys, series)
}

// BenchmarkExcludeKeys measures excluding keys from a frame. Writers exclude every key
// of a frame when another session holds control of them.
func BenchmarkExcludeKeys(b *testing.B) {
	for _, c := range []struct {
		name            string
		total, excluded int
	}{
		{"10Frame/2Excluded", 10, 2},
		{"10Frame/10Excluded", 10, 10},
		{"30Frame/30Excluded", 30, 30},
		{"60Frame/60Excluded", 60, 60},
		{"100Frame/100Excluded", 100, 100},
		{"10000Frame/10Excluded", 10_000, 10},
		{"10000Frame/10000Excluded", 10_000, 10_000},
	} {
		fr := newKeyFrame(c.total)
		excluded := fr.KeysSlice()[:c.excluded]
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = fr.ExcludeKeys(excluded)
			}
		})
	}
}

// BenchmarkGet measures getting the series of one key from a frame.
func BenchmarkGet(b *testing.B) {
	for _, total := range []int{10, 10_000} {
		fr := newKeyFrame(total)
		key := int32(total / 2)
		b.Run(fmt.Sprintf("frame=%d", total), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = fr.Get(key)
			}
		})
	}
}

// BenchmarkKeepTimed measures keeping the data series of a frame and the time series
// they name, with each data series on its own clock.
func BenchmarkKeepTimed(b *testing.B) {
	for _, clocks := range []int{4, 1_000} {
		var (
			keys   = make([]uint32, 0, 2*clocks)
			series = make([]telem.Series, 0, 2*clocks)
			kept   = set.New[uint32]()
		)
		for i := range uint32(clocks) {
			clock := uint32(clocks) + i
			keys = append(keys, i, clock)
			data := telem.NewSeriesV[float32](1)
			data.Clock = clock
			stamps := telem.NewSeriesSecondsTSV(1)
			stamps.Clock = clock
			series = append(series, data, stamps)
			kept.Add(i)
		}
		fr := telem.MultiFrame(keys, series)
		b.Run(fmt.Sprintf("clocks=%d", clocks), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = fr.KeepTimed(kept, nil, nil)
			}
		})
	}
}

// BenchmarkTimes finds the times of frames with a series of a channel and one of its
// clock for each part. The cost must grow in proportion to the parts.
func BenchmarkTimes(b *testing.B) {
	for _, parts := range []int{1, 2, 4, 8, 16, 64, 1_000, 10_000} {
		var fr telem.Frame[uint32]
		for i := range parts {
			number := uint32(2 * i)
			fr = fr.
				Append(1, placed(telem.NewSeriesSecondsTSV(1), 1, number)).
				Append(2, placed(telem.NewSeriesV[float32](1), 1, number))
		}
		b.Run(fmt.Sprintf("series=%d", 2*parts), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = fr.Times()
			}
		})
	}
}
