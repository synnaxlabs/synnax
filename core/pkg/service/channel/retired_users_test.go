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
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Users of a retired clock", func() {
	const (
		first distchannel.LocalKey = iota + 901
		second
		dataC
		dataA
		dataB
	)
	var (
		n   testutil.Node
		cfg channel.ServiceConfig
		svc *channel.Service
	)
	key := func(local distchannel.LocalKey) channel.Key {
		return distchannel.NewKey(n.Identity.HostKey, local)
	}
	stored := func(name string, local, index distchannel.LocalKey) v1.Channel {
		ch := v1.Channel{
			Name:        name,
			Leaseholder: n.Identity.HostKey,
			LocalKey:    local,
			LocalIndex:  index,
			DataType:    telem.Float64T,
		}
		if local == index {
			ch.IsIndex, ch.DataType = true, telem.TimestampT
		}
		return ch
	}
	open := func(ctx SpecContext) {
		GinkgoHelper()
		svc = MustSucceed(channel.OpenService(ctx, cfg))
	}
	restart := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(svc.Close()).To(Succeed())
		open(ctx)
	}
	// upgrade opens the service on channels, and retires the indexes with locals.
	upgrade := func(
		ctx SpecContext,
		locals []distchannel.LocalKey,
		channels ...v1.Channel,
	) {
		GinkgoHelper()
		createV062(ctx, n.DB, channels...)
		cfg, _ = serviceConfig(ctx, n, n.DB)
		open(ctx)
		DeferCleanup(func() { Expect(svc.Close()).To(Succeed()) })
		keys := make(channel.Keys, len(locals))
		for i, l := range locals {
			keys[i] = key(l)
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).RetireIndexes(ctx, keys, nil, nil, nil, nil)
		})).To(Succeed())
	}
	remove := func(ctx SpecContext, local distchannel.LocalKey) {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, key(local), false)
		})).To(Succeed())
	}
	retired := func(ctx SpecContext) map[channel.Key]channel.RetiredClock {
		GinkgoHelper()
		return MustSucceed(channel.RetiredClocks(ctx, n.DB))
	}
	// write commits a sample of data on the clock index.
	write := func(ctx SpecContext, index, data distchannel.LocalKey) {
		GinkgoHelper()
		clock, ch := uint32(key(index)), uint32(key(data))
		keys := []cesium.ChannelKey{clock, ch}
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    clock,
			Types: map[cesium.ChannelKey]telem.DataType{
				clock: telem.TimestampT,
				ch:    telem.Float64T,
			},
			Start: telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1), telem.NewSeriesV(1.0),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) { n = testutil.NewNode(ctx) })

	It("Should hold the data channels of each index in rising order of key",
		func(ctx SpecContext) {
			upgrade(
				ctx,
				[]distchannel.LocalKey{first, second},
				stored("clock", first, first),
				stored("other", second, second),
				stored("b", dataB, first),
				stored("a", dataA, second),
				stored("c", dataC, first),
			)
			Expect(retired(ctx)).To(Equal(map[channel.Key]channel.RetiredClock{
				key(first): {
					Key:   key(first),
					Path:  "clock",
					Users: channel.Keys{key(dataC), key(dataB)},
				},
				key(second): {
					Key:   key(second),
					Path:  "other",
					Users: channel.Keys{key(dataA)},
				},
			}))
		},
	)

	It("Should hold a channel that moved to another index under its last one only",
		func(ctx SpecContext) {
			write(ctx, first, dataA)
			upgrade(
				ctx,
				[]distchannel.LocalKey{first, second},
				stored("clock", first, first),
				stored("other", second, second),
				stored("a", dataA, second),
				stored("b", dataB, first),
			)
			clocks := retired(ctx)
			Expect(clocks[key(first)].Users).To(Equal([]channel.Key{key(dataB)}))
			Expect(clocks[key(second)].Users).To(Equal([]channel.Key{key(dataA)}))
		},
	)

	It("Should write an entry with RecordUsers for each index that times a channel, "+
		"and change no channel", func(ctx SpecContext) {
		createV062(
			ctx,
			n.DB,
			stored("clock", first, first),
			stored("other", second, second),
			stored("a", dataA, first),
		)
		cfg, _ = serviceConfig(ctx, n, n.DB)
		open(ctx)
		DeferCleanup(func() { Expect(svc.Close()).To(Succeed()) })
		before := MustSucceed(channel.IndexFacts(ctx, n.DB))
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				RecordUsers(ctx, channel.Keys{key(first), key(second)})
		})).To(Succeed())
		Expect(retired(ctx)).To(Equal(map[channel.Key]channel.RetiredClock{
			key(first): {
				Key:   key(first),
				Path:  "clock",
				Users: channel.Keys{key(dataA)},
			},
		}))
		Expect(channel.IndexFacts(ctx, n.DB)).To(Equal(before))
	})

	It("Should keep the list when a data channel is deleted", func(ctx SpecContext) {
		upgrade(
			ctx,
			[]distchannel.LocalKey{first},
			stored("clock", first, first),
			stored("a", dataA, first),
			stored("b", dataB, first),
		)
		want := retired(ctx)
		Expect(want[key(first)].Users).
			To(Equal([]channel.Key{key(dataA), key(dataB)}))
		remove(ctx, dataA)
		restart(ctx)
		Expect(retired(ctx)).To(Equal(want))
	})

	It("Should keep the entry of a clock with no samples until its last data channel "+
		"is deleted", func(ctx SpecContext) {
		upgrade(
			ctx,
			[]distchannel.LocalKey{first},
			stored("clock", first, first),
			stored("a", dataA, first),
			stored("b", dataB, first),
		)
		Expect(retired(ctx)).To(HaveKey(key(first)))
		restart(ctx)
		restart(ctx)
		Expect(retired(ctx)).To(HaveKey(key(first)))
		remove(ctx, dataB)
		restart(ctx)
		Expect(retired(ctx)).To(HaveKey(key(first)))
		remove(ctx, dataA)
		restart(ctx)
		Expect(retired(ctx)).To(BeEmpty())
	})

	It("Should delete the entry of a clock with no users and no samples at the next "+
		"start", func(ctx SpecContext) {
		upgrade(
			ctx,
			[]distchannel.LocalKey{first},
			stored("clock", first, first),
			stored("a", dataA, 0),
		)
		Expect(retired(ctx)).To(HaveKey(key(first)))
		restart(ctx)
		Expect(retired(ctx)).To(BeEmpty())
	})

	It("Should still name the data of a lost channel on a clock with no samples",
		func(ctx SpecContext) {
			// The record of b and the one of its clock are gone. The entry of first
			// stays for a.
			write(ctx, second, dataB)
			upgrade(
				ctx,
				[]distchannel.LocalKey{first},
				stored("clock", first, first),
				stored("a", dataA, first),
			)
			restart(ctx)
			Expect(retired(ctx)).To(HaveKey(key(first)))
			var st status.Status[any]
			Expect(gorp.BindValue(gorp.NewRetrieve[status.Key, *status.Status[any]]().
				Where(gorp.MatchKeys[status.Key, *status.Status[any]](
					"channel_kept_data",
				)), &st).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(st.Description).To(ContainSubstring(key(dataB).String()))
		},
	)
})
