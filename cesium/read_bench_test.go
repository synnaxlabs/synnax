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
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkReadDomains reads an index and a data channel stored as one-sample domains,
// the shape that many short writer sessions leave behind. With an open writer, a writer
// that has committed one more domain stays open during the reads. With fs=os, the DB is
// on disk.
func BenchmarkReadDomains(b *testing.B) {
	for _, count := range []int{1, 100, 1_000} {
		b.Run(fmt.Sprintf("domains=%d", count), func(b *testing.B) {
			benchmarkReadDomains(b, count, false, true)
		})
		b.Run(fmt.Sprintf("domains=%d/writer=open", count), func(b *testing.B) {
			benchmarkReadDomains(b, count, true, true)
		})
	}
	b.Run("domains=1000/fs=os", func(b *testing.B) {
		benchmarkReadDomains(b, 1_000, false, false)
	})
}

func benchmarkReadDomains(b *testing.B, count int, open, mem bool) {
	b.Helper()
	db := openBenchDB(b, mem)
	for i := range count {
		storeBench(b, db, benchKeys, benchStamps(1, secondAt(i), 0), floats(1))
	}
	if open {
		cfg := benchConfig(benchKeys, telem.Float32T)
		cfg.Start = secondAt(count)
		w := openBenchWriter(b, db, cfg)
		defer closeWriters(b, w)
		stamps := benchStamps(1, cfg.Start, 0)
		writeAndCommit(b, w, benchFrame(benchKeys, stamps, floats(1)))
		count++
	}
	b.ReportAllocs()
	for b.Loop() {
		readAll(b, db, benchKeys, 2*count)
	}
}

// secondAt returns the stamp of sample i of a clock with one sample a second.
func secondAt(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }

// BenchmarkReadAcrossDelete reads an index and a data channel stored as 100 domains of
// ten samples, in chunks of five, while a delete and a write of the domain in the
// middle land: before the read, or after its first chunk. After the first chunk, the
// read of the rest of the first domain finds its stamps in the version of the index
// that the delete kept.
func BenchmarkReadAcrossDelete(b *testing.B) {
	for _, at := range []string{"before", "mid"} {
		b.Run("delete="+at, func(b *testing.B) {
			benchmarkReadAcrossDelete(b, at == "mid")
		})
	}
}

func benchmarkReadAcrossDelete(b *testing.B, mid bool) {
	b.Helper()
	const count, samples = 100, 10
	ctx, db := b.Context(), openBenchDB(b, true)
	store := func(domain int) {
		stamps := benchStamps(samples, secondAt(domain), telem.MillisecondTS)
		storeBench(b, db, benchKeys, stamps, floats(samples))
	}
	for d := range count {
		store(d)
	}
	rewrite := func() {
		tr := secondAt(count / 2).SpanRange(telem.Second)
		if err := db.DeleteTimeRange(ctx, benchKeys, nil, tr); err != nil {
			b.Fatal(err)
		}
		store(count / 2)
	}
	b.ReportAllocs()
	for b.Loop() {
		if !mid {
			rewrite()
		}
		iter, err := db.OpenIterator(cesium.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			Channels:      benchKeys,
			AutoChunkSize: samples / 2,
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
		if want := 2 * count * samples; read != want {
			b.Fatalf("read %d samples, want %d", read, want)
		}
	}
}

// storeMillis stores n stamps a millisecond apart on the first of keys, and n-late
// zeros on each other from the stamp at late, and returns the stamps.
func storeMillis(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	n, late int,
) []telem.TimeStamp {
	b.Helper()
	stamps := benchStamps(n, telem.MillisecondTS, telem.MillisecondTS)
	// A frame holds every key of its writer, so a writer of the index alone writes the
	// stamps before late.
	if late > 0 {
		storeBench(b, db, keys[:1], stamps[:late], telem.Series{})
	}
	storeBench(b, db, keys, stamps[late:], floats(n-late))
	return stamps
}

// checkOptions returns the options of a database with read checks on or off.
func checkOptions(checked bool) []cesium.Option {
	if checked {
		return []cesium.Option{cesium.WithReadsChecked()}
	}
	return nil
}

// BenchmarkReadSamples reads an index and a data channel that hold a million samples in
// one domain each, with the data starting at the first index sample or partway through
// the index.
func BenchmarkReadSamples(b *testing.B) {
	const n = 1_000_000
	for _, c := range []struct {
		checked       bool
		late, readers int
	}{
		{readers: 1},
		{readers: 8},
		{late: n / 2, readers: 1},
		{checked: true, readers: 1},
		{checked: true, late: n / 2, readers: 1},
	} {
		b.Run(fmt.Sprintf(
			"checks=%t/late=%d/readers=%d",
			c.checked,
			c.late,
			c.readers,
		), func(b *testing.B) {
			db := openBenchDB(b, true, checkOptions(c.checked)...)
			storeMillis(b, db, benchKeys, n, c.late)
			loopReaders(b, c.readers, func(*rand.Rand) func() {
				return func() { readAll(b, db, benchKeys, 2*n-c.late) }
			})
		})
	}
}

// BenchmarkReadOneClock reads the middle half of the data channels of one clock, which
// share the clock's index lookups.
func BenchmarkReadOneClock(b *testing.B) {
	const n = 100_000
	for _, checked := range []bool{false, true} {
		for _, count := range []int{4, 16} {
			b.Run(fmt.Sprintf("checks=%t/keys=%d", checked, count), func(b *testing.B) {
				db := openBenchDB(b, true, checkOptions(checked)...)
				keys := benchRange(1, 1+count)
				stamps := storeMillis(b, db, keys, n, 0)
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
			keys := benchRange(1, 1+count)
			storeMillis(b, db, keys, n, 0)
			b.ReportAllocs()
			for b.Loop() {
				readAll(b, db, keys[1:], n*count)
			}
		})
	}
}

// BenchmarkReadWindow reads samples samples of a data channel of stamps samples from a
// random stamp, which looks the stamp up in its clock. The block cache holds a clock of
// 1M stamps. A clock of 10M stamps passes its budget, since it holds 80 MB.
func BenchmarkReadWindow(b *testing.B) {
	for _, c := range []struct {
		checked                  bool
		stamps, samples, readers int
	}{
		{stamps: 1_000_000, samples: 1, readers: 1},
		{stamps: 1_000_000, samples: 1, readers: 16},
		{stamps: 10_000_000, samples: 1, readers: 1},
		{stamps: 10_000_000, samples: 1, readers: 16},
		{stamps: 1_000_000, samples: 1_000, readers: 1},
		{stamps: 1_000_000, samples: 1_000, readers: 8},
		{checked: true, stamps: 1_000_000, samples: 1, readers: 1},
		{checked: true, stamps: 1_000_000, samples: 1, readers: 16},
		{checked: true, stamps: 10_000_000, samples: 1, readers: 1},
		{checked: true, stamps: 10_000_000, samples: 1, readers: 16},
	} {
		b.Run(fmt.Sprintf(
			"checks=%t/stamps=%d/samples=%d/readers=%d",
			c.checked,
			c.stamps,
			c.samples,
			c.readers,
		), func(b *testing.B) {
			db := openBenchDB(b, true, checkOptions(c.checked)...)
			stamps := storeMillis(b, db, benchKeys, c.stamps, 0)
			loopReaders(b, c.readers, func(r *rand.Rand) func() {
				return func() {
					first := stamps[r.IntN(c.stamps-c.samples+1)]
					if err := readWindow(
						b.Context(),
						db,
						first,
						c.samples,
					); err != nil {
						b.Error(err)
					}
				}
			})
		})
	}
}

// readWindow reads the data channel from the stamp first, and returns an error unless
// it gets n samples a millisecond apart.
func readWindow(
	ctx context.Context,
	db *cesium.DB,
	first telem.TimeStamp,
	n int,
) error {
	tr := first.Range(first + telem.TimeStamp(n-1)*telem.MillisecondTS + 1)
	fr, err := db.Read(ctx, tr, benchKeys[1])
	if err != nil {
		return err
	}
	if got := fr.Get(benchKeys[1]).Len(); got != int64(n) {
		return errors.Newf("read %d samples at %d, want %d", got, first, n)
	}
	return nil
}

// BenchmarkIterate moves the bounds of an open iterator to samples samples from a
// random stamp and seeks to their start. With next=true, it reads them with one Next.
func BenchmarkIterate(b *testing.B) {
	for _, next := range []bool{false, true} {
		for _, n := range []int{1, 100, 10_000} {
			b.Run(fmt.Sprintf("next=%t/samples=%d", next, n), func(b *testing.B) {
				benchmarkIterate(b, next, n)
			})
		}
	}
}

func benchmarkIterate(b *testing.B, next bool, n int) {
	b.Helper()
	const total = 100_000
	db := openBenchDB(b, true)
	stamps := storeMillis(b, db, benchKeys, total, 0)
	span := telem.TimeSpan(n) * telem.Millisecond
	loopReaders(b, 1, func(r *rand.Rand) func() {
		iter := openBenchIterator(b, db)
		return func() {
			iter.SetBounds(stamps[r.IntN(total-n)].SpanRange(span))
			if !iter.SeekFirst(b.Context()) {
				b.Fatal("the seek found no sample")
			}
			if !next {
				return
			}
			if !iter.Next(b.Context(), span) {
				b.Fatal("the iterator read no sample")
			}
			if got := iter.Value().Get(benchKeys[1]).Len(); got != int64(n) {
				b.Fatalf("read %d samples, want %d", got, n)
			}
		}
	})
}

// openBenchIterator opens an iterator of the data channel over all time until b ends.
func openBenchIterator(b *testing.B, db *cesium.DB) *cesium.Iterator {
	b.Helper()
	iter, err := db.OpenIterator(cesium.IteratorConfig{
		Bounds:   telem.TimeRangeMax,
		Channels: benchKeys[1:],
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := iter.Close(); err != nil {
			b.Error(err)
		}
	})
	return iter
}

// BenchmarkSeek seeks an iterator of a data channel for each reader to random stamps.
// Each seek loads the data channel and its clock. With writer=open, a writer commits a
// sample in a loop, so most seeks load a new state of both, and the allocations of the
// writer count too.
func BenchmarkSeek(b *testing.B) {
	for _, c := range []struct {
		readers int
		live    bool
	}{{readers: 1}, {readers: 8}, {readers: 8, live: true}} {
		b.Run(fmt.Sprintf("readers=%d/live=%t", c.readers, c.live), func(b *testing.B) {
			const n = 100_000
			db := openBenchDB(b, true)
			stamps := storeMillis(b, db, benchKeys, n, 0)
			if c.live {
				defer commitInLoop(b, db, stamps[n-1]+1)()
			}
			loopReaders(b, c.readers, seekRandom(b, db, stamps))
			b.StopTimer()
		})
	}
}

// seekRandom returns a reader for loopReaders that seeks an iterator of its own to
// random ones of stamps.
func seekRandom(
	b *testing.B,
	db *cesium.DB,
	stamps []telem.TimeStamp,
) func(*rand.Rand) func() {
	b.Helper()
	return func(r *rand.Rand) func() {
		iter := openBenchIterator(b, db)
		return func() {
			if !iter.SeekGE(b.Context(), stamps[r.IntN(len(stamps))]) {
				b.Error("the seek found no sample")
			}
		}
	}
}

// commitInLoop writes and commits one sample at a time from the stamp from on, until
// the returned function is called.
func commitInLoop(b *testing.B, db *cesium.DB, from telem.TimeStamp) (stop func()) {
	b.Helper()
	cfg := benchConfig(benchKeys, telem.Float32T)
	cfg.Start = from
	w := openBenchWriter(b, db, cfg)
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Go(func() {
		for ; ; from++ {
			select {
			case <-done:
				return
			default:
			}
			fr := benchFrame(benchKeys, benchStamps(1, from, 0), floats(1))
			_, _, err := w.Write(b.Context(), fr, nil)
			if err == nil {
				_, _, err = w.Commit(b.Context(), nil)
			}
			if err != nil {
				b.Error(err)
				return
			}
		}
	})
	return func() {
		close(done)
		wg.Wait()
		closeWriters(b, w)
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
			chs := createIndexedChannels(shape.clocks, shape.perClock)
			root := xfs.NewMem()
			var data []cesium.ChannelKey
			for _, ch := range chs {
				if err := oldlayout.Write(root, oldPieces(ch, pieces)); err != nil {
					b.Fatal(err)
				}
				if !ch.IsIndex {
					data = append(data, ch.Key)
				}
			}
			db, end := openBench(b, root)
			defer end()
			want := oldPieceSamples * len(pieces) * len(chs)
			b.ReportAllocs()
			for b.Loop() {
				read, err := countSamples(b.Context(), db, cesium.IteratorConfig{
					Channels: data,
					Timed:    data,
					Bounds:   telem.TimeRangeMax,
				}, wholeSpan)
				if err != nil {
					b.Fatal(err)
				}
				if read != want {
					b.Fatalf("read %d samples, want %d", read, want)
				}
			}
		})
	}
}

// BenchmarkReadStrings reads an index and a string channel stored as domains of 100
// samples, so each read of a domain takes its offsets from the cache.
func BenchmarkReadStrings(b *testing.B) {
	const samples = 100
	for _, count := range []int{1, 100} {
		b.Run(fmt.Sprintf("domains=%d", count), func(b *testing.B) {
			db := openBenchDB(b, true)
			for d := range count {
				values := make([]string, samples)
				for i := range values {
					values[i] = strconv.Itoa(d*samples + i)
				}
				stamps := benchStamps(samples, secondAt(d), 1)
				storeBench(b, db, benchKeys, stamps, telem.NewSeries(values))
			}
			b.ReportAllocs()
			for b.Loop() {
				readAll(b, db, benchKeys, 2*count*samples)
			}
		})
	}
}

// BenchmarkReadStringWindow reads ten samples of a string channel from a random stamp
// of one range on disk. With cache=cold, each read is the first of a DB, whose open the
// time does not count.
func BenchmarkReadStringWindow(b *testing.B) {
	for _, shape := range []struct{ size, total int }{
		{size: 10, total: 1_000_000},
		{size: 40_000, total: 1_000},
	} {
		for _, cache := range []string{"cold", "warm"} {
			b.Run(fmt.Sprintf("size=%d/cache=%s", shape.size, cache), func(
				b *testing.B,
			) {
				readStringWindow(b, shape.size, shape.total, cache == "cold")
			})
		}
	}
}

func readStringWindow(b *testing.B, size, total int, cold bool) {
	b.Helper()
	const n = 10
	root := benchRoot(b, false)
	db, end := openBench(b, root)
	defer func() { end() }()
	stamps := benchStamps(total, telem.MillisecondTS, telem.MillisecondTS)
	values := make([]string, total)
	for i := range values {
		values[i] = strings.Repeat("a", size)
	}
	storeBench(b, db, benchKeys, stamps, telem.NewSeries(values))
	loopReaders(b, 1, func(r *rand.Rand) func() {
		return func() {
			if cold {
				b.StopTimer()
				end()
				db, end = openBench(b, root)
				b.StartTimer()
			}
			first := stamps[r.IntN(total-n)]
			if err := readWindow(b.Context(), db, first, n); err != nil {
				b.Error(err)
			}
		}
	})
	b.StopTimer()
}

// BenchmarkReadMovedKey reads every sample of a key written in one stretch on one clock
// (clocks=1); in 65 stretches on one clock, back to back (stretches=65) or with a stamp
// of another key between each (gaps=64); in two stretches on two clocks (clocks=2); or
// in 65 stretches with a move to the other of two clocks between each (jumps=64).
func BenchmarkReadMovedKey(b *testing.B) {
	for _, fs := range []string{"mem", "disk"} {
		for _, shape := range []movedShape{
			{name: "clocks=1", stretches: 1},
			{name: "stretches=65", stretches: 65},
			{name: "gaps=64", stretches: 65, gaps: true},
			{name: "clocks=2", stretches: 2, gaps: true, moves: true},
			{name: "jumps=64", stretches: 65, gaps: true, moves: true},
		} {
			b.Run(fmt.Sprintf("fs=%s/%s", fs, shape.name), func(b *testing.B) {
				benchmarkReadMovedKey(b, fs == "mem", shape)
			})
		}
	}
}

// movedShape is how BenchmarkReadMovedKey writes its key.
type movedShape struct {
	name string
	// stretches is the number of writers that write the key, one after the other.
	stretches int
	// gaps puts a stamp of another key between the stretches.
	gaps bool
	// moves puts each stretch on the other of two clocks. It needs gaps.
	moves bool
}

func benchmarkReadMovedKey(b *testing.B, mem bool, shape movedShape) {
	b.Helper()
	const (
		moved   cesium.ChannelKey = 1
		samples                   = 65 * 1024
	)
	lease := &clockLease{}
	db := openBenchDB(b, mem, cesium.WithClockKeys(lease.take))
	db.SetRecordedClocks(nil)
	next, per := telem.SecondTS, samples/shape.stretches
	// store writes count samples to keys on the clock that the open picks.
	store := func(count int, keys ...cesium.ChannelKey) {
		cfg := cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: keys}},
			Types:  map[cesium.ChannelKey]telem.DataType{},
			Start:  next,
		}
		for _, key := range keys {
			cfg.Types[key] = telem.Float32T
		}
		w := openBenchWriter(b, db, cfg)
		stamps := benchStamps(count, next, telem.MillisecondTS)
		all := append(w.Clocks(), keys...)
		writeAndCommit(b, w, benchFrame(all, stamps, floats(count)))
		closeWriters(b, w)
		next += telem.TimeStamp(count) * telem.MillisecondTS
	}
	clocks := 1
	for i := range shape.stretches {
		// Each stretch holds a key that stays on one clock. That key alone writes the
		// stamp of a gap, so its clock has the latest stamp, and the open of the
		// stretch continues it.
		stays := moved + 1
		if shape.moves && i%2 == 1 {
			stays, clocks = moved+2, 2
		}
		if shape.gaps && i > 0 {
			store(1, stays)
		}
		store(per, moved, stays)
	}
	if lease.count() != clocks {
		b.Fatalf("the key is on %d clocks, want %d", lease.count(), clocks)
	}
	b.ReportAllocs()
	for b.Loop() {
		fr, err := db.Read(b.Context(), telem.TimeRangeMax, moved)
		if err != nil {
			b.Fatal(err)
		}
		if got := fr.Get(moved).Len(); got != int64(per*shape.stretches) {
			b.Fatalf("read %d samples, want %d", got, per*shape.stretches)
		}
	}
}

// BenchmarkReadParts reads two keys after daily switches, with the records of each day
// in a part or in the state. The reads take all days, the last day, or by turns the
// first and the last. With cache=cold, each batch of one read per reader follows a
// fresh open and one append.
func BenchmarkReadParts(b *testing.B) {
	for _, days := range []int{10, 100} {
		for _, parted := range []bool{false, true} {
			for _, c := range []struct{ cache, span string }{
				{"warm", "full"},
				{"warm", "last"},
				{"warm", "alternate"},
				{"cold", "full"},
				{"cold", "last"},
			} {
				for _, readers := range []int{1, 8} {
					b.Run(fmt.Sprintf(
						"days=%d/parts=%t/cache=%s/span=%s/readers=%d",
						days,
						parted,
						c.cache,
						c.span,
						readers,
					), func(b *testing.B) {
						benchmarkReadParts(b, days, parted, c.cache, c.span, readers)
					})
				}
			}
		}
	}
}

// perPart is the number of samples of each day that storeParts stores.
const perPart = 100

// storeParts returns a closed database of count sealed days, each in a part of its own
// when parted is set.
func storeParts(b *testing.B, count int, parted bool) *dailyDB {
	b.Helper()
	size, parts := telem.Size(0), 0
	if parted {
		size, parts = telem.Byte, count
	}
	d := openDailyDB(b, size)
	for i := range count {
		storeDays(b, d.db, benchKeys, i*perPart, perPart)
		d.pass()
	}
	// The extra switch parts the last sealed segments.
	d.pass()
	d.end()
	files, err := d.fs.List("")
	if err != nil {
		b.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".part") {
			parts--
		}
	}
	if parts != 0 {
		b.Fatalf("%d parts are missing", parts)
	}
	return d
}

// openParts opens a copy of the files of d, which holds count days, and stores a sample
// after them. The copy shares no cached state with d.
func openParts(b *testing.B, d *dailyDB, count int) (*cesium.DB, func()) {
	b.Helper()
	fs := xfs.NewMem()
	if err := xfs.CopyDir(d.fs, fs, ""); err != nil {
		b.Fatal(err)
	}
	db, end := d.open(fs)
	storeDays(b, db, benchKeys, count*perPart, 1)
	return db, end
}

func benchmarkReadParts(
	b *testing.B,
	count int,
	parted bool,
	cache, span string,
	readers int,
) {
	b.Helper()
	d := storeParts(b, count, parted)
	read := func(db *cesium.DB, first bool) {
		last := secondAt((count - 1) * perPart)
		bounds, want := last.Range(telem.TimeStampMax), perPart+1
		if span == "full" {
			bounds, want = telem.TimeRangeMax, count*perPart+1
		} else if first && span == "alternate" {
			bounds, want = secondAt(0).Range(secondAt(perPart)), perPart
		}
		got, err := countSamples(b.Context(), db, cesium.IteratorConfig{
			Bounds:   bounds,
			Channels: benchKeys,
		}, cesium.AutoSpan)
		if err != nil {
			b.Error(err)
		} else if got != 2*want {
			b.Errorf("read %d samples, want %d", got, 2*want)
		}
	}
	if cache == "warm" {
		db, end := openParts(b, d, count)
		defer end()
		read(db, false)
		read(db, true)
		loopReaders(b, readers, func(*rand.Rand) func() {
			first := false
			return func() { first = !first; read(db, first) }
		})
		b.StopTimer()
		return
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i += readers {
		b.StopTimer()
		db, end := openParts(b, d, count)
		var wg sync.WaitGroup
		b.StartTimer()
		for range min(readers, b.N-i) {
			wg.Go(func() { read(db, false) })
		}
		wg.Wait()
		b.StopTimer()
		end()
		b.StartTimer()
	}
}

// BenchmarkReadProgressions reads a sealed clock of 1M stamps 1 ms apart and a data
// channel, with the clock as bare stamps, with read checks off and on, and as
// progressions, whose reads are always checked. It scans the clock, scans both
// channels, seeks an iterator of the data to random stamps, and reads one sample of the
// data at random stamps.
func BenchmarkReadProgressions(b *testing.B) {
	const n = 1_000_000
	for _, layout := range []struct {
		name string
		rate telem.Size
		opts []cesium.Option
	}{
		{name: "bare", rate: heldRate},
		{name: "bare-checked", rate: heldRate, opts: checkOptions(true)},
		{name: "progressions", rate: fastRate},
	} {
		b.Run("clock="+layout.name, func(b *testing.B) {
			root := benchRoot(b, false)
			db, end := openBench(b, root, append(layout.opts, atRate(layout.rate))...)
			b.Cleanup(end)
			stamps := storeMillis(b, db, benchKeys, n, 0)
			sealAfter(b, db, benchKeys, stamps[n-1])
			if layout.rate != heldRate {
				awaitEncoded(b, root, benchKeys[0])
			}
			for _, op := range []struct {
				name  string
				start func(*rand.Rand) func()
			}{
				{"clock", func(*rand.Rand) func() {
					return func() { readAll(b, db, benchKeys[:1], n+1) }
				}},
				{"both", func(*rand.Rand) func() {
					return func() { readAll(b, db, benchKeys, 2*(n+1)) }
				}},
				{"seek", seekRandom(b, db, stamps)},
				{"point", func(r *rand.Rand) func() {
					return func() {
						first := stamps[r.IntN(n)]
						if err := readWindow(b.Context(), db, first, 1); err != nil {
							b.Error(err)
						}
					}
				}},
			} {
				b.Run(
					"read="+op.name,
					func(b *testing.B) { loopReaders(b, 1, op.start) },
				)
			}
		})
	}
}

// BenchmarkTimesWithData reads every time range of a data channel that holds the given
// number of recordings, an hour apart.
func BenchmarkTimesWithData(b *testing.B) {
	const samples = 100
	for _, recordings := range []int{1_000, 10_000} {
		b.Run(fmt.Sprintf("recordings=%d", recordings), func(b *testing.B) {
			db := openBenchDB(b, true)
			w := openBenchWriter(b, db, benchConfig(benchKeys, telem.Float32T))
			for i := range recordings {
				start := telem.SecondTS.Add(telem.TimeSpan(i) * telem.Hour)
				stamps := benchStamps(samples, start, 1)
				writeAndCommit(b, w, benchFrame(benchKeys, stamps, floats(samples)))
				if _, err := w.EndDomain(b.Context(), nil); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				got, err := db.TimesWithData(
					b.Context(),
					benchKeys[1],
					telem.TimeRangeMax,
				)
				if err != nil {
					b.Fatal(err)
				}
				if len(got) != recordings {
					b.Fatalf("read %d time ranges, want %d", len(got), recordings)
				}
			}
			b.StopTimer()
			closeWriters(b, w)
		})
	}
}
