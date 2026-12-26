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
	"sync"
	"testing"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	ctestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
)

// BenchmarkWrite writes and commits 100 samples to an index and a data channel per
// iteration. With contended set, a second writer, opened with Inheriting, writes the
// same channels for the whole benchmark with every channel skipped, as the framer
// writes for a writer without control.
func BenchmarkWrite(b *testing.B) {
	for _, fsName := range []string{"mem", "os"} {
		for _, contended := range []bool{false, true} {
			name := "fs=" + fsName + "/single"
			if contended {
				name = "fs=" + fsName + "/contended"
			}
			b.Run(name, func(b *testing.B) {
				benchmarkWrite(b, fsName == "mem", contended)
			})
		}
	}
}

func benchmarkWrite(b *testing.B, mem, contended bool) {
	b.Helper()
	db := openBenchDB(b, mem)
	keys := []cesium.ChannelKey{1, 2}
	chs := benchChannels(keys)
	w := openBenchWriter(b, db, keys, chs...)
	stop := func() {}
	if contended {
		lw, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
			Channels:   keys,
			Clock:      keys[0],
			Start:      telem.SecondTS,
			Inheriting: true,
			Types:      ctestutil.Types(chs...),
		})
		if err != nil {
			b.Fatal(err)
		}
		stop = retryWrites(b, lw, keys)
		defer func() {
			if err := lw.Close(b.Context()); err != nil {
				b.Error(err)
			}
		}()
	}
	// Runs before the deferred close above, so a failed iteration stops the retry
	// goroutine before its writer closes.
	defer stop()
	b.ReportAllocs()
	start := telem.SecondTS
	for b.Loop() {
		if _, _, err := w.Write(b.Context(), benchFrame(keys, start), nil); err != nil {
			b.Fatal(err)
		}
		if _, _, err := w.Commit(b.Context(), nil); err != nil {
			b.Fatal(err)
		}
		start += benchFrameSamples
	}
	b.StopTimer()
	stop()
	if err := w.Close(b.Context()); err != nil {
		b.Error(err)
	}
}

// retryWrites writes the same frame to w with every channel skipped, in a loop until
// the returned function runs.
func retryWrites(b *testing.B, w *cesium.Writer, keys []cesium.ChannelKey) func() {
	b.Helper()
	var (
		wg   sync.WaitGroup
		done = make(chan struct{})
	)
	wg.Go(func() {
		f := benchFrame(keys, telem.SecondTS)
		skip := set.New(keys...)
		for {
			select {
			case <-done:
				return
			default:
			}
			if _, _, err := w.Write(b.Context(), f, skip.Contains); err != nil {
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

// serveSyncDue syncs each of writers each time its SyncDue channel fires, as the Core
// does, until the returned function or the end of the benchmark stops it. Without it,
// the work that only a Sync releases piles up. A writer that closes ends its sync with
// no error.
func serveSyncDue(b *testing.B, writers ...*cesium.Writer) (stop func()) {
	b.Helper()
	ctx, cancel := context.WithCancel(b.Context())
	var wg sync.WaitGroup
	for _, w := range writers {
		due := w.SyncDue()
		if due == nil {
			continue
		}
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-due:
					err := w.Sync(ctx)
					if err == nil {
						continue
					}
					if ctx.Err() == nil && !errors.Is(err, cesium.ErrWriterClosed) {
						b.Error(err)
					}
					return
				}
			}
		})
	}
	stop = sync.OnceFunc(func() {
		cancel()
		wg.Wait()
	})
	b.Cleanup(stop)
	return stop
}

// openBenchDB opens a DB with extra on an in-memory file system when mem is true, and
// in a temporary directory otherwise. A file system in extra takes the place of the
// one in memory. The DB runs until the benchmark ends, then closes.
func openBenchDB(b *testing.B, mem bool, extra ...cesium.Option) *cesium.DB {
	b.Helper()
	opts := []cesium.Option{cesium.WithInstrumentation(alamos.New("bench"))}
	dir := b.TempDir()
	if mem {
		dir = ""
		opts = append(opts, cesium.WithFS(fs.NewMem()))
	}
	db, err := cesium.Open(b.Context(), dir, append(opts, extra...)...)
	if err != nil {
		b.Fatal(err)
	}
	stop := testutil.GoRun(b.Context(), db.Run)
	b.Cleanup(func() {
		if err := errors.Join(stop(), db.Close(context.Background())); err != nil {
			b.Error(err)
		}
	})
	return db
}

// benchChannels returns an index channel keys[0] and a float32 data channel keys[1]
// that it indexes.
func benchChannels(keys []cesium.ChannelKey) []ctestutil.Channel {
	return withIndex(keys[0], keys[1], telem.Float32T)
}

const benchFrameSamples = 100

// benchFrame returns a frame of benchFrameSamples samples for the channels
// benchChannels returns, with timestamps from start.
func benchFrame(keys []cesium.ChannelKey, start telem.TimeStamp) cesium.Frame {
	ts := make([]telem.TimeStamp, benchFrameSamples)
	for i := range ts {
		ts[i] = start + telem.TimeStamp(i)
	}
	return telem.MultiFrame(keys, []telem.Series{
		telem.NewSeries(ts),
		telem.NewSeries(make([]float32, benchFrameSamples)),
	})
}

// openBenchWriter opens a writer of keys, whose clock is keys[0], with the data types
// of chs.
func openBenchWriter(
	b *testing.B,
	db *cesium.DB,
	keys []cesium.ChannelKey,
	chs ...ctestutil.Channel,
) *cesium.Writer {
	b.Helper()
	w, err := db.OpenWriter(b.Context(), cesium.WriterConfig{
		Channels: keys,
		Clock:    keys[0],
		Start:    telem.SecondTS,
		Types:    ctestutil.Types(chs...),
	})
	if err != nil {
		b.Fatal(err)
	}
	serveSyncDue(b, w)
	return w
}

// BenchmarkCommitDataOnly writes and commits benchFrameSamples samples per iteration
// through a writer of a data channel alone, after an index writer writes and commits
// their stamps.
func BenchmarkCommitDataOnly(b *testing.B) { benchCommitDataOnly(b, 0) }

// BenchmarkCommitDataOnlyAhead is BenchmarkCommitDataOnly with the data writer one
// sample ahead of the index at each commit, so each commit stores all but the last
// sample, and the next commit stores that sample.
func BenchmarkCommitDataOnlyAhead(b *testing.B) { benchCommitDataOnly(b, 1) }

// benchCommitDataOnly runs BenchmarkCommitDataOnly with the data writer ahead samples
// ahead of the index at each commit.
func benchCommitDataOnly(b *testing.B, ahead int) {
	b.Helper()
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	types := ctestutil.Types(benchChannels(keys)...)
	open := func(cfg cesium.WriterConfig) *cesium.Writer {
		b.Helper()
		cfg.Clock, cfg.Start, cfg.Types = keys[0], telem.SecondTS, types
		w, err := db.OpenWriter(b.Context(), cfg)
		if err != nil {
			b.Fatal(err)
		}
		serveSyncDue(b, w)
		return w
	}
	idx := open(cesium.WriterConfig{Channels: keys[:1]})
	// The data writer waits for durable stamps when it fills a segment, and this
	// goroutine also drives the index writer, so the data writer syncs it, as the
	// Core does.
	data := open(cesium.WriterConfig{Channels: keys[1:], SyncClock: idx.Sync})
	values := telem.NewSeries(make([]float32, benchFrameSamples))
	stamps := make([]telem.TimeStamp, benchFrameSamples)
	start := telem.SecondTS
	if ahead > 0 {
		if _, _, err := data.Write(
			b.Context(),
			telem.UnaryFrame(keys[1], telem.NewSeries(make([]float32, ahead))),
			nil,
		); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		for i := range stamps {
			stamps[i] = start + telem.TimeStamp(i)
		}
		fr := telem.UnaryFrame(keys[0], telem.NewSeries(stamps))
		if _, _, err := idx.Write(b.Context(), fr, nil); err != nil {
			b.Fatal(err)
		}
		if _, _, err := idx.Commit(b.Context(), nil); err != nil {
			b.Fatal(err)
		}
		if _, _, err := data.Write(
			b.Context(),
			telem.UnaryFrame(keys[1], values),
			nil,
		); err != nil {
			b.Fatal(err)
		}
		if _, _, err := data.Commit(b.Context(), nil); err != nil {
			b.Fatal(err)
		}
		start += benchFrameSamples
	}
	b.StopTimer()
	// The index closes first, so its sync makes the stamps of the data durable.
	if err := errors.Join(idx.Close(b.Context()), data.Close(b.Context())); err != nil {
		b.Error(err)
	}
}
