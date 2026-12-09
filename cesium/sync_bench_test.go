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
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
)

// BenchmarkCommitSync writes and commits 100 samples to an index and a data channel per
// iteration on the OS file system, on both layouts. With synced set, it also syncs the
// writer after each commit, so the difference is the cost of a durable commit.
func BenchmarkCommitSync(b *testing.B) {
	for _, layout := range []string{"old", "pointer_log"} {
		for _, synced := range []bool{false, true} {
			name := "layout=" + layout + "/synced=false"
			if synced {
				name = "layout=" + layout + "/synced=true"
			}
			b.Run(name, func(b *testing.B) {
				var opts []cesium.Option
				if layout == "pointer_log" {
					opts = append(opts, cesium.WithPointerLog())
				}
				benchmarkCommitSync(b, synced, opts...)
			})
		}
	}
}

func benchmarkCommitSync(b *testing.B, synced bool, opts ...cesium.Option) {
	b.Helper()
	db := openBenchDB(b, false, opts...)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	w := openBenchWriter(b, db, keys)
	b.ReportAllocs()
	start := telem.SecondTS
	for b.Loop() {
		if _, _, err := w.Write(b.Context(), benchFrame(keys, start), nil); err != nil {
			b.Fatal(err)
		}
		if _, _, err := w.Commit(b.Context(), nil); err != nil {
			b.Fatal(err)
		}
		if synced {
			if err := w.Sync(); err != nil {
				b.Fatal(err)
			}
		}
		start += benchFrameSamples
	}
	b.StopTimer()
	if err := w.Close(); err != nil {
		b.Error(err)
	}
}

// BenchmarkVisibleWrite writes 100 samples to an index and a data channel per op on the
// OS file system, on both layouts. With every=1 each write commits, as an auto commit
// does. With every=10 the writer commits once per 10 writes. disk-B/write is the size
// of
// the DB directory over the writes.
func BenchmarkVisibleWrite(b *testing.B) {
	for _, layout := range []string{"old", "pointer_log"} {
		for _, every := range []int{1, 10} {
			b.Run(fmt.Sprintf("layout=%s/every=%d", layout, every), func(b *testing.B) {
				var opts []cesium.Option
				if layout == "pointer_log" {
					opts = append(opts, cesium.WithPointerLog())
				}
				benchmarkVisibleWrite(b, every, opts...)
			})
		}
	}
}

func benchmarkVisibleWrite(b *testing.B, every int, opts ...cesium.Option) {
	b.Helper()
	dir := b.TempDir()
	db, err := cesium.Open(b.Context(), dir, opts...)
	if err != nil {
		b.Fatal(err)
	}
	stop := testutil.GoRun(b.Context(), db.Run)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	w := openBenchWriter(b, db, keys)
	b.ReportAllocs()
	start := telem.SecondTS
	n := 0
	for b.Loop() {
		if _, _, err := w.Write(b.Context(), benchFrame(keys, start), nil); err != nil {
			b.Fatal(err)
		}
		n++
		if n%every == 0 {
			if _, _, err := w.Commit(b.Context(), nil); err != nil {
				b.Fatal(err)
			}
		}
		start += benchFrameSamples
	}
	b.StopTimer()
	if _, _, err := w.Commit(b.Context(), nil); err != nil {
		b.Fatal(err)
	}
	if err := errors.Join(w.Close(), stop(), db.Close()); err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(dirSize(b, dir))/float64(n), "disk-B/write")
}

func dirSize(b *testing.B, dir string) int64 {
	b.Helper()
	var size int64
	if err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	return size
}

// BenchmarkConcurrentSync runs writers on their own index and data channel in parallel
// on the OS file system. Each op is one write of 100 samples, a commit, and a sync, on
// one of the writers. The latency metrics are of the commit and the sync.
func BenchmarkConcurrentSync(b *testing.B) {
	for _, layout := range []string{"old", "pointer_log"} {
		for _, writers := range []int{1, 10, 100} {
			b.Run(
				fmt.Sprintf("layout=%s/writers=%d", layout, writers),
				func(b *testing.B) {
					var opts []cesium.Option
					if layout == "pointer_log" {
						opts = append(opts, cesium.WithPointerLog())
					}
					benchmarkConcurrentSync(b, writers, opts...)
				},
			)
		}
	}
}

func benchmarkConcurrentSync(b *testing.B, writers int, opts ...cesium.Option) {
	b.Helper()
	db := openBenchDB(b, false, opts...)
	keys := createIndexedChannels(b, db, writers, 1)
	ws := make([]*cesium.Writer, writers)
	for i := range ws {
		ws[i] = openBenchWriter(b, db, keys[2*i:2*i+2])
	}
	var (
		mu        sync.Mutex
		latencies = make([]time.Duration, 0, b.N)
		wg        sync.WaitGroup
		next      atomic.Int64
	)
	b.ResetTimer()
	begin := time.Now()
	for i, w := range ws {
		wg.Go(func() {
			own := keys[2*i : 2*i+2]
			start := telem.SecondTS
			for next.Add(1) <= int64(b.N) {
				if _, _, err := w.Write(
					b.Context(),
					benchFrame(own, start),
					nil,
				); err != nil {
					b.Error(err)
					return
				}
				t := time.Now()
				if _, _, err := w.Commit(b.Context(), nil); err != nil {
					b.Error(err)
					return
				}
				if err := w.Sync(); err != nil {
					b.Error(err)
					return
				}
				d := time.Since(t)
				mu.Lock()
				latencies = append(latencies, d)
				mu.Unlock()
				start += benchFrameSamples
			}
		})
	}
	wg.Wait()
	elapsed := time.Since(begin)
	b.StopTimer()
	for _, w := range ws {
		if err := w.Close(); err != nil {
			b.Error(err)
		}
	}
	if len(latencies) == 0 {
		return
	}
	slices.Sort(latencies)
	b.ReportMetric(float64(latencies[len(latencies)/2].Microseconds()), "p50-µs")
	b.ReportMetric(float64(latencies[len(latencies)*99/100].Microseconds()), "p99-µs")
	b.ReportMetric(float64(latencies[len(latencies)-1].Microseconds()), "p100-µs")
	b.ReportMetric(float64(len(latencies))/elapsed.Seconds(), "commits/s")
}
