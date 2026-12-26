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
	"math"
	"path"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// durations collects times from many goroutines.
type durations struct {
	mu   sync.Mutex
	took []time.Duration
}

func (d *durations) add(took time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.took = append(d.took, took)
}

func (d *durations) reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.took = nil
}

// report reports the p50, p99, and p100 of d.
func (d *durations) report(b *testing.B, name string) {
	b.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.took) == 0 {
		b.Fatalf("no %s was timed", name)
	}
	slices.Sort(d.took)
	for _, p := range []int{50, 99, 100} {
		i := int(math.Ceil(float64(p)/100*float64(len(d.took)))) - 1
		b.ReportMetric(
			float64(d.took[i].Microseconds()),
			fmt.Sprintf("%s-p%d-µs", name, p),
		)
	}
}

// syncTimes holds the time of each file sync of a timedFS.
type syncTimes struct{ segment, log durations }

// timedFS times each file sync.
type timedFS struct {
	xfs.FS
	times *syncTimes
}

func (f timedFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	return timedFS{FS: sub, times: f.times}, err
}

func (f timedFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	times := &f.times.log
	if path.Ext(name) == ".seg" {
		times = &f.times.segment
	}
	return timedFile{File: file, times: times}, nil
}

type timedFile struct {
	xfs.File
	times *durations
}

func (f timedFile) Sync() error {
	start := time.Now()
	err := f.File.Sync()
	f.times.add(time.Since(start))
	return err
}

// BenchmarkConcurrentSync runs writers of an index and a data channel each in parallel
// on the OS file system. Each op is one write of 100 samples, a commit, and a sync on
// one of the writers. The commit metrics time the commit and the sync together, and the
// segment and log metrics each sync of a file of that kind.
func BenchmarkConcurrentSync(b *testing.B) {
	for _, writers := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("writers=%d", writers), func(b *testing.B) {
			benchmarkConcurrentSync(b, writers)
		})
	}
}

func benchmarkConcurrentSync(b *testing.B, writers int) {
	b.Helper()
	times := &syncTimes{}
	db, end := openBench(b, timedFS{FS: benchRoot(b, false), times: times})
	b.Cleanup(end)
	const samples = 100
	keys := benchRange(1, 2*writers)
	ws := make([]*cesium.Writer, writers)
	for i := range ws {
		cfg := benchConfig(keys[2*i:2*i+2], telem.Float32T)
		cfg.Start = telem.SecondTS
		// openBenchWriter also syncs in the background, which the syncs here replace.
		w, err := db.OpenWriter(b.Context(), cfg)
		if err != nil {
			b.Fatal(err)
		}
		ws[i] = w
	}
	var (
		commits durations
		wg      sync.WaitGroup
		next    atomic.Int64
	)
	// The open of the DB and its writers syncs files too.
	times.segment.reset()
	times.log.reset()
	b.ResetTimer()
	for i, w := range ws {
		wg.Go(func() {
			own, start := keys[2*i:2*i+2], telem.SecondTS
			for next.Add(1) <= int64(b.N) {
				fr := benchFrame(own, benchStamps(samples, start, 1), floats(samples))
				if _, _, err := w.Write(b.Context(), fr, nil); err != nil {
					b.Error(err)
					return
				}
				begin := time.Now()
				if _, _, err := w.Commit(b.Context(), nil); err != nil {
					b.Error(err)
					return
				}
				if err := w.Sync(b.Context()); err != nil {
					b.Error(err)
					return
				}
				commits.add(time.Since(begin))
				start += samples
			}
		})
	}
	wg.Wait()
	b.StopTimer()
	closeWriters(b, ws...)
	commits.report(b, "commit")
	times.segment.report(b, "segment")
	times.log.report(b, "log")
}
