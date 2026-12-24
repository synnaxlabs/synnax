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
	"math/rand/v2"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// BenchmarkReadDomains reads an index and a data channel stored as one-sample domains,
// the shape that many short writer sessions leave behind. With an open writer, a writer
// that has committed one more domain stays open during the reads. With fs=os, the DB is
// on disk.
func BenchmarkReadDomains(b *testing.B) {
	for _, count := range []int{1, 100, 1_000} {
		for _, open := range []bool{false, true} {
			name := fmt.Sprintf("domains=%d", count)
			if open {
				name += "/writer=open"
			}
			b.Run(name, func(b *testing.B) {
				benchmarkReadDomains(b, count, open, true)
			})
		}
	}
	b.Run("domains=1000/fs=os", func(b *testing.B) {
		benchmarkReadDomains(b, 1_000, false, false)
	})
}

func benchmarkReadDomains(b *testing.B, count int, open, mem bool) {
	b.Helper()
	ctx := b.Context()
	db := openBenchDB(b, mem)
	keys := []cesium.ChannelKey{1, 2}
	chs := withIndex(keys[0], keys[1], telem.Float32T)
	frame := func(i int) (telem.TimeStamp, cesium.Frame) {
		start := telem.TimeStamp(i+1) * telem.SecondTS
		return start, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesV(start),
			telem.NewSeriesV(float32(i)),
		})
	}
	for i := range count {
		start, fr := frame(i)
		if err := write(ctx, db, start, fr, chs...); err != nil {
			b.Fatal(err)
		}
	}
	if open {
		start, fr := frame(count)
		count++
		w, err := db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    testutil.Types(chs...),
			Clock:    keys[0],
			Start:    start,
		})
		if err != nil {
			b.Fatal(err)
		}
		serveSyncDue(b, w)
		defer func() {
			if err := w.Close(ctx); err != nil {
				b.Error(err)
			}
		}()
		if _, _, err := w.Write(ctx, fr, nil); err != nil {
			b.Fatal(err)
		}
		if _, _, err := w.Commit(ctx, nil); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if read := readAll(b, db, keys); read != 2*count {
			b.Fatalf("read %d samples, want %d", read, 2*count)
		}
	}
}

// BenchmarkReadAcrossDelete reads an index and a data channel stored as domains of ten
// samples, in chunks of five, while a delete and a write of the domain in the middle
// land: before the read, or after its first chunk. After the first chunk, the read of
// the rest of the first domain finds its stamps in the version of the index that the
// delete kept.
func BenchmarkReadAcrossDelete(b *testing.B) {
	for _, mid := range []bool{false, true} {
		name := "domains=100/delete=before"
		if mid {
			name = "domains=100/delete=mid"
		}
		b.Run(name, func(b *testing.B) { benchmarkReadAcrossDelete(b, 100, mid) })
	}
}

func benchmarkReadAcrossDelete(b *testing.B, count int, mid bool) {
	b.Helper()
	ctx := b.Context()
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	chs := withIndex(keys[0], keys[1], telem.Float32T)
	for d := range count {
		start, fr := acrossDeleteFrame(keys, d)
		if err := write(ctx, db, start, fr, chs...); err != nil {
			b.Fatal(err)
		}
	}
	start, fr := acrossDeleteFrame(keys, count/2)
	rewrite := func() {
		if err := db.DeleteTimeRange(
			ctx,
			keys,
			nil,
			start.SpanRange(telem.Second),
		); err != nil {
			b.Fatal(err)
		}
		if err := write(ctx, db, start, fr, chs...); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if !mid {
			rewrite()
		}
		iter, err := db.OpenIterator(cesium.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			Channels:      keys,
			AutoChunkSize: acrossDeleteSamples / 2,
		})
		if err != nil {
			b.Fatal(err)
		}
		read := 0
		for first := iter.SeekFirst(ctx); iter.Next(ctx, cesium.AutoSpan); first = false {
			for _, series := range iter.Value().SeriesSlice() {
				read += int(series.Len())
			}
			if mid && first {
				rewrite()
			}
		}
		if err := iter.Close(); err != nil {
			b.Fatal(err)
		}
		if want := 2 * count * acrossDeleteSamples; read != want {
			b.Fatalf("read %d samples, want %d", read, want)
		}
	}
}

// acrossDeleteSamples is the count of samples of each domain of
// BenchmarkReadAcrossDelete.
const acrossDeleteSamples = 10

// acrossDeleteFrame returns the start and the frame of domain d of
// BenchmarkReadAcrossDelete: an index and a data series 1 ms apart from (d+1) s.
func acrossDeleteFrame(
	keys []cesium.ChannelKey,
	d int,
) (telem.TimeStamp, cesium.Frame) {
	start := telem.TimeStamp(d+1) * telem.SecondTS
	stamps := make([]telem.TimeStamp, acrossDeleteSamples)
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)*telem.MillisecondTS
	}
	return start, telem.MultiFrame(keys, []telem.Series{
		telem.NewSeries(stamps),
		telem.NewSeries(make([]float32, acrossDeleteSamples)),
	})
}

// readAll reads every sample of keys with AutoSpan and returns the number read.
func readAll(b *testing.B, db *cesium.DB, keys []cesium.ChannelKey) int {
	b.Helper()
	iter, err := db.OpenIterator(cesium.IteratorConfig{
		Bounds:   telem.TimeRangeMax,
		Channels: keys,
	})
	if err != nil {
		b.Fatal(err)
	}
	read := 0
	for iter.SeekFirst(b.Context()); iter.Next(b.Context(), cesium.AutoSpan); {
		for _, series := range iter.Value().SeriesSlice() {
			read += int(series.Len())
		}
	}
	if err := iter.Close(); err != nil {
		b.Fatal(err)
	}
	return read
}

// writeBenchData writes n timestamps one millisecond apart to the index keys[0], and
// n-late zeros to each data key of keys from the stamp at late, and returns the stamps.
// chs give the data type of each key. A frame holds every key of its writer, so a
// writer of the index alone writes the stamps before late.
func writeBenchData(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	n, late int,
	chs ...testutil.Channel,
) []telem.TimeStamp {
	b.Helper()
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
	}
	if late > 0 {
		writeBenchStamps(b, db, keys[0], late, chs...)
	}
	w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Channels: keys,
		Types:    testutil.Types(chs...),
		Clock:    keys[0],
		Start:    stamps[late],
	})
	if err != nil {
		b.Fatal(err)
	}
	serveSyncDue(b, w)
	series := make([]telem.Series, 0, len(keys))
	series = append(series, telem.NewSeriesV(stamps[late:]...))
	data := telem.NewSeriesV(make([]float32, n-late)...)
	for range keys[1:] {
		series = append(series, data)
	}
	if _, _, err = w.Write(
		b.Context(),
		telem.MultiFrame(keys, series),
		nil,
	); err != nil {
		b.Fatal(err)
	}
	if _, _, err = w.Commit(b.Context(), nil); err != nil {
		b.Fatal(err)
	}
	if err = w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	return stamps
}

// writeBenchStamps writes n timestamps one millisecond apart to the index channel key
// and returns them. chs give the data type of key.
func writeBenchStamps(
	b *testing.B,
	db *cesium.DB,
	key cesium.ChannelKey,
	n int,
	chs ...testutil.Channel,
) []telem.TimeStamp {
	b.Helper()
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
	}
	if err := writeSeries(
		b.Context(), db,
		key,
		stamps[0],
		telem.NewSeriesV(stamps...),
		chs...,
	); err != nil {
		b.Fatal(err)
	}
	return stamps
}

// BenchmarkReadSamples reads an index and a data channel that hold a million samples in
// one domain each, with the data starting at the first index sample or partway through
// the index, with read checks off.
func BenchmarkReadSamples(b *testing.B) { readSamples(b) }

// BenchmarkReadSamplesChecked is BenchmarkReadSamples with read checks on.
func BenchmarkReadSamplesChecked(b *testing.B) {
	readSamples(b, cesium.WithReadsChecked())
}

func readSamples(b *testing.B, opts ...cesium.Option) {
	b.Helper()
	const n = 1_000_000
	for _, late := range []int{0, n / 2} {
		b.Run(fmt.Sprintf("late=%d", late), func(b *testing.B) {
			db := openBenchDB(b, true, opts...)
			keys := []cesium.ChannelKey{1, 2}
			chs := withIndex(keys[0], keys[1], telem.Float32T)
			writeBenchData(b, db, keys, n, late, chs...)
			b.ReportAllocs()
			for b.Loop() {
				if read := readAll(b, db, keys); read != 2*n-late {
					b.Fatalf("read %d samples, want %d", read, 2*n-late)
				}
			}
		})
	}
}

// BenchmarkReadOneClock reads the middle half of the data channels of one clock, which
// share the clock's index lookups, with read checks off and on.
func BenchmarkReadOneClock(b *testing.B) {
	const n = 100_000
	checks := []struct {
		name string
		opts []cesium.Option
	}{
		{name: "off"},
		{name: "on", opts: []cesium.Option{cesium.WithReadsChecked()}},
	}
	for _, check := range checks {
		for _, count := range []int{4, 16} {
			name := fmt.Sprintf("checks=%s/keys=%d", check.name, count)
			b.Run(name, func(b *testing.B) {
				db := openBenchDB(b, true, check.opts...)
				keys, chs := createIndexedChannels(1, count)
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
					chs...,
				); err != nil {
					b.Fatal(err)
				}
				tr := stamps[n/4].Range(stamps[3*n/4])
				b.ReportAllocs()
				for b.Loop() {
					fr, err := db.Read(b.Context(), tr, keys[1:]...)
					if err != nil {
						b.Fatal(err)
					}
					if got := fr.Count(); got < count {
						b.Fatalf("read %d series, want at least %d", got, count)
					}
				}
			})
		}
	}
}

// BenchmarkReadAuto reads every sample of the data channels of one clock in chunks of
// an automatic span.
func BenchmarkReadAuto(b *testing.B) {
	const n = 200_000
	for _, count := range []int{1, 10, 500} {
		b.Run(fmt.Sprintf("keys=%d", count), func(b *testing.B) {
			db := openBenchDB(b, true)
			keys, chs := createIndexedChannels(1, count)
			writeBenchData(b, db, keys, n, 0, chs...)
			b.ReportAllocs()
			for b.Loop() {
				if got := readAll(b, db, keys[1:]); got != n*count {
					b.Fatalf("read %d samples, want %d", got, n*count)
				}
			}
		})
	}
}

// BenchmarkReadTimed reads whole channels of the old layout that a writer stored in 100
// pieces, with the stamps of each piece, on one clock or on a clock for each channel.
func BenchmarkReadTimed(b *testing.B) {
	pieces := make([]int, 100)
	for i := range pieces {
		pieces[i] = i
	}
	for _, shape := range []struct{ clocks, perClock int }{{1, 1}, {1, 100}, {100, 1}} {
		name := fmt.Sprintf("clocks=%d/perClock=%d", shape.clocks, shape.perClock)
		b.Run(name, func(b *testing.B) {
			_, chs := createIndexedChannels(shape.clocks, shape.perClock)
			mem := xfs.NewMem()
			data := make([]cesium.ChannelKey, 0, len(chs))
			for _, ch := range chs {
				if err := oldlayout.Write(mem, oldPieces(ch, pieces)); err != nil {
					b.Fatal(err)
				}
				if !ch.IsIndex {
					data = append(data, ch.Key)
				}
			}
			db := openBenchDB(b, true, cesium.WithFS(mem))
			want := oldPieceSamples * len(pieces) * len(chs)
			b.ReportAllocs()
			for b.Loop() {
				readTimed(b, db, data, want)
			}
		})
	}
}

// readTimed reads every sample of keys and its stamp, and expects want samples.
func readTimed(b *testing.B, db *cesium.DB, keys []cesium.ChannelKey, want int) {
	b.Helper()
	iter, err := db.OpenIterator(cesium.IteratorConfig{
		Channels: keys,
		Timed:    keys,
		Bounds:   telem.TimeRangeMax,
	})
	if err != nil {
		b.Fatal(err)
	}
	read := 0
	for ok := iter.SeekFirst(b.Context()) && iter.Next(b.Context(), wholeSpan); ok; {
		for _, s := range iter.Value().Entries() {
			read += int(s.Len())
		}
		ok = iter.Next(b.Context(), wholeSpan)
	}
	if err := iter.Error(); err != nil {
		b.Fatal(err)
	}
	if err := iter.Close(); err != nil {
		b.Fatal(err)
	}
	if read != want {
		b.Fatalf("read %d samples, want %d", read, want)
	}
}

// createIndexedChannels returns the given number of index channels, each with perIndex
// float32 data channels that it indexes, and their keys, each index followed by its
// data channels.
func createIndexedChannels(
	indexes, perIndex int,
) ([]cesium.ChannelKey, []testutil.Channel) {
	channels := make([]testutil.Channel, 0, indexes*(1+perIndex))
	for range indexes {
		index := cesium.ChannelKey(len(channels) + 1)
		channels = append(channels, testutil.Channel{
			Key:      index,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})
		for range perIndex {
			channels = append(channels, testutil.Channel{
				Key:      cesium.ChannelKey(len(channels) + 1),
				Index:    index,
				DataType: telem.Float32T,
			})
		}
	}
	keys := make([]cesium.ChannelKey, len(channels))
	for i, ch := range channels {
		keys[i] = ch.Key
	}
	return keys, channels
}

// BenchmarkPointReadsPointerLog reads one sample of a data channel at a random stamp,
// which looks the stamp up in its clock, on the pointer log with read checks off. With
// goroutines=16, the reads run in parallel.
func BenchmarkPointReadsPointerLog(b *testing.B) { pointReadCases(b) }

// BenchmarkPointReadsPointerLogChecked is BenchmarkPointReadsPointerLog with read
// checks on. The block cache holds a clock of 1M stamps. A clock of 10M stamps passes
// its budget, since it holds 80 MB.
func BenchmarkPointReadsPointerLogChecked(b *testing.B) {
	pointReadCases(b, cesium.WithReadsChecked())
}

// pointReadCases runs pointReads for each clock size and reader count.
func pointReadCases(b *testing.B, opts ...cesium.Option) {
	b.Helper()
	for _, n := range []int{1_000_000, 10_000_000} {
		for _, goroutines := range []int{1, 16} {
			name := fmt.Sprintf("stamps=%d/goroutines=%d", n, goroutines)
			b.Run(name, func(b *testing.B) { pointReads(b, n, goroutines, opts...) })
		}
	}
}

func pointReads(b *testing.B, n, goroutines int, opts ...cesium.Option) {
	b.Helper()
	db := openBenchDB(b, true, opts...)
	keys := []cesium.ChannelKey{1, 2}
	chs := withIndex(keys[0], keys[1], telem.Float32T)
	stamps := writeBenchData(b, db, keys, n, 0, chs...)
	read := func(r *rand.Rand) {
		s := stamps[r.IntN(n)]
		fr, err := db.Read(b.Context(), telem.TimeRange{Start: s, End: s + 1}, keys[1])
		if err != nil {
			b.Error(err)
			return
		}
		if read := fr.Get(keys[1]).Len(); read != 1 {
			b.Errorf("read %d samples at %d, want 1", read, s)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	if goroutines == 1 {
		r := rand.New(rand.NewPCG(1, 2))
		for b.Loop() {
			read(r)
		}
		return
	}
	procs := runtime.GOMAXPROCS(0)
	b.SetParallelism((goroutines + procs - 1) / procs)
	var seed atomic.Uint64
	b.RunParallel(func(pb *testing.PB) {
		r := rand.New(rand.NewPCG(seed.Add(1), 2))
		for pb.Next() {
			read(r)
		}
	})
}

// BenchmarkReadStrings reads an index and a string channel stored as domains of
// benchFrameSamples samples, so each read of a domain takes its offsets from the cache.
func BenchmarkReadStrings(b *testing.B) {
	for _, count := range []int{1, 100} {
		b.Run(fmt.Sprintf("domains=%d", count), func(b *testing.B) {
			benchmarkReadStrings(b, count)
		})
	}
}

func benchmarkReadStrings(b *testing.B, count int) {
	b.Helper()
	ctx := b.Context()
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	chs := withIndex(keys[0], keys[1], telem.StringT)
	stamps := make([]telem.TimeStamp, benchFrameSamples)
	values := make([]string, benchFrameSamples)
	for d := range count {
		start := telem.TimeStamp(d+1) * telem.SecondTS
		for i := range stamps {
			stamps[i] = start + telem.TimeStamp(i)
			values[i] = strconv.Itoa(d*benchFrameSamples + i)
		}
		if err := write(ctx, db, start, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), chs...); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if read := readAll(b, db, keys); read != 2*count*benchFrameSamples {
			b.Fatalf("read %d samples, want %d", read, 2*count*benchFrameSamples)
		}
	}
}

// BenchmarkSeekAndRead reads n samples of a data channel from a random stamp: with
// db.Read, with a seek of an open iterator to the start of bounds that hold the n
// samples, and with that seek and one Next.
func BenchmarkSeekAndRead(b *testing.B) {
	const total = 100_000
	for _, op := range []string{"read", "seek", "seek-next"} {
		for _, n := range []int{1, 100, 10_000} {
			b.Run(fmt.Sprintf("op=%s/samples=%d", op, n), func(b *testing.B) {
				seekAndRead(b, op, n, total)
			})
		}
	}
}

func seekAndRead(b *testing.B, op string, n, total int) {
	b.Helper()
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	chs := withIndex(keys[0], keys[1], telem.Float32T)
	stamps := writeBenchData(b, db, keys, total, 0, chs...)
	iter, err := db.OpenIterator(cesium.IteratorConfig{
		Bounds:   telem.TimeRangeMax,
		Channels: keys[1:],
	})
	if err != nil {
		b.Fatal(err)
	}
	span := telem.TimeSpan(n) * telem.Millisecond
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		tr := stamps[(i*7919)%(total-n)].SpanRange(span)
		i++
		var fr cesium.Frame
		switch op {
		case "read":
			if fr, err = db.Read(b.Context(), tr, keys[1]); err != nil {
				b.Fatal(err)
			}
		case "seek":
			iter.SetBounds(tr)
			if !iter.SeekFirst(b.Context()) {
				b.Fatal("seek found no sample")
			}
			continue
		default:
			iter.SetBounds(tr)
			if !iter.SeekFirst(b.Context()) || !iter.Next(b.Context(), span) {
				b.Fatal("seek or read found no sample")
			}
			fr = iter.Value()
		}
		if got := fr.Get(keys[1]).Len(); got != int64(n) {
			b.Fatalf("read %d samples, want %d", got, n)
		}
	}
	if err := iter.Close(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkSeekAndReadStrings reads ten samples of a string channel from a random stamp
// of one range on disk. With cache=cold, each read is the first of a DB, whose open the
// time does not count.
func BenchmarkSeekAndReadStrings(b *testing.B) {
	for _, shape := range []struct{ size, total int }{
		{size: 10, total: 1_000_000},
		{size: 40_000, total: 1_000},
	} {
		for _, cold := range []bool{true, false} {
			cache := "warm"
			if cold {
				cache = "cold"
			}
			b.Run(fmt.Sprintf("size=%d/cache=%s", shape.size, cache), func(
				b *testing.B,
			) {
				seekAndReadStrings(b, shape.size, shape.total, cold)
			})
		}
	}
}

func seekAndReadStrings(b *testing.B, size, total int, cold bool) {
	b.Helper()
	const n = 10
	var (
		ctx    = b.Context()
		dir    = b.TempDir()
		keys   = []cesium.ChannelKey{1, 2}
		chs    = withIndex(keys[0], keys[1], telem.StringT)
		stamps = make([]telem.TimeStamp, total)
		values = make([]string, total)
		value  = strings.Repeat("a", size)
	)
	for i := range stamps {
		stamps[i], values[i] = telem.TimeStamp(i+1)*telem.MillisecondTS, value
	}
	var identity uint64
	open := func() (*cesium.DB, func()) {
		db, err := cesium.Open(ctx, dir, cesium.WithIdentity(identity))
		if err != nil {
			b.Fatal(err)
		}
		identity = db.Identity().DB
		stop := xtestutil.GoRun(ctx, db.Run)
		return db, func() {
			if err := errors.Join(stop(), db.Close(ctx)); err != nil {
				b.Fatal(err)
			}
		}
	}
	db, closeDB := open()
	if err := write(ctx, db, stamps[0], telem.MultiFrame(keys, []telem.Series{
		telem.NewSeries(stamps),
		telem.NewSeries(values),
	}), chs...); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		if cold {
			b.StopTimer()
			closeDB()
			db, closeDB = open()
			b.StartTimer()
		}
		tr := stamps[(i*7919)%(total-n)].SpanRange(n * telem.Millisecond)
		i++
		fr, err := db.Read(ctx, tr, keys[1])
		if err != nil {
			b.Fatal(err)
		}
		if got := fr.Get(keys[1]).Len(); got != n {
			b.Fatalf("read %d samples, want %d", got, n)
		}
	}
	closeDB()
}
