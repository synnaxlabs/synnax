// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package deleter_test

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
		// records holds the records of the channels that the spec creates.
		records map[channel.Key]channel.Channel
	)
	// The storage writer takes clock for each group with no index, since no channel has
	// no index yet.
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
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		index := MustSucceed(node.CreateChannels(ctx, []channel.Channel{{
			Name:     "index",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}}))[0]
		data := MustSucceed(node.CreateChannels(ctx, []channel.Channel{
			{Name: "a", LocalIndex: index.LocalKey, DataType: telem.Float64T},
			{Name: "b", LocalIndex: index.LocalKey, DataType: telem.Float64T},
		}))
		a, b = data[0].Key(), data[1].Key()
		records = map[channel.Key]channel.Channel{a: data[0], b: data[1]}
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
	// resolve makes the deleter look up records in records, and fail the lookup of
	// clock with err when err is not nil.
	resolve := func(err error) {
		node.Framer.SetChannelResolver(
			resolver{records: records, clock: clock, err: err},
		)
	}
	// clockSize returns the size of the stamps of clock. It does not look at the users
	// of
	// clock, which go some time after the delete of their samples.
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

	It(
		"Should pass no clock with a record, and keep its stamps",
		func(ctx SpecContext) {
			records[clock] = channel.Channel{
				Leaseholder: clock.Lease(),
				LocalKey:    clock.LocalKey(),
				Name:        "clock",
				IsIndex:     true,
				DataType:    telem.TimestampT,
			}
			resolve(nil)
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

	It("Should delete nothing when the lookup of a clock fails", func(ctx SpecContext) {
		errLookup := errors.New("lookup failed")
		resolve(errLookup)
		Expect(node.Framer.DeleteTimeRange(ctx, channel.Keys{a}, telem.TimeRangeMax)).
			To(MatchError(errLookup))
		Expect(MustSucceed(node.Storage.TS.Read(
			ctx,
			telem.TimeRangeMax,
			uint32(a),
		)).Get(uint32(a)).Len()).To(Equal(int64(3)))
	})
})

// resolver gives the records of records, and fails a lookup of clock with err when err
// is not nil.
type resolver struct {
	records map[channel.Key]channel.Channel
	clock   channel.Key
	err     error
}

func (r resolver) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	found := make(map[channel.Key]channel.Channel, len(keys))
	for _, k := range keys {
		if k == r.clock && r.err != nil {
			return nil, r.err
		}
		if ch, ok := r.records[k]; ok {
			found[k] = ch
		}
	}
	return found, nil
}
