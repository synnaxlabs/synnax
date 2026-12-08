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
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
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
