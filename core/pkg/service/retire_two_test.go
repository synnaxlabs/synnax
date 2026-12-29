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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkav0 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	siftv0 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v0"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("One task of v0.62 that uses two index channels", func() {
	const sampled, empty = true, false
	var (
		n testutil.Node
		// clocks are the indexes a_time and b_time, which time a and b of data.
		clocks, data channel.Keys
		task         uuid.UUID
	)
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		task = uuid.New()
		storeV062(ctx, n, nil, func([]channelv1.Channel) {})
		names := []string{"a_time", "a", "b_time", "b"}
		stored := lo.Map(names, func(name string, i int) *channelv1.Channel {
			key := hostKeyV062(n, distchannel.LocalKey(i+1))
			ch := &channelv1.Channel{
				Name:        name,
				Leaseholder: key.Lease(),
				LocalKey:    key.LocalKey(),
				LocalIndex:  distchannel.LocalKey(i/2*2 + 1),
				IsIndex:     i%2 == 0,
				DataType:    telem.Float32T,
			}
			if ch.IsIndex {
				ch.DataType = telem.TimestampT
			}
			return ch
		})
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, stored...)).To(Succeed())
		clocks = channel.Keys{stored[0].Key(), stored[2].Key()}
		data = channel.Keys{stored[1].Key(), stored[3].Key()}
	})
	// stampsOf returns the times of the samples of clocks[i] and data[i].
	stampsOf := func(i int) []telem.TimeStamp {
		first := telem.TimeStamp(2*i+1) * telem.SecondTS
		return []telem.TimeStamp{first, first + telem.SecondTS}
	}
	// upgrade stores the task of store, and the samples of each channel when samples is
	// true, then starts a Core of this version.
	upgrade := func(
		ctx SpecContext,
		samples bool,
		store func(context.Context) string,
	) *service.Layer {
		GinkgoHelper()
		if samples {
			for i := range clocks {
				clock, value := uint32(clocks[i]), uint32(data[i])
				keys := []cesium.ChannelKey{clock, value}
				stamps := stampsOf(i)
				w := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Types: map[cesium.ChannelKey]telem.DataType{
						clock: telem.TimestampT,
						value: telem.Float32T,
					},
					Clock: clock,
					Start: stamps[0],
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesV(stamps...),
					telem.NewSeriesV[float32](1, 2),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
		}
		markTaskChain(ctx, n.DB, "v62_task_drop_snapshot")
		Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](n.DB).Set(ctx, &taskv4.Task{
			Key:  task,
			Name: "Plant",
			Type: store(ctx),
		})).To(Succeed())
		return MustOpenContext(layer.Open(ctx, n))
	}
	// at returns the keys of the channels at paths that exist.
	at := func(ctx SpecContext, l *service.Layer, paths ...string) channel.Keys {
		GinkgoHelper()
		var found []channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths(paths...)).
			Entries(&found).
			Exec(ctx, n.DB)).To(Succeed())
		return channel.KeysFromChannels(found)
	}
	// expectUses asserts that the task uses each channel of keys in direction.
	expectUses := func(
		ctx SpecContext,
		l *service.Layer,
		keys channel.Keys,
		direction channel.Direction,
	) {
		GinkgoHelper()
		Expect(MustSucceed(l.Channel.Uses(ctx, n.DB, keys))).To(HaveEach(ContainElement(
			SatisfyAll(
				HaveField("Holder.Key", gorp.FormatKey(task)),
				HaveField("Direction", direction),
			),
		)))
	}

	DescribeTable("Should keep both when the task writes only them", func(
		ctx SpecContext, samples, beside bool,
	) {
		record := func(name string, i int) kafkav0.ReadRecord {
			fields := []kafkav0.ReadField{{
				Key:        "sent",
				Name:       "sent",
				Channel:    clocks[i],
				Pointer:    "/sent",
				DataType:   telem.TimestampT,
				TimeFormat: new(payload.TimeFormatUnixSec),
			}}
			if beside {
				fields = append(fields, kafkav0.ReadField{
					Key:      "value",
					Name:     "value",
					Channel:  data[i],
					Pointer:  "/value",
					DataType: telem.Float32T,
					Disabled: true,
				})
			}
			return kafkav0.ReadRecord{
				Key: name, RecordKey: name, Index: "sent", Fields: fields,
			}
		}
		l := upgrade(ctx, samples, func(ctx context.Context) string {
			GinkgoHelper()
			Expect(gorp.WrapWriter[uuid.UUID, *kafkav0.ReadConfig](n.DB).Set(
				ctx,
				&kafkav0.ReadConfig{
					Key:     task,
					Topic:   "plant",
					Records: []kafkav0.ReadRecord{record("a", 0), record("b", 1)},
				},
			)).To(Succeed())
			return kafka.ReadTaskType
		})
		Expect(at(ctx, l, "a_time", "b_time")).To(ConsistOf(clocks))
		expectUses(ctx, l, clocks, channel.DirectionWrite)
		if samples {
			for i, key := range clocks {
				Expect(readTimes(ctx, l, key)).To(Equal(stampsOf(i)))
			}
		}
	},
		Entry("with samples", sampled, false),
		Entry("with no samples", empty, false),
		Entry("with samples, beside data that is off", sampled, true),
		Entry("with no samples, beside data that is off", empty, true),
	)

	DescribeTable(
		"Should retire both when the task writes them beside their data",
		func(
			ctx SpecContext, samples bool,
		) {
			l := upgrade(ctx, samples, func(ctx context.Context) string {
				GinkgoHelper()
				endpoint := func(name string, i int) map[string]any {
					return map[string]any{
						"key":    name,
						"method": "GET",
						"path":   "/" + name,
						"index":  "sent",
						"fields": []map[string]any{
							{
								"key": "sent", "name": "sent", "channel": clocks[i],
								"pointer": "/sent", "data_type": "timestamp",
								"time_format": "unix_sec",
							},
							{
								"key": "value", "name": "value", "channel": data[i],
								"pointer": "/value", "data_type": "float32",
							},
						},
					}
				}
				Expect(storeReadConfigV4(ctx, n.DB, task, map[string]any{
					"rate": 10,
					"endpoints": []map[string]any{
						endpoint("a", 0), endpoint("b", 1),
					},
				})).To(Succeed())
				return "http_read"
			})
			Expect(at(ctx, l, "a_time", "b_time")).To(BeEmpty())
			expectUses(ctx, l, data, channel.DirectionWrite)
			if samples {
				for i, key := range data {
					Expect(timesOf(ctx, l, key)).To(Equal(stampsOf(i)))
				}
			}
		},
		Entry("with samples", sampled),
		Entry("with no samples", empty),
	)

	It("Should move a task that reads both to a calculated channel for each", func(
		ctx SpecContext,
	) {
		l := upgrade(ctx, sampled, func(ctx context.Context) string {
			GinkgoHelper()
			cfg := kafkav0.WriteConfig{Key: task, Topic: "plant"}
			cfg.SetDefaults()
			cfg.Channels = lo.Map(clocks, func(
				key channel.Key, i int,
			) kafkav0.WriteChannel {
				return kafkav0.WriteChannel{
					Key:        []string{"a", "b"}[i],
					Channel:    key,
					JSONType:   payload.JSONTypeNumber,
					TimeFormat: new(payload.TimeFormatUnixNs),
				}
			})
			Expect(gorp.WrapWriter[uuid.UUID, *kafkav0.WriteConfig](n.DB).
				Set(ctx, &cfg)).To(Succeed())
			return kafka.WriteTaskType
		})
		moved := at(ctx, l, "a_time", "b_time")
		Expect(moved).To(HaveLen(2))
		Expect(moved).ToNot(ContainElement(BeElementOf(clocks)))
		expectUses(ctx, l, moved, channel.DirectionRead)
		for i, name := range []string{"a_time", "b_time"} {
			Expect(stampsAt(ctx, n, l, name)).To(Equal(stampsOf(i)))
		}
	})

	It("Should take both out of a Sift stream and keep the rest", func(
		ctx SpecContext,
	) {
		l := upgrade(ctx, sampled, func(ctx context.Context) string {
			GinkgoHelper()
			markApplied(
				ctx,
				n.DB,
				types.Name[siftv0.StreamConfig](),
				"v61_dangling_references",
			)
			Expect(gorp.WrapWriter[uuid.UUID, *siftv0.StreamConfig](n.DB).Set(
				ctx,
				&siftv0.StreamConfig{
					Key:      task,
					Asset:    "rig",
					Channels: channel.Keys{clocks[0], data[0], clocks[1], data[1]},
				},
			)).To(Succeed())
			return sift.StreamTaskType
		})
		Expect(at(ctx, l, "a_time", "b_time")).To(BeEmpty())
		Expect(MustSucceed(l.Sift.Stream.Read(ctx, n.DB, task))["channels"]).
			To(HaveExactElements(
				BeNumerically("==", data[0]), BeNumerically("==", data[1]),
			))
	})
})
