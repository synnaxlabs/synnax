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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channels of the messages of a task", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		plant cluster.Cluster
		ic    icd.ICD
		// temp holds numbers, and mode and text hold text.
		temp, mode, text icd.FieldKey
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		field := func(name string, v icd.JSONFieldVariant) icd.JSONField {
			f := icd.JSONField{Variant: v}
			f.SetBase(icd.JSONBaseField{
				Key: uuid.New(), Name: name, Scale: 1, Pointer: "/" + name,
			})
			return f
		}
		fields := []icd.JSONField{
			field("temp", icd.FloatJSONField{}),
			field("mode", icd.StringJSONField{}),
			field("text", icd.StringJSONField{}),
		}
		temp, mode, text = fields[0].Base().Key, fields[1].Base().Key,
			fields[2].Base().Key
		ic = icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{{
			Key:     uuid.New(),
			Name:    "Status",
			Payload: icd.Payload{Variant: icd.JSONPayload{Fields: fields}},
		}}}
		plant = cluster.Cluster{
			Name:    "Plant 1",
			Brokers: []net.Address{{Host: "kafka.example.com", Port: 9092}},
		}
		plant.SetDefaults()
		r := rack.Rack{
			Name:         "Stand",
			Integrations: []rack.Integration{cluster.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.ICD.NewWriter(tx).Create(ctx, &ic); err != nil {
				return err
			}
			if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			plant.Rack = r.Key
			return layer.Kafka.Clusters.NewWriter(tx).Create(ctx, &plant)
		})).To(Succeed())
	})

	createVirtual := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.StringT,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	retrieve := func(ctx context.Context, key channel.Key) (ch channel.Channel) {
		GinkgoHelper()
		Expect(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}

	// deploy stores a task that reads bindings from topic, gives it its channels, and
	// returns the bindings as they are stored.
	deploy := func(
		ctx context.Context,
		topic string,
		bindings ...icd.ReadBinding,
	) []icd.ReadBinding {
		GinkgoHelper()
		cfg := kafka.ReadConfig{
			Device: new(plant.Key),
			Topics: []kafka.ReadTopic{{
				Key:  "topic",
				Name: topic,
				Records: []kafka.ReadRecord{{
					Key: "record",
					ICD: ic.Key,
					Messages: []icd.ReadMessage{{
						Message: ic.Messages[0].Key, Bindings: bindings,
					}},
				}},
			}},
		}
		t := task.Task{
			Name:   uuid.New().String(),
			Rack:   new(plant.Rack),
			Type:   kafka.ReadTaskType,
			Config: MustSucceed(msgpack.NewEncodedJSON(cfg)),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.TaskProvision.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		var stored kafka.ReadConfig
		Expect(t.Config.Unmarshal(&stored)).To(Succeed())
		return stored.Topics[0].Records[0].Messages[0].Bindings
	}

	It("Should store a new text channel beside a new number", func(ctx SpecContext) {
		bound := deploy(
			ctx, "oven", icd.ReadBinding{Field: temp}, icd.ReadBinding{Field: mode},
		)
		Expect(bound).To(HaveLen(2))
		first, second := retrieve(ctx, bound[0].Channel), retrieve(ctx, bound[1].Channel)
		Expect(first.Name).To(Equal("Plant_1_oven_temp"))
		Expect(first.DataType).To(Equal(telem.Float64T))
		Expect(first.Virtual).To(BeFalse())
		Expect(second.Name).To(Equal("Plant_1_oven_mode"))
		Expect(second.DataType).To(Equal(telem.StringT))
		Expect(second.Virtual).To(BeFalse())
	})

	It("Should stream the new text of a message that stores nothing", func(
		ctx SpecContext,
	) {
		bound := deploy(ctx, "pump", icd.ReadBinding{Field: mode})
		Expect(retrieve(ctx, bound[0].Channel).Virtual).To(BeTrue())
	})

	It("Should keep each streamed channel when the message starts to store", func(
		ctx SpecContext,
	) {
		live := []channel.Channel{createVirtual(ctx), createVirtual(ctx)}
		bound := deploy(
			ctx,
			"valve",
			icd.ReadBinding{Field: mode, Channel: live[0].Key()},
			icd.ReadBinding{Field: temp},
			icd.ReadBinding{Field: text, Channel: live[1].Key()},
		)
		Expect(lo.Map(bound, func(b icd.ReadBinding, _ int) icd.FieldKey {
			return b.Field
		})).To(Equal([]icd.FieldKey{mode, temp, text}))
		Expect(bound[0].Channel).To(Equal(live[0].Key()))
		Expect(bound[2].Channel).To(Equal(live[1].Key()))
		Expect(retrieve(ctx, bound[1].Channel).Virtual).To(BeFalse())
		Expect(retrieve(ctx, live[0].Key())).To(Equal(live[0]))
	})
})
