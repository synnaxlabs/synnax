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
	"testing"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
)

// BenchmarkRollLatency measures each auto-commit Write of a live writer on the OS file
// system on the default layout, once a millisecond for one second per iteration. With
// roll=true the file size cap holds 50 writes of each channel, so about one write in
// 50 fills a file and starts the next one, and the p99 falls on those writes. With
// roll=false no file fills. It reports the p50, p99, and max of the times of the
// Writes, and their count.
func BenchmarkRollLatency(b *testing.B) {
	for _, shape := range []latencyShape{
		{name: "1ch-1kHz", channels: 1, samples: 1},
		{name: "32ch-25kHz", channels: 32, samples: 25},
	} {
		for _, roll := range []bool{false, true} {
			b.Run(
				fmt.Sprintf("shape=%s/roll=%t", shape.name, roll),
				func(b *testing.B) { benchmarkRollLatency(b, shape, roll) },
			)
		}
	}
}

func benchmarkRollLatency(b *testing.B, shape latencyShape, roll bool) {
	b.Helper()
	root, err := xfs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	opts := []cesium.Option{
		cesium.WithFS(root),
		cesium.WithInstrumentation(alamos.New("bench")),
	}
	if roll {
		size := telem.Size(50 * shape.samples * 8)
		opts = append(opts, cesium.WithFileSizeCap(size))
	}
	db, err := cesium.Open(b.Context(), "", opts...)
	if err != nil {
		b.Fatal(err)
	}
	stop := testutil.GoRun(b.Context(), db.Run)
	b.Cleanup(func() {
		if err := errors.Join(stop(), db.Close(context.Background())); err != nil {
			b.Error(err)
		}
	})
	l := (&compactBench{b: b, db: db}).openLive(shape)
	took := make([]time.Duration, 0, b.N)
	b.ResetTimer()
	for range b.N {
		run := l.run()
		time.Sleep(time.Second)
		took = append(took, run()...)
	}
	b.StopTimer()
	if err := l.w.Close(b.Context()); err != nil {
		b.Fatal(err)
	}
	reportLatency(b, took)
}
