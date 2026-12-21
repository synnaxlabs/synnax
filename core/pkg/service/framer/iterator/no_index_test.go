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
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A channel with no index", func() {
	const count = 100
	clock := distchannel.NewKey(7, 9)
	var (
		iteratorSvc *iterator.Service
		creator     calctestutil.Creator
		sensor      channel.Channel
		values      []float32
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
		node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		var channelSvc *channel.Service
		iteratorSvc, channelSvc, creator.Calculation = openServices(ctx, node)
		creator.DB, creator.Channel = node.DB, channelSvc
		sensor = channel.Channel{Name: "no_index_sensor", DataType: telem.Float32T}
		channeltestutil.Create(ctx, node.DB, channelSvc, &sensor)
		stamps := make([]telem.TimeStamp, count)
		values = make([]float32, count)
		for i := range count {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			values[i] = float32(i + 1)
		}
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(sensor.Key())}}},
			Start:  telem.SecondTS,
			Types: cesiumtestutil.Types(
				cesiumtestutil.Channel{
					Key:      uint32(clock),
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{
					Key:      uint32(sensor.Key()),
					DataType: telem.Float32T,
				},
			),
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(clock)}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{uint32(clock), uint32(sensor.Key())},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	})
	// readAll reads cfg in Next calls of span until none is left, and returns the
	// frames of the read in one frame.
	readAll := func(
		ctx SpecContext,
		cfg iterator.Config,
		span telem.TimeSpan,
	) framer.Frame {
		GinkgoHelper()
		iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
		var fr framer.Frame
		Expect(iter.SeekFirst()).To(BeTrue())
		for iter.Next(span) {
			fr = fr.Extend(iter.Value())
		}
		Expect(iter.Close()).To(Succeed())
		return fr
	}
	// doubled creates a calculation that doubles the sensor.
	doubled := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "doubled_no_index_sensor",
			DataType:   telem.Float32T,
			Expression: "return no_index_sensor * 2",
		}))
	}
	// twice returns each value of values times 2.
	twice := func() []float32 {
		out := make([]float32, len(values))
		for i, v := range values {
			out[i] = 2 * v
		}
		return out
	}

	It("Should read its series with the stamps of its clock", func(ctx SpecContext) {
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{sensor.Key()},
			Bounds: telem.TimeRangeMax,
		}, telem.TimeSpanMax)
		Expect(
			merged(fr.Get(sensor.Key()).Series).Unmarshal[float32](),
		).To(Equal(values))
		stamps := fr.TimeOf(sensor.Key())
		Expect(stamps.Len()).To(Equal(int64(count)))
		Expect(stamps.Series[0].ValueAt[telem.TimeStamp](0)).To(Equal(telem.SecondTS))
	})

	It("Should run a calculation on its history", func(ctx SpecContext) {
		calc := doubled(ctx)
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{calc.Key()},
			Bounds: telem.TimeRangeMax,
		}, telem.TimeSpanMax)
		Expect(
			merged(fr.Get(calc.Key()).Series).Unmarshal[float32](),
		).To(Equal(twice()))
		stamps := fr.TimeOf(calc.Key())
		Expect(stamps.Len()).To(Equal(int64(count)))
		Expect(stamps.Series[0].Clock).To(Equal(uint32(clock)))
		Expect(stamps.Series[0].ValueAt[telem.TimeStamp](0)).To(Equal(telem.SecondTS))
	})

	It("Should pace a calculation on its history in chunks", func(ctx SpecContext) {
		calc := doubled(ctx)
		fr := readAll(ctx, iterator.Config{
			Keys:      channel.Keys{calc.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 7,
		}, iterator.AutoSpan)
		Expect(len(fr.Get(calc.Key()).Series)).To(BeNumerically(">", 1))
		Expect(
			merged(fr.Get(calc.Key()).Series).Unmarshal[float32](),
		).To(Equal(twice()))
	})

	It("Should reduce it beside a calculation in a limited read", func(
		ctx SpecContext,
	) {
		calc := doubled(ctx)
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{sensor.Key(), calc.Key()},
			Bounds: telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.LimitReduction{
				Aggregation: telem.AggregationMinMax,
				PointLimit:  10,
			}},
		}, telem.TimeSpanMax)
		reduced := fr.Get(sensor.Key())
		Expect(reduced.Len()).To(BeNumerically("<", count))
		Expect(reduced.Series[0].Multiple()).To(BeNumerically(">", 1))
		Expect(fr.TimeOf(sensor.Key()).Len()).To(Equal(reduced.Len()))
		Expect(fr.Get(calc.Key()).Len()).To(BeNumerically("<", count))
	})
})
