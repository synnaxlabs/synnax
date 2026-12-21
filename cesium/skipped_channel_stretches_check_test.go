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
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a frame over two stretches of the clock after a commit that "+
	"skipped a channel", func() {
	DescribeTable("Should commit every sample at its stamp",
		func(ctx SpecContext, skipped, first int) {
			var (
				idx  = GenerateChannelKey()
				keys = []cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()}
				db   = openDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
			)
			DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
			DeferCleanup(StartRun(db.Run))
			types := testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: keys[0], Index: idx, DataType: telem.Int64T},
				testutil.Channel{Key: keys[1], Index: idx, DataType: telem.Int64T},
			)
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
			stamp := func(seconds ...telem.TimeStamp) {
				GinkgoHelper()
				MustSucceed2(clock.Write(
					ctx,
					telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(seconds...)),
					nil,
				))
				MustSucceed2(clock.Commit(ctx, nil))
			}
			stamp(10, 11, 12)
			Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
			stamp(20, 21, 22)
			data := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{
					Index:     idx,
					Keys:      keys,
					SyncClock: clock.Sync,
				}},
				Start: 10 * telem.SecondTS,
				Types: types,
			}))
			write := func(values ...int64) {
				GinkgoHelper()
				MustSucceed2(data.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesV(values...), telem.NewSeriesV(values...),
				}), nil))
			}
			all := []int64{10, 11, 12, 20, 21, 22}
			write(all[:first]...)
			MustSucceed2(data.Commit(ctx, func(key cesium.ChannelKey) bool {
				return skipped >= 0 && key == keys[skipped]
			}))
			write(all[first:]...)
			MustSucceed2(data.Commit(ctx, nil))
			Expect(data.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			for _, key := range keys {
				var got []int64
				for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
					Get(key).Series {
					got = append(got, s.Unmarshal[int64]()...)
				}
				Expect(got).To(Equal(all))
			}
		},
		Entry("of none", -1, 1),
		Entry("of the first one", 0, 1),
		Entry("of the second one", 1, 1),
		Entry("of the first one, with one stamp of the stretch left", 0, 2),
		Entry("of the first one, at the end of the stretch", 0, 3),
	)
})
