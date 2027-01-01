// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	"fmt"
	"testing"

	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkOneClock joins two channels of one task in frames of 40 ms, by a primary and
// with none. One op is one frame.
func BenchmarkOneClock(b *testing.B) {
	for _, primary := range []int{0, join.Automatic} {
		for _, rate := range []int{1_000, 100_000} {
			b.Run(fmt.Sprintf("primary=%d/rate=%d", primary, rate), func(b *testing.B) {
				benchmark(b, primary, []uint32{1, 1}, rate, rate/25)
			})
		}
	}
}

// BenchmarkTwoClocks joins two inputs at one rate, each on a clock of its own.
func BenchmarkTwoClocks(b *testing.B) {
	for _, primary := range []int{0, join.Automatic} {
		b.Run(fmt.Sprintf("primary=%d/rate=1000", primary), func(b *testing.B) {
			benchmark(b, primary, []uint32{1, 2}, 1_000, 40)
		})
	}
}

func benchmark(b *testing.B, primary int, clocks []uint32, rate, size int) {
	b.Helper()
	j, err := join.New(join.Config{Inputs: floatInputs(len(clocks)), Primary: primary})
	if err != nil {
		b.Fatal(err)
	}
	var (
		interval = telem.TimeStamp(telem.Second) / telem.TimeStamp(rate)
		data     = telem.NewSeries(make([]float64, size))
		ts       = make([]telem.TimeStamp, size)
		out      join.Output
		first    int
		outputs  int64
	)
	for b.Loop() {
		for i, clock := range clocks {
			for k := range ts {
				ts[k] = telem.TimeStamp(first+k)*interval + telem.TimeStamp(clock)
			}
			stamps := telem.NewSeries(ts)
			stamps.Alignment, stamps.Clock = telem.Alignment(first), clock
			if err := j.Push(i, data, stamps); err != nil {
				b.Fatal(err)
			}
		}
		out.Reset()
		j.Next(ts[size-1], &out)
		for _, run := range out.Runs {
			outputs += run.Time.Len()
		}
		first += size
	}
	if outputs < int64(first-2*size) {
		b.Fatalf("%d outputs of %d samples", outputs, first)
	}
}
