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
	"math/rand/v2"
	"sync/atomic"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
)

// sensorSample returns sample i of a slow wave with noise, through a converter with
// steps of 0.0003.
func sensorSample(r *rand.Rand, i int) float32 {
	v := math.Sin(float64(i)/100_000) + r.NormFloat64()*0.03
	return float32(math.Round(v/0.0003) * 0.0003)
}

// storePacked stores a sealed clock of n stamps about 1 ms apart and a sensor in a new
// root, and returns the database and the stamps. The steps of a steady clock are equal,
// so it is stored as progressions. With packed, the sensor and an uneven clock are
// packed.
func storePacked(
	b *testing.B,
	n int,
	steady, packed bool,
) (*cesium.DB, []telem.TimeStamp) {
	b.Helper()
	gomega.RegisterTestingT(b)
	root := benchRoot(b, false)
	room := noRoom()
	if steady {
		// Only the first try, that of the clock, has room.
		var asked atomic.Bool
		room = cesium.WithRewriteRoom(func() telem.Size {
			if asked.Swap(true) {
				return 0
			}
			return math.MaxInt64
		})
	}
	db, end := openBench(b, root, atRate(fastRate), room)
	r := rand.New(rand.NewPCG(3, 4))
	stamps := benchStamps(n, telem.SecondTS, telem.MillisecondTS)
	if !steady {
		for i := range stamps {
			stamps[i] += telem.TimeStamp(r.IntN(200_000))
		}
	}
	data := packedSamples(n, func(i int) float32 { return sensorSample(r, i) })
	storeBench(b, db, benchKeys, stamps, data)
	sealAfter(b, db, benchKeys, stamps[n-1])
	if steady {
		awaitEncoded(b, root, benchKeys[0])
	}
	end()
	if packed {
		packSegments(root, benchKeys...)
	}
	db, end = openBench(b, root, noRoom())
	b.Cleanup(end)
	return db, stamps
}

// BenchmarkReadPacked reads a sensor and its clock, raw and packed: whole, in chunks of
// 100 samples, in windows of 10,000 samples and of one at random stamps, and with seeks
// to random stamps.
func BenchmarkReadPacked(b *testing.B) {
	const n = 1_000_000
	for _, clock := range []string{"steady", "uneven"} {
		for _, layout := range []string{"raw", "packed"} {
			b.Run(fmt.Sprintf("clock=%s/data=%s", clock, layout), func(b *testing.B) {
				db, stamps := storePacked(b, n, clock == "steady", layout == "packed")
				window := func(k int) func(*rand.Rand) func() {
					return func(r *rand.Rand) func() {
						return func() {
							at := r.IntN(n - k)
							tr := stamps[at].Range(stamps[at+k-1] + 1)
							fr, err := db.Read(b.Context(), tr, benchKeys[1])
							if err != nil {
								b.Error(err)
							} else if got := fr.Get(benchKeys[1]).Len(); got != int64(k) {
								b.Errorf("read %d samples, want %d", got, k)
							}
						}
					}
				}
				for _, op := range []struct {
					name  string
					start func(*rand.Rand) func()
				}{
					{"both", func(*rand.Rand) func() {
						return func() { readAll(b, db, benchKeys, 2*(n+1)) }
					}},
					{"data", func(*rand.Rand) func() {
						return func() { readAll(b, db, benchKeys[1:], n+1) }
					}},
					{"stream", func(*rand.Rand) func() {
						return func() {
							got, err := countSamples(b.Context(), db, cesium.IteratorConfig{
								Bounds:   stamps[0].Range(stamps[n-1] + 1),
								Channels: benchKeys,
							}, 100*telem.Millisecond)
							if err != nil {
								b.Error(err)
							} else if got != 2*n {
								b.Errorf("read %d samples, want %d", got, 2*n)
							}
						}
					}},
					{"window", window(10_000)},
					{"point", window(1)},
					{"seek", seekRandom(b, db, stamps)},
				} {
					for _, readers := range []int{1, 8} {
						b.Run(
							fmt.Sprintf("read=%s/readers=%d", op.name, readers),
							func(b *testing.B) { loopReaders(b, readers, op.start) },
						)
					}
				}
			})
		}
	}
}
