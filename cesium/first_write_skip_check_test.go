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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the domain of a data channel that the first writes of a "+
	"writer of data alone skip", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				mu      sync.Mutex
				reports []error
			)
			DescribeTable(
				"Should start the domain of the channel at the stamp of the first "+
					"write that holds it",
				func(
					ctx SpecContext,
					skipFirst bool,
					skippedWrites int,
					stamps int,
					held bool,
					want [][]int64,
				) {
					mu.Lock()
					reports = nil
					mu.Unlock()
					db := mustOpenDBOnFS(ctx, openFS(), cesium.WithErrorHandler(
						func(err error) {
							mu.Lock()
							defer mu.Unlock()
							reports = append(reports, err)
						},
					))
					idx, a, b := GenerateChannelKey(), GenerateChannelKey(),
						GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{Key: a, Index: idx, DataType: telem.Int64T},
						cesium.Channel{Key: b, Index: idx, DataType: telem.Int64T},
					)).To(Succeed())
					seconds := make([]telem.TimeStamp, stamps)
					for i := range seconds {
						seconds[i] = telem.TimeStamp(10 + i)
					}
					Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
						idx,
						telem.NewSeriesSecondsTSV(seconds...),
					))).To(Succeed())
					skipped, other := b, a
					if skipFirst {
						skipped, other = a, b
					}
					open := func(keys ...cesium.ChannelKey) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels:         keys,
							Clock:            idx,
							Start:            10 * telem.SecondTS,
							EnableAutoCommit: new(false),
						}))
					}
					var holder *cesium.Writer
					if held {
						holder = open(skipped)
					}
					w := open(a, b)
					for v := range int64(3) {
						fr := telem.MultiFrame(
							[]cesium.ChannelKey{a, b},
							[]telem.Series{
								telem.NewSeriesV(v + 1),
								telem.NewSeriesV(v + 1),
							},
						)
						if int(v) >= skippedWrites {
							mustWrite(ctx, w, fr)
							continue
						}
						_, didSkip := MustSucceed2(w.Write(
							ctx,
							fr,
							func(k cesium.ChannelKey) bool { return k == skipped },
						))
						Expect(didSkip).To(BeTrue())
						if holder != nil && int(v) == skippedWrites-1 {
							Expect(holder.Close(ctx)).To(Succeed())
						}
					}
					Expect(mustCommit(ctx, w)).To(Equal(12*telem.SecondTS + 1))
					Expect(w.Close(ctx)).To(Succeed())
					bySecond := func(key cesium.ChannelKey) [][]int64 {
						GinkgoHelper()
						out := make([][]int64, 0, 3)
						for s := range 3 {
							series := MustSucceed(db.Read(
								ctx,
								telem.NewRangeSeconds(10+s, 11+s),
								key,
							)).Get(key)
							vals := []int64{}
							for _, sr := range series.Series {
								vals = append(vals, sr.Unmarshal[int64]()...)
							}
							out = append(out, vals)
						}
						return out
					}
					mu.Lock()
					got := reports
					mu.Unlock()
					Expect(got).To(BeEmpty())
					Expect(bySecond(other)).To(Equal([][]int64{{1}, {2}, {3}}))
					Expect(bySecond(skipped)).To(Equal(want))
				},
				Entry(
					"when the first write skips the first series of the frame",
					true, 1, 3, false,
					[][]int64{{}, {2}, {3}},
				),
				Entry(
					"when the first write skips the last series of the frame",
					false, 1, 3, false,
					[][]int64{{}, {2}, {3}},
				),
				Entry(
					"when the first write skips the last series and the index stamps a "+
						"later sample",
					false,
					1,
					5,
					false,
					[][]int64{{}, {2}, {3}},
				),
				Entry(
					"when the first two writes skip the channel",
					false, 2, 3, false,
					[][]int64{{}, {}, {3}},
				),
				Entry(
					"when another writer held the channel and wrote nothing",
					false, 1, 3, true,
					[][]int64{{}, {2}, {3}},
				),
			)
		})
	}
})
