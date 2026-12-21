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
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Purge", func() {
	var (
		node                  testutil.Node
		index, data, recorded channel.Key
	)
	key := func(local distchannel.LocalKey) channel.Key {
		return distchannel.NewKey(node.Identity.HostKey, local)
	}
	// store creates the channel ch in storage alone.
	store := func(ctx SpecContext, ch cesium.Channel) {
		GinkgoHelper()
		Expect(node.Storage.TS.CreateChannel(ctx, ch)).To(Succeed())
	}
	keptKeys := func(ctx SpecContext) []channel.Key {
		GinkgoHelper()
		kept := MustSucceed(channel.KeptData(ctx, node.DB, node.Storage.TS))
		return lo.Map(kept, func(k cesium.StoredKey, _ int) channel.Key {
			return channel.Key(k.Key)
		})
	}
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		index, data = key(900), key(901)
		store(ctx, cesium.Channel{
			Key:      uint32(index),
			IsIndex:  true,
			DataType: telem.TimestampT,
		})
		store(ctx, cesium.Channel{
			Key:      uint32(data),
			Index:    uint32(index),
			DataType: telem.Float64T,
		})
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{uint32(index), uint32(data)},
			Clock:    uint32(index),
			Start:    telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{uint32(index), uint32(data)},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV(1.0, 2.0, 3.0),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		cfg, _ := serviceConfig(ctx, node, node.DB)
		svc := MustSucceed(channel.OpenService(ctx, cfg))
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		recorded = ch.Key()
		Expect(svc.Close()).To(Succeed())
	})

	It("Should list the data that no channel record or pending drop names, with "+
		"its bytes", func(ctx SpecContext) {
		pending := key(920)
		store(ctx, cesium.Channel{
			Key:      uint32(pending),
			IsIndex:  true,
			DataType: telem.TimestampT,
		})
		Expect(gorp.WrapWriter[uuid.UUID, *channel.PendingDrop](node.DB).Set(
			ctx,
			&channel.PendingDrop{Key: uuid.New(), Keys: []channel.Key{pending}},
		)).To(Succeed())
		kept := MustSucceed(channel.KeptData(ctx, node.DB, node.Storage.TS))
		Expect(lo.Map(kept, func(k cesium.StoredKey, _ int) channel.Key {
			return channel.Key(k.Key)
		})).To(Equal([]channel.Key{index, data}))
		Expect(kept[1].Size).To(BeNumerically(">", 0))
	})

	It("Should remove the data of an index and the channel it indexes together",
		func(ctx SpecContext) {
			Expect(channel.Purge(ctx, node.DB, node.Storage.TS, []channel.Key{
				data,
				index,
			})).To(BeEmpty())
			Expect(keptKeys(ctx)).To(BeEmpty())
			Expect(node.Storage.TS.RetrieveChannel(ctx, uint32(index))).Error().
				To(MatchError(cesium.ErrChannelNotFound))
			MustSucceed(node.Storage.TS.RetrieveChannel(ctx, uint32(recorded)))
		})

	It("Should pass over a directory that storage skipped when it checks indexes",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			skipped := key(960)
			// An old data file with no metadata makes storage skip the directory.
			Expect(xfs.WriteFile(
				MustSucceed(fs.Sub(strconv.Itoa(int(skipped)))),
				"1.domain",
				[]byte{1},
			)).To(Succeed())
			errs := make(chan error, 1)
			ts := MustOpenContext(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			))
			StartRun(ts.Run)
			Expect(errs).To(Receive(MatchError(cesium.ErrMetaInvalid)))
			Expect(ts.CreateChannel(ctx, cesium.Channel{
				Key:      uint32(index),
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			Expect(channel.Purge(ctx, node.DB, ts, []channel.Key{index})).To(BeEmpty())
			Expect(ts.RetrieveChannel(ctx, uint32(index))).Error().
				To(MatchError(cesium.ErrChannelNotFound))
			Expect(fs.Exists(strconv.Itoa(int(skipped)))).To(BeTrue())
		})

	It("Should return the keys that hold no data, and remove the data of the rest",
		func(ctx SpecContext) {
			Expect(channel.Purge(ctx, node.DB, node.Storage.TS, []channel.Key{
				data,
				key(950),
				index,
			})).To(Equal(channel.Keys{key(950)}))
			Expect(keptKeys(ctx)).To(BeEmpty())
		})

	It("Should refuse a channel whose data a pending drop holds, and remove nothing",
		func(ctx SpecContext) {
			Expect(gorp.NewCreate[uuid.UUID, *channel.PendingDrop]().
				Entry(&channel.PendingDrop{Key: uuid.New(), Keys: channel.Keys{data}}).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(channel.Purge(ctx, node.DB, node.Storage.TS, []channel.Key{
				data,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"has a delete in progress. Start the Core to finish it",
				)),
			))
			MustSucceed(node.Storage.TS.RetrieveChannel(ctx, uint32(data)))
		})

	It("Should leave a clock with no channel out of the list, and refuse to purge it",
		func(ctx SpecContext) {
			clock := distchannel.NewKey(7, 9)
			node, _ = openNodeWithClock(ctx, clock)
			Expect(keptKeys(ctx)).To(BeEmpty())
			stored := MustSucceed(node.Storage.TS.Keys())
			Expect(channel.Purge(
				ctx,
				node.DB,
				node.Storage.TS,
				[]channel.Key{clock},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("is a clock that holds the stamps")),
			))
			Expect(node.Storage.TS.Keys()).To(Equal(stored))
		})

	DescribeTable("Should refuse a purge and remove nothing", func(
		ctx SpecContext,
		keys func() []channel.Key,
		message string,
	) {
		Expect(
			channel.Purge(ctx, node.DB, node.Storage.TS, keys()),
		).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		Expect(keptKeys(ctx)).To(Equal([]channel.Key{index, data}))
		MustSucceed(node.Storage.TS.RetrieveChannel(ctx, uint32(recorded)))
	},
		Entry(
			"of a channel with a record",
			func() []channel.Key { return []channel.Key{data, recorded} },
			"has a channel record",
		),
		Entry(
			"of an index whose channel keeps its data",
			func() []channel.Key { return []channel.Key{index} },
			"which keeps its data",
		),
	)
})
