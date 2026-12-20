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
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reused iterator seek", func() {
	const (
		idx  cesium.ChannelKey = 931
		data cesium.ChannelKey = 932
	)
	type result struct {
		moved  bool
		series int
	}
	DescribeTable("Should read all the data with Prev after a SeekGE past its end",
		func(ctx SpecContext, opts []cesium.Option, reused bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
			chs := []testutil.Channel{
				{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				{Key: data, Index: idx, DataType: telem.Int64T},
			}
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
					telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5),
				},
			), chs...)).To(Succeed())
			span := telem.TimeSpan(1e6) * telem.Second
			open := func() *cesium.Iterator {
				GinkgoHelper()
				return MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{data},
					Bounds:   telem.TimeRangeMax,
				}))
			}
			closed := func(iter *cesium.Iterator, moved bool) result {
				GinkgoHelper()
				r := result{moved: moved, series: len(iter.Value().Get(data).Series)}
				Expect(iter.Close()).To(Succeed())
				return r
			}
			want := result{moved: true, series: 1}
			first := open()
			Expect(first.SeekFirst(ctx)).To(BeTrue())
			Expect(closed(first, first.Next(ctx, span))).To(Equal(want))
			iter := open()
			if reused {
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, span)).To(BeTrue())
			}
			Expect(iter.SeekGE(ctx, 25*telem.SecondTS)).To(BeFalse())
			Expect(closed(iter, iter.Prev(ctx, span))).To(Equal(want))
		},
		Entry("on a fresh iterator on the old layout", nil, false),
		Entry("on a reused iterator on the old layout", nil, true),
		Entry("on a fresh iterator on the pointer log",
			[]cesium.Option{cesium.WithPointerLog()}, false),
		Entry("on a reused iterator on the pointer log",
			[]cesium.Option{cesium.WithPointerLog()}, true),
	)
})
