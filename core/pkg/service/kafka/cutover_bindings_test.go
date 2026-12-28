// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	v1 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Disabled fields of the update", func() {
	var on, off, old, idx channel.Channel
	BeforeEach(func(ctx SpecContext) {
		on = createChannel(ctx, telem.Float64T)
		off = createChannel(ctx, telem.Float64T)
		old = createChannel(ctx, telem.Float64T)
		idx = createChannel(ctx, telem.TimestampT)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			StageIndexFacts(ctx, tx, idx.Key(), on.Key(), off.Key())
			return rackSvc.NewWriter(tx).Apply(
				ctx,
				rackSvc.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []string{kcluster.Integration},
				}),
			)
		})).To(Succeed())
	})

	field := func(pointer string, ch channel.Key, disabled bool) v1.ReadField {
		return v1.ReadField{
			Key:      pointer,
			Name:     pointer,
			Pointer:  pointer,
			DataType: telem.Float64T,
			Channel:  ch,
			Disabled: disabled,
		}
	}
	// update stores a device with the read properties held and a read config whose
	// records are staged as v1.ReadMigration stages them, moves both, and returns the
	// config and the cluster.
	update := func(
		ctx context.Context,
		held map[string]any,
		records []v1.InlineRecord,
	) (kafka.ReadConfig, kcluster.Cluster) {
		GinkgoHelper()
		dev := device.Device{
			Key:      uuid.New().String(),
			Rack:     rackSvc.EmbeddedKey,
			Location: "Kafka",
			Make:     "kafka",
			Model:    "Kafka",
			Name:     "Plant",
			Properties: map[string]any{
				"brokers": cluster.ListenAddrs(), "read": held,
			},
		}
		cfg := kafka.ReadConfig{
			Key:         uuid.New(),
			Device:      new(device.TypedKey(dev.Key)),
			StartOffset: kafka.StartOffsetEarliest,
			Topics:      []kafka.ReadTopic{},
		}
		staged := MustSucceed(json.Marshal(v1.InlineRead{
			Topic: "plant", Records: records,
		}))
		names := func(
			context.Context, gorp.Tx, []uuid.UUID,
		) (map[uuid.UUID]string, error) {
			return map[uuid.UUID]string{cfg.Key: cfg.Key.String()}, nil
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.WrapWriter[device.Key, *device.Device](tx).
				Set(ctx, &dev); err != nil {
				return err
			}
			if err := gorp.WrapWriter[uuid.UUID, *kafka.ReadConfig](tx).
				Set(ctx, &cfg); err != nil {
				return err
			}
			if err := tx.Set(ctx, v1.StagedRecordsKVKey(cfg.Key), staged); err != nil {
				return err
			}
			if err := kafkaSvc.ICDMigration(names).
				Run(ctx, tx, alamos.Instrumentation{}); err != nil {
				return err
			}
			return kafkaSvc.DeviceMigration(deviceSvc).
				Run(ctx, tx, alamos.Instrumentation{})
		})).To(Succeed())
		var moved kafka.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *kafka.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *kafka.ReadConfig](cfg.Key)), &moved).
			Exec(ctx, db)).To(Succeed())
		var c kcluster.Cluster
		Expect(kafkaSvc.Clusters.NewRetrieve().
			Where(kcluster.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&c).
			Exec(ctx, db)).To(Succeed())
		return moved, c
	}

	// read is a read of a cluster, without its topic and message.
	type read struct {
		recordKey string
		pointer   payload.Pointer
		channel   channel.Key
	}
	readsOf := func(c kcluster.Cluster) []read {
		return lo.Map(c.Reads, func(r kcluster.Read, _ int) read {
			return read{lo.FromPtr(r.RecordKey), r.Pointer, r.Channel}
		})
	}
	DescribeTable("Should give the cluster the channels of the disabled fields",
		func(
			ctx SpecContext,
			records func() []v1.InlineRecord,
			bound func() []channel.Key,
			want func() []read,
		) {
			held := map[string]any{
				"old##" + uuid.New().String(): map[string]any{
					"channels": map[string]any{"/old": old.Key()},
				},
			}
			cfg, c := update(ctx, held, records())
			var bindings []channel.Key
			for _, r := range cfg.Topics[0].Records {
				for _, b := range r.Messages[0].Bindings {
					bindings = append(bindings, b.Channel)
				}
			}
			Expect(bindings).To(Equal(bound()))
			Expect(readsOf(c)).To(ConsistOf(
				append(want(), read{pointer: "/old", channel: old.Key()}),
			))
		},
		Entry("of a record with an enabled field",
			func() []v1.InlineRecord {
				return []v1.InlineRecord{
					{Key: "r1", RecordKey: "pump", Fields: []v1.ReadField{
						field("/on", on.Key(), false), field("/off", off.Key(), true),
					}},
				}
			},
			func() []channel.Key { return []channel.Key{on.Key()} },
			func() []read {
				return []read{{"pump", "/on", on.Key()}, {"pump", "/off", off.Key()}}
			},
		),
		Entry("of a record with no enabled field",
			func() []v1.InlineRecord {
				return []v1.InlineRecord{
					{Key: "r1", Fields: []v1.ReadField{field("/on", on.Key(), false)}},
					{Key: "r2", RecordKey: "pump", Fields: []v1.ReadField{
						field("/off", off.Key(), true),
					}},
				}
			},
			func() []channel.Key { return []channel.Key{on.Key()} },
			func() []read {
				return []read{{"", "/on", on.Key()}, {"pump", "/off", off.Key()}}
			},
		),
		Entry("but not over an enabled field of the same channel or pointer",
			func() []v1.InlineRecord {
				return []v1.InlineRecord{{Key: "r1", Fields: []v1.ReadField{
					field("/off", on.Key(), true),
					field("/on", on.Key(), false),
				}}, {Key: "r2", RecordKey: "pump", Fields: []v1.ReadField{
					{Key: "a", Pointer: "/x", Channel: idx.Key(), Disabled: true},
					{
						Key:      "b",
						Pointer:  "/x",
						DataType: telem.Float64T,
						Channel:  off.Key(),
					},
				}}}
			},
			func() []channel.Key { return []channel.Key{on.Key(), off.Key()} },
			func() []read {
				return []read{{"", "/on", on.Key()}, {"pump", "/x", off.Key()}}
			},
		),
		Entry("but not a missing channel or the time channel",
			func() []v1.InlineRecord {
				return []v1.InlineRecord{
					{Key: "r1", Index: "/ts", Fields: []v1.ReadField{
						{
							Key:        "/ts",
							Pointer:    "/ts",
							DataType:   telem.TimestampT,
							TimeFormat: new(payload.TimeFormatUnixNs),
							Channel:    idx.Key(),
							Disabled:   true,
						},
						field("/on", on.Key(), false),
						field("/gone", 999999, true),
					}},
				}
			},
			func() []channel.Key { return []channel.Key{on.Key()} },
			func() []read { return []read{{"", "/on", on.Key()}} },
		),
	)
})
