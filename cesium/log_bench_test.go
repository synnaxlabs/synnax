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
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
)

// BenchmarkCommitPointerLog writes one frame of float32 samples and commits it per
// iteration, on the pointer log layout and an in-memory file system, so the state of
// each commit is what it measures. A goroutine syncs the writer when its SyncDue fires.
func BenchmarkCommitPointerLog(b *testing.B) {
	for _, c := range []struct{ indexes, channels, samples int }{
		{indexes: 1, channels: 32, samples: 125},
		{indexes: 1, channels: 990, samples: 100},
	} {
		name := fmt.Sprintf(
			"indexes=%d/channels=%d/samples=%d",
			c.indexes,
			c.channels,
			c.samples,
		)
		b.Run(name, func(b *testing.B) {
			db := openBenchDB(b, true, cesium.WithPointerLog())
			benchmarkCommit(b, db, c.indexes, c.channels, c.samples, false)
		})
	}
}

// BenchmarkCommitGroupsPointerLog is BenchmarkCommitPointerLog on frames of several
// indexes, each written by one writer with a group for each index, or by one writer for
// each index.
func BenchmarkCommitGroupsPointerLog(b *testing.B) {
	for _, indexes := range []int{1, 4, 16} {
		for _, grouped := range []bool{false, true} {
			b.Run(fmt.Sprintf("indexes=%d/grouped=%t", indexes, grouped), func(
				b *testing.B,
			) {
				db := openBenchDB(b, true, cesium.WithPointerLog())
				benchmarkCommit(b, db, indexes, 32*indexes, 125, grouped)
			})
		}
	}
}

// BenchmarkCommitDataPointerLog writes one frame of float32 samples from a writer that
// does not write its clock, on stamps that a writer of the clock stores in the same
// iteration, and commits it, on the pointer log on an in-memory file system. The clock
// first holds sealed segments of earlier stamps. The write and commit of the clock are
// outside the timer. A goroutine for each writer syncs it inside the timer when its
// SyncDue fires, and a sync of data calls the SyncClock of its writer, which syncs the
// clock.
func BenchmarkCommitDataPointerLog(b *testing.B) {
	const samples = 125
	for _, c := range []struct{ channels, sealed int }{
		{channels: 1},
		{channels: 32},
		{channels: 1, sealed: 10_000},
	} {
		b.Run(fmt.Sprintf(
			"channels=%d/samples=%d/sealed=%d",
			c.channels,
			samples,
			c.sealed,
		), func(b *testing.B) {
			benchmarkCommitData(b, c.channels, samples, c.sealed, false)
		})
	}
}

// BenchmarkCommitEarlyDataPointerLog is BenchmarkCommitDataPointerLog on one channel,
// whose writer writes each frame one frame before its stamps, never or always.
func BenchmarkCommitEarlyDataPointerLog(b *testing.B) {
	b.Run("early=never", func(b *testing.B) {
		benchmarkCommitData(b, 1, 125, 0, false)
	})
	b.Run("early=always", func(b *testing.B) {
		benchmarkCommitData(b, 1, 125, 0, true)
	})
}

func benchmarkCommitData(b *testing.B, channels, samples, sealed int, early bool) {
	b.Helper()
	db := openBenchDB(b, true, cesium.WithPointerLog())
	keys := createIndexedChannels(b, db, 1, channels)
	clock := openBenchClock(b, db, keys[:1])
	start := sealClock(b, clock, keys[0], sealed)
	data, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Groups: []cesium.Group{{
			Index:     1,
			Keys:      keys[1:],
			SyncClock: clock.Sync,
		}},
		Start: start,
	})
	if err != nil {
		b.Fatal(err)
	}
	stop := serveSyncDue(b, []*cesium.Writer{clock, data})
	values := telem.NewSeries(make([]float32, samples))
	stamps := make([]telem.TimeStamp, samples)
	stamp := func() {
		for i := range stamps {
			stamps[i] = start + telem.TimeStamp(i)
		}
		writeAndCommit(b, clock, telem.UnaryFrame(keys[0], telem.NewSeries(stamps)))
		start += telem.TimeStamp(samples)
	}
	frame := func() cesium.Frame {
		series := make([]telem.Series, channels)
		for i := range series {
			series[i] = values
		}
		return telem.MultiFrame(keys[1:], series)
	}
	if early {
		stamp()
		writeAndCommit(b, data, frame())
		writeAndCommit(b, data, frame())
	}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		stamp()
		f := frame()
		b.StartTimer()
		writeAndCommit(b, data, f)
	}
	b.StopTimer()
	if early {
		stamp()
		if _, _, err = data.Commit(b.Context(), nil); err != nil {
			b.Error(err)
		}
	}
	stop()
	// The close of the clock syncs the stamps that the last commits of data need.
	for _, w := range []*cesium.Writer{clock, data} {
		if err := w.Close(b.Context()); err != nil {
			b.Error(err)
		}
	}
}

// sealClock writes n segments of the clock key through w from the first second, which
// the span bound of a segment seals at their second stamp, and returns the stamp after
// the last.
func sealClock(
	b *testing.B,
	w *cesium.Writer,
	key cesium.ChannelKey,
	n int,
) telem.TimeStamp {
	b.Helper()
	start := telem.SecondTS
	for range n {
		writeAndCommit(b, w, telem.UnaryFrame(
			key,
			telem.NewSeriesV(start, start.Add(7*telem.Day)),
		))
		start = start.Add(7*telem.Day + 1)
	}
	return start
}

// openBenchClock opens a writer of channels, timed by the first of the channels that
// createIndexedChannels makes, from the first second.
func openBenchClock(
	b *testing.B,
	db *cesium.DB,
	channels []cesium.ChannelKey,
) *cesium.Writer {
	b.Helper()
	w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Channels: channels,
		Clock:    1,
		Start:    telem.SecondTS,
	})
	if err != nil {
		b.Fatal(err)
	}
	return w
}

func writeAndCommit(b *testing.B, w *cesium.Writer, fr cesium.Frame) {
	b.Helper()
	if _, _, err := w.Write(b.Context(), fr, nil); err != nil {
		b.Fatal(err)
	}
	if _, _, err := w.Commit(b.Context(), nil); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkOpenPointerLog opens and closes a database on disk whose head names its
// first log, which holds frames of one commit each up to 1 MiB before the switch to the
// next log at three quarters of the file. So the recovery of the longest log that an
// open replays is what it measures.
func BenchmarkOpenPointerLog(b *testing.B) {
	mem := xfs.NewMem()
	const at = log.FileSize/4*3 - 1<<20
	commits := fillBenchLog(b, mem, at)
	dir := b.TempDir()
	disk, err := xfs.Default.Sub(dir)
	if err != nil {
		b.Fatal(err)
	}
	if err = xfs.CopyDir(mem, disk, ""); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		db, err := cesium.Open(b.Context(), dir, cesium.WithPointerLog())
		if err != nil {
			b.Fatal(err)
		}
		if err = db.Close(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(commits), "commits")
}

// fillBenchLog commits and syncs one stamp of an index channel at a time to a database
// in fsys until its first log holds data in the block at offset at, and returns the
// number of commits. It fails b when the database switched to its second log.
func fillBenchLog(b *testing.B, fsys xfs.FS, at int64) int {
	b.Helper()
	db, err := cesium.Open(
		b.Context(),
		"",
		cesium.WithFS(fsys),
		cesium.WithPointerLog(),
	)
	if err != nil {
		b.Fatal(err)
	}
	stop := testutil.GoRun(b.Context(), db.Run)
	keys := createIndexedChannels(b, db, 1, 0)
	w := openClockWriters(b, db, keys, 1, 0, false)[0]
	file, err := fsys.Open(log.Name(1), os.O_RDONLY)
	if err != nil {
		b.Fatal(err)
	}
	block := make([]byte, log.BlockSize)
	reached := func() bool {
		if _, err = file.ReadAt(block, at); err != nil {
			b.Fatal(err)
		}
		return slices.ContainsFunc(block, func(c byte) bool { return c != 0 })
	}
	i := 0
	for ; !reached(); i++ {
		if _, _, err = w.Write(b.Context(), telem.MultiFrame(
			keys,
			[]telem.Series{telem.NewSeriesV(telem.SecondTS + telem.TimeStamp(i))},
		), nil); err != nil {
			b.Fatal(err)
		}
		if _, _, err = w.Commit(b.Context(), nil); err != nil {
			b.Fatal(err)
		}
		if err = w.Sync(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
	if err = errors.Join(
		file.Close(),
		w.Close(b.Context()),
		stop(),
		db.Close(b.Context()),
	); err != nil {
		b.Fatal(err)
	}
	switched, err := fsys.Exists(checkpoint.Name(2))
	if err != nil {
		b.Fatal(err)
	}
	if switched {
		b.Fatal("the database switched to its second log")
	}
	return i
}

// openClockWriters opens one writer for each clock of keys, in which the keys of each
// index start at the index, or one writer with a group for each clock when grouped.
func openClockWriters(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	indexes, perIndex int,
	grouped bool,
) []*cesium.Writer {
	b.Helper()
	groups := make([]cesium.Group, indexes)
	for i := range groups {
		group := keys[i*(perIndex+1) : (i+1)*(perIndex+1)]
		groups[i] = cesium.Group{Index: group[0], Keys: group}
	}
	perWriter := 1
	if grouped {
		perWriter = indexes
	}
	writers := make([]*cesium.Writer, indexes/perWriter)
	for i := range writers {
		w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
			Groups: groups[i*perWriter : (i+1)*perWriter],
			Start:  telem.SecondTS,
		})
		if err != nil {
			b.Fatal(err)
		}
		writers[i] = w
	}
	return writers
}

func benchmarkCommit(
	b *testing.B,
	db *cesium.DB,
	indexes, channels, samples int,
	grouped bool,
) {
	b.Helper()
	perIndex := channels / indexes
	keys := createIndexedChannels(b, db, indexes, perIndex)
	writers := openClockWriters(b, db, keys, indexes, perIndex, grouped)
	perWriter := len(keys) / len(writers)
	data := telem.NewSeries(make([]float32, samples))
	stamps := make([]telem.TimeStamp, samples)
	start := telem.SecondTS
	stop := serveSyncDue(b, writers)
	b.ReportAllocs()
	for b.Loop() {
		for i := range stamps {
			stamps[i] = start + telem.TimeStamp(i)
		}
		// Write returns its frame to the caller, who may keep it, so each write gets
		// its own series slice and stamps.
		series := make([]telem.Series, len(keys))
		for i := range series {
			series[i] = data
		}
		time := telem.NewSeries(stamps)
		for i := 0; i < len(series); i += perIndex + 1 {
			series[i] = time
		}
		for i, w := range writers {
			lo, hi := i*perWriter, (i+1)*perWriter
			if _, _, err := w.Write(
				b.Context(),
				telem.MultiFrame(keys[lo:hi], series[lo:hi]),
				nil,
			); err != nil {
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
	stop()
	for _, w := range writers {
		if err := w.Close(b.Context()); err != nil {
			b.Error(err)
		}
	}
}

// serveSyncDue syncs each of writers in its own goroutine when its SyncDue fires, as
// the Core does, so a write never waits for a sync. The returned func stops the
// goroutines and waits for them.
func serveSyncDue(b *testing.B, writers []*cesium.Writer) func() {
	b.Helper()
	done := make(chan struct{})
	var wg sync.WaitGroup
	for _, w := range writers {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				case <-w.SyncDue():
					if err := w.Sync(b.Context()); err != nil {
						b.Error(err)
					}
				}
			}
		})
	}
	return func() {
		close(done)
		wg.Wait()
	}
}

// BenchmarkSeekPointerLog seeks iterators of a data channel on the pointer log to
// random stamps, from one reader per goroutine of RunParallel. Each seek loads the data
// channel and its clock. Run it with -cpu 8 for 8 readers.
func BenchmarkSeekPointerLog(b *testing.B) {
	const n = 100_000
	db := openBenchDB(b, true, cesium.WithPointerLog())
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
	}
	if err := write(b.Context(), db, stamps[0], telem.MultiFrame(
		keys,
		[]telem.Series{
			telem.NewSeriesV(stamps...),
			telem.NewSeriesV(make([]float32, n)...),
		},
	)); err != nil {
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
			if !iter.SeekGE(b.Context(), stamps[r.IntN(n)]) {
				b.Error("seek found no sample")
				break
			}
		}
		if err := iter.Close(); err != nil {
			b.Error(err)
		}
	})
}

// BenchmarkSeekPointerLogUnderWrite is BenchmarkSeekPointerLog with 8 readers while one
// writer commits a sample in a loop, so most seeks load a new state of the data channel
// and its clock. The allocations of the writer count too.
func BenchmarkSeekPointerLogUnderWrite(b *testing.B) {
	const (
		n       = 100_000
		readers = 8
	)
	db := openBenchDB(b, true, cesium.WithPointerLog())
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
	}
	if err := write(b.Context(), db, stamps[0], telem.MultiFrame(
		keys,
		[]telem.Series{
			telem.NewSeriesV(stamps...),
			telem.NewSeriesV(make([]float32, n)...),
		},
	)); err != nil {
		b.Fatal(err)
	}
	stop := commitInLoop(b, db, keys, stamps[n-1]+1)
	b.ReportAllocs()
	b.ResetTimer()
	var wg sync.WaitGroup
	for r := range readers {
		wg.Go(func() {
			iter, err := db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: keys[1:],
			})
			if err != nil {
				b.Error(err)
				return
			}
			rng := rand.New(rand.NewPCG(1, uint64(r)))
			for i := r; i < b.N; i += readers {
				if !iter.SeekGE(b.Context(), stamps[rng.IntN(n)]) {
					b.Error("seek found no sample")
					break
				}
			}
			if err := iter.Close(); err != nil {
				b.Error(err)
			}
		})
	}
	wg.Wait()
	b.StopTimer()
	if err := stop(); err != nil {
		b.Fatal(err)
	}
}

// commitInLoop writes and commits one sample of the channels that createBenchChannels
// creates, from stamp from on, in a loop until the returned function stops it.
func commitInLoop(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	from telem.TimeStamp,
) (stop func() error) {
	b.Helper()
	w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    from,
	})
	if err != nil {
		b.Fatal(err)
	}
	done, written := make(chan struct{}), make(chan error, 1)
	go func() {
		for stamp := from; ; stamp++ {
			select {
			case <-done:
				written <- w.Close(b.Context())
				return
			default:
			}
			_, _, err := w.Write(b.Context(), telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesV(stamp),
				telem.NewSeriesV[float32](0),
			}), nil)
			if err == nil {
				_, _, err = w.Commit(b.Context(), nil)
			}
			if err != nil {
				written <- errors.Join(err, w.Close(b.Context()))
				return
			}
		}
	}()
	return func() error {
		close(done)
		return <-written
	}
}

// BenchmarkCutPointerLog measures the delete of the end of one pointer of n samples on
// disk: a left cut, which places itself by the stamps of the clock, and the durable
// Tombstone. Each delete starts one sample before the last, so each cuts a pointer of
// about n samples.
func BenchmarkCutPointerLog(b *testing.B) {
	const (
		n     = 1 << 23
		chunk = 1 << 16
	)
	db := openBenchDB(b, false, cesium.WithPointerLog())
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    telem.SecondTS,
	})
	if err != nil {
		b.Fatal(err)
	}
	stamps := make([]telem.TimeStamp, chunk)
	values := make([]float32, chunk)
	for c := range n / chunk {
		for i := range stamps {
			stamps[i] = telem.TimeStamp(c*chunk+i+1) * telem.SecondTS
		}
		if _, _, err = w.Write(b.Context(), telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesV(stamps...),
			telem.NewSeriesV(values...),
		}), nil); err != nil {
			b.Fatal(err)
		}
	}
	if _, _, err = w.Commit(b.Context(), nil); err != nil {
		b.Fatal(err)
	}
	if err = w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		start := telem.TimeStamp(n-1-i%(n/2)) * telem.SecondTS
		if err = db.DeleteTimeRange(
			b.Context(),
			keys[1:],
			start.Range(telem.TimeStampMax),
		); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkCutVariablePointerLog is BenchmarkCutPointerLog on a string key, whose cut
// also finds the offset of its sample in a pointer of n strings of 20 bytes.
func BenchmarkCutVariablePointerLog(b *testing.B) {
	const (
		n     = 1 << 21
		chunk = 1 << 16
	)
	db := openBenchDB(b, false, cesium.WithPointerLog())
	keys := []cesium.ChannelKey{1, 2}
	if err := db.CreateChannel(
		b.Context(),
		cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: 2, Index: 1, DataType: telem.StringT},
	); err != nil {
		b.Fatal(err)
	}
	w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    telem.SecondTS,
	})
	if err != nil {
		b.Fatal(err)
	}
	stamps := make([]telem.TimeStamp, chunk)
	strs := make([]string, chunk)
	for c := range n / chunk {
		for i := range stamps {
			stamps[i] = telem.TimeStamp(c*chunk+i+1) * telem.SecondTS
			strs[i] = fmt.Sprintf("%020d", c*chunk+i)
		}
		if _, _, err = w.Write(b.Context(), telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesV(stamps...),
			telem.NewSeriesV(strs...),
		}), nil); err != nil {
			b.Fatal(err)
		}
	}
	if _, _, err = w.Commit(b.Context(), nil); err != nil {
		b.Fatal(err)
	}
	if err = w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		start := telem.TimeStamp(n-1-i%(n/2)) * telem.SecondTS
		if err = db.DeleteTimeRange(
			b.Context(),
			keys[1:],
			start.Range(telem.TimeStampMax),
		); err != nil {
			b.Fatal(err)
		}
	}
}
