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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the end of a clock that has a channel record", func() {
	It(
		"Should keep the clock when the delete of its last user ends it",
		func(ctx SpecContext) {
			clock := distchannel.NewKey(7, 9)
			store := DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(),
				storage.LayerConfig{
					PointerLogEnabled: new(true),
					ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
						return []cesium.ChannelKey{uint32(clock)}, nil
					},
				},
			))
			node := testutil.NewNode(
				ctx,
				distribution.LayerConfig{Storage: store.Layer},
			)
			cfg, _ := serviceConfig(ctx, node, node.DB)
			svc := MustSucceed(channel.OpenService(ctx, cfg))
			ix := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			data := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.Create(ctx, &ix); err != nil {
					return err
				}
				data.LocalIndex = ix.LocalKey
				return w.Create(ctx, &data)
			})).To(Succeed())
			d := uint32(data.Key())
			w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{d}}},
				Start:  1 * telem.SecondTS,
				Types: cesiumtestutil.Types(
					cesiumtestutil.Channel{
						Key:      uint32(clock),
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					cesiumtestutil.Channel{Key: d, DataType: telem.Float64T},
				),
			}))
			Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(clock)}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{uint32(clock), d},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float64](1, 2, 3),
				},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(MustSucceed(node.Storage.TS.Clocks(
				ctx,
				[]cesium.ChannelKey{d},
				telem.TimeRange{},
			))).To(Equal([]cesium.ChannelKey{uint32(clock)}))
			record := channel.Channel{
				Name:        channeltestutil.UniqueChannelName(),
				Leaseholder: clock.Lease(),
				LocalKey:    clock.LocalKey(),
				DataType:    telem.TimestampT,
				IsIndex:     true,
			}
			Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
				Entry(&record).
				Exec(ctx, node.DB)).To(Succeed())
			stopRun := StartRun(svc.Run)
			DeferCleanup(func() {
				stopRun()
				Expect(svc.Close()).To(Succeed())
			})
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, data.Key(), false)
			})).To(Succeed())
			Eventually(func(g Gomega) {
				var found []channel.PendingDrop
				g.Expect(gorp.BindValues(
					gorp.NewRetrieve[uuid.UUID, *channel.PendingDrop](),
					&found,
				).Exec(ctx, node.DB)).To(Succeed())
				g.Expect(found).To(BeEmpty())
				g.Expect(node.Storage.TS.Keys()).
					ToNot(ContainElement(HaveField("Key", d)))
			}).Should(Succeed())
			// The clock keeps its stamps with no user left.
			Expect(MustSucceed(node.Storage.TS.Keys())).To(ContainElement(
				SatisfyAll(
					HaveField("Key", uint32(clock)),
					HaveField("Deleted", false),
					HaveField("Users", BeEmpty()),
					HaveField("Size", BeNumerically(">", 0)),
				),
			))
		},
	)
})
