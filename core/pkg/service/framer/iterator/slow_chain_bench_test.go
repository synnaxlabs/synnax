// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"fmt"
	"testing"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/telem"
)

// writeSlow writes count samples to the channels, one each step, each late by up to
// delay.
func (e *benchIterEnv) writeSlow(
	b *testing.B,
	index *channel.Channel,
	data []*channel.Channel,
	count int,
	step, delay telem.TimeSpan,
) {
	b.Helper()
	keys := make(channel.Keys, 0, len(data)+1)
	keys = append(keys, index.Key())
	for _, ch := range data {
		keys = append(keys, ch.Key())
	}
	w, err := e.node.Framer.OpenWriter(b.Context(), framer.WriterConfig{
		Start:            telem.SecondTS,
		Keys:             keys,
		EnableAutoCommit: new(true),
		ControlSubject:   testSubject,
	})
	if err != nil {
		b.Fatalf("failed to open writer: %v", err)
	}
	for start := 0; start < count; start += histWriteChunk {
		var (
			size   = min(histWriteChunk, count-start)
			stamps = make([]telem.TimeStamp, size)
			values = make([]float32, size)
		)
		for i := range size {
			n := start + i
			// The delay changes from sample to sample in a pattern of 7.
			late := telem.TimeSpan(1+(n*3)%7) * delay / 7
			stamps[i] = telem.SecondTS.Add(telem.TimeSpan(n)*step + late)
			values[i] = float32(n)
		}
		series := make([]telem.Series, 0, len(keys))
		series = append(series, telem.NewSeries(stamps))
		for range data {
			series = append(series, telem.NewSeries(values))
		}
		if _, err := w.Write(frame.NewMulti(keys, series)); err != nil {
			b.Fatalf("failed to write frame: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		b.Fatalf("failed to close writer: %v", err)
	}
}

// BenchmarkIteratorCalc_SlowChain reads the whole history of calculations of two 1 Hz
// channels. Each level reads the one before it. A reduced read asks for the points of a
// line plot. The cost of a read must grow in proportion to its samples.
func BenchmarkIteratorCalc_SlowChain(b *testing.B) {
	for _, stamps := range []string{"equal", "apart", "one_clock"} {
		for _, count := range []int{1000, 2000, 4000, 86400} {
			b.Run(fmt.Sprintf("%s/samples=%d", stamps, count), func(b *testing.B) {
				benchChain(b, stamps, count, telem.Second)
			})
		}
	}
}

// BenchmarkIteratorCalc_FastChain reads an hour of the same calculations of two 1 kHz
// channels.
func BenchmarkIteratorCalc_FastChain(b *testing.B) {
	for _, stamps := range []string{"equal", "apart", "one_clock"} {
		b.Run(stamps, func(b *testing.B) {
			benchChain(b, stamps, 3_600_000, telem.Millisecond)
		})
	}
}

// BenchmarkIteratorCalc_SlowWeek reads a week of the same calculations of two 1 Hz
// channels.
func BenchmarkIteratorCalc_SlowWeek(b *testing.B) {
	for _, stamps := range []string{"equal", "apart", "one_clock"} {
		b.Run(stamps, func(b *testing.B) {
			benchChain(b, stamps, 604_800, telem.Second)
		})
	}
}

// BenchmarkIteratorCalc_SharedClock reads a day of calculations of one 1 Hz channel,
// which all have the clock of that channel, as the points of a line plot.
func BenchmarkIteratorCalc_SharedClock(b *testing.B) {
	env := newBenchIterEnv(b)
	defer env.close(b)
	index, data := env.createChannels(b, "shared", 1)
	env.writeSlow(b, index, data, 86400, telem.Second, 0)
	keys := make(channel.Keys, 0, 8)
	for i := range 8 {
		name := fmt.Sprintf("shared_calc_%d", i)
		expression := fmt.Sprintf("return %s * %d", data[0].Name, i+2)
		keys = append(keys, env.createCalculation(b, name, expression).Key())
	}
	for _, count := range []int{1, 2, 8} {
		b.Run(fmt.Sprintf("calculations=%d", count), func(b *testing.B) {
			readSlow(b, env, keys[:count], 1000, false)
		})
	}
}

// BenchmarkIteratorCalc_SlowPieces reads a calculation of two channels with equal
// stamps in the pieces that a Console reads with exact alignments: three raw blocks of
// a line plot, the newest sample of a value, and the first page of a log.
func BenchmarkIteratorCalc_SlowPieces(b *testing.B) {
	for _, rate := range []struct {
		name  string
		step  telem.TimeSpan
		count int
	}{
		{name: "1Hz", step: telem.Second, count: 86400},
		{name: "1kHz", step: telem.Millisecond, count: 600_000},
	} {
		b.Run(rate.name, func(b *testing.B) {
			env := newBenchIterEnv(b)
			defer env.close(b)
			pIndex, p := env.createChannels(b, "piece_p", 1)
			qIndex, q := env.createChannels(b, "piece_q", 1)
			env.writeSlow(b, pIndex, p, rate.count, rate.step, 0)
			env.writeSlow(b, qIndex, q, rate.count, rate.step, 0)
			key := env.createCalculation(
				b, "piece_sum", "return "+p[0].Name+" + "+q[0].Name,
			).Key()
			end := telem.SecondTS.Add(telem.TimeSpan(rate.count) * rate.step)
			blocks := telem.TimeRange{
				Start: end.Add(-3 * 65536 * telem.Millisecond),
				End:   end,
			}
			b.Run("blocks", func(b *testing.B) {
				readPiece(b, env, key, blocks, 0)
			})
			b.Run("latest=1", func(b *testing.B) {
				readPiece(b, env, key, telem.TimeRangeMax, 1)
			})
			b.Run("latest=10000", func(b *testing.B) {
				readPiece(b, env, key, telem.TimeRangeMax, 10_000)
			})
		})
	}
}

// readPiece reads the samples of key in bounds, or only the newest of them when latest
// is above 0.
func readPiece(
	b *testing.B,
	env *benchIterEnv,
	key channel.Key,
	bounds telem.TimeRange,
	latest int64,
) {
	b.Helper()
	b.ReportAllocs()
	outputs, series := 0, 0
	for b.Loop() {
		iter, err := env.iteratorSvc.Open(b.Context(), iterator.Config{
			Keys:      channel.Keys{key},
			Bounds:    bounds,
			ChunkSize: latest,
		})
		if err != nil {
			b.Fatal(err)
		}
		seek, move := iter.SeekFirst, iter.Next
		if latest > 0 {
			seek, move = iter.SeekLast, iter.Prev
		}
		seek()
		for move(iterator.AutoSpan) {
			for _, s := range iter.Value().Get(key).Series {
				outputs += int(s.Len())
				series++
			}
			if latest > 0 {
				break
			}
		}
		if err := iter.Close(); err != nil {
			b.Fatal(err)
		}
	}
	if outputs == 0 {
		b.Fatal("the read gave no output")
	}
	b.ReportMetric(float64(outputs)/float64(b.N), "outputs/op")
	b.ReportMetric(float64(series)/float64(b.N), "series/op")
}

func benchChain(b *testing.B, stamps string, count int, step telem.TimeSpan) {
	b.Helper()
	env := newBenchIterEnv(b)
	defer env.close(b)
	pIndex, p := env.createChannels(b, "slow_p", 1)
	second := "slow_q_sensor_0"
	if stamps == "one_clock" {
		pIndex, p = env.createChannels(b, "slow_both", 2)
		second = p[1].Name
	} else {
		var delay telem.TimeSpan
		if stamps == "apart" {
			delay = step * 7 / 10
		}
		qIndex, q := env.createChannels(b, "slow_q", 1)
		env.writeSlow(b, qIndex, q, count, step, delay)
	}
	env.writeSlow(b, pIndex, p, count, step, 0)
	for level, expression := range []string{
		"return " + p[0].Name + " + " + second,
		"return slow_level_0 - " + p[0].Name,
		"return slow_level_1 + slow_level_0",
	} {
		name := fmt.Sprintf("slow_level_%d", level)
		key := env.createCalculation(b, name, expression).Key()
		for _, limit := range []uint32{0, 1000} {
			b.Run(fmt.Sprintf("level=%d/limit=%d", level, limit), func(b *testing.B) {
				readSlow(b, env, channel.Keys{key}, limit, false)
			})
		}
		b.Run(fmt.Sprintf("level=%d/contiguous", level), func(b *testing.B) {
			readSlow(b, env, channel.Keys{key}, 0, true)
		})
	}
}

// readSlow reads all of keys. A limit of 0 reads each sample.
func readSlow(
	b *testing.B,
	env *benchIterEnv,
	keys channel.Keys,
	limit uint32,
	contiguous bool,
) {
	b.Helper()
	cfg := iterator.Config{
		Keys:       keys,
		Bounds:     telem.TimeRangeMax,
		Contiguous: contiguous,
	}
	if limit > 0 {
		cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
			Aggregation: telem.AggregationMinMax,
			PointLimit:  limit,
		}}
	}
	b.ReportAllocs()
	outputs := 0
	for b.Loop() {
		iter, err := env.iteratorSvc.Open(b.Context(), cfg)
		if err != nil {
			b.Fatal(err)
		}
		iter.SeekFirst()
		for iter.Next(iterator.AutoSpan) {
			for _, key := range keys {
				for _, s := range iter.Value().Get(key).Series {
					outputs += int(s.Len())
				}
			}
		}
		if err := iter.Close(); err != nil {
			b.Fatal(err)
		}
	}
	if outputs == 0 {
		b.Fatal("the read gave no output")
	}
	b.ReportMetric(float64(outputs)/float64(b.N), "outputs/op")
}
