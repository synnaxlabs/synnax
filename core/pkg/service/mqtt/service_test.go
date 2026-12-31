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
	"maps"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		db           *gorp.DB
		node         testutil.Node
		channels     *channel.Service
		enumerations *enumeration.Service
		icds         *icd.Service
		svc          *mqtt.Service
		tasks        *tasktestutil.Tasks
		statuses     *status.Service
		racks        *rack.Service
		scales       *scale.Service
	)
	BeforeEach(func(ctx SpecContext) {
		// The suite's Core holds a mqtt service and a task service of its own.
		node = testutil.NewNode(ctx)
		db = node.DB
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: NameRules(),
		}))
		channels = OpenService(ctx, node, statuses, groups)
		enumerations = MustOpen(enumeration.OpenService(
			ctx,
			enumeration.ServiceConfig{DB: db},
		))
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		icds = MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
			DB:          db,
			ImEx:        imex.NewService(),
			Enumeration: enumerations,
			Scale:       scales,
		}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    node.Identity.HostKey,
			Status:     statuses,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		}))
		secrets := secrettestutil.OpenService(
			ctx,
			db,
			secret.ServiceConfig{EncryptionKey: secret.NewEncryptionKey()},
		)
		svc = MustOpen(mqtt.OpenService(ctx, mqtt.ServiceConfig{
			DB:          db,
			Channel:     channels,
			ICD:         icds,
			Enumeration: enumerations,
			Status:      statuses,
			Secret:      secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      db,
					Secret:  secrets,
					Status:  statuses,
					Rack:    racks.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack: racks,
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: statuses,
			Rack:   racks,
			Stores: svc.Stores(),
		}))
	})

	// taskStatus returns the status of the task with the given key.
	taskStatus := func(ctx context.Context, key task.Key) task.Status {
		GinkgoHelper()
		var st task.Status
		Expect(statuses.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
			Entry(&st).
			Exec(ctx, db)).To(Succeed())
		return st
	}

	// createPing creates an ICD whose one message, Ping, has no fields.
	createPing := func(ctx context.Context) icd.ICD {
		GinkgoHelper()
		ic := icd.ICD{Name: "Plant", Messages: []icd.Message{jsonMessage("Ping", nil)}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdtestutil.Create(ctx, tx, icds, &ic)
		})).To(Succeed())
		return ic
	}

	// createBroker creates a broker with key on a new rack that runs MQTT.
	createBroker := func(ctx context.Context, key mqttbroker.Key) mqttbroker.Broker {
		GinkgoHelper()
		r := rack.Rack{
			Name:         "MQTT",
			Integrations: []rack.Integration{mqttbroker.Integration},
		}
		b := mqttbroker.Broker{Key: key, Name: "Plant"}
		b.SetDefaults()
		b.Address.Host = "127.0.0.1"
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := racks.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			b.Rack = r.Key
			return svc.Brokers.NewWriter(tx).Create(ctx, &b)
		})).To(Succeed())
		return b
	}

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string) {
				Expect(mqtt.OpenService(ctx, mqtt.ServiceConfig{})).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db"),
			Entry("channel", "channel"),
			Entry("ICD", "icd"),
			Entry("enumeration", "enumeration"),
			Entry("status", "status"),
			Entry("secret", "secret"),
			Entry("certificate", "certificate"),
			Entry("rack", "rack"),
		)
	})

	Describe("Stores", func() {
		It("Should expose one store per MQTT task type", func() {
			stores := svc.Stores()
			types := make([]string, len(stores))
			for i, s := range stores {
				types[i] = s.Type()
			}
			Expect(types).To(ConsistOf(
				mqtt.ReadTaskType,
				mqtt.WriteTaskType,
				mqtt.ScanTaskType,
				mqtt.EdgeTaskType,
			))
		})
	})

	Describe("Normalize", func() {
		DescribeTable(
			"Should import a config at versions 1 to 3 and reject a later version",
			func(ctx SpecContext, store func(*mqtt.Service) config.Store) {
				s := store(svc)
				Expect(s.Format().Version).To(BeEquivalentTo(3))
				MustSucceed(
					MustSucceed(
						s.Decode(ctx, 1, msgpack.EncodedJSON{}),
					).Normalize(ctx, db),
				)
				MustSucceed(
					MustSucceed(
						s.Decode(ctx, 2, msgpack.EncodedJSON{}),
					).Normalize(ctx, db),
				)
				MustSucceed(
					MustSucceed(
						s.Decode(ctx, 3, msgpack.EncodedJSON{}),
					).Normalize(ctx, db),
				)
				newer := "this Core supports %q up to version 3, and the file has version 4"
				Expect(s.Decode(ctx, 4, msgpack.EncodedJSON{})).Error().
					To(MatchError(ContainSubstring(newer, s.Type())))
			},
			Entry("read", func(s *mqtt.Service) config.Store { return s.Read }),
			Entry("write", func(s *mqtt.Service) config.Store { return s.Write }),
			Entry("scan", func(s *mqtt.Service) config.Store { return s.Scan }),
			Entry("edge", func(s *mqtt.Service) config.Store { return s.Edge }),
		)

		It("Should keep an edge tag whose command channel is missing, with no command",
			func(ctx SpecContext) {
				data := MustSucceed(MustSucceed(svc.Edge.Decode(
					ctx,
					3,
					msgpack.EncodedJSON{
						"group":     "plant",
						"edge_node": "synnax",
						"tags": []any{map[string]any{
							"key":  "tag-1",
							"name": "pressure",
							"command": map[string]any{
								"type":    "channel",
								"channel": 424242,
							},
						}},
					},
				)).Normalize(ctx, db))
				Expect(data["tags"]).To(HaveExactElements(SatisfyAll(
					HaveKeyWithValue("name", "pressure"),
					HaveKeyWithValue("command", HaveKeyWithValue("type", "none")),
				)))
			},
		)

		It("Should import a v2 read config as the same config at v3", func(
			ctx SpecContext,
		) {
			b := createBroker(ctx, device.TypedKey("broker-1"))
			m := jsonMessage(
				"Status", nil, jsonField("temp", "/temp", icd.FloatJSONField{}),
			)
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, icds, &ic)
			})).To(Succeed())
			plain := icdEntry("plant/status", ic, readMessage(m, map[string]any{
				"field": fieldKey(m, 0), "data_type": "float32",
			}))
			plain["qos"] = "exactly_once"
			plain["retained_ignored"] = true
			cfg := msgpack.EncodedJSON{"device": "broker-1", "entries": []any{
				plain,
				map[string]any{
					"key":       "tag",
					"type":      "sparkplug",
					"disabled":  true,
					"group":     "plant",
					"edge_node": "line1",
					"tag":       "temp",
					"data_type": "int32",
				},
			}}
			current := maps.Clone(cfg)
			current["device"] = b.Key
			v3 := MustSucceed(
				MustSucceed(svc.Read.Decode(ctx, 3, current)).Normalize(ctx, db),
			)
			Expect(v3["entries"]).To(HaveLen(2))
			Expect(
				MustSucceed(svc.Read.Decode(ctx, 2, cfg)).Normalize(ctx, db),
			).To(Equal(v3))
		})

		It("Should keep a Sparkplug target whose command channel is missing, with "+
			"no command", func(ctx SpecContext) {
			b := createBroker(ctx, uuid.New())
			cfg := msgpack.EncodedJSON{"device": b.Key, "targets": []any{
				map[string]any{
					"key":       "valve",
					"type":      "sparkplug",
					"group":     "plant",
					"edge_node": "line1",
					"tag":       "valve",
					"command":   map[string]any{"type": "channel", "channel": 999999},
				},
			}}
			normalized := MustSucceed(
				MustSucceed(svc.Write.Decode(ctx, 3, cfg)).Normalize(ctx, db),
			)
			var got mqtt.WriteConfig
			Expect(normalized.Unmarshal(&got)).To(Succeed())
			Expect(got.Targets).To(HaveLen(1))
			target, ok := got.Targets[0].Variant.(mqtt.SparkplugWriteTarget)
			Expect(ok).To(BeTrue())
			Expect(target.Tag).To(Equal("valve"))
			Expect(target.Command.Variant).To(Equal(mqtt.NoneWriteCommand{}))
		})
	})

	Describe("Write", func() {
		It("Should store a plain read entry with its schema defaults", func(
			ctx SpecContext,
		) {
			b := createBroker(ctx, uuid.New())
			ic := icd.ICD{Name: "Plant"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, icds, &ic)
			})).To(Succeed())
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"device": b.Key,
				"entries": []any{map[string]any{
					"key":   "entry-1",
					"type":  "plain",
					"topic": "plant/line1/temperature",
					"icd":   ic.Key,
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["device"]).To(Equal(b.Key.String()))
			Expect(data["entries"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("topic", "plant/line1/temperature"),
				HaveKeyWithValue("qos", "at_most_once"),
				HaveKeyWithValue("retained_ignored", false),
				HaveKeyWithValue("messages", BeEmpty()),
			)))
		})

		DescribeTable("Should give the stored name and the default name of a channel",
			func(
				ctx SpecContext,
				store func() config.Store,
				list string,
				entry map[string]any,
				fallback string,
			) {
				b := createBroker(ctx, uuid.New())
				entry["key"] = "a"
				if list == "entries" {
					entry["name"] = "engine.fuel."
				} else {
					entry["command"] = map[string]any{
						"type": "create",
						"name": "engine.fuel.",
					}
				}
				key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
					"device": b.Key, list: []any{entry},
				}))
				Expect(store().Slots(ctx, db, key)).To(HaveExactElements(SatisfyAll(
					HaveField("Name", "engine.fuel."),
					HaveField("Default", HaveSuffix(fallback)),
				)))
			},
			Entry("read entry", func() config.Store { return svc.Read }, "entries",
				map[string]any{
					"type":      "sparkplug",
					"group":     "g",
					"edge_node": "n",
					"tag":       "Tank.PV",
				}, "_g_n_Tank_PV"),
			Entry("write target", func() config.Store { return svc.Write }, "targets",
				map[string]any{
					"type":      "sparkplug",
					"group":     "g",
					"edge_node": "n",
					"tag":       "Tank.PV",
				}, "_g_n_Tank_PV_cmd"),
			Entry("edge tag", func() config.Store { return svc.Edge }, "tags",
				map[string]any{"name": "Tank.PV"}, "Tank_PV_cmd"),
		)

		It("Should reject a null read entry", func(ctx SpecContext) {
			Expect(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"entries": []any{nil},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("config.entries.0.type: required"),
			))
		})

		It("Should store no data type for a Sparkplug read entry that names none", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
				"entries": []any{map[string]any{
					"key":       "entry-1",
					"type":      "sparkplug",
					"group":     "plant",
					"edge_node": "line1",
					"tag":       "temperature",
				}},
			}))
			data := MustSucceed(svc.Read.Read(ctx, db, key))
			Expect(data["entries"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("edge_node", "line1"),
				Not(HaveKey("data_type")),
			)))
		})

		It("Should apply scan config schema defaults to absent fields", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Scan, msgpack.EncodedJSON{}))
			data := MustSucceed(svc.Scan.Read(ctx, db, key))
			Expect(data["rate"]).To(BeNumerically("==", 0.2))
		})

		It("Should default an edge node tag to the double type", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc.Edge, msgpack.EncodedJSON{
				"group":     "plant",
				"edge_node": "synnax",
				"tags":      []any{map[string]any{"key": "tag-1", "name": "pressure"}},
			}))
			data := MustSucceed(svc.Edge.Read(ctx, db, key))
			Expect(data["tags"]).To(HaveExactElements(
				HaveKeyWithValue("tag_type", "double"),
			))
		})

		It("Should return the validation error for an invalid QoS", func(
			ctx SpecContext,
		) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"entries": []any{map[string]any{"type": "plain", "qos": "twice"}},
			})).Error().
				To(MatchError(ContainSubstring("twice")))
		})

		It("Should return the validation error for an unknown entry type", func(
			ctx SpecContext,
		) {
			Expect(svc.Read.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"entries": []any{map[string]any{"type": "amqp"}},
			})).Error().
				To(MatchError(ContainSubstring("amqp")))
		})
	})

	Describe("Read config", func() {
		// createChannel creates a stored channel of dt.
		createChannel := func(
			ctx context.Context,
			dt telem.DataType,
		) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: dt,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}

		// format is an ICD with a Status message of a timestamp, a float, a string, a
		// bytes field at the root, and a scaled integer, a Stamped message of a
		// timestamp with a default, and channels to bind them to.
		type format struct {
			ic                             icd.ICD
			m, stamped                     icd.Message
			stamp, value, text, count, doc channel.Channel
		}

		createFormat := func(ctx context.Context) format {
			GinkgoHelper()
			m := jsonMessage("Status", nil,
				jsonField("ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
				}),
				jsonField("temp", "/temp", icd.FloatJSONField{}),
				jsonField("state", "/state", icd.StringJSONField{}),
				jsonField("raw", "", icd.BytesJSONField{}),
				icd.JSONField{Variant: icd.IntegerJSONField{
					JSONBaseField: icd.JSONBaseField{
						Key: uuid.New(), Name: "count", Pointer: "/count", Scale: 2,
					},
				}},
			)
			stamped := jsonMessage("Stamped", nil, jsonField(
				"ts", "/ts", icd.TimestampJSONField{
					TimeFormat: payload.TimeFormatUnixSec,
					Default: &icd.TimestampDefault{
						Variant: icd.ConstantTimestampDefault{Value: telem.SecondTS},
					},
				},
			))
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m, stamped}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, icds, &ic)
			})).To(Succeed())
			return format{
				ic:      ic,
				m:       m,
				stamped: stamped,
				stamp:   createChannel(ctx, telem.TimestampT),
				value:   createChannel(ctx, telem.Float64T),
				text:    createChannel(ctx, telem.StringT),
				count:   createChannel(ctx, telem.Int64T),
				doc:     createChannel(ctx, telem.JSONT),
			}
		}

		// tagOf returns a Sparkplug B entry of a tag on ch.
		tagOf := func(ch channel.Channel) map[string]any {
			return map[string]any{
				"key":       "tag",
				"type":      "sparkplug",
				"group":     "plant",
				"edge_node": "line1",
				"tag":       "temp",
				"channel":   ch.Key(),
			}
		}

		readConfigOf := func(entries ...map[string]any) msgpack.EncodedJSON {
			list := make([]any, len(entries))
			for i, e := range entries {
				list[i] = e
			}
			return msgpack.EncodedJSON{"entries": list}
		}

		prepare := func(ctx context.Context, cfg msgpack.EncodedJSON) error {
			_, err := svc.Read.Prepare(ctx, db, uuid.New(), "Pump", cfg)
			return err
		}

		It("Should accept a binding with no channel and the data type of a new one",
			func(ctx SpecContext) {
				f := createFormat(ctx)
				Expect(prepare(ctx, readConfigOf(icdEntry(
					"plant/status", f.ic, readMessage(f.m, map[string]any{
						"field": fieldKey(f.m, 1), "data_type": "float32",
					}),
				)))).To(Succeed())
			},
		)

		It("Should skip the checks of a disabled entry", func(ctx SpecContext) {
			f := createFormat(ctx)
			entry := icdEntry(
				"plant/+",
				f.ic,
				readMessage(f.m, binding(f.m, 2, f.value)),
			)
			entry["disabled"] = true
			Expect(prepare(ctx, readConfigOf(entry))).To(Succeed())
		})

		It("Should drop the binding of a removed field from a plain entry and leave "+
			"a Sparkplug B entry", func(ctx SpecContext) {
			f := createFormat(ctx)
			key := MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(
				icdEntry("plant/status", f.ic, readMessage(
					f.m, binding(f.m, 1, f.value), binding(f.m, 2, f.text),
				)),
				tagOf(f.count),
			)))
			before, ok := MustSucceed(svc.Read.Read(ctx, db, key))["entries"].([]any)
			Expect(ok).To(BeTrue())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icds.NewWriter(tx).Apply(ctx, f.ic.Key, icd.NewRemoveAction(
					icd.RemovePayload{
						Path: []string{
							"messages",
							f.m.Key.String(),
							"payload",
							"fields",
						},
						Key: fieldKey(f.m, 2).String(),
					},
				))
			})).To(Succeed())
			after := MustSucceed(svc.Read.Read(ctx, db, key))["entries"]
			Expect(after).To(HaveExactElements(
				HaveKeyWithValue("messages", HaveExactElements(HaveKeyWithValue(
					"bindings", HaveExactElements(
						HaveKeyWithValue("field", fieldKey(f.m, 1).String()),
					),
				))),
				Equal(before[1]),
			))
		})

		DescribeTable("Should keep an entry that an ICD edit breaks and report it on "+
			"the task status",
			func(ctx SpecContext, edit func(f format) icd.Action, expected string) {
				f := createFormat(ctx)
				key := MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(icdEntry(
					"plant/status", f.ic, readMessage(f.m, binding(f.m, 1, f.value)),
				))))
				act := edit(f)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).Apply(ctx, f.ic.Key, act)
				})).To(Succeed())
				Expect(
					MustSucceed(svc.Read.Read(ctx, db, key))["entries"],
				).To(HaveLen(1))
				st := taskStatus(ctx, key)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Description).To(ContainSubstring(expected))
			},
			Entry("removing the field that it binds", func(f format) icd.Action {
				return icd.NewRemoveAction(icd.RemovePayload{
					Path: []string{"messages", f.m.Key.String(), "payload", "fields"},
					Key:  fieldKey(f.m, 1).String(),
				})
			}, `The task reads no fields of message "Status". Change the config, then `+
				"deploy the task."),
			Entry("removing the message that it reads", func(f format) icd.Action {
				return icd.NewRemoveAction(icd.RemovePayload{
					Path: []string{"messages"}, Key: f.m.Key.String(),
				})
			}, `Topic "plant/status": the ICD Plant does not have the message. Change `+
				"the config, then deploy the task."),
		)

		Describe("A save after an ICD edit removes the message of an entry", func() {
			var (
				f      format
				key    task.Key
				stored map[string]any
			)
			BeforeEach(func(ctx SpecContext) {
				f = createFormat(ctx)
				stored = icdEntry(
					"plant/status", f.ic, readMessage(f.m, binding(f.m, 1, f.value)),
				)
				key = MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(stored)))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).Apply(ctx, f.ic.Key, icd.NewRemoveAction(
						icd.RemovePayload{
							Path: []string{"messages"},
							Key:  f.m.Key.String(),
						},
					))
				})).To(Succeed())
			})

			// setEntries returns the cursors of a save that sets the entries of the
			// task.
			setEntries := func(entries ...map[string]any) []patch.Cursor {
				GinkgoHelper()
				return []patch.Cursor{MustSucceed(patch.Begin(patch.Set{
					Path: []string{"config", "entries"}, Value: entries,
				})).Next()}
			}

			It("Should accept the entry that the edit broke", func(ctx SpecContext) {
				stored["topic"] = "plant/state"
				MustSucceed2(svc.Read.Edit(ctx, db, key, "", setEntries(stored)))
			})

			It("Should refuse a new entry with the same break", func(ctx SpecContext) {
				added := icdEntry(
					"plant/tank", f.ic, readMessage(f.m, binding(f.m, 1, f.value)),
				)
				Expect(svc.Read.Edit(ctx, db, key, "", setEntries(stored, added))).
					Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring(`entries.1.messages.0.message: topic `+
							`"plant/tank": the ICD Plant does not have the message`),
					),
				))
			})
		})

		It("Should save an entry of a message with no fields and report it on the "+
			"task status", func(ctx SpecContext) {
			ic := createPing(ctx)
			key := MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(icdEntry(
				"plant/ping", ic, readMessage(ic.Messages[0]),
			))))
			Expect(MustSucceed(svc.Read.Read(ctx, db, key))["entries"]).To(HaveLen(1))
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(Equal(
				`Message "Ping" has no fields. Change the config, then deploy the task.`,
			))
		})

		DescribeTable(
			"Should reject an entry with the path of the problem",
			func(
				ctx SpecContext,
				build func(f format) []map[string]any,
				path string,
				msg string,
			) {
				err := prepare(ctx, readConfigOf(build(createFormat(ctx))...))
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).To(MatchError(HavePrefix(path + ": ")))
				Expect(err).To(MatchError(ContainSubstring(msg)))
			},
			Entry("a message that the ICD lacks", func(f format) []map[string]any {
				other := jsonMessage(
					"Other",
					nil,
					jsonField("v", "/v", icd.FloatJSONField{}),
				)
				read := readMessage(other, binding(other, 0, f.value))
				return []map[string]any{icdEntry("plant/x", f.ic, read)}
			}, "entries.0.messages.0.message",
				`topic "plant/x": the ICD Plant does not have the message`),
			Entry("a message that the ICD lacks, in an entry with no topic",
				func(f format) []map[string]any {
					other := jsonMessage(
						"Other",
						nil,
						jsonField("v", "/v", icd.FloatJSONField{}),
					)
					read := readMessage(other, binding(other, 0, f.value))
					return []map[string]any{icdEntry("", f.ic, read)}
				},
				"entries.0.messages.0.message",
				"entries.0.messages.0.message: the ICD Plant does not have the message",
			),
			Entry("a field that the message lacks", func(f format) []map[string]any {
				read := readMessage(f.m, map[string]any{
					"field": uuid.New(), "channel": f.value.Key(),
				})
				return []map[string]any{icdEntry("plant/x", f.ic, read)}
			}, "entries.0.messages.0.bindings.0.field", "does not exist in message Status"),
			Entry("a bytes field at the root", func(f format) []map[string]any {
				read := readMessage(f.m, map[string]any{"field": fieldKey(f.m, 3)})
				return []map[string]any{icdEntry("plant/x", f.ic, read)}
			}, "entries.0.messages.0.bindings.0.field",
				"bytes field raw requires a JSON pointer"),
			Entry("a data type that the field kind does not suit",
				func(f format) []map[string]any {
					read := readMessage(f.m, map[string]any{
						"field": fieldKey(f.m, 2), "data_type": "float64",
					})
					return []map[string]any{icdEntry("plant/x", f.ic, read)}
				},
				"entries.0.messages.0.bindings.0.data_type",
				"field state of kind string cannot read into data type float64",
			),
			Entry("a channel that the field kind does not convert to",
				func(f format) []map[string]any {
					read := readMessage(f.m, binding(f.m, 2, f.value))
					return []map[string]any{icdEntry("plant/x", f.ic, read)}
				},
				"entries.0.messages.0.bindings.0.channel",
				"field state of kind string cannot read into channel",
			),
			Entry("a scaled field on an integer channel",
				func(f format) []map[string]any {
					read := readMessage(f.m, binding(f.m, 4, f.count))
					return []map[string]any{icdEntry("plant/x", f.ic, read)}
				},
				"entries.0.messages.0.bindings.0.channel",
				"scaled field count of kind integer cannot read into channel",
			),
			Entry("a tag on a channel that cannot take its values",
				func(f format) []map[string]any {
					return []map[string]any{tagOf(f.doc)}
				},
				"entries.0.channel",
				"of data type json cannot take the values of a tag",
			),
			Entry("a time field that is not a timestamp",
				func(f format) []map[string]any {
					read := readMessage(f.m, binding(f.m, 1, f.value))
					read["time"] = fieldKey(f.m, 1)
					return []map[string]any{icdEntry("plant/x", f.ic, read)}
				},
				"entries.0.messages.0.time",
				"the time field temp must be a timestamp field",
			),
			Entry(
				"a time field with a constant default",
				func(f format) []map[string]any {
					read := readMessage(f.stamped, binding(f.stamped, 0, f.stamp))
					read["time"] = fieldKey(f.stamped, 0)
					return []map[string]any{icdEntry("plant/x", f.ic, read)}
				},
				"entries.0.messages.0.time",
				"the time field ts cannot take a constant default",
			),
			Entry("a time field on a channel that is not a timestamp",
				func(f format) []map[string]any {
					read := readMessage(f.m, map[string]any{
						"field": fieldKey(f.m, 0), "channel": f.value.Key(),
					})
					read["time"] = fieldKey(f.m, 0)
					return []map[string]any{icdEntry("plant/x", f.ic, read)}
				},
				"entries.0.messages.0.bindings.0.channel",
				"field ts of kind timestamp cannot read into channel",
			),
			Entry("a channel that two entries write", func(f format) []map[string]any {
				return []map[string]any{
					icdEntry(
						"plant/a",
						f.ic,
						readMessage(f.m, binding(f.m, 1, f.value)),
					),
					icdEntry(
						"plant/b",
						f.ic,
						readMessage(f.m, binding(f.m, 1, f.value)),
					),
				}
			}, "entries.1.messages.0.bindings.0.channel",
				`field temp of message Status (topic "plant/a") and field temp of `+
					`message Status (topic "plant/b") both use channel `),
			Entry("a channel that a tag also writes", func(f format) []map[string]any {
				return []map[string]any{
					icdEntry(
						"plant/a",
						f.ic,
						readMessage(f.m, binding(f.m, 1, f.value)),
					),
					tagOf(f.value),
				}
			}, "entries.1.channel",
				`field temp of message Status (topic "plant/a") and tag `+
					"plant/line1/temp both use channel "),
			Entry("a channel that a later entry also writes",
				func(f format) []map[string]any {
					return []map[string]any{
						tagOf(f.value),
						icdEntry(
							"plant/a",
							f.ic,
							readMessage(f.m, binding(f.m, 1, f.value)),
						),
					}
				}, "entries.1.messages.0.bindings.0.channel",
				"tag plant/line1/temp and field temp of message Status (topic "+
					`"plant/a") both use channel `),
		)

		Describe("Import", func() {
			// v1 is a v1 read config with one plain entry that reads its time field
			// and a field into channels, and holds a disabled field. The field has
			// enums as its enum values.
			v1 := func(
				at, value channel.Channel,
				enums ...payload.EnumEntry,
			) msgpack.EncodedJSON {
				return msgpack.EncodedJSON{"entries": []any{map[string]any{
					"key":   "entry-1",
					"type":  "plain",
					"topic": "plant/level",
					"qos":   "exactly_once",
					"index": "time",
					"fields": []any{
						map[string]any{
							"key":         "time",
							"name":        "Time",
							"channel":     at.Key(),
							"pointer":     "/ts",
							"data_type":   "timestamp",
							"time_format": "unix_sec",
						},
						map[string]any{
							"key":         "level",
							"channel":     value.Key(),
							"pointer":     "/level",
							"data_type":   "float64",
							"enum_values": enums,
						},
						map[string]any{
							"key":       "spare",
							"name":      "Spare",
							"pointer":   "/spare",
							"data_type": "int16",
							"disabled":  true,
						},
					},
				}}}
			}

			DescribeTable("Should take the float64 that v0.62 stored for a tag off an "+
				"imported tag on another channel",
				func(
					ctx SpecContext,
					version imex.Version,
					held telem.DataType,
					expected OmegaMatcher,
				) {
					ch := createChannel(ctx, held)
					data := MustSucceed(MustSucceed(svc.Read.Decode(
						ctx,
						version,
						msgpack.EncodedJSON{"entries": []any{map[string]any{
							"key": "entry-1", "type": "sparkplug", "tag": "flow",
							"channel": ch.Key(), "data_type": "float64",
						}}},
					)).Import(ctx, db, "Plant", imex.ImportOptions{}))
					Expect(data["entries"]).To(HaveExactElements(expected))
				},
				Entry("an integer channel", imex.Version(2), telem.Int16T,
					Not(HaveKey("data_type"))),
				Entry("a text channel", imex.Version(2), telem.StringT,
					Not(HaveKey("data_type"))),
				Entry("but not on a float channel", imex.Version(2), telem.Float32T,
					HaveKeyWithValue("data_type", "float64")),
				Entry("but not out of a file of this version", imex.Version(3),
					telem.Int16T, HaveKeyWithValue("data_type", "float64")),
			)

			It("Should move the fields of a v1 config into an ICD named after its task",
				func(ctx SpecContext) {
					at := createChannel(ctx, telem.TimestampT)
					value := createChannel(ctx, telem.Float32T)
					data := MustSucceed(
						MustSucceed(
							svc.Read.Decode(ctx, 1, v1(at, value)),
						).Normalize(ctx, db),
					)
					key := MustSucceed(tasks.Create(ctx, svc.Read, data))
					stored := MustSucceed(svc.Read.Read(ctx, db, key))
					Expect(stored).ToNot(HaveKey("inline"))
					var cfg mqtt.ReadConfig
					Expect(stored.Unmarshal(&cfg)).To(Succeed())
					Expect(cfg.Entries).To(HaveLen(1))
					entry, ok := cfg.Entries[0].Variant.(mqtt.PlainReadEntry)
					Expect(ok).To(BeTrue())
					Expect(entry.Key).To(Equal("entry-1"))
					Expect(entry.Topic).To(Equal("plant/level"))
					Expect(entry.Qos).To(Equal(mqtt.QoSExactlyOnce))
					var ic icd.ICD
					Expect(icds.NewRetrieve().
						Where(icd.MatchKeys(entry.ICD)).
						Entry(&ic).
						Exec(ctx, db)).To(Succeed())
					Expect(ic.Name).To(Equal(MustSucceed(tasks.Name(ctx, key))))
					Expect(ic.Messages).To(HaveLen(1))
					m := ic.Messages[0]
					Expect(m.Name).To(Equal("plant/level"))
					fields := jsonFields(m)
					names := make([]string, 0, len(fields))
					kinds := make([]payload.Kind, 0, len(fields))
					for _, f := range fields {
						names = append(names, f.Base().Name)
						kinds = append(kinds, f.Type())
					}
					Expect(names).To(Equal([]string{"Time", "level", "Spare"}))
					Expect(kinds).To(Equal([]payload.Kind{
						payload.KindTimestamp, payload.KindFloat, payload.KindInteger,
					}))
					stamp := fieldKey(m, 0)
					Expect(entry.Messages).To(Equal([]icd.ReadMessage{{
						Message: m.Key,
						Time:    &stamp,
						Bindings: []icd.ReadBinding{
							{Field: fieldKey(m, 1), Channel: value.Key()},
						},
						DisabledBindings: []icd.ReadBinding{},
					}}))
				},
			)

			It("Should give a field of a v1 config with enum values states of an "+
				"enumeration it creates", func(ctx SpecContext) {
				at := createChannel(ctx, telem.TimestampT)
				value := createChannel(ctx, telem.Float32T)
				data := MustSucceed(MustSucceed(svc.Read.Decode(ctx, 1, v1(
					at,
					value,
					payload.EnumEntry{Label: "LOW", Value: 1},
					payload.EnumEntry{Label: "HIGH", Value: 2},
				))).Normalize(ctx, db))
				key := MustSucceed(tasks.Create(ctx, svc.Read, data))
				var cfg mqtt.ReadConfig
				Expect(MustSucceed(svc.Read.Read(ctx, db, key)).Unmarshal(&cfg)).
					To(Succeed())
				entry, ok := cfg.Entries[0].Variant.(mqtt.PlainReadEntry)
				Expect(ok).To(BeTrue())
				var ic icd.ICD
				Expect(icds.NewRetrieve().
					Where(icd.MatchKeys(entry.ICD)).
					Entry(&ic).
					Exec(ctx, db)).To(Succeed())
				icdtestutil.ExpectStates(
					ctx,
					db,
					enumerations,
					jsonFields(ic.Messages[0])[1],
					ic.Name+": level",
					enumeration.Entry{Value: 1, Name: "LOW"},
					enumeration.Entry{Value: 2, Name: "HIGH"},
				)
			})

			It("Should leave a v1 config with no plain entry without an ICD",
				func(ctx SpecContext) {
					data := MustSucceed(
						MustSucceed(svc.Read.Decode(ctx, 1, msgpack.EncodedJSON{
							"entries": []any{map[string]any{
								"key":       "tag",
								"type":      "sparkplug",
								"group":     "plant",
								"edge_node": "line1",
								"tag":       "temp",
							}},
						})).Normalize(ctx, db),
					)
					MustSucceed(tasks.Create(ctx, svc.Read, data))
					var found []icd.ICD
					Expect(icds.NewRetrieve().Entries(&found).Exec(ctx, db)).
						To(Succeed())
					Expect(found).To(BeEmpty())
				},
			)
		})

		Describe("Config hash", func() {
			var (
				f   format
				key task.Key
			)
			hash := func(ctx context.Context) string {
				GinkgoHelper()
				var t task.Task
				Expect(tasks.NewRetrieve().
					Where(task.MatchKeys(key)).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				return t.ConfigHash
			}
			set := func(ctx context.Context, path []string, value any) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).Apply(ctx, f.ic.Key, icd.NewSetAction(
						icd.SetPayload{Path: path, Value: value},
					))
				})).To(Succeed())
			}
			// pointerPath is the path of the pointer of field i of m.
			pointerPath := func(m icd.Message, i int) []string {
				return []string{
					"messages", m.Key.String(),
					"payload", "fields", fieldKey(m, i).String(),
					"pointer",
				}
			}
			BeforeEach(func(ctx SpecContext) {
				f = createFormat(ctx)
				key = MustSucceed(tasks.Create(ctx, svc.Read, readConfigOf(icdEntry(
					"plant/status",
					f.ic,
					readMessage(f.m, binding(f.m, 1, f.value)),
				))))
			})

			It("Should change when the format of a message the task reads changes",
				func(ctx SpecContext) {
					before := hash(ctx)
					set(ctx, pointerPath(f.m, 1), "/temperature")
					Expect(hash(ctx)).ToNot(Equal(before))
				},
			)

			It("Should change when the data type of a channel the task binds changes",
				func(ctx SpecContext) {
					before := hash(ctx)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := channels.NewWriter(tx).Apply(
							ctx,
							f.value.Key(),
							channel.NewSetAction(channel.SetPayload{
								Path:  []string{"data_type"},
								Value: telem.Float32T,
							}),
						)
						return err
					})).To(Succeed())
					Expect(hash(ctx)).ToNot(Equal(before))
				},
			)

			It("Should not change when a channel the task binds is renamed",
				func(ctx SpecContext) {
					before := hash(ctx)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channels.NewWriter(tx).Rename(
							ctx,
							f.value.Key(),
							UniqueChannelName(),
							false,
						)
					})).To(Succeed())
					Expect(hash(ctx)).To(Equal(before))
				},
			)

			It("Should return to its value when an edit is undone", func(
				ctx SpecContext,
			) {
				before := hash(ctx)
				set(ctx, pointerPath(f.m, 1), "/temperature")
				set(ctx, pointerPath(f.m, 1), "/temp")
				Expect(hash(ctx)).To(Equal(before))
			})

			It("Should not change when the name of the ICD changes", func(
				ctx SpecContext,
			) {
				before := hash(ctx)
				set(ctx, []string{"name"}, "Line")
				Expect(hash(ctx)).To(Equal(before))
			})

			It("Should not change when a message the task does not read changes",
				func(ctx SpecContext) {
					before := hash(ctx)
					other := jsonMessage(
						"Other",
						nil,
						jsonField("ts", "/ts", icd.TimestampJSONField{
							TimeFormat: payload.TimeFormatUnixSec,
						}),
					)
					set(ctx, []string{"messages"}, []icd.Message{f.m, other})
					set(ctx, pointerPath(other, 0), "/time")
					Expect(hash(ctx)).To(Equal(before))
				},
			)

			It("Should match the hash of the stored config", func(ctx SpecContext) {
				set(ctx, pointerPath(f.m, 1), "/temperature")
				Expect(hash(ctx)).To(Equal(MustSucceed(svc.Read.Hash(ctx, db, key))))
			})
		})
	})

	Describe("Write config", func() {
		createCommand := func(ctx context.Context, dt telem.DataType) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: dt,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		retrieveICD := func(ctx context.Context, key icd.Key) icd.ICD {
			GinkgoHelper()
			var ic icd.ICD
			Expect(icds.NewRetrieve().
				Where(icd.MatchKeys(key)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			return ic
		}
		// createSetpoint creates an ICD with a message whose value field takes no
		// default, and a command channel for the field. It returns the message, and
		// a plain target that sends it to plant/x.
		createSetpoint := func(
			ctx context.Context,
			fields ...icd.JSONField,
		) (icd.ICD, icd.Message, map[string]any) {
			GinkgoHelper()
			m := jsonMessage("Setpoint", nil, append([]icd.JSONField{
				jsonField("value", "/value", icd.FloatJSONField{}),
			}, fields...)...)
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdtestutil.Create(ctx, tx, icds, &ic)
			})).To(Succeed())
			cmd := createCommand(ctx, telem.Float64T)
			return ic, m, messageTarget("plant/x", ic, m, channelBinding(m, 0, cmd))
		}
		plainTarget := func(cfg mqtt.WriteConfig) mqtt.PlainWriteTarget {
			GinkgoHelper()
			Expect(cfg.Targets).To(HaveLen(1))
			t, ok := cfg.Targets[0].Variant.(mqtt.PlainWriteTarget)
			Expect(ok).To(BeTrue())
			return t
		}

		Describe("Import", func() {
			// v2 is a v2 write config with one plain target that sends a command
			// channel and a static unit.
			v2 := func(command map[string]any) msgpack.EncodedJSON {
				return msgpack.EncodedJSON{"targets": []any{map[string]any{
					"key":      "target-1",
					"type":     "plain",
					"topic":    "plant/valve",
					"qos":      "exactly_once",
					"retained": true,
					"channel":  command,
					"fields": []any{map[string]any{
						"key":       "unit",
						"type":      "static",
						"pointer":   "/unit",
						"json_type": "string",
						"value":     "psi",
					}},
				}}}
			}
			importV2 := func(
				ctx context.Context,
				command map[string]any,
			) (task.Key, mqtt.PlainWriteTarget) {
				GinkgoHelper()
				data := MustSucceed(
					MustSucceed(
						svc.Write.Decode(ctx, 2, v2(command)),
					).Normalize(ctx, db),
				)
				key := MustSucceed(tasks.Create(ctx, svc.Write, data))
				stored := MustSucceed(svc.Write.Read(ctx, db, key))
				Expect(stored).ToNot(HaveKey("inline"))
				var cfg mqtt.WriteConfig
				Expect(stored.Unmarshal(&cfg)).To(Succeed())
				return key, plainTarget(cfg)
			}

			It(
				"Should move the targets of a v2 config into an ICD named after its task",
				func(ctx SpecContext) {
					cmd := createCommand(ctx, telem.Uint8T)
					key, t := importV2(ctx, map[string]any{
						"channel":   cmd.Key(),
						"pointer":   "/open",
						"json_type": "boolean",
					})
					Expect(t.Key).To(Equal("target-1"))
					Expect(t.Topic).To(Equal("plant/valve"))
					Expect(t.Qos).To(Equal(mqtt.QoSExactlyOnce))
					Expect(t.Retained).To(BeTrue())
					ic := retrieveICD(ctx, t.ICD)
					Expect(ic.Name).To(Equal(MustSucceed(tasks.Name(ctx, key))))
					Expect(ic.Messages).To(HaveLen(1))
					m := ic.Messages[0]
					Expect(m.Name).To(Equal("plant/valve"))
					fields := jsonFields(m)
					Expect(fields).To(HaveLen(2))
					Expect(fields[0].Type()).To(Equal(payload.KindBoolean))
					unit, ok := fields[1].Variant.(icd.StringJSONField)
					Expect(ok).To(BeTrue())
					Expect(unit.Default).To(HaveValue(Equal("psi")))
					Expect(t.Message).To(Equal(icd.WriteMessage{
						Message: m.Key,
						Bindings: []icd.WriteBinding{{Variant: icd.ChannelWriteBinding{
							Field:   fieldKey(m, 0),
							Channel: cmd.Key(),
						}}},
						DisabledBindings: []icd.WriteBinding{},
					}))
				},
			)

			It("Should bind a field to a new channel of the stored data type when its "+
				"channel does not exist", func(ctx SpecContext) {
				_, t := importV2(ctx, map[string]any{
					"pointer":   "/setpoint",
					"json_type": "number",
					"data_type": "float32",
				})
				m := retrieveICD(ctx, t.ICD).Messages[0]
				Expect(t.Message.Bindings).To(Equal([]icd.WriteBinding{{
					Variant: icd.ChannelWriteBinding{
						Field:    fieldKey(m, 0),
						DataType: new(telem.Float32T),
					},
				}}))
			})

			It("Should give the channel of a v2 config with enum values states of an "+
				"enumeration it creates", func(ctx SpecContext) {
				cmd := createCommand(ctx, telem.Uint8T)
				_, t := importV2(ctx, map[string]any{
					"channel":   cmd.Key(),
					"pointer":   "/mode",
					"json_type": "string",
					"enum_values": []payload.EnumEntry{
						{Label: "AUTO", Value: 1},
						{Label: "MANUAL", Value: 2},
					},
				})
				ic := retrieveICD(ctx, t.ICD)
				icdtestutil.ExpectStates(
					ctx,
					db,
					enumerations,
					jsonFields(ic.Messages[0])[0],
					ic.Name+": mode",
					enumeration.Entry{Value: 1, Name: "AUTO"},
					enumeration.Entry{Value: 2, Name: "MANUAL"},
				)
			})

			It("Should leave a v2 config with no plain target without an ICD",
				func(ctx SpecContext) {
					data := MustSucceed(
						MustSucceed(svc.Write.Decode(ctx, 2, msgpack.EncodedJSON{
							"targets": []any{map[string]any{
								"key":       "tag",
								"type":      "sparkplug",
								"group":     "plant",
								"edge_node": "line1",
								"tag":       "valve",
							}},
						})).Normalize(ctx, db),
					)
					MustSucceed(tasks.Create(ctx, svc.Write, data))
					var found []icd.ICD
					Expect(icds.NewRetrieve().Entries(&found).Exec(ctx, db)).
						To(Succeed())
					Expect(found).To(BeEmpty())
				},
			)
		})

		It("Should change the config hash with the scale of an enabled Sparkplug entry",
			func(ctx SpecContext) {
				key := MustSucceed(scaletestutil.Create(ctx, db, scales, ""))
				create := func(ctx context.Context, disabled bool) task.Key {
					GinkgoHelper()
					return MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
						"entries": []any{map[string]any{
							"key":       "tag",
							"type":      "sparkplug",
							"disabled":  disabled,
							"group":     "plant",
							"edge_node": "line1",
							"tag":       "temp",
							"data_type": "float32",
							"scale":     key,
						}},
					}))
				}
				used, unused := create(ctx, false), create(ctx, true)
				before := MustSucceed(svc.Read.Hash(ctx, db, used))
				beforeUnused := MustSucceed(svc.Read.Hash(ctx, db, unused))
				Expect(scaletestutil.Set(
					ctx, db, scales, key, 250, "curve", "slope",
				)).To(Succeed())
				Expect(svc.Read.Hash(ctx, db, used)).ToNot(Equal(before))
				Expect(svc.Read.Hash(ctx, db, unused)).To(Equal(beforeUnused))
			},
		)

		It("Should change the config hash when the data type of a command channel "+
			"changes", func(ctx SpecContext) {
			ic, m, _ := createSetpoint(ctx)
			cmd := createCommand(ctx, telem.Float64T)
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{
					messageTarget("plant/x", ic, m, channelBinding(m, 0, cmd)),
				},
			}))
			hash := func() string {
				GinkgoHelper()
				var t task.Task
				Expect(tasks.NewRetrieve().
					Where(task.MatchKeys(key)).
					Entry(&t).
					Exec(ctx, db)).To(Succeed())
				return t.ConfigHash
			}
			before := hash()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := channels.NewWriter(tx).Apply(
					ctx,
					cmd.Key(),
					channel.NewSetAction(channel.SetPayload{
						Path:  []string{"data_type"},
						Value: telem.Int32T,
					}),
				)
				return err
			})).To(Succeed())
			Expect(hash()).ToNot(Equal(before))
		})

		It("Should default a plain write target to QoS 1 and not retained", func(
			ctx SpecContext,
		) {
			_, _, target := createSetpoint(ctx)
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target},
			}))
			data := MustSucceed(svc.Write.Read(ctx, db, key))
			Expect(data["targets"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("qos", "at_least_once"),
				HaveKeyWithValue("retained", false),
			)))
		})

		It("Should reject a target with the path of a field it cannot send",
			func(ctx SpecContext) {
				unit := jsonField("unit", "/unit", icd.StringJSONField{})
				_, _, target := createSetpoint(ctx, unit)
				Expect(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"targets": []any{target},
				})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"targets.0.message.bindings."+unit.Base().Key.String()+
							": message Setpoint: field unit: needs a channel or a default",
					)),
				))
			},
		)

		It("Should reject a target with no topic that sends a message its ICD lacks, "+
			"with no name", func(ctx SpecContext) {
			ic, _, _ := createSetpoint(ctx)
			other := jsonMessage(
				"Other",
				nil,
				jsonField("v", "/v", icd.FloatJSONField{}),
			)
			cmd := createCommand(ctx, telem.Float64T)
			Expect(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{
					messageTarget("", ic, other, channelBinding(other, 0, cmd)),
				},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"targets.0.message.message: the ICD Plant does not have the message",
				)),
			))
		})

		It("Should reject a null binding", func(ctx SpecContext) {
			_, _, target := createSetpoint(ctx)
			message, ok := target["message"].(map[string]any)
			Expect(ok).To(BeTrue())
			bindings, ok := message["bindings"].([]any)
			Expect(ok).To(BeTrue())
			message["bindings"] = append(bindings, nil)
			Expect(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("config.targets.0.message.bindings.1.type: required"),
			))
		})

		Describe("Fixed values", func() {
			// fixedTarget returns a target that sends the value field from a channel
			// and the fixed value of the unit field.
			fixedTarget := func(ctx context.Context, fixed map[string]any) map[string]any {
				GinkgoHelper()
				ic, m, _ := createSetpoint(
					ctx, jsonField("unit", "/unit", icd.StringJSONField{}),
				)
				cmd := createCommand(ctx, telem.Float64T)
				return messageTarget(
					"plant/x",
					ic,
					m,
					channelBinding(m, 0, cmd),
					valueBinding(m, 1, fixed),
				)
			}
			degC := map[string]any{"type": "string", "value": "degC"}

			It("Should store a fixed value for a field that has no default",
				func(ctx SpecContext) {
					key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
						"targets": []any{
							fixedTarget(ctx, degC),
						},
					}))
					var cfg mqtt.WriteConfig
					Expect(MustSucceed(svc.Write.Read(ctx, db, key)).Unmarshal(&cfg)).
						To(Succeed())
					t := plainTarget(cfg)
					Expect(t.Message.Bindings).To(HaveLen(2))
					Expect(t.Message.Bindings[1].Variant).To(HaveField(
						"Value",
						icd.WriteValue{Variant: icd.StringWriteValue{Value: "degC"}},
					))
				},
			)
		})

		It("Should change the config hash when the format of a message that a target "+
			"sends changes", func(ctx SpecContext) {
			ic, m, target := createSetpoint(ctx)
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target},
			}))
			before := MustSucceed(svc.Write.Hash(ctx, db, key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icds.NewWriter(tx).Apply(ctx, ic.Key, icd.NewSetAction(
					icd.SetPayload{Path: []string{
						"messages", m.Key.String(),
						"payload", "fields", fieldKey(m, 0).String(),
						"pointer",
					}, Value: "/setpoint"},
				))
			})).To(Succeed())
			Expect(svc.Write.Hash(ctx, db, key)).ToNot(Equal(before))
		})

		It(
			"Should report an ICD edit that adds a field with no default to the message of "+
				"a target on the task status",
			func(ctx SpecContext) {
				ic, m, target := createSetpoint(ctx)
				key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"targets": []any{target},
				}))
				unit := jsonField("unit", "/unit", icd.StringJSONField{})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).
						Apply(ctx, ic.Key, icd.NewSetAction(icd.SetPayload{
							Path: []string{
								"messages",
								m.Key.String(),
								"payload",
								"fields",
							},
							Value: append(jsonFields(m), unit),
						}))
				})).To(Succeed())
				st := taskStatus(ctx, key)
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Description).To(ContainSubstring(
					"Message Setpoint: field unit: needs a channel or a default. Change " +
						"the config, then deploy the task.",
				))
			},
		)

		Describe("A save after an ICD edit adds two fields with no default", func() {
			var (
				key    task.Key
				cmd    channel.Channel
				ic     icd.ICD
				edited icd.Message
			)
			BeforeEach(func(ctx SpecContext) {
				var m icd.Message
				ic, m, _ = createSetpoint(ctx)
				cmd = createCommand(ctx, telem.Float64T)
				key = MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"targets": []any{
						messageTarget("plant/x", ic, m, channelBinding(m, 0, cmd)),
					},
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).
						Apply(ctx, ic.Key, icd.NewSetAction(icd.SetPayload{
							Path: []string{
								"messages",
								m.Key.String(),
								"payload",
								"fields",
							},
							Value: append(
								jsonFields(m),
								jsonField("unit", "/unit", icd.StringJSONField{}),
								jsonField("mode", "/mode", icd.StringJSONField{}),
							),
						}))
				})).To(Succeed())
				edited = retrieveICD(ctx, ic.Key).Messages[0]
			})

			// save returns the cursors of a save that sends psi as the unit, with the
			// bindings of mode.
			save := func(mode ...map[string]any) []patch.Cursor {
				GinkgoHelper()
				return []patch.Cursor{MustSucceed(patch.Begin(patch.Set{
					Path: []string{"config", "targets"},
					Value: []any{messageTarget(
						"plant/x",
						ic,
						edited,
						append([]map[string]any{
							channelBinding(edited, 0, cmd),
							valueBinding(
								edited,
								1,
								map[string]any{"type": "string", "value": "psi"},
							),
						}, mode...)...,
					)},
				})).Next()}
			}

			It("Should store a save that fixes one of the two breaks",
				func(ctx SpecContext) {
					MustSucceed2(svc.Write.Edit(ctx, db, key, "", save()))
				},
			)

			It("Should refuse a save that binds the other field to a channel that "+
				"cannot write it", func(ctx SpecContext) {
				Expect(svc.Write.Edit(
					ctx, db, key, "", save(channelBinding(edited, 2, cmd)),
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("targets.0.message.bindings.2: "+
						"message Setpoint: field mode: cannot write float64 channels "+
						"to string fields")),
				))
			})
		})

		It("Should refuse a save that adds a break to a target whose fixed value an "+
			"ICD edit made stale", func(ctx SpecContext) {
			ic, m, _ := createSetpoint(
				ctx,
				jsonField("unit", "/unit", icd.StringJSONField{}),
				jsonField("mode", "/mode", icd.StringJSONField{}),
			)
			cmd := createCommand(ctx, telem.Float64T)
			target := func(mode map[string]any) map[string]any {
				return messageTarget(
					"plant/x",
					ic,
					m,
					channelBinding(m, 0, cmd),
					valueBinding(
						m,
						1,
						map[string]any{"type": "string", "value": "psi"},
					),
					mode,
				)
			}
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target(valueBinding(
					m, 2, map[string]any{"type": "string", "value": "auto"},
				))},
			}))
			fields := jsonFields(m)
			unit := icd.JSONField{Variant: icd.FloatJSONField{}}
			unit.SetBase(fields[1].Base())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icds.NewWriter(tx).
					Apply(ctx, ic.Key, icd.NewSetAction(icd.SetPayload{
						Path: []string{
							"messages",
							m.Key.String(),
							"payload",
							"fields",
						},
						Value: []icd.JSONField{fields[0], unit, fields[2]},
					}))
			})).To(Succeed())
			Expect(taskStatus(ctx, key).Description).
				To(ContainSubstring("Field unit of kind float needs a value of its kind."))
			save := MustSucceed(patch.Begin(patch.Set{
				Path:  []string{"config", "targets"},
				Value: []any{target(channelBinding(m, 2, cmd))},
			})).Next()
			Expect(svc.Write.Edit(ctx, db, key, "", []patch.Cursor{save})).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("targets.0.message.bindings.2: message "+
					"Setpoint: field mode: cannot write float64 channels to string "+
					"fields")),
			))
		})

		It("Should refuse a save that breaks a target that an ICD edit left whole",
			func(ctx SpecContext) {
				ic, m, _ := createSetpoint(ctx)
				cmd := createCommand(ctx, telem.Float64T)
				level := jsonMessage(
					"Level",
					nil,
					jsonField("level", "/level", icd.FloatJSONField{}),
					jsonField("unit", "/unit", icd.StringJSONField{}),
				)
				other := icd.ICD{Name: "Tank", Messages: []icd.Message{level}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icdtestutil.Create(ctx, tx, icds, &other)
				})).To(Succeed())
				lvl := createCommand(ctx, telem.Float64T)
				broken := messageTarget("plant/x", ic, m, channelBinding(m, 0, cmd))
				whole := messageTarget(
					"plant/y",
					other,
					level,
					channelBinding(level, 0, lvl),
					valueBinding(
						level,
						1,
						map[string]any{"type": "string", "value": "m"},
					),
				)
				key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"targets": []any{broken, whole},
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return icds.NewWriter(tx).
						Apply(ctx, ic.Key, icd.NewSetAction(icd.SetPayload{
							Path: []string{
								"messages",
								m.Key.String(),
								"payload",
								"fields",
							},
							Value: append(
								jsonFields(m),
								jsonField("unit", "/unit", icd.StringJSONField{}),
							),
						}))
				})).To(Succeed())
				save := MustSucceed(patch.Begin(patch.Set{
					Path: []string{"config", "targets"},
					Value: []any{broken, messageTarget(
						"plant/y",
						other,
						level,
						channelBinding(level, 0, lvl),
						valueBinding(
							level,
							1,
							map[string]any{"type": "float", "value": 1.5},
						),
					)},
				})).Next()
				Expect(svc.Write.Edit(ctx, db, key, "", []patch.Cursor{save})).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(
							ContainSubstring("targets.1.message.bindings.1.value: "+
								"field unit of kind string needs a value of its kind"),
						),
					))
			},
		)

		It("Should drop the binding of a field that an ICD edit removes from a plain "+
			"target", func(ctx SpecContext) {
			ic, m, _ := createSetpoint(
				ctx, jsonField("unit", "/unit", icd.StringJSONField{}),
			)
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{
					messageTarget(
						"plant/x",
						ic,
						m,
						channelBinding(m, 0, createCommand(ctx, telem.Float64T)),
						valueBinding(
							m,
							1,
							map[string]any{"type": "string", "value": "psi"},
						),
					),
				},
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icds.NewWriter(tx).Apply(ctx, ic.Key, icd.NewRemoveAction(
					icd.RemovePayload{
						Path: []string{"messages", m.Key.String(), "payload", "fields"},
						Key:  fieldKey(m, 1).String(),
					},
				))
			})).To(Succeed())
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).
				To(HaveExactElements(HaveKeyWithValue(
					"message",
					HaveKeyWithValue("bindings", HaveExactElements(
						HaveKeyWithValue("field", fieldKey(m, 0).String()),
					)),
				)))
			Expect(taskStatus(ctx, key).Variant).ToNot(Equal(status.VariantError))
		})

		It("Should refuse a created task that binds a field that the message lacks",
			func(ctx SpecContext) {
				ic, m, _ := createSetpoint(ctx)
				misspelled := uuid.New()
				Expect(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
					"targets": []any{messageTarget(
						"plant/x",
						ic,
						m,
						channelBinding(m, 0, createCommand(ctx, telem.Float64T)),
						map[string]any{
							"type":    "channel",
							"field":   misspelled,
							"channel": createCommand(ctx, telem.Float64T).Key(),
						},
					)},
				})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring("targets.0.message.bindings.1: message "+
							"Setpoint: field "+misspelled.String()+" does not exist"),
					),
				))
			},
		)

		It("Should keep a target whose message an ICD edit removes and report it on "+
			"the task status", func(ctx SpecContext) {
			ic, m, target := createSetpoint(ctx)
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{target},
			}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icds.NewWriter(tx).Apply(ctx, ic.Key, icd.NewRemoveAction(
					icd.RemovePayload{Path: []string{"messages"}, Key: m.Key.String()},
				))
			})).To(Succeed())
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).To(HaveLen(1))
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Description).To(ContainSubstring(
				"Target plant/x: the ICD Plant does not have the message. Change the " +
					"config, then deploy the task.",
			))
		})

		It("Should save a target of a message with no fields and report it on the "+
			"task status", func(ctx SpecContext) {
			ic := createPing(ctx)
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"targets": []any{messageTarget("plant/ping", ic, ic.Messages[0])},
			}))
			Expect(MustSucceed(svc.Write.Read(ctx, db, key))["targets"]).To(HaveLen(1))
			st := taskStatus(ctx, key)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(Equal(
				`Message "Ping" has no fields. Change the config, then deploy the task.`,
			))
		})
	})

	DescribeTable("Should reject a scan config whose rate the Core cannot run",
		func(ctx SpecContext, rate float64, msg string) {
			Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"rate": rate,
			})).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("zero", 0.0, "rate: must be greater than 0"),
		Entry("negative", -1.0, "rate: must be greater than 0"),
		Entry("above 1 GHz", 2e9, "rate: must be less than or equal to 1e+09"),
	)

	It("Should bound an imported scan rate above 1 GHz by its version", func(
		ctx SpecContext,
	) {
		in := msgpack.EncodedJSON{"rate": 1e10}
		By("Refusing an import at the current version as a save refuses it")
		_, saveErr := svc.Scan.Prepare(ctx, db, uuid.New(), "", in)
		Expect(saveErr).To(MatchError(ContainSubstring(
			"rate: must be less than or equal to 1e+09",
		)))
		current := MustSucceed(MustSucceed(svc.Scan.Decode(
			ctx, svc.Scan.Format().Version, in,
		)).Normalize(ctx, db))
		Expect(svc.Scan.Prepare(ctx, db, uuid.New(), "", current)).
			Error().To(MatchError(saveErr.Error()))
		By("Lowering the rate of an older import to 1 GHz")
		older := MustSucceed(MustSucceed(svc.Scan.Decode(
			ctx, svc.Scan.Format().Version-1, in,
		)).Normalize(ctx, db))
		Expect(older["rate"]).To(BeNumerically("==", 1e9))
	})

	Describe("Points", func() {
		var (
			broker mqttbroker.Broker
			chs    []channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			broker = createBroker(ctx, uuid.New())
			chs = lo.Times(5, func(int) channel.Channel {
				return channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
					Virtual:  true,
				}
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
		})
		disabled := func(entry map[string]any) map[string]any {
			entry["disabled"] = true
			return entry
		}

		// createReading creates an ICD that holds a message of two floats.
		createReading := func(ctx context.Context) (icd.ICD, icd.Message) {
			GinkgoHelper()
			m := jsonMessage("Reading", nil,
				jsonField("level", "/level", icd.FloatJSONField{}),
				jsonField("flow", "/flow", icd.FloatJSONField{}),
			)
			ic := icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{m}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icds.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			return ic, m
		}

		It("Should return the topic or tag that a read task reads each channel from",
			func(ctx SpecContext) {
				ic, m := createReading(ctx)
				unbound := tagEntry("plant", "line1", "", "speed", channel.Channel{})
				key := MustSucceed(tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{
					"device": broker.Key,
					"entries": []any{
						icdEntry("plant/tank", ic, readMessage(
							m, binding(m, 0, chs[0]), binding(m, 1, chs[1]),
						)),
						disabled(tagEntry("plant", "line1", "pump", "speed", chs[2])),
						saving(tagEntry("plant", "line1", "", "speed", chs[3]), chs[4]),
						disabled(unbound),
					},
				}))
				id := mqttbroker.ResourceID(broker.Key)
				Expect(svc.Read.Points(ctx, db, key)).To(Equal([]config.Point{
					{Channel: chs[0].Key(), Device: id, Address: "plant/tank"},
					{Channel: chs[1].Key(), Device: id, Address: "plant/tank"},
					{
						Channel:  chs[2].Key(),
						Device:   id,
						Address:  "plant/line1/pump/speed",
						Disabled: true,
					},
					{Channel: chs[3].Key(), Device: id, Address: "plant/line1/speed"},
					{Channel: chs[4].Key(), Device: id, Address: "plant/line1/speed"},
					{Device: id, Address: "plant/line1/speed", Disabled: true},
				}))
			},
		)

		It("Should return the topic or tag that a write task writes each channel to, "+
			"and nothing for a value or a tag with no command", func(
			ctx SpecContext,
		) {
			ic, m := createReading(ctx)
			unbound := tagTarget("plant", "line1", "pump", "mode", "double", chs[0])
			unbound["command"] = map[string]any{"type": "none"}
			key := MustSucceed(tasks.Create(ctx, svc.Write, msgpack.EncodedJSON{
				"device": broker.Key,
				"targets": []any{
					messageTarget(
						"plant/tank",
						ic,
						m,
						channelBinding(m, 0, chs[0]),
						valueBinding(
							m,
							1,
							map[string]any{"type": "float", "value": 1.5},
						),
					),
					tagTarget("plant", "line1", "", "speed", "double", chs[1]),
					disabled(
						tagTarget("plant", "line1", "pump", "speed", "double", chs[2]),
					),
					unbound,
				},
			}))
			id := mqttbroker.ResourceID(broker.Key)
			Expect(svc.Write.Points(ctx, db, key)).To(Equal([]config.Point{
				{Channel: chs[0].Key(), Device: id, Address: "plant/tank"},
				{Channel: chs[1].Key(), Device: id, Address: "plant/line1/speed"},
				{
					Channel:  chs[2].Key(),
					Device:   id,
					Address:  "plant/line1/pump/speed",
					Disabled: true,
				},
			}))
		})

		It("Should return the tag that an edge task publishes each channel as, with "+
			"the command channel of the tag first", func(ctx SpecContext) {
			command := edgeTag("setpoint", chs[1], "double")
			command["command"] = map[string]any{
				"type": "channel", "channel": chs[0].Key(),
			}
			key := MustSucceed(tasks.Create(ctx, svc.Edge, edgeConfig(
				broker,
				command,
				edgeTag("speed", chs[2], "double"),
				disabled(edgeTag("pump/flow", chs[3], "double")),
			)))
			id := mqttbroker.ResourceID(broker.Key)
			Expect(svc.Edge.Points(ctx, db, key)).To(Equal([]config.Point{
				{Channel: chs[0].Key(), Device: id, Address: "plant/line1/setpoint"},
				{Channel: chs[1].Key(), Device: id, Address: "plant/line1/setpoint"},
				{Channel: chs[2].Key(), Device: id, Address: "plant/line1/speed"},
				{
					Channel:  chs[3].Key(),
					Device:   id,
					Address:  "plant/line1/pump/flow",
					Disabled: true,
				},
			}))
		})
	})
})
