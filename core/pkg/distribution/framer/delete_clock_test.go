// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The end of a clock", func() {
	clock := channel.NewKey(7, 9)
	var (
		node testutil.Node
		a, b channel.Key
	)
	// The storage writer takes clock for its group.
	BeforeEach(func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{
				ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
					return []cesium.ChannelKey{uint32(clock)}, nil
				},
			},
		))
		store.TS.SetRecordedClocks(nil)
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		data := MustSucceed(node.CreateChannels(ctx, []channel.Channel{
			{Name: "a", DataType: telem.Float64T},
			{Name: "b", DataType: telem.Float64T},
		}))
		a, b = data[0].Key(), data[1].Key()
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(a), uint32(b)}}},
			Start:  telem.SecondTS,
			Types: cesiumtestutil.Types(
				cesiumtestutil.Channel{
					Key:      uint32(clock),
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{Key: uint32(a), DataType: telem.Float64T},
				cesiumtestutil.Channel{Key: uint32(b), DataType: telem.Float64T},
			),
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(clock)}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{uint32(clock), uint32(a), uint32(b)},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV(1.0, 2.0, 3.0),
				telem.NewSeriesV(1.0, 2.0, 3.0),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	})
	// clockSize returns the size of the stamps of clock. It does not look at the users
	// of clock, which go some time after the delete of their samples.
	clockSize := func() telem.Size {
		GinkgoHelper()
		for _, k := range MustSucceed(node.Storage.TS.Keys()) {
			if k.Key == uint32(clock) {
				return k.Size
			}
		}
		Fail("the DB lists no clock")
		return 0
	}
	stored := func() ([]uint32, error) {
		keys, err := node.Storage.TS.Keys()
		return lo.Map(
			keys,
			func(k cesium.StoredKey, _ int) uint32 { return k.Key },
		), err
	}

	It("Should keep the stamps that a kept channel uses, and end the clock with the "+
		"range delete of its last user", func(ctx SpecContext) {
		Expect(node.Framer.DeleteTimeRange(ctx, channel.Keys{a}, telem.TimeRangeMax)).
			To(Succeed())
		Expect(stored()).To(ContainElement(uint32(clock)))
		Expect(MustSucceed(node.Storage.TS.Read(
			ctx,
			telem.TimeRangeMax,
			uint32(b),
		)).Get(uint32(b)).Len()).To(Equal(int64(3)))
		Expect(node.Framer.DeleteTimeRange(ctx, channel.Keys{b}, telem.TimeRangeMax)).
			To(Succeed())
		Eventually(stored).ShouldNot(ContainElement(uint32(clock)))
	})

	It("Should delete each of several time ranges with its stamps, and nothing with "+
		"none", func(ctx SpecContext) {
		values := func(key channel.Key) []float64 {
			GinkgoHelper()
			series := MustSucceed(node.Storage.TS.Read(
				ctx,
				telem.TimeRangeMax,
				uint32(key),
			)).Get(uint32(key)).Series
			out := make([]float64, 0, len(series))
			for _, s := range series {
				out = append(out, s.Unmarshal[float64]()...)
			}
			return out
		}
		before := clockSize()
		Expect(node.Framer.DeleteTimeRange(ctx, channel.Keys{a, b})).To(Succeed())
		Expect(values(a)).To(Equal([]float64{1, 2, 3}))
		Expect(node.Framer.DeleteTimeRange(
			ctx,
			channel.Keys{a, b},
			telem.NewRangeSeconds(0, 1),
			telem.NewRangeSeconds(1, 2),
			telem.NewRangeSeconds(3, 4),
			telem.NewRangeSeconds(8, 9),
		)).To(Succeed())
		Expect(values(a)).To(Equal([]float64{2}))
		Expect(values(b)).To(Equal([]float64{2}))
		Expect(clockSize()).To(Equal(before / 3))
	})

	It(
		"Should keep the stamps of a clock that something holds",
		func(ctx SpecContext) {
			node.Framer.SetClocks(clocks{})
			before := clockSize()
			Expect(
				node.Framer.DeleteTimeRange(ctx, channel.Keys{a}, telem.TimeRangeMax),
			).
				To(Succeed())
			Expect(
				node.Framer.DeleteTimeRange(ctx, channel.Keys{b}, telem.TimeRangeMax),
			).
				To(Succeed())
			Expect(clockSize()).To(Equal(before))
		},
	)

	It("Should preview the stamps that the delete takes with its samples", func(
		ctx SpecContext,
	) {
		preview := func(keys ...channel.Key) telem.Size {
			GinkgoHelper()
			return MustSucceed(node.Framer.PreviewDelete(
				ctx, keys, []telem.TimeRange{telem.TimeRangeMax}, nil,
			)).Size
		}
		one := preview(a)
		Expect(one).To(BeNumerically(">=", 3*telem.Float64T.Density()))
		Expect(preview(a, b)).To(Equal(3 * one))
		node.Framer.SetClocks(clocks{})
		Expect(preview(a, b)).To(Equal(2 * one))
	})

	It("Should preview each time range alone, and its part inside others", func(
		ctx SpecContext,
	) {
		node.Framer.SetClocks(clocks{})
		all := []telem.TimeRange{telem.TimeRangeMax}
		whole := MustSucceed(node.Framer.PreviewDelete(ctx, channel.Keys{a}, all, all))
		Expect(whole.Inside).To(Equal([]telem.Size{whole.Size}))
		ends := MustSucceed(node.Framer.PreviewDelete(
			ctx,
			channel.Keys{a},
			[]telem.TimeRange{telem.NewRangeSeconds(1, 2), telem.NewRangeSeconds(3, 4)},
			[]telem.TimeRange{telem.NewRangeSeconds(3, 9), telem.NewRangeSeconds(2, 3)},
		))
		Expect(ends.Size).To(BeNumerically("~", 2*whole.Size/3, 2))
		Expect(ends.Inside[0]).To(BeNumerically("~", whole.Size/3, 2))
		Expect(ends.Inside[1]).To(BeZero())
		Expect(node.Framer.PreviewDelete(ctx, channel.Keys{a}, nil, all)).
			To(Equal(cesium.DeletePreview{Inside: []telem.Size{0}}))
	})

	It("Should measure the stamps that a delete takes with its samples", func(
		ctx SpecContext,
	) {
		measure := func(keys ...channel.Key) telem.Size {
			GinkgoHelper()
			return MustSucceed(node.Framer.DeletableUsage(
				ctx, keys, telem.TimeRangeMax,
			)).TimeRanges[0]
		}
		one := measure(a)
		Expect(one).To(BeNumerically(">=", 3*telem.Float64T.Density()))
		Expect(measure(a, b)).To(Equal(3 * one))
		node.Framer.SetClocks(clocks{})
		Expect(measure(a, b)).To(Equal(2 * one))
		errLookup := errors.New("lookup failed")
		node.Framer.SetClocks(clocks{err: errLookup})
		Expect(node.Framer.DeletableUsage(
			ctx, channel.Keys{a}, telem.TimeRangeMax,
		)).Error().To(MatchError(errLookup))
	})

	It("Should not preview a delete that cannot find its clocks or channels", func(
		ctx SpecContext,
	) {
		all := []telem.TimeRange{telem.TimeRangeMax}
		missing := channel.NewKey(1, 999_999)
		Expect(node.Framer.PreviewDelete(ctx, channel.Keys{missing}, all, nil)).
			Error().To(MatchError(cesium.ErrChannelNotFound))
		errLookup := errors.New("lookup failed")
		node.Framer.SetClocks(clocks{err: errLookup})
		Expect(node.Framer.PreviewDelete(ctx, channel.Keys{a}, all, nil)).
			Error().To(MatchError(errLookup))
	})

	It("Should refuse a delete with no clocks configured", func(ctx SpecContext) {
		node.Framer.SetClocks(nil)
		Expect(node.Framer.DeleteTimeRange(ctx, channel.Keys{a}, telem.TimeRangeMax)).
			To(MatchError("cannot delete a time range: SetClocks was not called"))
	})

	It("Should delete nothing when the lookup of a clock fails", func(ctx SpecContext) {
		errLookup := errors.New("lookup failed")
		node.Framer.SetClocks(clocks{err: errLookup})
		Expect(node.Framer.DeleteTimeRange(ctx, channel.Keys{a}, telem.TimeRangeMax)).
			To(MatchError(errLookup))
		Expect(MustSucceed(node.Storage.TS.Read(
			ctx,
			telem.TimeRangeMax,
			uint32(a),
		)).Get(uint32(a)).Len()).To(Equal(int64(3)))
	})
})

// clocks holds every clock, and fails each lookup with err when err is not nil.
type clocks struct{ err error }

func (c clocks) Unheld(
	context.Context,
	[]cesium.ChannelKey,
) ([]cesium.ChannelKey, error) {
	return nil, c.err
}
