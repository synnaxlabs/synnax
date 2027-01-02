// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/can"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channels of task messages", Ordered, ContinueOnFailure, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		plant cluster.Cluster
		site  broker.Broker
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
			Name: "Plant 1",
			Brokers: []net.Address{
				{Host: "kafka.example.com", Port: new(uint16(9092))},
			},
		}
		plant.SetDefaults()
		r := rack.Rack{
			Name: "Stand",
			Integrations: []rack.Integration{
				cluster.Integration, broker.Integration, rack.IntegrationCAN,
			},
		}
		site = broker.Broker{
			Name: "Site", Address: net.Address{Host: "mqtt.example.com"},
		}
		site.SetDefaults()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.ICD.NewWriter(tx).Create(ctx, &ic); err != nil {
				return err
			}
			if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			plant.Rack, site.Rack = r.Key, r.Key
			if err := layer.Kafka.Clusters.NewWriter(tx).
				Create(ctx, &plant); err != nil {
				return err
			}
			return layer.MQTT.Brokers.NewWriter(tx).Create(ctx, &site)
		})).To(Succeed())
	})

	createVirtual := func(ctx context.Context, dt telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: dt,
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

	// create stores a task with cfg, gives it its channels, and decodes its stored
	// config into stored.
	create := func(ctx context.Context, taskType string, cfg, stored any) {
		GinkgoHelper()
		t := task.Task{
			Name:   uuid.New().String(),
			Rack:   new(plant.Rack),
			Type:   taskType,
			Config: MustSucceed(msgpack.NewEncodedJSON(cfg)),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.TaskProvision.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		Expect(t.Config.Unmarshal(stored)).To(Succeed())
	}

	// readOf returns the config of a task that reads bindings from topic.
	readOf := func(topic string, bindings ...icd.ReadBinding) kafka.ReadConfig {
		return kafka.ReadConfig{
			Device:      new(plant.Key),
			StartOffset: kafka.StartOffsetLatest,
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
	}

	// deploy stores a task that reads bindings from topic, gives it its channels, and
	// returns the bindings as they are stored.
	deploy := func(
		ctx context.Context,
		topic string,
		bindings ...icd.ReadBinding,
	) []icd.ReadBinding {
		GinkgoHelper()
		var stored kafka.ReadConfig
		create(ctx, kafka.ReadTaskType, readOf(topic, bindings...), &stored)
		return stored.Topics[0].Records[0].Messages[0].Bindings
	}

	DescribeTable(
		"Should take a channel out of",
		func(
			ctx SpecContext,
			taskType string,
			config func(ctx SpecContext, taken, kept channel.Key) any,
			remaining func(config msgpack.EncodedJSON, taken, kept channel.Key),
		) {
			taken := createVirtual(ctx, telem.Float64T)
			kept := createVirtual(ctx, telem.StringT)
			store := func(taskType string, config any) task.Task {
				GinkgoHelper()
				t := task.Task{
					Name:   uuid.New().String(),
					Rack:   new(plant.Rack),
					Type:   taskType,
					Config: MustSucceed(msgpack.NewEncodedJSON(config)),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Task.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				return t
			}
			old := store(taskType, config(ctx, taken.Key(), kept.Key()))
			into := store(kafka.ReadTaskType, readOf(
				"into", icd.ReadBinding{Field: temp, Channel: taken.Key()},
			))
			Expect(layer.TaskMove.Takes(ctx, db, []task.Key{into.Key}, nil)).
				To(Equal([]move.Take{{
					Task: into.Key, From: old.Key, Name: old.Name,
					Channels: []string{taken.Name},
				}}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := layer.TaskMove.NewWriter(tx, nil).
					Take(ctx, into.Key, []task.Key{old.Key})
				return err
			})).To(Succeed())
			Expect(layer.TaskMove.Takes(ctx, db, []task.Key{into.Key}, nil)).
				To(BeEmpty())
			var left task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(old.Key)).
				Entry(&left).
				Exec(ctx, db)).To(Succeed())
			remaining(left.Config, taken.Key(), kept.Key())
		},
		Entry("a message of a Kafka task", kafka.ReadTaskType,
			func(_ SpecContext, taken, kept channel.Key) any {
				return readOf("old",
					icd.ReadBinding{Field: temp, Channel: taken},
					icd.ReadBinding{Field: mode, Channel: kept},
				)
			},
			func(config msgpack.EncodedJSON, _, kept channel.Key) {
				GinkgoHelper()
				var c kafka.ReadConfig
				Expect(config.Unmarshal(&c)).To(Succeed())
				Expect(c.Topics[0].Records[0].Messages[0].Bindings).
					To(Equal([]icd.ReadBinding{{Field: mode, Channel: kept}}))
			},
		),
		Entry("an MQTT task that reads a message and a tag", mqtt.ReadTaskType,
			func(_ SpecContext, taken, kept channel.Key) any {
				message := mqtt.PlainReadEntry{
					Topic: "a", Qos: mqtt.QoSAtMostOnce, ICD: ic.Key,
					Messages: []icd.ReadMessage{{
						Message: ic.Messages[0].Key,
						Bindings: []icd.ReadBinding{
							{Field: temp, Channel: taken},
						},
					}},
				}
				message.Key = "message"
				tag := mqtt.SparkplugReadEntry{
					Group: "g", EdgeNode: "n", Tag: "t", Channel: kept,
				}
				tag.Key = "tag"
				return mqtt.ReadConfig{Device: &site.Key, Entries: []mqtt.ReadEntry{
					{Variant: message}, {Variant: tag},
				}}
			},
			func(config msgpack.EncodedJSON, _, kept channel.Key) {
				GinkgoHelper()
				var c mqtt.ReadConfig
				Expect(config.Unmarshal(&c)).To(Succeed())
				Expect(c.Entries).To(HaveExactElements(
					HaveField("Variant.Key", "tag"),
				))
			},
		),
		Entry("a Sparkplug tag of an MQTT task", mqtt.ReadTaskType,
			func(_ SpecContext, taken, kept channel.Key) any {
				entries := make([]mqtt.ReadEntry, 2)
				for i, ch := range []channel.Key{taken, kept} {
					tag := mqtt.SparkplugReadEntry{
						Group: "g", EdgeNode: "n", Tag: ch.String(), Channel: ch,
					}
					tag.Key = ch.String()
					entries[i] = mqtt.ReadEntry{Variant: tag}
				}
				return mqtt.ReadConfig{Device: &site.Key, Entries: entries}
			},
			func(config msgpack.EncodedJSON, _, kept channel.Key) {
				GinkgoHelper()
				var c mqtt.ReadConfig
				Expect(config.Unmarshal(&c)).To(Succeed())
				Expect(c.Entries).To(HaveExactElements(
					HaveField("Variant.Key", kept.String()),
				))
			},
		),
		Entry("the command of a Sparkplug edge node", mqtt.EdgeTaskType,
			func(_ SpecContext, taken, kept channel.Key) any {
				command := mqtt.ChannelEdgeCommand{Channel: taken}
				return mqtt.EdgeConfig{
					Device: &site.Key, Group: "g", EdgeNode: "n",
					Tags: []mqtt.EdgeTag{{
						Key: "a", Channel: kept,
						TagType: mqtt.SparkplugDataTypeString,
						Command: mqtt.EdgeCommand{Variant: command},
					}, {
						Key: "b", Channel: kept,
						TagType: mqtt.SparkplugDataTypeString,
						Command: mqtt.EdgeCommand{Variant: mqtt.ChannelEdgeCommand{
							Channel: kept,
						}},
					}},
				}
			},
			func(config msgpack.EncodedJSON, _, kept channel.Key) {
				GinkgoHelper()
				var c mqtt.EdgeConfig
				Expect(config.Unmarshal(&c)).To(Succeed())
				Expect(c.Tags).To(HaveLen(2))
				Expect(c.Tags[0].Channel).To(Equal(kept))
				Expect(c.Tags[0].Command.Variant).To(Equal(mqtt.NoneEdgeCommand{}))
				Expect(c.Tags[1].Command.Variant).
					To(Equal(mqtt.ChannelEdgeCommand{Channel: kept}))
			},
		),
		Entry("an endpoint of an HTTP task", "http_read",
			func(ctx SpecContext, taken, kept channel.Key) any {
				var site server.Server
				site.SetDefaults()
				site.Rack, site.Name = plant.Rack, uuid.New().String()
				site.Address.Host = "weather.example.com"
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.HTTP.Servers.NewWriter(tx).Create(ctx, &site)
				})).To(Succeed())
				endpoint := func(
					key string, field icd.FieldKey, ch channel.Key,
				) http.ReadEndpoint {
					return http.ReadEndpoint{
						Key: key, ICD: &ic.Key, Messages: []icd.ReadMessage{{
							Message:  ic.Messages[0].Key,
							Bindings: []icd.ReadBinding{{Field: field, Channel: ch}},
						}},
					}
				}
				return http.ReadConfig{
					Rate:   1,
					Device: &site.Key,
					Endpoints: []http.ReadEndpoint{
						endpoint("a", temp, taken), endpoint("b", mode, kept),
					},
				}
			},
			func(config msgpack.EncodedJSON, _, kept channel.Key) {
				GinkgoHelper()
				var c http.ReadConfig
				Expect(config.Unmarshal(&c)).To(Succeed())
				Expect(c.Endpoints).To(HaveExactElements(HaveField("Key", "b")))
			},
		),
		Entry("a CAN signal and its raw readings", "can_read",
			func(ctx SpecContext, taken, kept channel.Key) any {
				raw := createVirtual(ctx, telem.Float64T)
				b := canbus.Bus{
					Name: uuid.New().String(),
					Rack: plant.Rack,
					Adapter: canbus.Adapter{
						Variant: canbus.SocketcanAdapter{Interface: "can0"},
					},
				}
				b.SetDefaults()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.CAN.Buses.NewWriter(tx).Create(ctx, &b)
				})).To(Succeed())
				return can.ReadConfig{Device: new(b.Key), Entries: []bus.ReadEntry{{
					Key: "entry", ICD: ic.Key, Messages: []icd.ReadMessage{{
						Message: ic.Messages[0].Key,
						Bindings: []icd.ReadBinding{
							{
								Field: temp, Channel: taken,
								Raw: &scale.RawReadings{Channel: raw.Key()},
							},
							{Field: mode, Channel: kept},
						},
					}},
				}}}
			},
			func(config msgpack.EncodedJSON, _, kept channel.Key) {
				GinkgoHelper()
				var c can.ReadConfig
				Expect(config.Unmarshal(&c)).To(Succeed())
				Expect(c.Entries[0].Messages[0].Bindings).To(Equal([]icd.ReadBinding{
					{Field: mode, Channel: kept},
				}))
			},
		),
	)

	It("Should store a new text channel beside a new number", func(ctx SpecContext) {
		bound := deploy(
			ctx, "oven", icd.ReadBinding{Field: temp}, icd.ReadBinding{Field: mode},
		)
		Expect(bound).To(HaveLen(2))
		first := retrieve(ctx, bound[0].Channel)
		second := retrieve(ctx, bound[1].Channel)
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
		live := []channel.Channel{
			createVirtual(ctx, telem.StringT),
			createVirtual(ctx, telem.StringT),
		}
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

	// level returns a payload of one JSON field, temp, of the variant v.
	level := func(v icd.JSONFieldVariant) icd.Payload {
		f := icd.JSONField{Variant: v}
		f.SetBase(
			icd.JSONBaseField{Key: temp, Name: "level", Scale: 1, Pointer: "/temp"},
		)
		return icd.Payload{Variant: icd.JSONPayload{Fields: []icd.JSONField{f}}}
	}

	// signal returns the payload of a CAN message of one 8-bit signal, temp, with
	// factor.
	signal := func(factor float64) icd.Payload {
		return icd.Payload{Variant: icd.BinaryPayload{
			Identifier: &icd.Identifier{Variant: icd.CANIdentifier{
				ID: 0x100, Transport: icd.Transport{Variant: icd.FrameTransport{}},
			}},
			Fields: []icd.BinaryField{{Variant: icd.UnsignedBinaryField{
				BinaryBaseField: icd.BinaryBaseField{
					BaseField: icd.BaseField{Key: temp, Name: "level", Scale: factor},
					BitLength: 8,
					ByteOrder: icd.ByteOrderLittleEndian,
				},
			}}},
		}}
	}

	It("Should change a streamed integer channel to a float one in place for a field "+
		"that became a float, and read into it", func(ctx SpecContext) {
		live := createVirtual(ctx, telem.Int64T)
		tank := icd.ICD{Key: uuid.New(), Name: "Tank", Messages: []icd.Message{{
			Key:     uuid.New(),
			Name:    "Level",
			Payload: level(icd.IntegerJSONField{}),
		}}}
		bound := []icd.ReadBinding{{Field: temp, Channel: live.Key()}}
		rd := read.Read{ICD: tank.Key, Messages: []icd.ReadMessage{{
			Message: tank.Messages[0].Key, Bindings: bound,
		}}}
		cfg := readOf("tank")
		cfg.Topics[0].Records[0].ICD = rd.ICD
		cfg.Topics[0].Records[0].Messages = rd.Messages
		t := task.Task{
			Name:   uuid.New().String(),
			Rack:   new(plant.Rack),
			Type:   kafka.ReadTaskType,
			Config: MustSucceed(msgpack.NewEncodedJSON(cfg)),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.ICD.NewWriter(tx).Create(ctx, &tank); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		payload := []string{"messages", tank.Messages[0].Key.String(), "payload"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.ICD.NewWriter(tx).Apply(ctx, tank.Key, icd.NewSetAction(
				icd.SetPayload{Path: payload, Value: level(icd.FloatJSONField{})},
			)); err != nil {
				return err
			}
			var err error
			t, err = layer.TaskProvision.NewWriter(tx).Apply(ctx, t.Key)
			return err
		})).To(Succeed())
		var stored kafka.ReadConfig
		Expect(t.Config.Unmarshal(&stored)).To(Succeed())
		Expect(stored.Topics[0].Records[0].Messages[0].Bindings).To(Equal(bound))
		live.DataType = telem.Float64T
		Expect(retrieve(ctx, live.Key())).To(Equal(live))

		checker := MustSucceed(
			read.NewResolver(layer.ICD, icd.ReadChannels(layer.Channel)).
				NewChecker(ctx, db, []read.Read{rd}, nil, nil, nil),
		)
		Expect(checker.Read(rd, nil)).To(Succeed())
		samples, ok := MustSucceed2(
			MustSucceed(checker.Bind(rd)).Decode([]byte(`{"temp":1.5}`)),
		)
		Expect(ok).To(BeTrue())
		Expect(samples).To(Equal([]read.Sample{
			{Data: [][]byte{telem.NewSeriesV(1.5).Data}},
		}))
	})

	DescribeTable("Should change a stored integer channel to float64 in place when an "+
		"edit to its field makes the field send decimals",
		func(
			ctx SpecContext,
			whole, decimal func() icd.Payload,
			taskType string,
			config func(ctx SpecContext, ic icd.Key, m icd.ReadMessage) any,
		) {
			held := channel.Channel{
				Name: channeltestutil.UniqueChannelName(), DataType: telem.Int16T,
			}
			tank := icd.ICD{
				Key:  uuid.New(),
				Name: uuid.New().String(),
				Messages: []icd.Message{{
					Key: uuid.New(), Name: "Level", Payload: whole(),
				}},
			}
			t := task.Task{
				Name: uuid.New().String(), Rack: new(plant.Rack), Type: taskType,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Channel.NewWriter(tx).Create(ctx, &held); err != nil {
					return err
				}
				return layer.ICD.NewWriter(tx).Create(ctx, &tank)
			})).To(Succeed())
			t.Config = MustSucceed(msgpack.NewEncodedJSON(
				config(ctx, tank.Key, icd.ReadMessage{
					Message:  tank.Messages[0].Key,
					Bindings: []icd.ReadBinding{{Field: temp, Channel: held.Key()}},
				}),
			))
			path := []string{"messages", tank.Messages[0].Key.String(), "payload"}
			var deployed task.Task
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Task.NewWriter(tx).Create(ctx, &t); err != nil {
					return err
				}
				if err := layer.ICD.NewWriter(tx).Apply(ctx, tank.Key, icd.NewSetAction(
					icd.SetPayload{Path: path, Value: decimal()},
				)); err != nil {
					return err
				}
				var err error
				deployed, err = layer.TaskProvision.NewWriter(tx).Apply(ctx, t.Key)
				return err
			})).To(Succeed())
			Expect(deployed.Config).To(Equal(t.Config))
			held.DataType = telem.Float64T
			Expect(retrieve(ctx, held.Key())).To(Equal(held))
		},
		Entry("a JSON field that became a float, with no scale and no factor",
			func() icd.Payload { return level(icd.IntegerJSONField{}) },
			func() icd.Payload { return level(icd.FloatJSONField{}) },
			kafka.ReadTaskType,
			func(_ SpecContext, ic icd.Key, m icd.ReadMessage) any {
				cfg := readOf("level")
				cfg.Topics[0].Records[0].ICD = ic
				cfg.Topics[0].Records[0].Messages = []icd.ReadMessage{m}
				return cfg
			},
		),
		Entry("a CAN signal that got a factor",
			func() icd.Payload { return signal(1) },
			func() icd.Payload { return signal(0.1) },
			"can_read",
			func(ctx SpecContext, ic icd.Key, m icd.ReadMessage) any {
				b := canbus.Bus{
					Name: "Bus",
					Rack: plant.Rack,
					Adapter: canbus.Adapter{
						Variant: canbus.SocketcanAdapter{Interface: "can0"},
					},
				}
				b.SetDefaults()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.CAN.Buses.NewWriter(tx).Create(ctx, &b)
				})).To(Succeed())
				return can.ReadConfig{
					Device: new(b.Key),
					Entries: []bus.ReadEntry{{
						Key: "entry", ICD: ic, Messages: []icd.ReadMessage{m},
					}},
				}
			},
		),
	)

	It("Should change an integer channel to a float one in place for a field that is "+
		"read through a scale", func(ctx SpecContext) {
		volts := MustSucceed(scaletestutil.Create(ctx, db, layer.Scale, ""))
		held := channel.Channel{
			Name: channeltestutil.UniqueChannelName(), DataType: telem.Int64T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &held)
		})).To(Succeed())
		bound := icd.ReadBinding{Field: temp, Channel: held.Key(), Scale: &volts}
		Expect(deploy(ctx, "scaled", bound)).To(Equal([]icd.ReadBinding{bound}))
		held.DataType = telem.Float64T
		Expect(retrieve(ctx, held.Key())).To(Equal(held))
	})

	DescribeTable("Should give two fields that share a virtual channel one type that "+
		"both can take, whichever comes first",
		func(ctx SpecContext, scaled bool, first, second icd.JSONFieldVariant) {
			shared := createVirtual(ctx, telem.Uint8T)
			keys := []icd.FieldKey{uuid.New(), uuid.New()}
			// payload returns a payload of two fields of the variants.
			payload := func(variants ...icd.JSONFieldVariant) icd.Payload {
				fields := lo.Map(variants, func(
					v icd.JSONFieldVariant, i int,
				) icd.JSONField {
					f, name := icd.JSONField{Variant: v}, []string{"a", "b"}[i]
					f.SetBase(icd.JSONBaseField{
						Key: keys[i], Name: name, Scale: 1, Pointer: "/" + name,
					})
					return f
				})
				return icd.Payload{Variant: icd.JSONPayload{Fields: fields}}
			}
			rig := icd.ICD{
				Key:  uuid.New(),
				Name: uuid.New().String(),
				Messages: []icd.Message{{
					Key:     uuid.New(),
					Name:    "Rig",
					Payload: payload(icd.BooleanJSONField{}, icd.BooleanJSONField{}),
				}},
			}
			bindings := lo.Map(keys, func(key icd.FieldKey, _ int) icd.ReadBinding {
				return icd.ReadBinding{Field: key, Channel: shared.Key()}
			})
			if scaled {
				bindings[0].Scale = new(MustSucceed(
					scaletestutil.Create(ctx, db, layer.Scale, ""),
				))
			}
			cfg := readOf("rig")
			cfg.Topics[0].Records[0].ICD = rig.Key
			cfg.Topics[0].Records[0].Messages = []icd.ReadMessage{{
				Message: rig.Messages[0].Key, Bindings: bindings,
			}}
			t := task.Task{
				Name:   uuid.New().String(),
				Rack:   new(plant.Rack),
				Type:   kafka.ReadTaskType,
				Config: MustSucceed(msgpack.NewEncodedJSON(cfg)),
			}
			path := []string{"messages", rig.Messages[0].Key.String(), "payload"}
			var deployed task.Task
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				icds := layer.ICD.NewWriter(tx)
				if err := icds.Create(ctx, &rig); err != nil {
					return err
				}
				if err := layer.Task.NewWriter(tx).Create(ctx, &t); err != nil {
					return err
				}
				if err := icds.Apply(ctx, rig.Key, icd.NewSetAction(
					icd.SetPayload{Path: path, Value: payload(first, second)},
				)); err != nil {
					return err
				}
				var err error
				deployed, err = layer.TaskProvision.NewWriter(tx).Apply(ctx, t.Key)
				return err
			})).To(Succeed())
			Expect(deployed.Config).To(Equal(t.Config))
			shared.DataType = telem.Float64T
			Expect(retrieve(ctx, shared.Key())).To(Equal(shared))
		},
		Entry("a boolean, then a decimal", false,
			icd.BooleanJSONField{}, icd.FloatJSONField{}),
		Entry("a decimal, then an integer", false,
			icd.FloatJSONField{}, icd.IntegerJSONField{}),
		Entry("an integer, then a decimal", false,
			icd.IntegerJSONField{}, icd.FloatJSONField{}),
		Entry("a decimal through a scale, then an integer", true,
			icd.FloatJSONField{}, icd.IntegerJSONField{}),
	)

	It("Should refuse a message that binds no field before the task starts", func(
		ctx SpecContext,
	) {
		t := task.Task{
			Name:   uuid.New().String(),
			Rack:   new(plant.Rack),
			Type:   kafka.ReadTaskType,
			Config: MustSucceed(msgpack.NewEncodedJSON(readOf("idle"))),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.TaskProvision.NewWriter(tx).Apply(ctx, t.Key)
			return err
		})).To(MatchError("config.topics.0.records.0.messages.0: the task reads no " +
			`fields of message "Status"`))
	})

	It("Should make the channels of an MQTT topic and of a tag", func(ctx SpecContext) {
		plain := mqtt.PlainReadEntry{
			Key:   "plain",
			Topic: "line/1", Qos: mqtt.QoSAtMostOnce, ICD: ic.Key,
			Messages: []icd.ReadMessage{{
				Message:  ic.Messages[0].Key,
				Bindings: []icd.ReadBinding{{Field: temp}},
			}},
		}
		tag := mqtt.SparkplugReadEntry{
			Key:   "tag",
			Group: "plant", EdgeNode: "edge", Tag: "flow", DataType: new(telem.Int32T),
		}
		var stored mqtt.ReadConfig
		create(ctx, mqtt.ReadTaskType, mqtt.ReadConfig{
			Device:  new(site.Key),
			Entries: []mqtt.ReadEntry{{Variant: plain}, {Variant: tag}},
		}, &stored)
		read, ok := stored.Entries[0].Variant.(mqtt.PlainReadEntry)
		Expect(ok).To(BeTrue())
		Expect(retrieve(ctx, read.Messages[0].Bindings[0].Channel).Name).To(
			Equal("Site_line_1_temp"),
		)
		flow, ok := stored.Entries[1].Variant.(mqtt.SparkplugReadEntry)
		Expect(ok).To(BeTrue())
		ch := retrieve(ctx, flow.Channel)
		Expect(ch.Name).To(Equal("Site_plant_edge_flow"))
		Expect(ch.DataType).To(Equal(telem.Int32T))
	})

	DescribeTable(
		"Should keep the integer channel of a Sparkplug tag, unless its entry "+
			"names a decimal",
		func(ctx SpecContext, named *telem.DataType, expected telem.DataType) {
			held := channel.Channel{
				Name: channeltestutil.UniqueChannelName(), DataType: telem.Int16T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &held)
			})).To(Succeed())
			tag := mqtt.SparkplugReadEntry{
				Key: "tag", Group: "plant", EdgeNode: "edge", Tag: "flow",
				Channel: held.Key(), DataType: named,
			}
			var stored mqtt.ReadConfig
			create(ctx, mqtt.ReadTaskType, mqtt.ReadConfig{
				Device: new(site.Key), Entries: []mqtt.ReadEntry{{Variant: tag}},
			}, &stored)
			Expect(stored.Entries[0].Variant).To(Equal(tag))
			held.DataType = expected
			Expect(retrieve(ctx, held.Key())).To(Equal(held))
		},
		Entry("a decimal", new(telem.Float64T), telem.Float64T),
		Entry("an integer", new(telem.Int32T), telem.Int16T),
		Entry("no type, which keeps the channel", nil, telem.Int16T),
	)

	It("Should refuse a Sparkplug tag whose channel became a boolean", func(
		ctx SpecContext,
	) {
		held := createVirtual(ctx, telem.Float64T)
		t := task.Task{
			Name: uuid.New().String(),
			Rack: new(plant.Rack),
			Type: mqtt.ReadTaskType,
			Config: MustSucceed(msgpack.NewEncodedJSON(mqtt.ReadConfig{
				Device: new(site.Key),
				Entries: []mqtt.ReadEntry{{Variant: mqtt.SparkplugReadEntry{
					Key: "tag", Group: "plant", EdgeNode: "edge", Tag: "flow",
					Channel: held.Key(),
				}}},
			})),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Task.NewWriter(tx).Create(ctx, &t); err != nil {
				return err
			}
			return layer.Channel.NewWriter(tx).
				ChangeDataType(ctx, held.Key(), telem.BooleanT)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.TaskProvision.NewWriter(tx).Apply(ctx, t.Key)
			return err
		})).To(MatchError("config.entries.0.channel: channel " + held.Name +
			" holds boolean, but tag flow needs float64. Pick another channel or Create " +
			"channel, then deploy the task."))
		held.DataType = telem.BooleanT
		Expect(retrieve(ctx, held.Key())).To(Equal(held))
	})

	It(
		"Should refuse the integer command channel of a field that got a scale, and keep "+
			"its type",
		func(ctx SpecContext) {
			held := channel.Channel{
				Name: channeltestutil.UniqueChannelName(), DataType: telem.Int64T,
			}
			// payload returns a payload of one integer field, temp, that the ICD
			// scales.
			payload := func(scale float64) icd.Payload {
				f := icd.JSONField{Variant: icd.IntegerJSONField{}}
				f.SetBase(icd.JSONBaseField{
					Key: temp, Name: "level", Scale: scale, Pointer: "/level",
				})
				return icd.Payload{Variant: icd.JSONPayload{Fields: []icd.JSONField{f}}}
			}
			valve := icd.ICD{Key: uuid.New(), Name: "Valve", Messages: []icd.Message{{
				Key: uuid.New(), Name: "Set", Payload: payload(1),
			}}}
			target := mqtt.PlainWriteTarget{
				Key:   "target",
				Topic: "valve/set",
				Qos:   mqtt.QoSAtMostOnce,
				ICD:   valve.Key,
				Message: icd.WriteMessage{
					Message:  valve.Messages[0].Key,
					Bindings: make([]icd.WriteBinding, 1),
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Channel.NewWriter(tx).Create(ctx, &held); err != nil {
					return err
				}
				return layer.ICD.NewWriter(tx).Create(ctx, &valve)
			})).To(Succeed())
			target.Message.Bindings[0].Variant = icd.ChannelWriteBinding{
				Field:   temp,
				Channel: held.Key(),
			}
			t := task.Task{
				Name: uuid.New().String(),
				Rack: new(plant.Rack),
				Type: mqtt.WriteTaskType,
				Config: MustSucceed(msgpack.NewEncodedJSON(mqtt.WriteConfig{
					Device: new(
						site.Key,
					),
					Targets: []mqtt.WriteTarget{{Variant: target}},
				})),
			}
			path := []string{"messages", valve.Messages[0].Key.String(), "payload"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Task.NewWriter(tx).Create(ctx, &t); err != nil {
					return err
				}
				return layer.ICD.NewWriter(tx).Apply(ctx, valve.Key, icd.NewSetAction(
					icd.SetPayload{Path: path, Value: payload(0.5)},
				))
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.TaskProvision.NewWriter(tx).Apply(ctx, t.Key)
				return err
			})).To(MatchError(And(
				HavePrefix("config.targets.0.message.bindings.0.channel: "),
				ContainSubstring("holds int64, but field level of message Set"),
				ContainSubstring(
					"needs float64. Pick another channel or Create channel",
				),
			)))
			Expect(retrieve(ctx, held.Key())).To(Equal(held))
		},
	)

	It("Should make the command channels of an MQTT topic and of a tag", func(
		ctx SpecContext,
	) {
		plain := mqtt.PlainWriteTarget{
			Key:   "plain",
			Topic: "line/2", Qos: mqtt.QoSAtMostOnce, ICD: ic.Key,
			Message: icd.WriteMessage{
				Message: ic.Messages[0].Key,
				Bindings: lo.Map(
					[]icd.FieldKey{temp, mode, text},
					func(key icd.FieldKey, _ int) icd.WriteBinding {
						return icd.WriteBinding{Variant: icd.ChannelWriteBinding{
							WriteBaseBinding: icd.WriteBaseBinding{Field: key},
						}}
					},
				),
			},
		}
		tag := mqtt.SparkplugWriteTarget{
			Key:      "tag",
			Group:    "plant",
			EdgeNode: "edge",
			Tag:      "speed",
			TagType:  mqtt.SparkplugDataTypeFloat,
			Command: mqtt.WriteCommand{
				Variant: mqtt.CreateWriteCommand{Name: "pump_speed"},
			},
		}
		var stored mqtt.WriteConfig
		create(ctx, mqtt.WriteTaskType, mqtt.WriteConfig{
			Device:  new(site.Key),
			Targets: []mqtt.WriteTarget{{Variant: plain}, {Variant: tag}},
		}, &stored)
		sent, ok := stored.Targets[0].Variant.(mqtt.PlainWriteTarget)
		Expect(ok).To(BeTrue())
		Expect(lo.Map(sent.Message.Bindings, func(b icd.WriteBinding, _ int) string {
			bound, ok := b.Variant.(icd.ChannelWriteBinding)
			Expect(ok).To(BeTrue())
			return retrieve(ctx, bound.Channel).Name
		})).To(Equal([]string{
			"Site_line_2_temp_cmd", "Site_line_2_mode_cmd", "Site_line_2_text_cmd",
		}))
		speed, ok := stored.Targets[1].Variant.(mqtt.SparkplugWriteTarget)
		Expect(ok).To(BeTrue())
		command, ok := speed.Command.Variant.(mqtt.ChannelWriteCommand)
		Expect(ok).To(BeTrue())
		ch := retrieve(ctx, command.Channel)
		Expect(ch.Name).To(Equal("pump_speed"))
		Expect(ch.DataType).To(Equal(telem.Float32T))
	})

	It("Should keep one command channel on each MQTT target that holds it", func(
		ctx SpecContext,
	) {
		shared := channel.Channel{
			Name: "line_set", DataType: telem.Float64T, Virtual: true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &shared)
		})).To(Succeed())
		plain := func(topic string) mqtt.WriteTarget {
			t := mqtt.PlainWriteTarget{
				Key:   topic,
				Topic: topic, Qos: mqtt.QoSAtMostOnce, ICD: ic.Key,
				Message: icd.WriteMessage{
					Message: ic.Messages[0].Key,
					Bindings: append(
						[]icd.WriteBinding{{Variant: icd.ChannelWriteBinding{
							WriteBaseBinding: icd.WriteBaseBinding{Field: temp},
							Channel:          shared.Key(),
						}}},
						lo.Map([]icd.FieldKey{mode, text}, func(
							key icd.FieldKey, _ int,
						) icd.WriteBinding {
							return icd.WriteBinding{Variant: icd.ValueWriteBinding{
								WriteBaseBinding: icd.WriteBaseBinding{Field: key},
								Value: icd.WriteValue{
									Variant: icd.StringWriteValue{Value: "on"},
								},
							}}
						})...,
					),
				},
			}
			return mqtt.WriteTarget{Variant: t}
		}
		tag := func(name string) mqtt.WriteTarget {
			t := mqtt.SparkplugWriteTarget{
				Key:      name,
				Group:    "plant",
				EdgeNode: "edge",
				Tag:      name,
				TagType:  mqtt.SparkplugDataTypeDouble,
				Command: mqtt.WriteCommand{
					Variant: mqtt.ChannelWriteCommand{Channel: shared.Key()},
				},
			}
			return mqtt.WriteTarget{Variant: t}
		}
		targets := []mqtt.WriteTarget{
			plain("line/1"), plain("line/2"), tag("setPV"), tag("set_p_v"),
		}
		var stored mqtt.WriteConfig
		create(ctx, mqtt.WriteTaskType, mqtt.WriteConfig{
			Device: new(site.Key), Targets: targets,
		}, &stored)
		Expect(lo.Map(stored.Targets, func(t mqtt.WriteTarget, _ int) channel.Key {
			switch t := t.Variant.(type) {
			case mqtt.PlainWriteTarget:
				if b, ok := t.Message.Bindings[0].Variant.(icd.ChannelWriteBinding); ok {
					return b.Channel
				}
			case mqtt.SparkplugWriteTarget:
				if c, ok := t.Command.Variant.(mqtt.ChannelWriteCommand); ok {
					return c.Channel
				}
			}
			return 0
		})).To(Equal(
			[]channel.Key{shared.Key(), shared.Key(), shared.Key(), shared.Key()},
		))
	})

	It("Should keep the text and the boolean commands that an MQTT target holds", func(
		ctx SpecContext,
	) {
		held := []channel.Channel{
			createVirtual(ctx, telem.BooleanT), createVirtual(ctx, telem.StringT),
		}
		send := func(field icd.FieldKey, ch channel.Key) icd.WriteBinding {
			return icd.WriteBinding{Variant: icd.ChannelWriteBinding{
				WriteBaseBinding: icd.WriteBaseBinding{Field: field}, Channel: ch,
			}}
		}
		target := mqtt.PlainWriteTarget{
			Key:   "hold",
			Topic: "line/hold", Qos: mqtt.QoSAtMostOnce, ICD: ic.Key,
			Message: icd.WriteMessage{
				Message: ic.Messages[0].Key,
				Bindings: []icd.WriteBinding{
					send(temp, held[0].Key()), send(mode, held[1].Key()), send(text, 0),
				},
			},
		}
		var stored mqtt.WriteConfig
		create(ctx, mqtt.WriteTaskType, mqtt.WriteConfig{
			Device: new(site.Key), Targets: []mqtt.WriteTarget{{Variant: target}},
		}, &stored)
		plain, ok := stored.Targets[0].Variant.(mqtt.PlainWriteTarget)
		Expect(ok).To(BeTrue())
		Expect(plain.Message.Bindings[:2]).To(Equal(target.Message.Bindings[:2]))
		for _, ch := range held {
			Expect(retrieve(ctx, ch.Key())).To(Equal(ch))
		}
	})

	It("Should make the command channel of a tag of an edge node", func(
		ctx SpecContext,
	) {
		source := channel.Channel{Name: "tank_level", DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &source)
		})).To(Succeed())
		tag := func(key string, command mqtt.EdgeCommand) mqtt.EdgeTag {
			t := mqtt.EdgeTag{
				Key:     key,
				Channel: source.Key(),
				Name:    "level " + key,
				TagType: mqtt.SparkplugDataTypeFloat,
				Command: command,
			}
			return t
		}
		var stored mqtt.EdgeConfig
		create(ctx, mqtt.EdgeTaskType, mqtt.EdgeConfig{
			Device: new(site.Key), Group: "plant", EdgeNode: "gateway",
			Tags: []mqtt.EdgeTag{
				tag("none", mqtt.EdgeCommand{Variant: mqtt.NoneEdgeCommand{}}),
				tag("named", mqtt.EdgeCommand{
					Variant: mqtt.CreateEdgeCommand{Name: "level_setpoint"},
				}),
			},
		}, &stored)
		Expect(stored.Tags[0].Command.Variant).To(Equal(mqtt.NoneEdgeCommand{}))
		command, ok := stored.Tags[1].Command.Variant.(mqtt.ChannelEdgeCommand)
		Expect(ok).To(BeTrue())
		ch := retrieve(ctx, command.Channel)
		Expect(ch.Name).To(Equal("level_setpoint"))
		Expect(ch.DataType).To(Equal(telem.Float32T))
	})

	Describe("HTTP endpoints", func() {
		var (
			api     server.Server
			get     icd.Message
			put     icd.Message
			base    icd.Message
			unit    icd.HTTPParameter
			service icd.ICD
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			payload := icd.Payload{Variant: icd.TextPayload{Delimiter: ","}}
			unit = icd.HTTPParameter{
				Key: uuid.New(), Name: "unit", Location: icd.HTTPParameterLocationPath,
			}
			status := icd.Message{
				Key: uuid.New(), Name: "Unit", Payload: ic.Messages[0].Payload,
			}
			replies := []icd.MessageKey{status.Key}
			get = icd.Message{
				Key: uuid.New(), Name: "Read unit", Payload: payload, Replies: replies,
				HTTP: &icd.HTTPRequest{
					Method:     xhttp.MethodGet,
					Path:       "/units/{unit}",
					Parameters: []icd.HTTPParameter{unit},
				},
			}
			base = icd.Message{
				Key: uuid.New(), Name: "Read all", Payload: payload, Replies: replies,
				HTTP: &icd.HTTPRequest{Method: xhttp.MethodGet},
			}
			put = icd.Message{
				Key: uuid.New(), Name: "Set unit", Payload: ic.Messages[0].Payload,
				HTTP: &icd.HTTPRequest{Method: xhttp.MethodPut, Path: "/setpoint"},
			}
			service = icd.ICD{
				Name: "Weather", Messages: []icd.Message{status, get, put, base},
			}
			api.SetDefaults()
			api.Rack, api.Name = plant.Rack, "Weather API"
			api.Address.Host = "weather.example.com"
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.ICD.NewWriter(tx).Create(ctx, &service); err != nil {
					return err
				}
				return layer.HTTP.Servers.NewWriter(tx).Create(ctx, &api)
			})).To(Succeed())
		})

		// read returns an endpoint that sends request and reads the number of the
		// reply.
		read := func(request icd.WriteMessage) http.ReadEndpoint {
			return http.ReadEndpoint{
				Key:     uuid.New().String(),
				ICD:     &service.Key,
				Request: &request,
				Messages: []icd.ReadMessage{{
					Message:  service.Messages[0].Key,
					Bindings: []icd.ReadBinding{{Field: temp}},
				}},
			}
		}

		It("Should name the channels of a read after the server and the path", func(
			ctx SpecContext,
		) {
			at := read(icd.WriteMessage{
				Message: get.Key,
				Bindings: []icd.WriteBinding{{Variant: icd.ValueWriteBinding{
					WriteBaseBinding: icd.WriteBaseBinding{Field: unit.Key},
					Value: icd.WriteValue{
						Variant: icd.StringWriteValue{Value: "3"},
					},
				}}},
			})
			off := read(icd.WriteMessage{Message: base.Key})
			off.Disabled = true
			var stored http.ReadConfig
			create(ctx, "http_read", http.ReadConfig{
				Rate:   1,
				Device: &api.Key,
				Endpoints: []http.ReadEndpoint{
					at, read(icd.WriteMessage{Message: base.Key}), off,
				},
			}, &stored)
			keys := lo.Map(stored.Endpoints, func(
				ep http.ReadEndpoint, _ int,
			) channel.Key {
				return ep.Messages[0].Bindings[0].Channel
			})
			Expect(retrieve(ctx, keys[0]).Name).To(Equal("Weather_API_units_3_temp"))
			Expect(retrieve(ctx, keys[1]).Name).To(Equal("Weather_API_temp"))
			Expect(keys[2]).To(BeZero())
		})

		It("Should name the command channels of a write after the server and the path",
			func(ctx SpecContext) {
				var stored http.WriteConfig
				create(ctx, "http_write", http.WriteConfig{
					Device: &api.Key,
					Endpoints: []http.WriteEndpoint{{
						Key: uuid.New().String(),
						ICD: &service.Key,
						Message: &icd.WriteMessage{
							Message: put.Key,
							Bindings: lo.Map(
								[]icd.FieldKey{temp, mode, text},
								func(key icd.FieldKey, _ int) icd.WriteBinding {
									return icd.WriteBinding{
										Variant: icd.ChannelWriteBinding{
											WriteBaseBinding: icd.WriteBaseBinding{
												Field: key,
											},
										},
									}
								},
							),
						},
					}},
				}, &stored)
				Expect(lo.Map(stored.Endpoints[0].Message.Bindings, func(
					b icd.WriteBinding, _ int,
				) string {
					bound, ok := b.Variant.(icd.ChannelWriteBinding)
					Expect(ok).To(BeTrue())
					return retrieve(ctx, bound.Channel).Name
				})).To(Equal([]string{
					"Weather_API_setpoint_temp_cmd",
					"Weather_API_setpoint_mode_cmd",
					"Weather_API_setpoint_text_cmd",
				}))
			},
		)

		It("Should refuse a task with no server at its device", func(ctx SpecContext) {
			t := task.Task{
				Name: uuid.New().String(),
				Rack: new(plant.Rack),
				Type: "http_read",
				Config: MustSucceed(msgpack.NewEncodedJSON(http.ReadConfig{
					Rate: 1, Endpoints: []http.ReadEndpoint{
						read(icd.WriteMessage{Message: base.Key}),
					},
				})),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.TaskProvision.NewWriter(tx).Create(ctx, &t)
			})).To(MatchError(ContainSubstring("device: choose a server")))
		})
	})
})
