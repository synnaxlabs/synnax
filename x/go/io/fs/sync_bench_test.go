// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/synnaxlabs/x/io/fs"
)

// BenchmarkSync writes one block to each of n files and then syncs them all at once.
// Each op is one such round. The metrics are of the time of each sync.
func BenchmarkSync(b *testing.B) {
	for _, n := range []int{1, 10, 50, 100} {
		b.Run(fmt.Sprintf("files=%d", n), func(b *testing.B) { benchSync(b, n) })
	}
}

func benchSync(b *testing.B, n int) {
	b.Helper()
	dir, err := fs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	files := make([]fs.File, n)
	for i := range files {
		files[i], err = dir.Open(strconv.Itoa(i), os.O_CREATE|os.O_RDWR)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() {
			if err := files[i].Close(); err != nil {
				b.Error(err)
			}
		})
	}
	var (
		block = make([]byte, 4096)
		took  = make([]time.Duration, 0, 1024*n)
		times = make([]time.Duration, n)
	)
	for b.Loop() {
		for _, f := range files {
			if _, err := f.Write(block); err != nil {
				b.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		for i, f := range files {
			wg.Go(func() {
				start := time.Now()
				if err := f.Sync(); err != nil {
					b.Error(err)
				}
				times[i] = time.Since(start)
			})
		}
		wg.Wait()
		took = append(took, times...)
	}
	slices.Sort(took)
	for _, p := range []int{50, 99, 100} {
		i := (len(took)*p+99)/100 - 1
		b.ReportMetric(float64(took[i].Microseconds()), fmt.Sprintf("p%d-µs", p))
	}
}
