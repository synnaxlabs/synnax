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
	"sync/atomic"
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkReadParallel reads an index and a data channel of a million samples on the
// default layout, from 1 and from 8 readers at once. A full read iterates every sample.
// A window read reads 1,000 samples of the data channel from a random stamp.
func BenchmarkReadParallel(b *testing.B) {
	for _, op := range []string{"full", "window"} {
		for _, readers := range []int{1, 8} {
			b.Run(fmt.Sprintf("op=%s/readers=%d", op, readers), func(b *testing.B) {
				readParallel(b, op, readers)
			})
		}
	}
}

func readParallel(b *testing.B, op string, readers int) {
	b.Helper()
	const (
		n      = 1_000_000
		window = 1_000
	)
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	stamps := writeBenchData(b, db, keys, n, 0, false)
	read := func(r *rand.Rand) {
		if op == "full" {
			if got := readAll(b, db, keys); got != 2*n {
				b.Errorf("read %d samples, want %d", got, 2*n)
			}
			return
		}
		i := r.IntN(n - window)
		tr := telem.TimeRange{Start: stamps[i], End: stamps[i+window]}
		fr, err := db.Read(b.Context(), tr, keys[1])
		if err != nil {
			b.Error(err)
			return
		}
		if got := fr.Get(keys[1]).Len(); got != window {
			b.Errorf("read %d samples at %d, want %d", got, stamps[i], window)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	if readers == 1 {
		r := rand.New(rand.NewPCG(1, 2))
		for b.Loop() {
			read(r)
		}
		return
	}
	procs := runtime.GOMAXPROCS(0)
	b.SetParallelism((readers + procs - 1) / procs)
	var seed atomic.Uint64
	b.RunParallel(func(pb *testing.PB) {
		r := rand.New(rand.NewPCG(seed.Add(1), 2))
		for pb.Next() {
			read(r)
		}
	})
}
