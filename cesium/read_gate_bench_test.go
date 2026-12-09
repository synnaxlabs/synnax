// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"math/rand/v2"
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkReadGate runs the read shapes of the gate on the pointer log, in memory and
// on disk, with one reader per goroutine of RunParallel. Run it with -cpu 1,8.
func BenchmarkReadGate(b *testing.B) {
	for _, mem := range []bool{true, false} {
		fs := "disk"
		if mem {
			fs = "mem"
		}
		b.Run("shape=samples/fs="+fs, func(b *testing.B) { gateSamples(b, mem, false) })
		b.Run("shape=limited/fs="+fs, func(b *testing.B) { gateSamples(b, mem, true) })
		b.Run("shape=clock/fs="+fs, func(b *testing.B) { gateClock(b, mem, false) })
		b.Run("shape=span/fs="+fs, func(b *testing.B) { gateClock(b, mem, true) })
		b.Run("shape=domains/fs="+fs, func(b *testing.B) { gateDomains(b, mem) })
		b.Run("shape=seek/fs="+fs, func(b *testing.B) { gateSeek(b, mem) })
	}
}

// gateRead reads every sample of keys in bounds once, with AutoSpan, or in chunks of
// fixed spans when span is set, and returns how many it read.
func gateRead(
	ctx context.Context,
	db *cesium.DB,
	cfg cesium.IteratorConfig,
	span telem.TimeSpan,
) (int, error) {
	iter, err := db.OpenIterator(cfg)
	if err != nil {
		return 0, err
	}
	read := 0
	count := func(fr cesium.Frame) error {
		for _, s := range fr.SeriesSlice() {
			read += int(s.Len())
		}
		return nil
	}
	if span == 0 {
		for iter.SeekFirst(); iter.Next(cesium.AutoSpan); {
			if err = count(iter.Value()); err != nil {
				break
			}
		}
	} else {
		iter.SeekFirst()
		_, err = iter.NextChunks(ctx, span, count)
	}
	if cerr := iter.Close(); err == nil {
		err = cerr
	}
	return read, err
}

func gateParallel(b *testing.B, read func() (int, error), want int) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			got, err := read()
			if err != nil {
				b.Error(err)
				return
			}
			if got != want {
				b.Errorf("read %d samples, want %d", got, want)
				return
			}
		}
	})
}

func gateSamples(b *testing.B, mem, limited bool) {
	const n = 1_000_000
	db := openBenchDB(b, mem, layout(true)...)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	writeBenchData(b, db, keys, n, 0, true)
	cfg := cesium.IteratorConfig{Bounds: telem.TimeRangeMax, Channels: keys}
	want := 2 * n
	if limited {
		cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
			PointLimit:  1000,
			Aggregation: telem.AggregationAverage,
		}}
		got, err := gateRead(b.Context(), db, cfg, 0)
		if err != nil {
			b.Fatal(err)
		}
		want = got
	}
	gateParallel(
		b,
		func() (int, error) { return gateRead(b.Context(), db, cfg, 0) },
		want,
	)
}

func gateClock(b *testing.B, mem, span bool) {
	const (
		n     = 100_000
		count = 16
	)
	db := openBenchDB(b, mem, layout(true)...)
	keys := createIndexedChannels(b, db, 1, count)
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
	}
	series := []telem.Series{telem.NewSeriesV(stamps...)}
	for range count {
		series = append(series, telem.NewSeriesV(make([]float32, n)...))
	}
	if err := write(
		b.Context(),
		db,
		stamps[0],
		telem.MultiFrame(keys, series),
	); err != nil {
		b.Fatal(err)
	}
	cfg := cesium.IteratorConfig{
		Bounds:   stamps[n/4].Range(stamps[3*n/4]),
		Channels: keys[1:],
	}
	var fixed telem.TimeSpan
	if span {
		fixed = cfg.Bounds.Span()
	}
	gateParallel(
		b,
		func() (int, error) { return gateRead(b.Context(), db, cfg, fixed) },
		count*n/2,
	)
}

func gateDomains(b *testing.B, mem bool) {
	const count = 100
	db := openBenchDB(b, mem, layout(true)...)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	for i := range count {
		start := telem.TimeStamp(i+1) * telem.SecondTS
		if err := write(b.Context(), db, start, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesV(start),
			telem.NewSeriesV(float32(i)),
		})); err != nil {
			b.Fatal(err)
		}
	}
	cfg := cesium.IteratorConfig{Bounds: telem.TimeRangeMax, Channels: keys}
	gateParallel(
		b,
		func() (int, error) { return gateRead(b.Context(), db, cfg, 0) },
		2*count,
	)
}

func gateSeek(b *testing.B, mem bool) {
	const n = 100_000
	db := openBenchDB(b, mem, layout(true)...)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
	}
	if err := write(b.Context(), db, stamps[0], telem.MultiFrame(keys, []telem.Series{
		telem.NewSeriesV(stamps...),
		telem.NewSeriesV(make([]float32, n)...),
	})); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		iter, err := db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys[1:],
		})
		if err != nil {
			b.Error(err)
			return
		}
		r := rand.New(rand.NewPCG(1, 2))
		for pb.Next() {
			if !iter.SeekGE(stamps[r.IntN(n)]) {
				b.Error("seek found no sample")
				break
			}
		}
		if err := iter.Close(); err != nil {
			b.Error(err)
		}
	})
}
