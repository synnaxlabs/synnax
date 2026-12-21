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
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A channel with no index", func() {
	clock := channel.NewKey(7, 9)
	var (
		dist testutil.Node
		ch   channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{
				PointerLogEnabled: new(true),
				ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
					return []cesium.ChannelKey{uint32(clock)}, nil
				},
			},
		))
		dist = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		ch = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     "pressure",
			DataType: telem.Float64T,
		}}))[0]
		w := MustSucceed(dist.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(ch.Key())}}},
			Start:  telem.SecondTS,
			Types: cesiumtestutil.Types(
				cesiumtestutil.Channel{
					Key:      uint32(clock),
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{Key: uint32(ch.Key()), DataType: telem.Float64T},
			),
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(clock)}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{uint32(clock), uint32(ch.Key())},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3, 4),
				telem.NewSeriesV(1.0, 2.0, 3.0, 4.0),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	})
	// read returns the frame of one read of ch over all time with reduction.
	read := func(ctx SpecContext, reduction telem.Reduction) frame.Frame {
		GinkgoHelper()
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{ch.Key()},
			Bounds:    telem.TimeRangeMax,
			Reduction: reduction,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		return fr
	}

	It("Should read its series with the stamps of its clock", func(ctx SpecContext) {
		fr := read(ctx, telem.Reduction{})
		values := fr.Get(ch.Key()).Series
		Expect(values).To(HaveLen(1))
		Expect(values[0]).To(MatchSeriesData(telem.NewSeriesV(1.0, 2.0, 3.0, 4.0)))
		Expect(values[0].Clock).To(Equal(uint32(clock)))
		stamps := fr.Get(clock).Series
		Expect(stamps).To(HaveLen(1))
		Expect(stamps[0]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 2, 3, 4)))
		Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
	})

	It("Should read no stamps when the read takes it with no time", func(
		ctx SpecContext,
	) {
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:        channel.Keys{ch.Key()},
			UntimedKeys: channel.Keys{ch.Key()},
			Bounds:      telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		Expect(iter.Value().KeysSlice()).To(Equal([]channel.Key{ch.Key()}))
		Expect(iter.Close()).To(Succeed())
	})

	It("Should give a limited read of it the stamps of its reduced points", func(
		ctx SpecContext,
	) {
		fr := read(ctx, telem.Reduction{Variant: telem.LimitReduction{
			Aggregation: telem.AggregationDecimate,
			PointLimit:  2,
		}})
		values := fr.Get(ch.Key()).Series
		Expect(values).To(HaveLen(1))
		Expect(values[0].Multiple()).To(BeNumerically(">", 1))
		stamps := fr.Get(clock).Series
		Expect(stamps).To(HaveLen(1))
		Expect(stamps[0].Len()).To(Equal(values[0].Len()))
		Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
	})
})
