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
	"slices"
	"sync"
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkWrite writes and commits one frame of 100 samples on an index and a data
// channel per iteration. With contended, a second writer writes the same channels the
// whole time with every channel skipped, as the framer does for a writer that does not
// have control.
func BenchmarkWrite(b *testing.B) {
	for _, fsName := range []string{"mem", "os"} {
		for _, name := range []string{"single", "contended"} {
			b.Run("fs="+fsName+"/"+name, func(b *testing.B) {
				benchmarkWrite(b, fsName == "mem", name == "contended")
			})
		}
	}
}

func benchmarkWrite(b *testing.B, mem, contended bool) {
	b.Helper()
	const samples = 100
	db := openBenchDB(b, mem)
	cfg := benchConfig(benchKeys, telem.Float32T)
	w := openBenchWriter(b, db, cfg)
	stop := func() {}
	if contended {
		cfg.Inheriting = true
		second := openBenchWriter(b, db, cfg)
		stop = retryWrites(b, second, benchFrame(
			benchKeys,
			benchStamps(samples, telem.SecondTS, 1),
			floats(samples),
		))
		defer closeWriters(b, second)
	}
	// Ends the retries before the deferred close, also after a failed iteration.
	defer stop()
	b.ReportAllocs()
	start, data := telem.SecondTS, floats(samples)
	for b.Loop() {
		fr := benchFrame(benchKeys, benchStamps(samples, start, 1), data)
		if _, _, err := w.Write(b.Context(), fr, nil); err != nil {
			b.Fatal(err)
		}
		if _, _, err := w.Commit(b.Context(), nil); err != nil {
			b.Fatal(err)
		}
		start += samples
	}
	b.StopTimer()
	stop()
	closeWriters(b, w)
}

// retryWrites writes fr through w in a loop, with a predicate that skips every channel
// of fr, until the returned function is called.
func retryWrites(b *testing.B, w *cesium.Writer, fr cesium.Frame) func() {
	b.Helper()
	var (
		wg   sync.WaitGroup
		done = make(chan struct{})
		skip = set.New(fr.KeysSlice()...)
	)
	wg.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			if _, _, err := w.Write(b.Context(), fr, skip.Contains); err != nil {
				b.Error(err)
				return
			}
		}
	})
	return sync.OnceFunc(func() {
		close(done)
		wg.Wait()
	})
}

// BenchmarkCommit writes one frame of float32 samples and commits it per iteration, in
// memory, so the state of each commit is what it measures. The channels of several
// clocks have a writer for each clock, or one writer with a group for each clock.
func BenchmarkCommit(b *testing.B) {
	for _, c := range []struct {
		clocks, perClock, samples int
		grouped                   bool
	}{
		{clocks: 1, perClock: 32, samples: 125},
		{clocks: 1, perClock: 990, samples: 100},
		{clocks: 1, perClock: 32, samples: 125, grouped: true},
		{clocks: 4, perClock: 32, samples: 125},
		{clocks: 4, perClock: 32, samples: 125, grouped: true},
		{clocks: 16, perClock: 32, samples: 125},
		{clocks: 16, perClock: 32, samples: 125, grouped: true},
	} {
		b.Run(fmt.Sprintf(
			"clocks=%d/perClock=%d/samples=%d/grouped=%t",
			c.clocks,
			c.perClock,
			c.samples,
			c.grouped,
		), func(b *testing.B) {
			benchmarkCommit(b, c.clocks, c.perClock, c.samples, c.grouped)
		})
	}
}

func benchmarkCommit(b *testing.B, clocks, perClock, samples int, grouped bool) {
	b.Helper()
	db := openBenchDB(b, true, cesium.WithClockKeys((&clockLease{}).take))
	db.SetRecordedClocks(nil)
	groups := slices.Collect(
		slices.Chunk(benchRange(1, clocks*(1+perClock)), 1+perClock),
	)
	var writers []*cesium.Writer
	if grouped {
		cfg := cesium.WriterConfig{Types: map[cesium.ChannelKey]telem.DataType{}}
		for _, keys := range groups {
			cfg.Groups = append(cfg.Groups, cesium.Group{Keys: slices.Clone(keys[1:])})
			for _, key := range keys[1:] {
				cfg.Types[key] = telem.Float32T
			}
		}
		w := openBenchWriter(b, db, cfg)
		writers = append(writers, w)
		// A group picks its clock.
		for i, clock := range w.Clocks() {
			groups[i][0] = clock
		}
	} else {
		for _, keys := range groups {
			cfg := benchConfig(keys, telem.Float32T)
			writers = append(writers, openBenchWriter(b, db, cfg))
		}
	}
	keys := slices.Concat(groups...)
	perWriter := len(keys) / len(writers)
	data := floats(samples)
	start := telem.SecondTS
	b.ReportAllocs()
	for b.Loop() {
		// Write returns its frame to the caller, who may keep it, so each write gets
		// its own series slice and stamps.
		stamps := telem.NewSeries(benchStamps(samples, start, 1))
		series := make([]telem.Series, len(keys))
		for i := range series {
			series[i] = data
			if i%(1+perClock) == 0 {
				series[i] = stamps
			}
		}
		for i, w := range writers {
			lo, hi := i*perWriter, (i+1)*perWriter
			fr := telem.MultiFrame(keys[lo:hi], series[lo:hi])
			if _, _, err := w.Write(b.Context(), fr, nil); err != nil {
				b.Fatal(err)
			}
		}
		for _, w := range writers {
			if _, _, err := w.Commit(b.Context(), nil); err != nil {
				b.Fatal(err)
			}
		}
		start += telem.TimeStamp(samples)
	}
	b.StopTimer()
	closeWriters(b, writers...)
}

// BenchmarkCommitMoved writes one stamp and one sample of each channel of an adaptive
// group and commits them per iteration, after a pause moved another channel out of the
// group.
func BenchmarkCommitMoved(b *testing.B) {
	for _, channels := range []int{1, 100, 5000} {
		b.Run(fmt.Sprintf("channels=%d", channels), func(b *testing.B) {
			benchmarkCommitMoved(b, channels)
		})
	}
}

func benchmarkCommitMoved(b *testing.B, channels int) {
	b.Helper()
	db := openBenchDB(b, true, cesium.WithClockKeys((&clockLease{}).take))
	db.SetRecordedClocks(nil)
	// The first key is that of the clock, which the group picks.
	all := benchRange(1, 2+channels)
	types := benchTypes(all, telem.Float32T)
	delete(types, all[0])
	w := openBenchWriter(b, db, cesium.WriterConfig{
		Types:  types,
		Groups: []cesium.Group{{Keys: slices.Clone(all[1:]), Adaptive: true}},
	})
	all[0] = w.Clocks()[0]
	rest, data, start := all[:1+channels], floats(1), telem.SecondTS
	write := func(keys []cesium.ChannelKey) cesium.Frame {
		fr := benchFrame(keys, []telem.TimeStamp{start}, data)
		written, _, err := w.Write(b.Context(), fr, nil)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err = w.Commit(b.Context(), nil); err != nil {
			b.Fatal(err)
		}
		start++
		return written
	}
	for range 100 {
		write(rest)
		write(all)
	}
	if write(all).Get(all[1+channels]).Series[0].Clock == all[0] {
		b.Fatal("no pause moved the last channel to another clock")
	}
	b.ReportAllocs()
	for b.Loop() {
		write(rest)
	}
	b.StopTimer()
	closeWriters(b, w)
}

// BenchmarkCommitData writes and commits one frame of 125 float32 samples from a writer
// that does not write its clock, on stamps that a writer of the clock stores in the
// same iteration, outside the timer. The clock first holds sealed segments of earlier
// stamps.
func BenchmarkCommitData(b *testing.B) {
	for _, c := range []struct{ channels, sealed int }{
		{channels: 1},
		{channels: 32},
		{channels: 1, sealed: 10_000},
	} {
		b.Run(fmt.Sprintf("channels=%d/sealed=%d", c.channels, c.sealed), func(
			b *testing.B,
		) {
			benchmarkCommitData(b, c.channels, c.sealed)
		})
	}
}

func benchmarkCommitData(b *testing.B, channels, sealed int) {
	b.Helper()
	const samples = 125
	db := openBenchDB(b, true)
	keys := benchRange(1, 1+channels)
	cfg := benchConfig(keys, telem.Float32T)
	cfg.Channels = keys[:1]
	clock := openBenchWriter(b, db, cfg)
	start := telem.SecondTS
	for range sealed {
		// The span bound of a segment seals it at the second stamp.
		stamps := benchStamps(2, start, telem.TimeStamp(7*telem.Day))
		writeAndCommit(b, clock, benchFrame(keys[:1], stamps, telem.Series{}))
		start = stamps[1] + 1
	}
	// A sync of the data waits for durable stamps, so it syncs the clock.
	cfg.Channels, cfg.Start, cfg.SyncClock = keys[1:], start, clock.Sync
	data := openBenchWriter(b, db, cfg)
	values := slices.Repeat([]telem.Series{floats(samples)}, channels)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		stamps := benchStamps(samples, start, 1)
		writeAndCommit(b, clock, benchFrame(keys[:1], stamps, telem.Series{}))
		start += samples
		fr := telem.MultiFrame(keys[1:], slices.Clone(values))
		b.StartTimer()
		writeAndCommit(b, data, fr)
	}
	b.StopTimer()
	// The close of the clock syncs the stamps that the last commits of data need.
	closeWriters(b, clock, data)
}

// BenchmarkCommitParts commits 10 samples to 32 int64 channels per iteration while
// parts hold their older records. With ahead=true, a channel of its own holds stamps
// far after them, so the parts do too. With reopened=true, the database opened again
// after the parts, so its memory holds none of their records.
func BenchmarkCommitParts(b *testing.B) {
	for _, parts := range []int{0, 1, 10, 100} {
		for _, c := range []struct{ ahead, reopened bool }{
			{},
			{ahead: true},
			{ahead: true, reopened: true},
		} {
			if parts == 0 && c.ahead {
				continue
			}
			b.Run(fmt.Sprintf(
				"parts=%d/ahead=%t/reopened=%t",
				parts,
				c.ahead,
				c.reopened,
			), func(b *testing.B) {
				benchmarkCommitParts(b, parts, c.ahead, c.reopened)
			})
		}
	}
}

func benchmarkCommitParts(b *testing.B, parts int, ahead, reopened bool) {
	b.Helper()
	const samples = 10
	d := openDailyDB(b, telem.Byte)
	defer func() { d.end() }()
	keys, far := benchRange(1, 33), benchRange(1000, 2)
	for i := range parts {
		storeDays(b, d.db, keys, i*samples, samples)
		if ahead {
			storeDays(b, d.db, far, 1_000_000_000+i*samples, samples)
		}
		d.pass()
	}
	// A head parts the stretch before the last one, so the last switch has no stretch.
	if parts > 0 {
		d.pass()
	}
	if reopened {
		d.reopen()
	}
	cfg := benchConfig(keys, telem.Int64T)
	cfg.Start = telem.TimeStamp(parts*samples+10) * telem.SecondTS
	w := openBenchWriter(b, d.db, cfg)
	start, data := cfg.Start, telem.MakeSeries(telem.Int64T, samples)
	b.ReportAllocs()
	for b.Loop() {
		stamps := benchStamps(samples, start, telem.MicrosecondTS)
		writeAndCommit(b, w, benchFrame(keys, stamps, data))
		start += samples * telem.MicrosecondTS
	}
	b.StopTimer()
	closeWriters(b, w)
}
