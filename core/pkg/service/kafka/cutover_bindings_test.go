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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	v1 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Disabled fields of the update", func() {
	var on, off, idx channel.Channel
	BeforeEach(func(ctx SpecContext) {
		on = createChannel(ctx, telem.Float64T)
		off = createChannel(ctx, telem.Float64T)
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
	stamp := func(disabled bool) v1.ReadField {
		return v1.ReadField{
			Key:        "/ts",
			Name:       "/ts",
			Pointer:    "/ts",
			DataType:   telem.TimestampT,
			TimeFormat: new(payload.TimeFormatUnixNs),
			Channel:    idx.Key(),
			Disabled:   disabled,
		}
	}
	// update stores a device and a read config whose records of topic are staged as
	// v1.ReadMigration stages them, moves both, and returns the config and the cluster.
	update := func(
		ctx context.Context,
		topic string,
		records ...v1.InlineRecord,
	) (kafka.ReadConfig, kcluster.Cluster) {
		GinkgoHelper()
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       rackSvc.EmbeddedKey,
			Location:   "Kafka",
			Make:       "kafka",
			Model:      "Kafka",
			Name:       "Plant",
			Properties: map[string]any{"brokers": cluster.ListenAddrs()},
		}
		cfg := kafka.ReadConfig{
			Key:         uuid.New(),
			Device:      new(device.TypedKey(dev.Key)),
			StartOffset: kafka.StartOffsetEarliest,
			Topics:      []kafka.ReadTopic{},
		}
		staged := MustSucceed(json.Marshal(v1.InlineRead{
			Topic: topic, Records: records,
		}))
		names := func(
			context.Context, gorp.Tx, []uuid.UUID,
		) (map[uuid.UUID]string, error) {
			return map[uuid.UUID]string{cfg.Key: "Plant"}, nil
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

	It("Should give the cluster the channel of a disabled field, which stays off",
		func(ctx SpecContext) {
			cfg, c := update(ctx, "plant", v1.InlineRecord{
				Key:       "r1",
				RecordKey: "pump",
				Fields: []v1.ReadField{
					field("/on", on.Key(), false),
					field("/off", off.Key(), true),
				},
			})
			read := cfg.Topics[0].Records[0].Messages[0]
			Expect(read.Bindings).To(HaveExactElements(
				HaveField("Channel", on.Key()),
			))
			Expect(c.Reads).To(HaveExactElements(
				kcluster.Read{
					Topic:     "plant",
					RecordKey: new("pump"),
					Message:   read.Message,
					Pointer:   "/on",
					Channel:   on.Key(),
				},
				kcluster.Read{
					Topic:     "plant",
					RecordKey: new("pump"),
					Message:   read.Message,
					Pointer:   "/off",
					Channel:   off.Key(),
				},
			))
		},
	)

	It("Should give the cluster the channels of a record with no enabled field",
		func(ctx SpecContext) {
			cfg, c := update(ctx, "plant",
				v1.InlineRecord{
					Key:    "r1",
					Fields: []v1.ReadField{field("/on", on.Key(), false)},
				},
				v1.InlineRecord{
					Key:       "r2",
					RecordKey: "pump",
					Fields:    []v1.ReadField{field("/off", off.Key(), true)},
				},
			)
			disabled := cfg.Topics[0].Records[1]
			Expect(disabled.Disabled).To(BeTrue())
			Expect(disabled.Messages[0].Bindings).To(BeEmpty())
			Expect(c.Reads).To(HaveExactElements(
				HaveField("Channel", on.Key()),
				kcluster.Read{
					Topic:     "plant",
					RecordKey: new("pump"),
					Message:   disabled.Messages[0].Message,
					Pointer:   "/off",
					Channel:   off.Key(),
				},
			))
		},
	)

	DescribeTable("Should keep the read of an enabled field over a disabled one",
		func(ctx SpecContext, fields func() []v1.ReadField) {
			_, c := update(ctx, "plant", v1.InlineRecord{Key: "r1", Fields: fields()})
			Expect(c.Reads).To(HaveExactElements(And(
				HaveField("Pointer", "/on"),
				HaveField("Channel", on.Key()),
			)))
		},
		Entry("of the same channel", func() []v1.ReadField {
			return []v1.ReadField{
				field("/off", on.Key(), true),
				field("/on", on.Key(), false),
			}
		}),
		Entry("of the same pointer", func() []v1.ReadField {
			return []v1.ReadField{
				field("/on", off.Key(), true),
				field("/on", on.Key(), false),
			}
		}),
	)

	It("Should keep no read of a missing channel or of an index channel",
		func(ctx SpecContext) {
			_, c := update(ctx, "plant", v1.InlineRecord{
				Key:   "r1",
				Index: "/ts",
				Fields: []v1.ReadField{
					stamp(true),
					field("/on", on.Key(), false),
					field("/gone", 999999, true),
				},
			})
			Expect(c.Reads).To(HaveExactElements(HaveField("Channel", on.Key())))
		},
	)

	It("Should write the channels of the enabled fields alone when the task starts",
		func(ctx SpecContext) {
			topic := uniqueTopic()
			Expect(cluster.CreateTopic(topic, 1, nil)).To(Succeed())
			cfg, c := update(ctx, topic,
				v1.InlineRecord{
					Key:   "r1",
					Index: "/ts",
					Fields: []v1.ReadField{
						stamp(false),
						field("/on", on.Key(), false),
						field("/off", off.Key(), true),
					},
				},
				v1.InlineRecord{
					Key:       "r2",
					RecordKey: "pump",
					Fields:    []v1.ReadField{field("/off", off.Key(), true)},
				},
			)
			Expect(c.Reads).To(ContainElement(HaveField("Channel", off.Key())))
			cfg.Key = uuid.Nil()
			t := newTask(ctx, kafka.ReadTaskType, cfg)
			dt := MustSucceed(newFactory().ConfigureTask(ctx, t, "cmd-1"))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
			Expect(dt.Exec(
				ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-2"},
			)).To(Succeed())
			producer := newKafkaClient()
			for _, key := range []string{"", "pump"} {
				produceJSON(ctx, producer, topic, key, map[string]any{
					"ts": 10e9 + float64(len(key)), "on": 1.5, "off": 2.5,
				})
			}
			Eventually(func() int64 { return stored(ctx, on.Key()).Len() }).
				WithTimeout(15 * time.Second).Should(BeNumerically(">=", 1))
			Expect(controlSvc.Retrieve(ctx, on.Key(), off.Key())).
				To(HaveExactElements(HaveField("Resource", on.Key())))
			Expect(stored(ctx, off.Key()).Len()).To(BeZero())
		},
	)
})
