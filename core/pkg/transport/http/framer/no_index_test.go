// Copyright 2026 Synnax Labs, Inc.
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
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("An export of a channel with no index", func() {
	clock := distchannel.NewKey(7, 9)
	var (
		node testutil.Node
		ch   svcchannel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		suiteDB, suiteChannel, suiteFramer := db, channelSvc, framerSvc
		suiteCreator, suiteAPIChannel := creator, apiChannelSvc
		DeferCleanup(func() {
			db, channelSvc, framerSvc = suiteDB, suiteChannel, suiteFramer
			creator, apiChannelSvc = suiteCreator, suiteAPIChannel
		})
		st := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{
				PointerLogEnabled: new(true),
				ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
					return []cesium.ChannelKey{uint32(clock)}, nil
				},
			},
		))
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: st.Layer})
		openServices(ctx, node)
		ch = svcchannel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(ch.Key())}}},
			Start:  2 * telem.SecondTS,
			Types: cesiumtestutil.Types(
				cesiumtestutil.Channel{
					Key:      uint32(clock),
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{Key: uint32(ch.Key()), DataType: telem.Float32T},
			),
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(clock)}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{uint32(clock), uint32(ch.Key())},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(2, 4),
				telem.NewSeriesV[float32](20, 40),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should write a CSV row for each stamp of its clock", func(ctx SpecContext) {
		res := response(
			[]svcchannel.Channel{ch},
			nil,
			svcframer.IteratorConfig{},
		)
		Expect(string(MustSucceed(encode(ctx, csvEncoder, res)))).To(Equal(fmt.Sprintf(
			"time,%s\n2000000000,20\n4000000000,40\n",
			ch.Name,
		)))
	})

	It("Should merge its CSV rows with the rows of an indexed channel", func(
		ctx SpecContext,
	) {
		index, indexed := createIndexed(ctx, telem.Float32T)
		write(
			ctx,
			index,
			telem.NewSeriesSecondsTSV(1, 3),
			indexed,
			telem.NewSeriesV[float32](10, 30),
		)
		res := response(
			append(slices.Clone(indexed), ch),
			[]svcchannel.Channel{index},
			svcframer.IteratorConfig{},
		)
		Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).To(Equal([]string{
			"1000000000,10,",
			"2000000000,,20",
			"3000000000,30,",
			"4000000000,,40",
		}))
	})

	It("Should write the newest CSV rows of a latest read", func(ctx SpecContext) {
		res := response([]svcchannel.Channel{ch}, nil, svcframer.IteratorConfig{})
		res.Latest = 1
		Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).
			To(Equal([]string{"4000000000,40"}))
	})

	It("Should write its samples and the stamps of its clock to TDMS", func(
		ctx SpecContext,
	) {
		res := response([]svcchannel.Channel{ch}, nil, svcframer.IteratorConfig{})
		segments := parseTDMS(MustSucceed(encode(ctx, tdmsEncoder, res)))
		Expect(tdmsChannelData(segments, tdmsPath(tdmsTime, ch.Name)).data).
			To(Equal(telem.NewSeriesV[float32](20, 40).Data))
		Expect(decodeTDMSTimeStamps(
			tdmsChannelData(segments, tdmsPath(tdmsTime, tdmsTime)),
		)).To(Equal([]telem.TimeStamp{2 * telem.SecondTS, 4 * telem.SecondTS}))
	})
})
