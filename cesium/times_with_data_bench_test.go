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
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkTimesWithData reads every time range of a data channel that holds the given
// number of recordings, an hour apart.
func BenchmarkTimesWithData(b *testing.B) {
	for _, recordings := range []int{1_000, 10_000} {
		b.Run(fmt.Sprintf("recordings=%d", recordings), func(b *testing.B) {
			db := openBenchDB(b, true)
			keys := []cesium.ChannelKey{1, 2}
			w := openBenchWriter(b, db, keys, benchChannels(keys)...)
			for i := range recordings {
				start := telem.SecondTS.Add(telem.TimeSpan(i) * telem.Hour)
				writeAndCommit(b, w, benchFrame(keys, start))
				if _, err := w.EndDomain(b.Context(), nil); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				got, err := db.TimesWithData(b.Context(), keys[1], telem.TimeRangeMax)
				if err != nil {
					b.Fatal(err)
				}
				if len(got) != recordings {
					b.Fatalf("read %d time ranges, want %d", len(got), recordings)
				}
			}
			b.StopTimer()
			if err := w.Close(b.Context()); err != nil {
				b.Fatal(err)
			}
		})
	}
}
