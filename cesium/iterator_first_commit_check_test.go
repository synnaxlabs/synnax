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
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a read beside the first commit of its channels", func() {
	// The lookups of many channels leave the commit room between two of them.
	const channels, trials = 200, 300

	DescribeTable("Should give every channel of the commit or none",
		func(ctx SpecContext, move func(*cesium.Iterator, SpecContext)) {
			db := mustOpenDBOnFS(ctx, fs.NewMem())
			for trial := range trials {
				var (
					index = GenerateChannelKey()
					keys  = []cesium.ChannelKey{index}
					types = []testutil.Channel{{
						Key: index, IsIndex: true, DataType: telem.TimestampT,
					}}
					series = []telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)}
				)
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
				it := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Channels: keys, Bounds: telem.TimeRangeMax,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
				var (
					start     = make(chan struct{})
					committed = make(chan error, 1)
				)
				go func() {
					<-start
					_, _, err := w.Commit(ctx, nil)
					committed <- err
				}()
				close(start)
				for given := 0; given == 0; {
					move(it, ctx)
					if it.Next(ctx, telem.TimeSpanMax) {
						for _, key := range keys {
							if it.Value().Get(key).Len() == 3 {
								given++
							}
						}
						Expect(it.Value().Get(index).Len()).
							To(BeEquivalentTo(3), "trial %d: data with no clock", trial)
						Expect(given).To(Equal(len(keys)), "trial %d", trial)
					}
					Expect(it.Error()).To(Succeed())
				}
				Eventually(committed).Should(Receive(BeNil()))
				Expect(it.Close()).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
			}
		},
		Entry("after a seek", func(it *cesium.Iterator, ctx SpecContext) {
			it.SeekFirst(ctx)
		}),
		Entry("after new bounds", func(it *cesium.Iterator, _ SpecContext) {
			it.SetBounds(telem.TimeRangeMax)
		}),
	)
})
