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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reduced read after a failed seek", func() {
	const (
		idx  cesium.ChannelKey = 941
		data cesium.ChannelKey = 942
		late cesium.ChannelKey = 943
	)
	// channels returns the sorted keys of the channels that fr holds samples of.
	channels := func(fr cesium.Frame) []cesium.ChannelKey {
		var keys []cesium.ChannelKey
		for k, s := range fr.Entries() {
			if s.Len() > 0 && !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		return keys
	}
	DescribeTable(
		"Should keep a channel that starts after a failed SeekLE in a reduced read",
		func(ctx SpecContext, opts []cesium.Option, reused bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
			stamps := make([]telem.TimeStamp, 12)
			values := make([]int64, 12)
			for i := range 12 {
				stamps[i] = telem.TimeStamp(10+i) * telem.SecondTS
				values[i] = int64(i)
			}
			Expect(write(
				ctx,
				db,
				10*telem.SecondTS,
				telem.MultiFrame(
					[]cesium.ChannelKey{idx, data, late},
					[]telem.Series{
						telem.NewSeries(stamps),
						telem.NewSeries(values),
						telem.NewSeries(values),
					},
				),
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				testutil.Channel{Key: late, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{late},
				nil,
				(10 * telem.SecondTS).Range(16*telem.SecondTS),
			)).To(Succeed())
			span := telem.TimeSpan(1e6) * telem.Second
			read := func(reduction telem.Reduction) cesium.Frame {
				GinkgoHelper()
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Channels:  []cesium.ChannelKey{late, data},
					Bounds:    telem.TimeRangeMax,
					Reduction: reduction,
				}))
				if reused {
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					Expect(iter.Next(ctx, span)).To(BeTrue())
				}
				Expect(iter.SeekLE(ctx, 10500*telem.MillisecondTS)).To(BeTrue())
				Expect(iter.Next(ctx, span)).To(BeTrue())
				fr := iter.Value()
				Expect(iter.Close()).To(Succeed())
				return fr
			}
			Expect(channels(read(telem.Reduction{}))).To(
				Equal([]cesium.ChannelKey{data, late}),
			)
			Expect(channels(read(telem.Reduction{Variant: telem.LimitReduction{
				PointLimit:  3,
				Aggregation: telem.AggregationAverage,
			}}))).To(Equal([]cesium.ChannelKey{data, late}))
		},
		Entry("on a fresh iterator on the old layout", nil, false),
		Entry("on a fresh iterator on the pointer log",
			[]cesium.Option{cesium.WithPointerLog()}, false),
		Entry("on a reused iterator on the pointer log",
			[]cesium.Option{cesium.WithPointerLog()}, true),
	)
})
