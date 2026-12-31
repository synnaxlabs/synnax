// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("The channels that a legacy device stores", func() {
	var (
		m           icd.Message
		ic          icd.ICD
		speed, ramp channel.Channel
		dev         device.Device
	)
	BeforeEach(func(ctx SpecContext) {
		m = jsonMessage(
			"m",
			nil,
			jsonField("speed", "/speed", icd.FloatJSONField{}),
			jsonField("maxRamp", "/maxRamp", icd.FloatJSONField{}),
			jsonField("ts", "/ts", icd.TimestampJSONField{
				TimeFormat: payload.TimeFormatUnixSec,
			}),
		)
		ic = createICD(ctx, m)
		data := createChannels(ctx, telem.Float64T, telem.Float64T)
		speed, ramp = data[0], data[1]
		r := rack.Rack{
			Name:         "MQTT",
			Integrations: []rack.Integration{broker.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		dev = device.Device{
			Key:      uuid.New().String(),
			Rack:     r.Key,
			Location: "broker.local",
			Make:     "mqtt",
			Model:    "MQTT broker",
			Name:     "Plant " + uuid.New().String(),
		}
	})

	// move stores dev with props, and moves it.
	move := func(ctx SpecContext, props map[string]any, ins alamos.Instrumentation) {
		GinkgoHelper()
		dev.Properties = props
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.WrapWriter[device.Key, *device.Device](tx).
				Set(ctx, &dev); err != nil {
				return err
			}
			return mqttSvc.DeviceMigration(deviceSvc).Run(ctx, tx, ins)
		})).To(Succeed())
	}

	Describe("Reads", func() {
		// source returns the stored channels of one message.
		source := func(channels map[string]any) map[string]any {
			return map[string]any{"index": 0, "channels": channels}
		}
		// entry returns an entry on plant/a that binds the first fields of message to
		// channels.
		entry := func(message icd.Message, channels ...channel.Key) mqtt.PlainReadEntry {
			rm := icd.ReadMessage{Message: message.Key}
			for i, ch := range channels {
				rm.Bindings = append(rm.Bindings, icd.ReadBinding{
					Field: fieldKey(message, i), Channel: ch,
				})
			}
			return mqtt.PlainReadEntry{
				Topic: "plant/a", ICD: ic.Key, Messages: []icd.ReadMessage{rm},
			}
		}
		// fill moves dev, which stores reads, and returns the entries of a read task
		// that held entries.
		fill := func(
			ctx SpecContext,
			reads map[string]any,
			entries ...mqtt.ReadEntryVariant,
		) []mqtt.ReadEntry {
			GinkgoHelper()
			cfg := mqtt.ReadConfig{
				Key:    uuid.New(),
				Device: new(device.TypedKey(dev.Key)),
				Entries: lo.Map(entries, func(
					v mqtt.ReadEntryVariant, _ int,
				) mqtt.ReadEntry {
					return mqtt.ReadEntry{Variant: v}
				}),
			}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.ReadConfig](db).Set(ctx, &cfg)).
				To(Succeed())
			move(ctx, map[string]any{"read": reads}, alamos.Instrumentation{})
			var got mqtt.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *mqtt.ReadConfig](cfg.Key)), &got).
				Exec(ctx, db)).To(Succeed())
			return got.Entries
		}
		// plain returns the first message of e.
		plain := func(e mqtt.ReadEntry) icd.ReadMessage {
			GinkgoHelper()
			p, ok := e.Variant.(mqtt.PlainReadEntry)
			Expect(ok).To(BeTrue())
			return p.Messages[0]
		}
		bound := func(message icd.Message, field int, ch channel.Key) icd.ReadBinding {
			return icd.ReadBinding{Field: fieldKey(message, field), Channel: ch}
		}
		own := func() string { return "plant/a#" + m.Key.String() }

		It(
			"Should fill a field with no channel, and keep a field that is switched off "+
				"in the disabled bindings",
			func(ctx SpecContext) {
				rm := plain(fill(ctx, map[string]any{own(): source(map[string]any{
					"/speed": speed.Key(), "/maxRamp": ramp.Key(),
				})}, entry(m, 0))[0])
				Expect(
					rm.Bindings,
				).To(Equal([]icd.ReadBinding{bound(m, 0, speed.Key())}))
				Expect(rm.DisabledBindings).To(Equal([]icd.ReadBinding{
					bound(m, 1, ramp.Key()),
				}))
			},
		)

		It("Should keep the channel that a field holds", func(ctx SpecContext) {
			rm := plain(fill(ctx, map[string]any{own(): source(map[string]any{
				"/speed": ramp.Key(),
			})}, entry(m, speed.Key()))[0])
			Expect(rm.Bindings).To(Equal([]icd.ReadBinding{bound(m, 0, speed.Key())}))
			Expect(rm.DisabledBindings).To(BeEmpty())
		})

		It("Should leave out the time channel, a missing channel, and one of a type "+
			"that the field does not fit", func(ctx SpecContext) {
			idx := createChannels(ctx, telem.TimestampT)[0]
			text := createVirtual(ctx, telem.StringT)
			rm := plain(fill(ctx, map[string]any{own(): map[string]any{
				"index": idx.Key(),
				"channels": map[string]any{
					"/speed": text.Key(), "/maxRamp": 999999, "/ts": idx.Key(),
				},
			}}, entry(m, 0))[0])
			Expect(rm.Bindings).To(Equal([]icd.ReadBinding{bound(m, 0, 0)}))
			Expect(rm.DisabledBindings).To(BeEmpty())
		})

		It("Should not fill a field with the channel of another enabled field", func(
			ctx SpecContext,
		) {
			got := fill(ctx, map[string]any{own(): source(map[string]any{
				"/speed": speed.Key(),
			})}, entry(m, 0), entry(m, speed.Key()))
			Expect(plain(got[0]).Bindings).
				To(Equal([]icd.ReadBinding{bound(m, 0, 0)}))
		})

		It("Should fill the fields of a disabled entry", func(ctx SpecContext) {
			off := entry(m, 0)
			off.Disabled = true
			got := fill(ctx, map[string]any{own(): source(map[string]any{
				"/speed": speed.Key(),
			})}, off, entry(m, speed.Key()))
			Expect(plain(got[0]).Bindings).
				To(Equal([]icd.ReadBinding{bound(m, 0, speed.Key())}))
		})

		// The v0.61 Console stored the channels of a topic under the bare topic.
		Describe("Stored by topic", func() {
			It("Should fill the message that binds one of the channels", func(
				ctx SpecContext,
			) {
				other := jsonMessage(
					"other", nil, jsonField("speed", "/speed", icd.FloatJSONField{}),
				)
				ic = createICD(ctx, other, m)
				got := fill(ctx, map[string]any{"plant/a": source(map[string]any{
					"/speed": speed.Key(), "/maxRamp": ramp.Key(),
				})}, entry(other, 0), entry(m, speed.Key()))
				Expect(plain(got[0]).Bindings).
					To(Equal([]icd.ReadBinding{bound(other, 0, 0)}))
				Expect(plain(got[1]).DisabledBindings).
					To(Equal([]icd.ReadBinding{bound(m, 1, ramp.Key())}))
			})

			It("Should fill the first message when none binds one of the channels",
				func(ctx SpecContext) {
					got := fill(ctx, map[string]any{"plant/a": source(map[string]any{
						"/speed": speed.Key(),
					})}, entry(m, 0))
					Expect(plain(got[0]).Bindings).
						To(Equal([]icd.ReadBinding{bound(m, 0, speed.Key())}))
				},
			)

			It("Should fill no message that has a key of its own", func(
				ctx SpecContext,
			) {
				rm := plain(fill(ctx, map[string]any{
					own():     source(map[string]any{"/speed": speed.Key()}),
					"plant/a": source(map[string]any{"/maxRamp": ramp.Key()}),
				}, entry(m, 0))[0])
				Expect(rm.Bindings).
					To(Equal([]icd.ReadBinding{bound(m, 0, speed.Key())}))
				Expect(rm.DisabledBindings).To(BeEmpty())
			})
		})

		It("Should fill a tag", func(ctx SpecContext) {
			got := fill(ctx, map[string]any{
				"spBv1.0/g/n//Pressure/In": source(map[string]any{"": speed.Key()}),
			}, mqtt.SparkplugReadEntry{
				Group:    "g",
				EdgeNode: "n",
				Tag:      "Pressure/In",
			})
			Expect(got[0].Variant).To(HaveField("Channel", speed.Key()))
		})

		DescribeTable(
			"Should clear the type of a tag that names a float on another channel",
			func(ctx SpecContext, held, named telem.DataType, expected *telem.DataType) {
				ch := createChannels(ctx, held)[0].Key()
				got := fill(ctx, map[string]any{}, mqtt.SparkplugReadEntry{
					Group: "g", EdgeNode: "n", Tag: "Pressure/In",
					Channel: ch, DataType: &named,
				})
				Expect(got[0].Variant).To(SatisfyAll(
					HaveField("Channel", ch), HaveField("DataType", expected),
				))
			},
			Entry("an integer channel", telem.Int16T, telem.Float64T, nil),
			Entry("a text channel", telem.StringT, telem.Float64T, nil),
			Entry("but not a float channel",
				telem.Float32T, telem.Float64T, new(telem.Float64T)),
			Entry("but not the type of an integer",
				telem.Int16T, telem.Int32T, new(telem.Int32T)),
		)

		It("Should fill the task of a device that does not move", func(
			ctx SpecContext,
		) {
			dev.Location = ""
			rm := plain(fill(ctx, map[string]any{own(): source(map[string]any{
				"/speed": speed.Key(),
			})}, entry(m, 0))[0])
			Expect(rm.Bindings).To(Equal([]icd.ReadBinding{bound(m, 0, speed.Key())}))
		})
	})

	Describe("Commands", func() {
		var cmd channel.Channel
		BeforeEach(func(ctx SpecContext) { cmd = createVirtual(ctx, telem.Float64T) })
		target := func(command mqtt.WriteCommandVariant) mqtt.WriteTarget {
			return mqtt.WriteTarget{Variant: mqtt.SparkplugWriteTarget{
				Group:    "g",
				EdgeNode: "n",
				Device:   "d",
				Tag:      "Speed",
				TagType:  mqtt.SparkplugDataTypeDouble,
				Command:  mqtt.WriteCommand{Variant: command},
			}}
		}

		DescribeTable("Should fill a tag of a write task",
			func(
				ctx SpecContext,
				held func() mqtt.WriteCommandVariant,
				want func() channel.Key,
			) {
				cfg := mqtt.WriteConfig{
					Key:     uuid.New(),
					Device:  new(device.TypedKey(dev.Key)),
					Targets: []mqtt.WriteTarget{target(held())},
				}
				Expect(gorp.WrapWriter[uuid.UUID, *mqtt.WriteConfig](db).
					Set(ctx, &cfg)).To(Succeed())
				move(ctx, map[string]any{"write": map[string]any{
					"spBv1.0/g/n/d/Speed": cmd.Key(),
				}}, alamos.Instrumentation{})
				var got mqtt.WriteConfig
				Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.WriteConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *mqtt.WriteConfig](cfg.Key)), &got).
					Exec(ctx, db)).To(Succeed())
				Expect(got.Targets).To(Equal([]mqtt.WriteTarget{
					target(mqtt.ChannelWriteCommand{Channel: want()}),
				}))
			},
			Entry("with no command channel",
				func() mqtt.WriteCommandVariant { return mqtt.NoneWriteCommand{} },
				func() channel.Key { return cmd.Key() },
			),
			Entry("with only the name of one",
				func() mqtt.WriteCommandVariant {
					return mqtt.CreateWriteCommand{Name: "speed_cmd"}
				},
				func() channel.Key { return cmd.Key() },
			),
			Entry("but not over the channel that it holds",
				func() mqtt.WriteCommandVariant {
					return mqtt.ChannelWriteCommand{Channel: speed.Key()}
				},
				func() channel.Key { return speed.Key() },
			),
		)

		It("Should fill every target of one tag, and keep a channel that targets share",
			func(ctx SpecContext) {
				held := target(mqtt.ChannelWriteCommand{Channel: speed.Key()})
				none := target(mqtt.NoneWriteCommand{})
				cfg := mqtt.WriteConfig{
					Key:     uuid.New(),
					Device:  new(device.TypedKey(dev.Key)),
					Targets: []mqtt.WriteTarget{none, none, held, held},
				}
				Expect(gorp.WrapWriter[uuid.UUID, *mqtt.WriteConfig](db).
					Set(ctx, &cfg)).To(Succeed())
				move(ctx, map[string]any{"write": map[string]any{
					"spBv1.0/g/n/d/Speed": cmd.Key(),
				}}, alamos.Instrumentation{})
				var got mqtt.WriteConfig
				Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.WriteConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *mqtt.WriteConfig](cfg.Key)), &got).
					Exec(ctx, db)).To(Succeed())
				filled := target(mqtt.ChannelWriteCommand{Channel: cmd.Key()})
				Expect(got.Targets).To(Equal(
					[]mqtt.WriteTarget{filled, filled, held, held},
				))
			},
		)

		It("Should fill a tag of an edge task that names its command, and leave one "+
			"with no command", func(ctx SpecContext) {
			tag := func(name string, c mqtt.EdgeCommandVariant) mqtt.EdgeTag {
				return mqtt.EdgeTag{
					Key:     name,
					Name:    name,
					Channel: speed.Key(),
					TagType: mqtt.SparkplugDataTypeDouble,
					Command: mqtt.EdgeCommand{Variant: c},
				}
			}
			cfg := mqtt.EdgeConfig{
				Key:      uuid.New(),
				Device:   new(device.TypedKey(dev.Key)),
				Group:    "g",
				EdgeNode: "core",
				Tags: []mqtt.EdgeTag{
					tag("a", mqtt.CreateEdgeCommand{Name: "a_cmd"}),
					tag("b", mqtt.NoneEdgeCommand{}),
				},
			}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.EdgeConfig](db).Set(ctx, &cfg)).
				To(Succeed())
			move(ctx, map[string]any{"edge": map[string]any{
				"spBv1.0/g/core//a": cmd.Key(), "spBv1.0/g/core//b": ramp.Key(),
			}}, alamos.Instrumentation{})
			var got mqtt.EdgeConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.EdgeConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *mqtt.EdgeConfig](cfg.Key)), &got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Tags).To(Equal([]mqtt.EdgeTag{
				tag("a", mqtt.ChannelEdgeCommand{Channel: cmd.Key()}),
				tag("b", mqtt.NoneEdgeCommand{}),
			}))
		})

		It("Should fill the target of a topic before its message moves into an ICD",
			func(ctx SpecContext) {
				owner := device.TypedKey(dev.Key)
				dev.Properties = map[string]any{"write": map[string]any{
					"plant/setPoint": cmd.Key(),
				}}
				cfg := mqtt.WriteConfig{Key: uuid.New(), Device: new(owner)}
				staged := MustSucceed(json.Marshal(v3.InlineWrite{
					Targets: []v3.InlineTarget{{
						Key:   "t",
						Topic: "plant/setPoint",
						Channel: v3.ChannelField{
							Pointer: "/value", JSONType: payload.JSONTypeNumber,
						},
					}},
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
					if err := gorp.WrapWriter[uuid.UUID, *mqtt.WriteConfig](tx).
						Set(ctx, &cfg); err != nil {
						return err
					}
					err := tx.Set(ctx, v3.StagedTargetsKVKey(cfg.Key), staged)
					if err != nil {
						return err
					}
					return mqttSvc.ICDMigration(names, deviceSvc).
						Run(ctx, tx, alamos.Instrumentation{})
				})).To(Succeed())
				var got mqtt.WriteConfig
				Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.WriteConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *mqtt.WriteConfig](cfg.Key)), &got).
					Exec(ctx, db)).To(Succeed())
				t, ok := got.Targets[0].Variant.(mqtt.PlainWriteTarget)
				Expect(ok).To(BeTrue())
				Expect(t.Message.Bindings).To(HaveExactElements(
					HaveField("Variant", HaveField("Channel", cmd.Key())),
				))
			},
		)
	})

	Describe("Deleted channels", func() {
		// gone returns the key of a channel that is deleted.
		gone := func(ctx SpecContext) channel.Key {
			GinkgoHelper()
			ch := createVirtual(ctx, telem.Float64T)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
			return ch.Key()
		}

		It("Should leave a read field with no channel", func(ctx SpecContext) {
			held := mqtt.PlainReadEntry{
				Topic: "plant/a",
				ICD:   ic.Key,
				Messages: []icd.ReadMessage{{
					Message:  m.Key,
					Bindings: []icd.ReadBinding{{Field: fieldKey(m, 0)}},
				}},
			}
			cfg := mqtt.ReadConfig{
				Key:     uuid.New(),
				Device:  new(device.TypedKey(dev.Key)),
				Entries: []mqtt.ReadEntry{{Variant: held}},
			}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.ReadConfig](db).Set(ctx, &cfg)).
				To(Succeed())
			move(ctx, map[string]any{"read": map[string]any{
				"plant/a#" + m.Key.String(): map[string]any{
					"index": 0, "channels": map[string]any{"/speed": gone(ctx)},
				},
			}}, alamos.Instrumentation{})
			var got mqtt.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *mqtt.ReadConfig](cfg.Key)), &got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Entries).To(Equal([]mqtt.ReadEntry{{Variant: held}}))
		})

		It("Should leave a tag of a write task with no command channel", func(
			ctx SpecContext,
		) {
			targets := []mqtt.WriteTarget{{Variant: mqtt.SparkplugWriteTarget{
				Group:    "g",
				EdgeNode: "n",
				Tag:      "Speed",
				TagType:  mqtt.SparkplugDataTypeDouble,
				Command:  mqtt.WriteCommand{Variant: mqtt.NoneWriteCommand{}},
			}}}
			cfg := mqtt.WriteConfig{
				Key:     uuid.New(),
				Device:  new(device.TypedKey(dev.Key)),
				Targets: targets,
			}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.WriteConfig](db).Set(ctx, &cfg)).
				To(Succeed())
			move(ctx, map[string]any{"write": map[string]any{
				"spBv1.0/g/n//Speed": gone(ctx),
			}}, alamos.Instrumentation{})
			var got mqtt.WriteConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *mqtt.WriteConfig](cfg.Key)), &got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Targets).To(Equal(targets))
		})

		It("Should leave a tag of an edge task with the name of its command", func(
			ctx SpecContext,
		) {
			tags := []mqtt.EdgeTag{{
				Key:     "a",
				Name:    "a",
				Channel: speed.Key(),
				TagType: mqtt.SparkplugDataTypeDouble,
				Command: mqtt.EdgeCommand{
					Variant: mqtt.CreateEdgeCommand{Name: "a_cmd"},
				},
			}}
			cfg := mqtt.EdgeConfig{
				Key:      uuid.New(),
				Device:   new(device.TypedKey(dev.Key)),
				Group:    "g",
				EdgeNode: "core",
				Tags:     tags,
			}
			Expect(gorp.WrapWriter[uuid.UUID, *mqtt.EdgeConfig](db).Set(ctx, &cfg)).
				To(Succeed())
			move(ctx, map[string]any{"edge": map[string]any{
				"spBv1.0/g/core//a": gone(ctx),
			}}, alamos.Instrumentation{})
			var got mqtt.EdgeConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.EdgeConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *mqtt.EdgeConfig](cfg.Key)), &got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Tags).To(Equal(tags))
		})
	})

	DescribeTable("Should warn with no value of stored channels that do not decode",
		func(ctx SpecContext, kind string) {
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			move(ctx, map[string]any{kind: "hunter2"}, ins)
			entries := logs.FilterMessage(
				"dropped the stored channels of an MQTT device that do not decode",
			).All()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].ContextMap()).To(Equal(map[string]any{
				"key": dev.Key, "name": dev.Name, "kind": kind,
			}))
			Expect(mqttSvc.Brokers.NewRetrieve().
				Where(broker.MatchKeys(device.TypedKey(dev.Key))).
				Exists(ctx, db)).To(BeTrue())
		},
		Entry("for the reads", "read"),
		Entry("for the writes", "write"),
		Entry("for the edge commands", "edge"),
	)
})
