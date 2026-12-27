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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A group with no index continues the clock of its channels' kept data, unless the
// channel service records that clock as a channel that can hold stamps of its own.
var _ = Describe("Recorded clocks", func() {
	fresh := distchannel.NewKey(7, 9)
	var node testutil.Node
	BeforeEach(func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{
				TSFS: xfs.NewMem(),
				ClockKeys: func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
					keys := make([]cesium.ChannelKey, n)
					for i := range keys {
						keys[i] = uint32(fresh)
					}
					return keys, nil
				},
			},
		))
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
	})
	// create creates an index channel and a data channel on it in one transaction.
	create := func(ctx context.Context, svc *channel.Service) (index, data channel.Key) {
		GinkgoHelper()
		ix := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
		}
		d := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			if err := w.Create(ctx, &ix); err != nil {
				return err
			}
			return w.Create(ctx, &d)
		})).To(Succeed())
		return ix.Key(), d.Key()
	}
	write := func(ctx SpecContext, index, data channel.Key) {
		GinkgoHelper()
		writeTimed(ctx, node.Storage.TS, index, data, telem.SecondTS)
	}

	It("Should record an index channel that a create commits", func(ctx SpecContext) {
		svc := openService(ctx, node)
		index, data := create(ctx, svc)
		write(ctx, index, data)
		Expect(clockOf(ctx, node.Storage.TS, data)).To(Equal(fresh))
	})

	It(
		"Should record the index channels in the table when it opens",
		func(ctx SpecContext) {
			cfg, _ := serviceConfig(ctx, node, node.DB)
			svc := MustSucceed(channel.OpenService(ctx, cfg))
			index, data := create(ctx, svc)
			Expect(svc.Close()).To(Succeed())
			write(ctx, index, data)
			node.Storage.TS.SetRecordedClocks(nil)
			StartRun(MustOpen(channel.OpenService(ctx, cfg)).Run)
			Expect(clockOf(ctx, node.Storage.TS, data)).To(Equal(fresh))
		},
	)

	It(
		"Should record both index channels of two concurrent creates",
		func(ctx SpecContext) {
			svc := openService(ctx, node)
			var (
				wg      sync.WaitGroup
				indexes [2]channel.Key
				data    [2]channel.Key
			)
			for i := range indexes {
				wg.Go(func() {
					defer GinkgoRecover()
					indexes[i], data[i] = create(ctx, svc)
				})
			}
			wg.Wait()
			for i := range indexes {
				write(ctx, indexes[i], data[i])
				Expect(clockOf(ctx, node.Storage.TS, data[i])).To(Equal(fresh))
			}
		},
	)

	Describe("a channel of timestamps that is no index", func() {
		var (
			svc        *channel.Service
			kept, data channel.Key
		)
		// plain creates a channel with no index channel.
		plain := func(ctx context.Context, dt telem.DataType) channel.Key {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: dt,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch.Key()
		}
		BeforeEach(func(ctx SpecContext) {
			svc = openService(ctx, node)
			kept, data = plain(ctx, telem.TimestampT), plain(ctx, telem.Float64T)
			write(ctx, kept, data)
			Expect(gorp.WrapWriter[channel.Key, *channel.RetiredClock](node.DB).
				Set(ctx, &channel.RetiredClock{
					Key: kept, Users: channel.Keys{data},
				})).To(Succeed())
		})
		// retype makes kept a channel of int64 and creates one of timestamps, which
		// makes the service read the table again.
		retype := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeDataType(ctx, kept, telem.Int64T)
			})).To(Succeed())
			plain(ctx, telem.TimestampT)
		}

		It("Should record one that a create commits", func(ctx SpecContext) {
			Expect(clockOf(ctx, node.Storage.TS, data)).To(Equal(fresh))
		})

		It("Should record one that changes its data type", func(ctx SpecContext) {
			retype(ctx)
			Expect(clockOf(ctx, node.Storage.TS, data)).To(Equal(fresh))
		})

		DescribeTable("Should leave the stamps of its channels at a delete", func(
			ctx SpecContext, change func(SpecContext),
		) {
			change(ctx)
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, kept, false)
			})).To(Succeed())
			Eventually(func() []channel.PendingDrop {
				return pendingDrops(ctx, node.DB)
			}).Should(BeEmpty())
			read := MustSucceed(
				node.Storage.TS.Read(ctx, telem.TimeRangeMax, uint32(data)),
			)
			Expect(read.Len()).To(Equal(int64(3)))
		},
			Entry("of one of timestamps", func(SpecContext) {}),
			Entry("of one with a changed data type", retype),
		)
	})

	It(
		"Should stop recording an index channel that a delete takes",
		func(ctx SpecContext) {
			svc := openService(ctx, node)
			index, data := create(ctx, svc)
			_, other := create(ctx, svc)
			write(ctx, index, other)
			Expect(clockOf(ctx, node.Storage.TS, other)).To(Equal(fresh))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.Delete(ctx, data, false); err != nil {
					return err
				}
				return w.Delete(ctx, index, false)
			})).To(Succeed())
			Expect(clockOf(ctx, node.Storage.TS, other)).To(Equal(index))
		},
	)
})
