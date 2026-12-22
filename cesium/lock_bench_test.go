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

// BenchmarkOpenWriter opens and closes a writer on an index and a data channel.
func BenchmarkOpenWriter(b *testing.B) {
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	b.ReportAllocs()
	for b.Loop() {
		w := openBenchWriter(b, db, keys)
		if err := w.Close(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkOpenWriterTakeover opens a writer on the pointer log that takes over the
// open segments of an index and a string channel, whose last session wrote 30,000
// one-byte strings, and closes it.
func BenchmarkOpenWriterTakeover(b *testing.B) {
	db := openBenchDB(b, true, cesium.WithPointerLog())
	keys := []cesium.ChannelKey{1, 2}
	if err := db.CreateChannel(
		b.Context(),
		cesium.Channel{Key: keys[0], IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: keys[1], Index: keys[0], DataType: telem.StringT},
	); err != nil {
		b.Fatal(err)
	}
	const n = 30_000
	stamps, texts := make([]telem.TimeStamp, n), make([]string, n)
	for i := range stamps {
		stamps[i], texts[i] = telem.SecondTS+telem.TimeStamp(i), "x"
	}
	w := openBenchWriter(b, db, keys)
	fr := telem.MultiFrame(keys, []telem.Series{
		telem.NewSeries(stamps),
		telem.NewSeriesV(texts...),
	})
	if _, _, err := w.Write(b.Context(), fr, nil); err != nil {
		b.Fatal(err)
	}
	if _, _, err := w.Commit(b.Context(), nil); err != nil {
		b.Fatal(err)
	}
	if err := w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	cfg := cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    telem.SecondTS + n,
	}
	b.ReportAllocs()
	for b.Loop() {
		w, err := db.OpenWriter(b.Context(), cfg)
		if err != nil {
			b.Fatal(err)
		}
		if err := w.Close(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkCreateChannel creates data channels on an existing index in one call, in
// memory or on the OS file system.
func BenchmarkCreateChannel(b *testing.B) {
	for _, mem := range []bool{true, false} {
		for _, n := range []int{1, 1_000} {
			b.Run(fmt.Sprintf("mem=%v/channels=%d", mem, n), func(b *testing.B) {
				db := openBenchDB(b, mem)
				createBenchChannels(b, db, []cesium.ChannelKey{1, 2})
				channels := make([]cesium.Channel, n)
				key := cesium.ChannelKey(3)
				b.ReportAllocs()
				for b.Loop() {
					for i := range channels {
						channels[i] = cesium.Channel{
							Key:      key,
							Index:    1,
							DataType: telem.Float32T,
						}
						key++
					}
					if err := db.CreateChannel(b.Context(), channels...); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkDeleteTimeRange deletes a frame of samples from an index and a data
// channel. Writing the frame is not timed.
func BenchmarkDeleteTimeRange(b *testing.B) {
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	b.ReportAllocs()
	start := telem.SecondTS
	for range b.N {
		b.StopTimer()
		if err := write(b.Context(), db, start, benchFrame(keys, start)); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err := db.DeleteTimeRange(
			b.Context(),
			keys,
			nil,
			start.Range(start+benchFrameSamples),
		); err != nil {
			b.Fatal(err)
		}
		start += benchFrameSamples
	}
}
