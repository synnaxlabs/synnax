// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Stored samples", func() {
	var (
		node testutil.Node
		svc  *channel.Service
		data channel.Channel
	)
	// write commits series to data at timestamps, in the type of series.
	write := func(ctx SpecContext, timestamps, series telem.Series) {
		GinkgoHelper()
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(data.Key())}}},
			Types: map[cesium.ChannelKey]telem.DataType{
				uint32(data.Key()): series.DataType,
			},
			Start: timestamps.ValueAt[telem.TimeStamp](0),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{w.Clocks()[0], uint32(data.Key())},
			[]telem.Series{timestamps, series},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		svc = openService(ctx, node)
		data = channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float32T,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
	})

	It("Should return the types of the stored samples of a channel in a time range",
		func(ctx SpecContext) {
			write(ctx, telem.NewSeriesSecondsTSV(1, 2), telem.NewSeriesV[float32](1, 2))
			write(ctx, telem.NewSeriesSecondsTSV(3, 4), telem.NewSeriesV("a", "b"))
			Expect(svc.DataTypes(ctx, data.Key(), telem.TimeRangeMax)).
				To(Equal([]telem.DataType{telem.Float32T, telem.StringT}))
			Expect(svc.DataTypes(
				ctx,
				data.Key(),
				(3 * telem.SecondTS).Range(5*telem.SecondTS),
			)).To(Equal([]telem.DataType{telem.StringT}))
		},
	)

	It("Should return the time ranges of the stored samples of a channel", func(
		ctx SpecContext,
	) {
		const s = telem.SecondTS
		Expect(svc.TimesWithData(ctx, data.Key(), telem.TimeRangeMax)).To(BeEmpty())
		write(ctx, telem.NewSeriesSecondsTSV(1, 2), telem.NewSeriesV[float32](1, 2))
		write(ctx, telem.NewSeriesSecondsTSV(5, 6), telem.NewSeriesV[float32](3, 4))
		Expect(svc.TimesWithData(ctx, data.Key(), (2 * s).Range(10*s))).To(
			Equal([]telem.TimeRange{(2 * s).Range(2*s + 1), (5 * s).Range(6*s + 1)}),
		)
	})

	It("Should return no types for a channel with no stored samples", func(
		ctx SpecContext,
	) {
		Expect(svc.DataTypes(ctx, data.Key(), telem.TimeRangeMax)).To(BeEmpty())
	})
})
