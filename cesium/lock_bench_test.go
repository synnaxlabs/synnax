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
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkOpenWriter opens and closes a writer on an index and a data channel.
func BenchmarkOpenWriter(b *testing.B) {
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	chs := benchChannels(keys)
	b.ReportAllocs()
	for b.Loop() {
		w := openBenchWriter(b, db, keys, chs...)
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
	chs := withIndex(keys[0], keys[1], telem.StringT)
	const n = 30_000
	stamps, texts := make([]telem.TimeStamp, n), make([]string, n)
	for i := range stamps {
		stamps[i], texts[i] = telem.SecondTS+telem.TimeStamp(i), "x"
	}
	w := openBenchWriter(b, db, keys, chs...)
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
		Types:    testutil.Types(chs...),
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

// BenchmarkDeleteTimeRange deletes a frame of samples from an index and a data
// channel. Writing the frame is not timed.
func BenchmarkDeleteTimeRange(b *testing.B) {
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	chs := benchChannels(keys)
	b.ReportAllocs()
	start := telem.SecondTS
	for range b.N {
		b.StopTimer()
		if err := write(
			b.Context(),
			db,
			start,
			benchFrame(keys, start),
			chs...,
		); err != nil {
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
