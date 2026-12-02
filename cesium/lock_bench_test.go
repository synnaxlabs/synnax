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
	"testing"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkOpenWriter opens and closes a writer on an index and a data channel.
func BenchmarkOpenWriter(b *testing.B) {
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	b.ReportAllocs()
	for b.Loop() {
		w := openBenchWriter(b, db, keys, control.AuthorityAbsolute)
		if err := w.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkCreateChannel creates data channels on an existing index in one call, in
// memory or on the OS file system.
func BenchmarkCreateChannel(b *testing.B) {
	for _, mem := range []bool{true, false} {
		for _, n := range []int{1, 1_000} {
			b.Run(fmt.Sprintf("mem=%v/channels=%d", mem, n), func(b *testing.B) {
				db := openBenchDB(b, mem)
				createBenchChannels(b, db, []cesium.ChannelKey{1, 2})
				channels := make([]cesium.Channel, n)
				key := cesium.ChannelKey(3)
				b.ReportAllocs()
				for b.Loop() {
					for i := range channels {
						channels[i] = cesium.Channel{
							Key:      key,
							Name:     "data",
							Index:    1,
							DataType: telem.Float32T,
						}
						key++
					}
					if err := db.CreateChannel(b.Context(), channels...); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkDeleteTimeRange deletes a frame of samples from an index and a data
// channel. Writing the frame is not timed.
func BenchmarkDeleteTimeRange(b *testing.B) {
	db := openBenchDB(b, true)
	keys := []cesium.ChannelKey{1, 2}
	createBenchChannels(b, db, keys)
	b.ReportAllocs()
	start := telem.SecondTS
	for range b.N {
		b.StopTimer()
		if err := db.Write(b.Context(), start, benchFrame(keys, start)); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err := db.DeleteTimeRange(
			b.Context(),
			keys,
			start.Range(start+benchFrameSamples),
		); err != nil {
			b.Fatal(err)
		}
		start += benchFrameSamples
	}
}
