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
	"math/rand/v2"
	"runtime"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a read beside the first write of its channels", func() {
	// The segments of many channels leave room for a seek between two of them.
	const channels, trials = 50, 400

	DescribeTable("Should give every channel of the write or none",
		func(
			ctx SpecContext,
			place func(*cesium.Iterator, context.Context),
			move func(*cesium.Iterator, context.Context, telem.TimeSpan) bool,
		) {
			var (
				db = mustOpenDBOnFS(ctx, fs.NewMem())
				r  = rand.New(rand.NewPCG(8253, 1))
				// took is how long the last write and its commit took. A seek starts at
				// a
				// random time of it.
				took         = time.Millisecond
				before, some int
			)
			for trial := range trials {
				var (
					index  = GenerateChannelKey()
					keys   = []cesium.ChannelKey{index}
					types  = make([]testutil.Channel, 0, channels+1)
					series = []telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)}
				)
				types = append(types, testutil.Channel{
					Key: index, IsIndex: true, DataType: telem.TimestampT,
				})
				for range channels {
					key := GenerateChannelKey()
					keys = append(keys, key)
					types = append(types, testutil.Channel{
						Key: key, Index: index, DataType: telem.Uint8T,
					})
					series = append(series, telem.NewSeriesV[uint8](1, 2, 3))
				}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    index,
					Start:    10 * telem.SecondTS,
					Types:    testutil.Types(types...),
				}))
				read := slices.Clone(keys)
				r.Shuffle(len(read), func(i, j int) {
					read[i], read[j] = read[j], read[i]
				})
				r.Shuffle(len(keys), func(i, j int) {
					keys[i], keys[j] = keys[j], keys[i]
					series[i], series[j] = series[j], series[i]
				})
				it := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Channels: read, Bounds: telem.TimeRangeMax,
				}))
				var (
					wait  = time.Duration(r.Float64() * 1.5 * float64(took))
					done  = make(chan error, 1)
					spent time.Duration
					start = time.Now()
				)
				go func() {
					_, _, err := w.Write(ctx, telem.MultiFrame(keys, series), nil)
					if err == nil {
						_, _, err = w.Commit(ctx, nil)
					}
					spent = time.Since(start)
					done <- err
				}()
				for time.Since(start) < wait {
					runtime.Gosched()
				}
				place(it, ctx)
				Eventually(done).Should(Receive(BeNil()))
				took = spent
				move(it, ctx, telem.TimeSpanMax)
				Expect(it.Error()).To(Succeed())
				given := 0
				for _, key := range keys {
					if it.Value().Get(key).Len() == 3 {
						given++
					}
				}
				Expect(given).To(
					Or(Equal(0), Equal(len(keys))),
					"trial %d: %d channels of %d, and %d stamps",
					trial, given, len(keys), it.Value().Get(index).Len(),
				)
				if given == 0 {
					before++
				} else {
					some++
				}
				it.SeekFirst(ctx)
				Expect(it.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
				for _, key := range keys {
					Expect(it.Value().Get(key).Len()).To(BeEquivalentTo(3))
				}
				Expect(it.Close()).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
			}
			GinkgoWriter.Printf("no channel %d times, all %d times\n", before, some)
			Expect(before).To(BeNumerically(">", trials/20))
			Expect(some).To(BeNumerically(">", trials/20))
		},
		Entry("in a seek", func(it *cesium.Iterator, ctx context.Context) {
			it.SeekFirst(ctx)
		}, (*cesium.Iterator).Next),
		Entry("in new bounds", func(it *cesium.Iterator, _ context.Context) {
			it.SetBounds(telem.TimeRange{Start: 1, End: 100 * telem.SecondTS})
		}, (*cesium.Iterator).Prev),
	)
})
