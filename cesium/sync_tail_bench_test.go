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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// syncProbe records the time of each file sync, split by log and segment files, and
// the most syncs in flight at once.
type syncProbe struct {
	mu       sync.Mutex
	log, seg []time.Duration
	inFlight atomic.Int64
	maxIn    atomic.Int64
}

type probeFS struct {
	xfs.FS
	probe *syncProbe
	dir   string
}

func (p probeFS) Open(name string, flag int) (xfs.File, error) {
	f, err := p.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return probeFile{File: f, probe: p.probe, name: filepath.Join(p.dir, name)}, nil
}

func (p probeFS) Sub(name string) (xfs.FS, error) {
	sub, err := p.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return probeFS{FS: sub, probe: p.probe, dir: filepath.Join(p.dir, name)}, nil
}

type probeFile struct {
	xfs.File
	probe *syncProbe
	name  string
}

func (f probeFile) Sync() error {
	n := f.probe.inFlight.Add(1)
	for {
		m := f.probe.maxIn.Load()
		if n <= m || f.probe.maxIn.CompareAndSwap(m, n) {
			break
		}
	}
	start := time.Now()
	err := f.File.Sync()
	d := time.Since(start)
	f.probe.inFlight.Add(-1)
	f.probe.mu.Lock()
	if strings.Contains(f.name, "log") {
		f.probe.log = append(f.probe.log, d)
	} else {
		f.probe.seg = append(f.probe.seg, d)
	}
	f.probe.mu.Unlock()
	return err
}

func reportTail(b *testing.B, ds []time.Duration, unit string) {
	b.Helper()
	if len(ds) == 0 {
		return
	}
	slices.Sort(ds)
	b.ReportMetric(float64(ds[len(ds)/2].Microseconds()), unit+"-p50-µs")
	b.ReportMetric(float64(ds[len(ds)*99/100].Microseconds()), unit+"-p99-µs")
	b.ReportMetric(float64(ds[len(ds)-1].Microseconds()), unit+"-p100-µs")
}

// BenchmarkSyncTail runs the concurrent sync bench on the pointer log through a probe
// that times every file sync, to find what sets the tail of a durable commit.
func BenchmarkSyncTail(b *testing.B) {
	for _, writers := range []int{1, 10, 100} {
		b.Run(fmt.Sprintf("writers=%d", writers), func(b *testing.B) {
			probe := &syncProbe{}
			dir := b.TempDir()
			root, err := xfs.Default.Sub(dir)
			if err != nil {
				b.Fatal(err)
			}
			benchmarkConcurrentSync(
				b,
				writers,
				cesium.WithPointerLog(),
				cesium.WithFS(probeFS{FS: root, probe: probe}),
			)
			reportTail(b, probe.seg, "seg-sync")
			reportTail(b, probe.log, "log-sync")
			b.ReportMetric(float64(len(probe.seg))/float64(b.N), "seg-syncs/commit")
			b.ReportMetric(float64(len(probe.log))/float64(b.N), "log-syncs/commit")
			b.ReportMetric(float64(probe.maxIn.Load()), "max-in-flight")
		})
	}
}

// BenchmarkParallelFsync writes 4 KiB to each of n files and syncs them all at once, by
// File.Sync (F_FULLFSYNC on macOS) or by a plain fsync. It shows whether syncs of
// different files run in parallel or one after another on this OS and drive.
func BenchmarkParallelFsync(b *testing.B) {
	for _, mode := range []string{"file_sync", "fsync"} {
		for _, n := range []int{1, 10, 100} {
			b.Run(fmt.Sprintf("mode=%s/files=%d", mode, n), func(b *testing.B) {
				benchParallelFsync(b, n, mode == "fsync")
			})
		}
	}
}

func benchParallelFsync(b *testing.B, n int, plain bool) {
	b.Helper()
	dir := b.TempDir()
	files := make([]*os.File, n)
	for i := range files {
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("f%d", i)))
		if err != nil {
			b.Fatal(err)
		}
		files[i] = f
		b.Cleanup(func() {
			if err := f.Close(); err != nil {
				b.Error(err)
			}
		})
	}
	buf := make([]byte, 4096)
	var (
		mu    sync.Mutex
		each  = make([]time.Duration, 0, b.N*n)
		round = make([]time.Duration, 0, b.N)
	)
	b.ResetTimer()
	for range b.N {
		var wg sync.WaitGroup
		start := time.Now()
		for _, f := range files {
			wg.Go(func() {
				if _, err := f.Write(buf); err != nil {
					b.Error(err)
					return
				}
				t := time.Now()
				var err error
				if plain {
					err = syscall.Fsync(int(f.Fd()))
				} else {
					err = f.Sync()
				}
				if err != nil {
					b.Error(err)
					return
				}
				d := time.Since(t)
				mu.Lock()
				each = append(each, d)
				mu.Unlock()
			})
		}
		wg.Wait()
		round = append(round, time.Since(start))
	}
	b.StopTimer()
	reportTail(b, each, "sync")
	reportTail(b, round, "round")
}
