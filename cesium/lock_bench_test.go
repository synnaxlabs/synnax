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
	"time"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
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
	db := openBenchDB(b, true)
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

// BenchmarkOpenWriterStamps opens a writer of 1,000 keys on a picked clock, writes and
// commits one sample of each, and closes it. The first key holds timestamps and once
// stored its own stamps. With recorded, SetRecordedClocks names it. With parts, a part
// holds the older records of the keys. It reports the time of the open alone as
// open-ns/op.
func BenchmarkOpenWriterStamps(b *testing.B) {
	for _, parts := range []bool{false, true} {
		for _, recorded := range []bool{false, true} {
			b.Run(
				fmt.Sprintf("parts=%t/recorded=%t", parts, recorded),
				func(b *testing.B) { benchmarkOpenWriterStamps(b, parts, recorded) },
			)
		}
	}
}

func benchmarkOpenWriterStamps(b *testing.B, parts, recorded bool) {
	b.Helper()
	ctx, fs, lease := b.Context(), xfs.NewMem(), &clockLease{}
	clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	db, stop := runPartsDB(
		b, ctx, fs, clock, 64*telem.Kilobyte, cesium.WithClockKeys(lease.take),
	)
	defer stop()
	indexed, own := partsKeys(1, 999), partsKeys(5000, 1)
	writePartsStretch(b, ctx, db, indexed, 0, 10)
	writePartsStretch(b, ctx, db, own, 0, 10)
	if parts {
		for i := range 2 {
			clock.Advance(25 * time.Hour)
			waitFor(b, fs, fmt.Sprintf("%016x.head", i+2))
		}
	}
	if recorded {
		db.SetRecordedClocks(own[:1])
	} else {
		db.SetRecordedClocks(nil)
	}
	keys := append([]cesium.ChannelKey{own[0]}, indexed[1:]...)
	cfg := cesium.WriterConfig{
		Groups: []cesium.Group{{Keys: keys}},
		Types:  partsTypes(keys),
		Start:  20 * telem.SecondTS,
	}
	var opens time.Duration
	write := func() {
		start := time.Now()
		w, err := db.OpenWriter(ctx, cfg)
		opens += time.Since(start)
		if err != nil {
			b.Fatal(err)
		}
		stop := serveSyncDue(b, w)
		stamps := telem.NewSeriesV(cfg.Start)
		series := make([]telem.Series, 0, 1+len(keys))
		series = append(series, stamps, stamps)
		for range keys[1:] {
			series = append(series, telem.NewSeriesV(int64(1)))
		}
		writeAndCommit(b, w, telem.MultiFrame(
			append([]cesium.ChannelKey{w.Clocks()[0]}, keys...), series,
		))
		if err = w.Close(ctx); err != nil {
			b.Fatal(err)
		}
		stop()
		cfg.Start += telem.TimeStamp(telem.Millisecond)
	}
	// The first writer moves the keys to the picked clock.
	write()
	opens = 0
	b.ReportAllocs()
	for b.Loop() {
		write()
	}
	b.ReportMetric(float64(opens.Nanoseconds())/float64(b.N), "open-ns/op")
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
