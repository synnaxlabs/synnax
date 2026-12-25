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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// BenchmarkReadParts reads two keys after daily switches. A cold batch starts after a
// fresh open and one append. Use a fixed count divisible by eight for full batches.
func BenchmarkReadParts(b *testing.B) {
	cases := []struct{ mode, span string }{
		{"warm", "full"},
		{"warm", "last"},
		{"warm", "alternate"},
		{"cold", "full"},
		{"cold", "last"},
	}
	for _, days := range []int{10, 100} {
		for _, parted := range []bool{false, true} {
			for _, c := range cases {
				for _, readers := range []int{1, 8} {
					name := fmt.Sprintf("days=%d/parts=%t/%s/%s/readers=%d",
						days, parted, c.mode, c.span, readers)
					b.Run(name, func(b *testing.B) {
						benchmarkReadParts(b, days, parted, c.mode, c.span, readers)
					})
				}
			}
		}
	}
}

const samplesPerDay = 100

func benchmarkReadParts(
	b *testing.B,
	days int,
	parted bool,
	mode, span string,
	readers int,
) {
	b.Helper()
	b.StopTimer()
	keys := []cesium.ChannelKey{1, 2}
	open := createPartsHistory(b, days, parted, keys)
	full := 2 * (days*samplesPerDay + 1)
	first := telem.TimeRange{
		Start: telem.SecondTS,
		End:   (samplesPerDay + 1) * telem.SecondTS,
	}
	last := telem.TimeRange{
		Start: telem.TimeStamp((days-1)*samplesPerDay+1) * telem.SecondTS,
		End:   telem.TimeStamp(days*samplesPerDay+2) * telem.SecondTS,
	}
	read := func(db *cesium.DB, n int) {
		bounds, want := last, 2*(samplesPerDay+1)
		switch {
		case span == "full":
			bounds, want = telem.TimeRangeMax, full
		case span == "alternate" && n%2 != 0:
			bounds, want = first, 2*samplesPerDay
		}
		got, err := readBounds(b.Context(), db, keys, bounds)
		if err != nil {
			b.Error(err)
		} else if got != want {
			b.Errorf("read %d samples, want %d", got, want)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	if mode == "cold" {
		for i := 0; i < b.N; i += readers {
			db, stop := open()
			readBatch(b, db, min(readers, b.N-i), readers, read)
			stop()
		}
		return
	}
	db, stop := open()
	defer stop()
	read(db, 0)
	if span == "alternate" {
		read(db, 1)
	}
	readBatch(b, db, b.N, readers, read)
}

// Each worker alternates its own bounds. One operation is one read.
func readBatch(
	b *testing.B,
	db *cesium.DB,
	n, readers int,
	read func(*cesium.DB, int),
) {
	b.Helper()
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	active := min(n, readers)
	ready.Add(active)
	done.Add(active)
	for i := range active {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			for j := i; j < n; j += active {
				read(db, j/active+i)
			}
		}()
	}
	ready.Wait()
	b.StartTimer()
	close(start)
	done.Wait()
	b.StopTimer()
}

// Each open gets a copy of the same files so cold reads share no cached state.
func createPartsHistory(
	b *testing.B,
	days int,
	parted bool,
	keys []cesium.ChannelKey,
) func() (*cesium.DB, func()) {
	b.Helper()
	var size telem.Size
	wantParts := 0
	if parted {
		size, wantParts = telem.Byte, days
	}
	ctx, fs := b.Context(), xfs.NewMem()
	clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	db, stop := runPartsDB(b, ctx, fs, clock, size)
	// The extra switch gives the checkpoint owner the last sealed segments.
	for d := range days + 1 {
		if d < days {
			writePartsStretch(b, ctx, db, keys, d*samplesPerDay, samplesPerDay)
		}
		clock.Advance(25 * time.Hour)
		waitFor(b, fs, fmt.Sprintf("%016x.head", d+2))
	}
	stop()
	files, err := fs.List("")
	if err != nil {
		b.Fatal(err)
	}
	parts := 0
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".part") {
			parts++
		}
	}
	if parts != wantParts {
		b.Fatalf("found %d parts, want %d", parts, wantParts)
	}
	dir := b.TempDir()
	return func() (*cesium.DB, func()) {
		disk, remove := newDisk(b, dir)
		if err := xfs.CopyDir(fs, disk, ""); err != nil {
			b.Fatal(err)
		}
		db, stop := runPartsDB(b, ctx, disk, clock, size)
		writePartsStretch(b, ctx, db, keys, days*samplesPerDay, 1)
		return db, func() { stop(); remove() }
	}
}

// newDisk returns an empty directory for one copy, and a func that removes it. With
// BENCH_DISK=os, the directory is a folder of dir, so that each copy goes after its
// batch, not at the end of the benchmark.
func newDisk(b *testing.B, dir string) (xfs.FS, func()) {
	b.Helper()
	if os.Getenv("BENCH_DISK") != "os" {
		return xfs.NewMem(), func() {}
	}
	name := filepath.Join(dir, "copy")
	disk, err := xfs.Default.Sub(name)
	if err != nil {
		b.Fatal(err)
	}
	return disk, func() {
		if err := os.RemoveAll(name); err != nil {
			b.Error(err)
		}
	}
}

func readBounds(
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	bounds telem.TimeRange,
) (int, error) {
	iter, err := db.OpenIterator(cesium.IteratorConfig{Bounds: bounds, Channels: keys})
	if err != nil {
		return 0, err
	}
	read := 0
	for iter.SeekFirst(ctx); iter.Next(ctx, cesium.AutoSpan); {
		for _, series := range iter.Value().SeriesSlice() {
			read += int(series.Len())
		}
	}
	if err := iter.Close(); err != nil {
		return 0, err
	}
	return read, nil
}

// waitFor waits until fs holds the file name.
func waitFor(b *testing.B, fs xfs.FS, name string) {
	b.Helper()
	waitUntil(b, name, func() (bool, error) { return fs.Exists(name) })
}

// waitUntil waits until done returns true. It fails b with the name of what it waits
// for after 10 s.
func waitUntil(b *testing.B, name string, done func() (bool, error)) {
	b.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		ok, err := done()
		if err != nil {
			b.Fatal(err)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			b.Fatalf("no %s", name)
		}
		time.Sleep(time.Millisecond)
	}
}

// runPartsDB opens the pointer log on fs with extra and the identity that fs holds,
// waits until its switch timer is on clock, and returns a function to stop it.
func runPartsDB(
	b *testing.B,
	ctx context.Context,
	fs xfs.FS,
	clock *timetestutil.Clock,
	partSize telem.Size,
	extra ...cesium.Option,
) (*cesium.DB, func()) {
	b.Helper()
	id, _, err := cesium.RootIdentity(fs)
	if err != nil {
		b.Fatal(err)
	}
	db, err := cesium.Open(ctx, "", append([]cesium.Option{
		cesium.WithFS(fs),
		cesium.WithIdentity(id),
		cesium.WithClock(clock),
		cesium.WithPartSize(partSize),
	}, extra...)...)
	if err != nil {
		b.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { defer close(ran); ran <- db.Run(runCtx) }()
	armed := clock.Now().Add(24 * time.Hour)
	waitUntil(b, "switch timer", func() (bool, error) {
		return slices.ContainsFunc(clock.Deadlines(), armed.Equal), nil
	})
	return db, func() {
		cancel()
		if err := <-ran; err != nil && !errors.Is(err, context.Canceled) {
			b.Error(err)
		}
		if err := db.Close(ctx); err != nil {
			b.Error(err)
		}
	}
}

// partsFrame returns a frame of stamps for the first of keys and values for each other.
func partsFrame(
	keys []cesium.ChannelKey,
	stamps []telem.TimeStamp,
	values []int64,
) cesium.Frame {
	series := make([]telem.Series, len(keys))
	series[0] = telem.NewSeries(stamps)
	for i := range series[1:] {
		series[i+1] = telem.NewSeries(values)
	}
	return telem.MultiFrame(keys, series)
}

// partsTypes returns the data types of keys, an index and its int64 data channels.
func partsTypes(keys []cesium.ChannelKey) map[cesium.ChannelKey]telem.DataType {
	types := make(map[cesium.ChannelKey]telem.DataType, len(keys))
	types[keys[0]] = telem.TimestampT
	for _, key := range keys[1:] {
		types[key] = telem.Int64T
	}
	return types
}

// writePartsStretch writes samples samples from sample first to keys, an index and its
// int64 data channels, with one writer.
func writePartsStretch(
	b *testing.B,
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	first, samples int,
) {
	b.Helper()
	stamps, values := make([]telem.TimeStamp, samples), make([]int64, samples)
	for i := range samples {
		stamps[i] = telem.TimeStamp(first+i+1) * telem.SecondTS
		values[i] = int64(first + i)
	}
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    stamps[0],
		Types:    partsTypes(keys),
	})
	if err != nil {
		b.Fatal(err)
	}
	serveSyncDue(b, w)
	if _, _, err = w.Write(ctx, partsFrame(keys, stamps, values), nil); err == nil {
		_, _, err = w.Commit(ctx, nil)
	}
	if err = errors.Join(err, w.Close(ctx)); err != nil {
		b.Fatal(err)
	}
}
