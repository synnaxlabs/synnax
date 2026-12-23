// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.
package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	channelv3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// The channel table migrates in a transaction of its own, before the migrations that
// read the index facts. A Core can stop between the two.
var _ = Describe("Index facts of an upgrade", func() {
	var (
		n             testutil.Node
		daqTime, data channelv1.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"trig"}, func([]channelv1.Channel) {})
		keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
			{Name: "daq_time"}, {Name: "ai_0"},
		}))
		index := keys[0].Key().LocalKey()
		stored := lo.Map(keys, func(k distchannel.Channel, _ int) channelv1.Channel {
			return channelv1.Channel{
				Name:        k.Name,
				Leaseholder: k.Key().Lease(),
				LocalKey:    k.Key().LocalKey(),
				LocalIndex:  index,
				DataType:    telem.Float32T,
			}
		})
		stored[0].DataType, stored[0].IsIndex = telem.TimestampT, true
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, lo.ToSlicePtr(stored)...)).To(Succeed())
		daqTime, data = stored[0], stored[1]
		clock, key := uint32(daqTime.Key()), uint32(data.Key())
		w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock, key},
			Types: map[cesium.ChannelKey]telem.DataType{
				clock: telem.TimestampT,
				key:   telem.Float32T,
			},
			Clock: clock,
			Start: telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{clock, key},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[float32](1, 2, 3),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	})
	// staged returns how many facts the store holds.
	staged := func() (count int) {
		GinkgoHelper()
		it := MustSucceed(
			n.DB.OpenIterator(kv.IterPrefix([]byte(channelv3.IndexFactKVPrefix))),
		)
		for it.First(); it.Valid(); it.Next() {
			count++
		}
		Expect(it.Close()).To(Succeed())
		return count
	}
	// openChannels opens the channel table, and stops before any later migration.
	openChannels := func(ctx SpecContext) {
		GinkgoHelper()
		statuses := MustSucceed(status.OpenService(ctx, status.ServiceConfig{DB: n.DB}))
		groups := MustSucceed(group.OpenService(ctx, group.ServiceConfig{
			DB: n.DB, NameRules: channeltestutil.NameRules(),
		}))
		channels := MustSucceed(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: n.Channel,
			TS:      n.Storage.TS,
			Framer:  n.Framer,
			DB:      n.DB,
			HostKey: n.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
		Expect(channels.Close()).To(Succeed())
		Expect(groups.Close()).To(Succeed())
		Expect(statuses.Close()).To(Succeed())
	}

	DescribeTable("Should retire the index and leave no fact", func(
		ctx SpecContext,
		stops int,
	) {
		for range stops {
			openChannels(ctx)
			Expect(staged()).To(Equal(2))
		}
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(staged()).To(BeZero())
		var channels []channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchNames("daq_time", "ai_0")).
			Entries(&channels).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(channels).To(HaveExactElements(SatisfyAll(
			HaveField("RawKey", data.Key()),
			HaveField("Name", "ai_0"),
			HaveField("DataType", telem.Float32T),
		)))
	},
		Entry("in one start", 0),
		Entry("after a stop between the channel table and the rest", 1),
		Entry("after two such stops", 2),
	)
})
