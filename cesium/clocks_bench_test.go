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
	"fmt"
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkReadClocks reads a data key whose segments alternate between its own clock
// and a second clock, against the same segments on its own clock alone, with one reader
// per goroutine of RunParallel. Run it with -cpu 1,8.
func BenchmarkReadClocks(b *testing.B) {
	for _, mem := range []bool{true, false} {
		fs := "disk"
		if mem {
			fs = "mem"
		}
		for _, segs := range []int{2, 65} {
			for _, clocks := range []int{1, 2} {
				for _, span := range []bool{false, true} {
					read := "auto"
					if span {
						read = "span"
					}
					name := fmt.Sprintf(
						"fs=%s/segs=%d/clocks=%d/read=%s", fs, segs, clocks, read,
					)
					b.Run(name, func(b *testing.B) {
						benchmarkReadClocks(b, mem, segs, clocks, span)
					})
				}
			}
		}
	}
}

func benchmarkReadClocks(b *testing.B, mem bool, segs, clocks int, span bool) {
	const n = 100_000
	db := openBenchDB(b, mem, layout(true)...)
	var (
		own, other, data cesium.ChannelKey = 1, 2, 3
		ctx                                = b.Context()
	)
	if err := db.CreateChannel(
		ctx,
		cesium.Channel{Key: own, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: other, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: data, Index: own, DataType: telem.Float32T},
	); err != nil {
		b.Fatal(err)
	}
	per := n / segs
	for s := range segs {
		clock := own
		if clocks == 2 && s%2 == 1 {
			clock = other
		}
		stamps := make([]telem.TimeStamp, per)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(s*per+i+1) * telem.MillisecondTS
		}
		keys := []cesium.ChannelKey{clock, data}
		w, err := db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    clock,
			Start:    stamps[0],
		})
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err = w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesV(stamps...),
			telem.NewSeriesV(make([]float32, per)...),
		}), nil); err != nil {
			b.Fatal(err)
		}
		if _, _, err = w.Commit(ctx, nil); err != nil {
			b.Fatal(err)
		}
		if err = w.Close(); err != nil {
			b.Fatal(err)
		}
	}
	cfg := cesium.IteratorConfig{
		Bounds:   telem.TimeRangeMax,
		Channels: []cesium.ChannelKey{data},
	}
	var fixed telem.TimeSpan
	if span {
		cfg.Bounds = telem.MillisecondTS.Range(
			telem.TimeStamp(n+1) * telem.MillisecondTS,
		)
		fixed = cfg.Bounds.Span()
	}
	gateParallel(
		b,
		func() (int, error) { return gateRead(ctx, db, cfg, fixed) },
		per*segs,
	)
}
