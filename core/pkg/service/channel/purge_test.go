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
	"fmt"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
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
		writeTimed(ctx, node.Storage.TS, index, data, telem.SecondTS)
		cfg, _ := serviceConfig(ctx, node, node.DB)
		svc := MustSucceed(channel.OpenService(ctx, cfg))
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		recorded = ch.Key()
		Expect(svc.Close()).To(Succeed())
		writeSamples(ctx, node.Storage.TS, recorded)
	})

	It("Should list the data that no channel record or pending drop names, with "+
		"its bytes", func(ctx SpecContext) {
		pending := key(920)
		writeIndex(ctx, node.Storage.TS, pending)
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
			Expect(node.Storage.TS.Keys()).ToNot(ContainElement(liveKey(index)))
			Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(recorded)))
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
			writeIndex(ctx, ts, index)
			Expect(channel.Purge(ctx, node.DB, ts, []channel.Key{index})).To(BeEmpty())
			Expect(ts.Keys()).ToNot(ContainElement(liveKey(index)))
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

	DescribeTable("Should refuse a channel whose data a pending drop holds, and "+
		"remove nothing", func(
		ctx SpecContext,
		keys func() (purged channel.Key, dropped channel.Keys),
	) {
		purged, dropped := keys()
		Expect(gorp.NewCreate[uuid.UUID, *channel.PendingDrop]().
			Entry(&channel.PendingDrop{Key: uuid.New(), Keys: dropped}).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(channel.Purge(ctx, node.DB, node.Storage.TS, []channel.Key{
			purged,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"channel "+purged.String()+" has a delete in progress. Start the "+
					"Core to finish it",
			)),
		))
		Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(purged)))
	},
		Entry("of a data channel", func() (channel.Key, channel.Keys) {
			return data, channel.Keys{data}
		}),
		Entry("of an index whose data channel the drop also holds", func() (
			channel.Key,
			channel.Keys,
		) {
			return index, channel.Keys{index, data}
		}),
	)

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

	Describe("With two indexes in one large part of the records", func() {
		const timed = 450
		var (
			ts           *cesium.DB
			first, other channel.Key
			// low and high are the channels of other and of first, in rising order, so
			// each channel of other goes before each channel of first.
			low, high []channel.Key
		)
		old := func(key, index channel.Key) oldlayout.Key {
			data := telem.NewSeriesSecondsTSV(1, 2)
			if key != index {
				data = telem.NewSeriesV[int64](1, 2)
			}
			return oldlayout.Key{
				Channel: oldlayout.Channel{
					Key:      cesium.ChannelKey(key),
					Index:    cesium.ChannelKey(index),
					IsIndex:  key == index,
					DataType: data.DataType,
					Version:  3,
				},
				Counter: 1,
				Files:   map[uint16][]byte{1: data.Data},
				Pointers: []oldlayout.Pointer{{
					TimeRange: telem.SecondTS.Range(2*telem.SecondTS + 1),
					File:      1,
					Size:      uint32(len(data.Data)),
				}},
			}
		}
		BeforeEach(func(ctx SpecContext) {
			first, other = key(5000), key(5001)
			low = make([]channel.Key, 0, timed)
			high = make([]channel.Key, 0, timed)
			root := make([]oldlayout.Key, 0, 2*timed+2)
			root = append(root, old(first, first), old(other, other))
			for i := range distchannel.LocalKey(timed) {
				low, high = append(low, key(2000+i)), append(high, key(3000+i))
				root = append(root, old(key(2000+i), other), old(key(3000+i), first))
			}
			fs := xfs.NewMem()
			Expect(oldlayout.Write(fs, root...)).To(Succeed())
			ts = MustOpenContext(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPartSize(telem.Byte),
			))
			StartRun(ts.Run)
			// The conversion leaves records above the part size, which move to a part.
			// A part above this length does not tell the clock of a key without a read
			// of its records.
			Eventually(func(g Gomega) {
				var length int64
				for _, info := range MustSucceed(fs.List("")) {
					if strings.HasSuffix(info.Name(), ".part") {
						length = max(length, info.Size())
					}
				}
				g.Expect(length).To(BeNumerically(">", 70_000))
			}).Should(Succeed())
		})

		It("Should remove an index with all of its channels", func(ctx SpecContext) {
			Expect(channel.Purge(ctx, node.DB, ts, append(high, first))).To(BeEmpty())
			stored := MustSucceed(ts.Keys())
			Expect(stored).ToNot(ContainElement(liveKey(first)))
			Expect(stored).To(ContainElement(liveKey(other)))
		})

		It("Should name a channel of the index that it refuses to purge", func(
			ctx SpecContext,
		) {
			Expect(channel.Purge(ctx, node.DB, ts, []channel.Key{first})).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(fmt.Sprintf(
						"channel %d is the index of channel %d, which keeps its data",
						first,
						high[0],
					))),
				))
		})

		It("Should list the data of an index when another one times a channel with a "+
			"record", func(ctx SpecContext) {
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[channel.Key, *channel.Channel](tx).Set(
					ctx,
					&channel.Channel{
						Name:     "recorded",
						RawKey:   low[0],
						DataType: telem.Int64T,
					},
				)
			})).To(Succeed())
			kept := MustSucceed(channel.KeptData(ctx, node.DB, ts))
			Expect(kept).To(ContainElement(HaveField("Key", uint32(first))))
			Expect(kept).ToNot(ContainElement(HaveField("Key", uint32(other))))
		})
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
		Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(recorded)))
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

var _ = Describe("The keys of deleted channels", func() {
	It("Should give a new channel no key of a deleted index that kept data uses", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		data := distchannel.NewKey(node.Identity.HostKey, 60_000)
		index := distchannel.NewKey(node.Identity.HostKey, 60_001)
		writeTimed(ctx, node.Storage.TS, index, data, telem.SecondTS)
		// The data channel names index, so Cesium keeps its files and lists it as
		// deleted.
		Expect(node.Storage.TS.Delete([]cesium.ChannelKey{uint32(index)})).To(Succeed())
		cfg, _ := serviceConfig(ctx, node, node.DB)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		Expect(createTyped(ctx, node.DB, svc, telem.Int64T).Key()).
			To(BeNumerically(">", index))
	})
})
