// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// An upgraded database holds clocks that have a channel record, so a read can request
// one by its key.
var _ = Describe("Read of a clock that has a record", func() {
	var (
		dist        testutil.Node
		clock, data channel.Key
		text        channel.Key
	)
	// write writes stamps to clock and the values of each of keys at them.
	write := func(
		ctx context.Context,
		stamps telem.Series,
		keys channel.Keys,
		values ...telem.Series,
	) {
		GinkgoHelper()
		all := append(channel.Keys{clock}, keys...).Uint32()
		types := map[cesium.ChannelKey]telem.DataType{
			uint32(clock): telem.TimestampT,
			uint32(data):  telem.Float32T,
			uint32(text):  telem.StringT,
		}
		w := MustSucceed(dist.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Index: uint32(clock), Keys: all}},
			Start:  stamps.ValueAt[telem.TimeStamp](0),
			Types:  types,
		}))
		MustSucceed2(w.Write(
			ctx,
			telem.MultiFrame(all, append([]telem.Series{stamps}, values...)),
			nil,
		))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		dist = testutil.NewNode(ctx)
		chs := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{
			{Name: "recorded_clock", DataType: telem.TimestampT},
			{Name: "recorded_data", DataType: telem.Float32T},
			{Name: "recorded_text", DataType: telem.StringT},
		}))
		clock, data, text = chs[0].Key(), chs[1].Key(), chs[2].Key()
		dist.Storage.TS.SetRecordedClocks([]cesium.ChannelKey{uint32(clock)})
	})

	It("Should send each stamp of the clock once beside a key that it times", func(
		ctx SpecContext,
	) {
		write(ctx, telem.NewSeriesSecondsTSV(5, 6, 7), nil)
		write(
			ctx,
			telem.NewSeriesSecondsTSV(10, 11, 12),
			channel.Keys{data},
			telem.NewSeriesV[float32](1, 2, 3),
		)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{clock, data},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 3,
		}))
		var fr frame.Frame
		Expect(iter.SeekFirst()).To(BeTrue())
		for iter.Next(iterator.AutoSpan) {
			fr = fr.Extend(iter.Value())
		}
		Expect(iter.Close()).To(Succeed())
		Expect(DataOf(fr.Get(clock))).To(Equal(
			telem.NewSeriesSecondsTSV(5, 6, 7, 10, 11, 12).Data,
		))
		Expect(DataOf(fr.Get(data))).To(Equal(telem.NewSeriesV[float32](1, 2, 3).Data))
	})

	It("Should send the clock at the alignments of each series that it times in a "+
		"read of a fixed span", func(ctx SpecContext) {
		write(
			ctx,
			telem.NewSeriesSecondsTSV(10, 11, 12),
			channel.Keys{data},
			telem.NewSeriesV[float32](1, 2, 3),
		)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{clock, data},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		var timed int
		for iter.Next(2 * telem.Second) {
			fr := iter.Value()
			for _, s := range fr.Get(data).Series {
				timeOf(fr, s)
				timed++
			}
		}
		Expect(iter.Close()).To(Succeed())
		Expect(timed).To(Equal(2))
	})

	It("Should send only the reduced stamps of the clock beside a raw key", func(
		ctx SpecContext,
	) {
		seconds, values := make([]int64, 100), make([]string, 100)
		for i := range seconds {
			seconds[i], values[i] = int64(1+i), "v"
		}
		write(
			ctx,
			secondStamps(seconds...),
			channel.Keys{text},
			telem.NewSeries(values),
		)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{text, clock},
			Bounds: telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.LimitReduction{
				Aggregation: telem.AggregationMinMax,
				PointLimit:  10,
			}},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		Expect(fr.Get(text).Series).To(HaveLen(1))
		Expect(fr.Get(text).Series[0].Multiple()).To(Equal(uint32(1)))
		Expect(fr.Get(clock).Series).To(HaveLen(1))
		Expect(fr.Get(clock).Series[0]).To(MatchSeriesData(
			secondStamps(1, 20, 21, 40, 41, 60, 61, 80, 81, 100),
		))
	})
})
