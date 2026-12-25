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
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Staged index facts", func() {
	var n testutil.Node
	BeforeEach(func(ctx SpecContext) { n = testutil.NewNode(ctx) })
	key := func(local distchannel.LocalKey) channel.Key {
		return distchannel.NewKey(n.Identity.HostKey, local)
	}
	// write commits three samples of data, 1 s apart from start, on the clock index, as
	// a v0.62 Core did.
	write := func(ctx SpecContext, index, data channel.Key, start telem.TimeStamp) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{uint32(index), uint32(data)}
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    uint32(index),
			Types: map[cesium.ChannelKey]telem.DataType{
				uint32(index): telem.TimestampT,
				uint32(data):  telem.Float64T,
			},
			Start: start,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesV(
				start, start.Add(telem.Second), start.Add(2*telem.Second),
			),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// clockOf opens a writer of data in a group with no index and returns the clock
	// that storage picks for it.
	clockOf := func(ctx SpecContext, data channel.Key) channel.Key {
		GinkgoHelper()
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(data)}}},
			Types:  map[cesium.ChannelKey]telem.DataType{uint32(data): telem.Float64T},
			Start:  10 * telem.SecondTS,
		}))
		clocks := w.Clocks()
		Expect(w.Close(ctx)).To(Succeed())
		Expect(clocks).To(HaveLen(1))
		return channel.Key(clocks[0])
	}
	// storeV062 stores the records of an index channel and a data channel that it
	// times, as a v0.62 Core left them.
	storeV062 := func(ctx SpecContext, index, data channel.Key) {
		GinkgoHelper()
		createV062(ctx, n.DB, v1.Channel{
			Name:        "daq_time",
			Leaseholder: index.Lease(),
			LocalKey:    index.LocalKey(),
			LocalIndex:  index.LocalKey(),
			DataType:    telem.TimestampT,
			IsIndex:     true,
		}, v1.Channel{
			Name:        "ai_0",
			Leaseholder: data.Lease(),
			LocalKey:    data.LocalKey(),
			LocalIndex:  index.LocalKey(),
			DataType:    telem.Float64T,
		})
	}
	facts := func(ctx SpecContext) map[channel.Key]channel.IndexFact {
		GinkgoHelper()
		return lo.OmitBy(
			MustSucceed(channel.IndexFacts(ctx, n.DB)),
			func(_ channel.Key, f channel.IndexFact) bool { return f.Index == 0 },
		)
	}

	It("Should hold the facts of an upgraded store until a writer deletes them, "+
		"over a start between", func(ctx SpecContext) {
		index, data := key(901), key(902)
		storeV062(ctx, index, data)
		write(ctx, index, data, telem.SecondTS)
		want := map[channel.Key]channel.IndexFact{
			index: {Key: index, Name: "daq_time", Index: index, IsIndex: true},
			data:  {Key: data, Name: "ai_0", Index: index},
		}
		cfg, _ := serviceConfig(ctx, n, n.DB)
		// The first start stops after the channel table migrated.
		Expect(MustSucceed(channel.OpenService(ctx, cfg)).Close()).To(Succeed())
		Expect(facts(ctx)).To(Equal(want))
		svc := MustOpen(channel.OpenService(ctx, cfg))
		StartRun(svc.Run)
		Expect(facts(ctx)).To(Equal(want))
		Expect(channel.IndexFactsOf(ctx, n.DB, channel.Keys{data, key(999)})).
			To(Equal(map[channel.Key]channel.IndexFact{data: want[data]}))
		// Storage takes no index channel as the clock of a group with no index.
		Expect(clockOf(ctx, data)).ToNot(Equal(index))

		failed := errors.New("failed")
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			Expect(svc.NewWriter(tx).DeleteIndexFacts(ctx)).To(Succeed())
			return failed
		})).To(MatchError(failed))
		Expect(facts(ctx)).To(Equal(want))

		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).DeleteIndexFacts(ctx)
		})).To(Succeed())
		Expect(facts(ctx)).To(BeEmpty())
	})

	It("Should keep new data off an index channel once its fact is gone", func(
		ctx SpecContext,
	) {
		index, data := key(901), key(902)
		storeV062(ctx, index, data)
		write(ctx, index, data, telem.SecondTS)
		svc := openService(ctx, n)
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).DeleteIndexFacts(ctx)
		})).To(Succeed())
		Expect(clockOf(ctx, data)).ToNot(Equal(index))
	})

	It("Should read the facts that its transaction stages and clears", func(
		ctx SpecContext,
	) {
		index, data := key(901), key(902)
		storeV062(ctx, index, data)
		openService(ctx, n)
		moved := key(903)
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			channeltestutil.StageIndexFacts(ctx, tx, moved, data)
			got := MustSucceed(channel.IndexFactsOf(ctx, tx, channel.Keys{data}))
			Expect(got[data].Index).To(Equal(moved))
			Expect(channel.ClearIndexFacts(ctx, tx, channel.Keys{data, key(999)})).
				To(Succeed())
			got = MustSucceed(channel.IndexFactsOf(ctx, tx, channel.Keys{data, index}))
			Expect(got[data].Index).To(BeZero())
			Expect(got[index].IsIndex).To(BeTrue())
			return nil
		})).To(Succeed())
	})

	It("Should keep the data of each channel of a store that no Core of this version "+
		"opened when a purge removes other data", func(ctx SpecContext) {
		index, data, lost := key(901), key(902), key(903)
		storeV062(ctx, index, data)
		write(ctx, index, data, telem.SecondTS)
		write(ctx, index, lost, 10*telem.SecondTS)
		kept := func() []channel.Key {
			GinkgoHelper()
			return lo.Map(
				MustSucceed(channel.KeptData(ctx, n.DB, n.Storage.TS)),
				func(k cesium.StoredKey, _ int) channel.Key {
					return channel.Key(k.Key)
				},
			)
		}
		Expect(kept()).To(Equal([]channel.Key{lost}))
		for _, k := range []channel.Key{index, data} {
			Expect(channel.Purge(ctx, n.DB, n.Storage.TS, []channel.Key{k})).Error().
				To(MatchError(ContainSubstring("has a channel record")))
		}
		Expect(channel.Purge(ctx, n.DB, n.Storage.TS, []channel.Key{lost})).
			To(BeEmpty())
		Expect(kept()).To(BeEmpty())
		series := MustSucceed(n.Storage.TS.Read(
			ctx, telem.TimeRangeMax, uint32(index), uint32(data),
		))
		Expect(series.Get(uint32(index)).Len()).To(BeEquivalentTo(6))
		Expect(series.Get(uint32(data)).Len()).To(BeEquivalentTo(3))
	})

	It("Should keep an index whose last timed channel a purge removes", func(
		ctx SpecContext,
	) {
		index, lost := key(901), key(903)
		storeV062(ctx, index, key(902))
		write(ctx, index, lost, telem.SecondTS)
		Expect(channel.Purge(ctx, n.DB, n.Storage.TS, []channel.Key{lost})).
			To(BeEmpty())
		Expect(MustSucceed(n.Storage.TS.Read(
			ctx, telem.TimeRangeMax, uint32(index),
		)).Get(uint32(index)).Len()).To(BeEquivalentTo(3))
	})
})

var _ = Describe("Leaseholder", func() {
	It("Should be the free node for a free channel and the host for each other one",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			svc := openService(ctx, n)
			host := n.Identity.HostKey
			Expect(svc.HostKey()).To(Equal(host))
			Expect(svc.Leaseholder(distchannel.NewKey(host, 1))).To(Equal(host))
			Expect(svc.Leaseholder(distchannel.NewKey(node.KeyFree, 1))).
				To(Equal(node.KeyFree))
			// A key above the first 2^20 keys holds another number in its first bits.
			Expect(svc.Leaseholder(distchannel.NewKey(host+1, 1))).To(Equal(host))
		})

	It("Should filter channels by the node that leases them", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		svc := openService(ctx, n)
		stored := channel.Channel{Name: "stored", DataType: telem.Float32T}
		free := channel.Channel{
			RawKey:   channel.FreeKey,
			Name:     "free",
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			if err := w.Create(ctx, &stored); err != nil {
				return err
			}
			return w.Create(ctx, &free)
		})).To(Succeed())
		find := func(nodes ...node.Key) []channel.Key {
			GinkgoHelper()
			var found []channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchLeaseholders(nodes...)).
				Entries(&found).
				Exec(ctx, n.DB)).To(Succeed())
			return channel.KeysFromChannels(found)
		}
		host := n.Identity.HostKey
		Expect(find(host)).
			To(And(ContainElement(stored.Key()), Not(ContainElement(free.Key()))))
		Expect(find(node.KeyFree)).
			To(And(ContainElement(free.Key()), Not(ContainElement(stored.Key()))))
		Expect(find(host, node.KeyFree)).
			To(ContainElements(stored.Key(), free.Key()))
		Expect(find(host + 1)).To(BeEmpty())
	})
})
