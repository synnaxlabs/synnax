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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the close of a promised commit in a region that another "+
	"writer shares", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should commit only the samples that the clock stamps",
				func(ctx SpecContext, stampedFirst, closes bool) {
					db := mustOpenDBOnFS(ctx, makeFS())
					index, data := GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, index, data, telem.Int64T)
					readData := func(tr telem.TimeRange) []int64 {
						GinkgoHelper()
						series := MustSucceed(db.Read(ctx, tr, data)).Get(data).Series
						values := make([]int64, 0, len(series))
						for _, s := range series {
							values = append(values, s.Unmarshal[int64]()...)
						}
						return values
					}
					open := func(key cesium.ChannelKey) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{key},
							Clock:    index,
							Start:    10 * telem.SecondTS,
						}))
					}
					clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{index},
						Clock:    index,
						Start:    10 * telem.SecondTS,
					}))
					stampClock := func(stamps ...telem.TimeStamp) {
						GinkgoHelper()
						MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
							index,
							telem.NewSeriesV(stamps...),
						), nil))
						MustSucceed2(clock.Commit(ctx, nil))
					}
					By("Promising a commit of one sample that the clock does not stamp")
					w := open(data)
					MustSucceed2(w.Write(ctx, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](1),
					), nil))
					MustSucceed2(w.Commit(ctx, nil))
					By("Writing two samples of another writer in the same region")
					v := open(data)
					MustSucceed2(v.Write(ctx, telem.UnaryFrame(
						data,
						telem.NewSeriesV[int64](2, 3),
					), nil))
					if stampedFirst {
						stampClock(
							10*telem.SecondTS,
							11*telem.SecondTS,
							12*telem.SecondTS,
						)
					} else {
						stampClock(10 * telem.SecondTS)
					}
					if closes {
						By("Closing the writer of the promised commit")
						Expect(w.Close(ctx)).To(Succeed())
					} else {
						By("Committing the writer of the promised commit again")
						MustSucceed2(w.Commit(ctx, nil))
					}
					if !stampedFirst {
						By(
							"Reading the samples before the clock stamps the other writer",
						)
						Expect(readData(telem.TimeRangeMax)).To(
							Equal([]int64{1}),
							"the close stored samples that no stamp covers",
						)
						stampClock(11*telem.SecondTS, 12*telem.SecondTS)
					}
					MustSucceed2(v.Commit(ctx, nil))
					Expect(v.Close(ctx)).To(Succeed())
					if !closes {
						Expect(w.Close(ctx)).To(Succeed())
					}
					Expect(clock.Close(ctx)).To(Succeed())
					By("Reading each sample at its own stamp")
					for i, value := range []int64{1, 2, 3} {
						start := telem.TimeStamp(10+i) * telem.SecondTS
						Expect(readData(start.Range(start+telem.SecondTS))).To(
							Equal([]int64{value}),
							"the sample read at %v",
							start,
						)
					}
					Expect(readData(telem.TimeRangeMax)).To(Equal([]int64{1, 2, 3}))
				},
				Entry("a close after the clock stamps the other writer", true, true),
				Entry("a close before the clock stamps the other writer", false, true),
				Entry("a commit after the clock stamps the other writer", true, false),
				Entry(
					"a commit before the clock stamps the other writer",
					false,
					false,
				),
			)
		})
	}
})
