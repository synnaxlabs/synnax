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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	schematicversions "github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("References", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})

	createTask := func(ctx SpecContext, typ string, cfg msgpack.EncodedJSON) task.Task {
		GinkgoHelper()
		t := task.Task{Name: typ + "_" + uuid.New().String(), Type: typ, Config: cfg}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}

	Describe("Task configs", func() {
		var (
			ch  channel.Channel
			dev modbus.Server
			tsk task.Task
		)
		BeforeEach(func(ctx SpecContext) {
			ch = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			dev = modbustestutil.NewServer(layer.Rack.EmbeddedKey)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev)
			})).To(Succeed())
			tsk = createTask(ctx, "modbus_read", msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "coil-1",
					"channel": ch.Key(),
				}},
			})
		})

		It("Should refuse deleting a channel that a task config names", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(
				MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("channel", ch.Key()),
					Holder:    gorp.NewTarget("modbus_read_config", tsk.Key),
					Reference: "channels.channel",
				}),
			)
		})

		// Only the config of a task keeps its channel, as a device lets go of a deleted
		// one.
		DescribeTable("Should refuse deleting a channel that no device binds and a "+
			"task config names",
			func(ctx SpecContext, typ, field string, entry map[string]any) {
				named := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Create(ctx, &named)
				})).To(Succeed())
				entry["key"], entry[field] = "ch", named.Key()
				holder := createTask(ctx, typ, msgpack.EncodedJSON{
					"channels": []any{entry},
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Delete(ctx, named.Key(), false)
				})).To(MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("channel", named.Key()),
					Holder:    gorp.NewTarget(typ+"_config", holder.Key),
					Reference: "channels." + field,
				}))
			},
			Entry("a Modbus write", "modbus_write", "channel",
				map[string]any{"type": "coil"}),
			Entry("an OPC UA read", "opc_read", "channel", map[string]any{}),
			Entry("an OPC UA write", "opc_write", "cmd_channel", map[string]any{}),
			Entry("a Logix read", "logix_read", "channel", map[string]any{}),
			Entry("a Logix write", "logix_write", "cmd_channel", map[string]any{}),
			Entry("a LabJack read", "labjack_read", "channel",
				map[string]any{"type": "analog"}),
			Entry("a LabJack command", "labjack_write", "cmd_channel",
				map[string]any{"type": "digital"}),
			Entry("a LabJack state", "labjack_write", "state_channel",
				map[string]any{"type": "digital"}),
			Entry("an NI analog read", "ni_analog_read", "channel",
				map[string]any{"type": "ai_voltage"}),
			Entry("an NI counter read", "ni_counter_read", "channel",
				map[string]any{"type": "ci_edge_count"}),
			Entry("an NI digital read", "ni_digital_read", "channel", map[string]any{}),
			Entry("an NI analog command", "ni_analog_write", "cmd_channel",
				map[string]any{"type": "ao_voltage"}),
			Entry("an NI digital state", "ni_digital_write", "state_channel",
				map[string]any{}),
			Entry("an EtherCAT read", "ethercat_read", "channel",
				map[string]any{"type": "entry"}),
			Entry("an EtherCAT command", "ethercat_write", "cmd_channel",
				map[string]any{"type": "entry"}),
			Entry("an EtherCAT state", "ethercat_write", "state_channel",
				map[string]any{"type": "entry"}),
		)

		Describe("MQTT", func() {
			var (
				message icd.Message
				field   icd.JSONField
				ic      icd.ICD
			)
			BeforeEach(func(ctx SpecContext) {
				field = icd.JSONField{Variant: icd.FloatJSONField{}}
				field.SetBase(icd.JSONBaseField{
					Key: uuid.New(), Name: "level", Scale: 1, Pointer: "/level",
				})
				message = icd.Message{
					Key:  uuid.New(),
					Name: "Tank",
					Payload: icd.Payload{Variant: icd.JSONPayload{
						Fields: []icd.JSONField{field},
					}},
				}
				ic = icd.ICD{
					Name: uuid.New().String(), Messages: []icd.Message{message},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.ICD.NewWriter(tx).Create(ctx, &ic)
				})).To(Succeed())
			})

			// plain returns the config of a topic whose message binds the field.
			plain := func(binding map[string]any) map[string]any {
				binding["field"] = field.Base().Key
				return map[string]any{
					"type": "plain", "topic": "plant/tank", "icd": ic.Key,
					"messages": []any{map[string]any{
						"message": message.Key, "bindings": []any{binding},
					}},
				}
			}
			// command returns the command that takes its values from ch.
			command := func(ch channel.Key) map[string]any {
				return map[string]any{"type": "channel", "channel": ch}
			}

			DescribeTable("Should make a task the only use of its channel and refuse "+
				"deleting the channel",
				func(
					ctx SpecContext,
					typ, list, reference string,
					direction channel.Direction,
					entry func(ch channel.Key) map[string]any,
				) {
					holder := gorp.NewTarget(typ+"_config", createTask(
						ctx, typ, msgpack.EncodedJSON{list: []any{entry(ch.Key())}},
					).Key)
					// The Modbus task of the group holds the channel until it goes.
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return layer.Task.NewWriter(tx).Delete(ctx, tsk.Key, false)
					})).To(Succeed())
					Expect(layer.Channel.Uses(ctx, db, []channel.Key{ch.Key()})).
						To(HaveExactElements(HaveExactElements(channel.Use{
							Holder: holder, Direction: direction,
						})))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
					})).To(MatchError(gorp.RestrictError{
						Target:    gorp.NewTarget("channel", ch.Key()),
						Holder:    holder,
						Reference: reference,
					}))
				},
				Entry("a read field", "mqtt_read", "entries",
					"entries.messages.bindings.channel", channel.DirectionWrite,
					func(ch channel.Key) map[string]any {
						return plain(map[string]any{"channel": ch})
					},
				),
				Entry("a Sparkplug read", "mqtt_read", "entries",
					"entries.channel", channel.DirectionWrite,
					func(ch channel.Key) map[string]any {
						return map[string]any{"type": "sparkplug", "channel": ch}
					},
				),
				Entry("a write field", "mqtt_write", "targets",
					"targets.message.bindings.channel", channel.DirectionRead,
					func(ch channel.Key) map[string]any {
						target := plain(command(ch))
						messages, ok := target["messages"].([]any)
						Expect(ok).To(BeTrue())
						target["message"] = messages[0]
						delete(target, "messages")
						return target
					},
				),
				Entry("a write command", "mqtt_write", "targets",
					"targets.command.channel", channel.DirectionRead,
					func(ch channel.Key) map[string]any {
						return map[string]any{
							"type": "sparkplug", "command": command(ch),
						}
					},
				),
				Entry("an edge tag", "mqtt_sparkplug_edge", "tags",
					"tags.channel", channel.DirectionRead,
					func(ch channel.Key) map[string]any {
						return map[string]any{"key": "a", "channel": ch}
					},
				),
				Entry("an edge command", "mqtt_sparkplug_edge", "tags",
					"tags.command.channel", channel.DirectionWrite,
					func(ch channel.Key) map[string]any {
						return map[string]any{"key": "a", "command": command(ch)}
					},
				),
			)

			It("Should list one use for each direction of a channel that an edge task "+
				"reads and writes", func(ctx SpecContext) {
				both := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Create(ctx, &both)
				})).To(Succeed())
				holder := gorp.NewTarget("mqtt_sparkplug_edge_config", createTask(
					ctx,
					"mqtt_sparkplug_edge",
					msgpack.EncodedJSON{"tags": []any{map[string]any{
						"key":     "a",
						"channel": both.Key(),
						"command": command(both.Key()),
					}}},
				).Key)
				Expect(layer.Channel.Uses(ctx, db, []channel.Key{both.Key()})).
					To(HaveExactElements(ConsistOf(
						channel.Use{Holder: holder, Direction: channel.DirectionRead},
						channel.Use{Holder: holder, Direction: channel.DirectionWrite},
					)))
			})
		})

		It("Should refuse deleting the channel that an RTSP task writes", func(
			ctx SpecContext,
		) {
			video := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.VideoT,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &video)
			})).To(Succeed())
			holder := createTask(ctx, "rtsp_read", msgpack.EncodedJSON{
				"path": "/stream", "channel": video.Key(),
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, video.Key(), false)
			})).To(MatchError(gorp.RestrictError{
				Target:    gorp.NewTarget("channel", video.Key()),
				Holder:    gorp.NewTarget("rtsp_read_config", holder.Key),
				Reference: "channel",
			}))
		})

		It("Should keep and log a channel with no data type that a task config names",
			func(ctx SpecContext) {
				ch.DataType = ""
				Expect(
					gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &ch),
				).
					To(Succeed())
				ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.UntypedDeleteMigration().Run(ctx, tx, ins)
				})).To(Succeed())
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Exists(ctx, db)).To(BeTrue())
				kept := logs.FilterMessage(
					"kept a channel with no data type that another entry references",
				).All()
				Expect(kept).To(HaveLen(1))
				Expect(kept[0].ContextMap()).To(HaveKeyWithValue(
					"holder", "modbus_read_config "+tsk.Key.String(),
				))
			},
		)

		It("Should refuse deleting a server that a task config names", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Modbus.Servers.NewWriter(tx).Delete(ctx, dev.Key)
			})).To(
				MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("modbus_server", dev.Key),
					Holder:    gorp.NewTarget("modbus_read_config", tsk.Key),
					Reference: "device",
				}),
			)
		})

		It("Should delete the channel and server once the task is gone", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Task.NewWriter(tx).Delete(ctx, tsk.Key, false)
			})).
				To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).
				To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Modbus.Servers.NewWriter(tx).Delete(ctx, dev.Key)
			})).To(Succeed())
		})
	})

	Describe("Uses", func() {
		It("Should list each record that reads or writes a channel", func(
			ctx SpecContext,
		) {
			proj := project.Project{Name: "Uses"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev)
			})).To(Succeed())
			tsk := createTask(ctx, "modbus_read", msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "coil-1",
					"channel": ch.Key(),
				}},
			})
			sch := schematic.Schematic{
				Name:    "pid",
				Project: &proj.Key,
				Nodes:   []schematic.Node{readoutNode(ch.Key())},
			}
			plot := defaults.Fill(lineplot.LinePlot{Name: "plot", Project: &proj.Key})
			plot.Channels.Y1 = []channel.Key{ch.Key()}
			lg := defaults.Fill(log.Log{Name: "log", Project: &proj.Key})
			lg.Channels = []log.ChannelEntry{
				defaults.Fill(log.ChannelEntry{Channel: ch.Key()}),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Schematic.NewWriter(tx).Create(ctx, &sch); err != nil {
					return err
				}
				if err := layer.LinePlot.NewWriter(tx).Create(ctx, &plot); err != nil {
					return err
				}
				return layer.Log.NewWriter(tx).Create(ctx, &lg)
			})).To(Succeed())
			uses := MustSucceed(layer.Channel.Uses(ctx, db, []channel.Key{ch.Key()}))
			Expect(uses).To(HaveLen(1))
			Expect(uses[0]).To(ConsistOf(
				channel.Use{
					Holder:    gorp.NewTarget("modbus_read_config", tsk.Key),
					Direction: channel.DirectionWrite,
				},
				channel.Use{
					Holder:    gorp.NewTarget("schematic", sch.Key),
					Direction: channel.DirectionRead,
				},
				channel.Use{
					Holder:    gorp.NewTarget("lineplot", plot.Key),
					Direction: channel.DirectionRead,
				},
				channel.Use{
					Holder:    gorp.NewTarget("log", lg.Key),
					Direction: channel.DirectionRead,
				},
			))
		})

		DescribeTable("Should give the command channel of a write task a read use",
			func(ctx SpecContext, typ, field string, entry map[string]any) {
				cmd := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Create(ctx, &cmd)
				})).To(Succeed())
				entry["key"], entry[field] = "ch", cmd.Key()
				holder := createTask(ctx, typ, msgpack.EncodedJSON{
					"channels": []any{entry},
				})
				Expect(layer.Channel.Uses(ctx, db, []channel.Key{cmd.Key()})).
					To(HaveExactElements(HaveExactElements(channel.Use{
						Holder:    gorp.NewTarget(typ+"_config", holder.Key),
						Direction: channel.DirectionRead,
					})))
			},
			Entry("EtherCAT", "ethercat_write", "cmd_channel",
				map[string]any{"type": "entry"}),
			Entry("Logix", "logix_write", "cmd_channel", map[string]any{}),
			Entry("Modbus", "modbus_write", "channel", map[string]any{"type": "coil"}),
			Entry("NI analog", "ni_analog_write", "cmd_channel",
				map[string]any{"type": "ao_voltage"}),
			Entry("NI digital", "ni_digital_write", "cmd_channel", map[string]any{}),
			Entry("OPC UA", "opc_write", "cmd_channel", map[string]any{}),
		)
	})

	Describe("Schematic and table channels", func() {
		var (
			ch   channel.Channel
			proj project.Project
		)
		BeforeEach(func(ctx SpecContext) {
			proj = project.Project{Name: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
			ch = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
		})

		deleteChannel := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
		}

		valueSchematic := func(key channel.Key) schematic.Schematic {
			return schematic.Schematic{
				Name:    "pid",
				Project: &proj.Key,
				Nodes:   []schematic.Node{readoutNode(key)},
			}
		}

		It("Should keep a schematic and its key when its channel is deleted", func(
			ctx SpecContext,
		) {
			s := valueSchematic(ch.Key())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Schematic.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			deleteChannel(ctx)
			var res schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(s.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			value, ok := res.Nodes[0].Config.Variant.(schematic.ReadoutNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(value.Channel).To(Equal(ch.Key()))
		})

		It("Should refuse a schematic that names a channel key never issued", func(
			ctx SpecContext,
		) {
			key := ch.Key() + 1000
			s := valueSchematic(key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Schematic.NewWriter(tx).Create(ctx, &s)
			})).To(MatchError(ContainSubstring(
				"nodes.0.config.channel: channel " + key.String() + " was never issued",
			)))
		})

		It("Should clear a never-issued key on import and keep a deleted one", func(
			ctx SpecContext,
		) {
			dead := valueSchematic(ch.Key())
			deleteChannel(ctx)
			never := valueSchematic(
				ch.Key() + 1000,
			)
			dead.Nodes = append(dead.Nodes, never.Nodes[0])
			dead.Nodes[1].Key = "never"
			env := imex.Envelope{
				Version: schematicversions.Latest,
				Type:    string(resource.TypeSchematic),
				Name:    dead.Name,
			}
			Expect(env.Encode(dead)).To(Succeed())
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = layer.ImEx.Import(
					ctx,
					tx,
					WireRoundTrip(env),
					imex.ImportOptions{Parent: proj.ResourceID()},
				)
				return err
			})).To(Succeed())
			var res schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			channelOf := func(n schematic.Node) channel.Key {
				GinkgoHelper()
				value, ok := n.Config.Variant.(schematic.ReadoutNodeConfig)
				Expect(ok).To(BeTrue())
				return value.Channel
			}
			Expect(channelOf(res.Nodes[0])).To(Equal(ch.Key()))
			Expect(channelOf(res.Nodes[1])).To(BeZero())
		})

		It("Should keep a table cell and its key when its channel is deleted", func(
			ctx SpecContext,
		) {
			var cell table.ReadoutCellConfig
			cell.SetDefaults()
			cell.Channel = ch.Key()
			cell.Sparkline.Channels = []channel.Key{ch.Key()}
			t := defaults.Fill(table.Table{
				Name:    "readings",
				Project: &proj.Key,
				Columns: []table.Column{{Key: "column", Size: 72}},
				Rows: []table.Row{{
					Key:  "row",
					Size: 36,
					Cells: []table.Cell{{
						Key:    "cell",
						Config: table.CellConfig{Variant: cell},
					}},
				}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Table.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			deleteChannel(ctx)
			var res table.Table
			Expect(layer.Table.NewRetrieve().
				Where(table.MatchKeys(t.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			stored, ok := res.Rows[0].Cells[0].Config.Variant.(table.ReadoutCellConfig)
			Expect(ok).To(BeTrue())
			Expect(stored.Channel).To(Equal(ch.Key()))
			Expect(stored.Sparkline.Channels).To(Equal([]channel.Key{ch.Key()}))
		})
	})

	It(
		"Should clear the status of a PagerDuty alert and keep the alert",
		func(ctx SpecContext) {
			st := status.Status[any]{
				Key:     UniqueChannelName(),
				Name:    "pressure",
				Variant: status.VariantWarning,
				Time:    telem.Now(),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
			tsk := createTask(ctx, pagerduty.AlertTaskType, msgpack.EncodedJSON{
				"alerts": []any{map[string]any{
					"key":    "alert-1",
					"status": st.Key,
				}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Status.NewWriter(tx).Delete(ctx, st.Key)
			})).To(Succeed())
			var res task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(tsk.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.Config["alerts"]).To(HaveExactElements(SatisfyAll(
				HaveKeyWithValue("key", "alert-1"),
				HaveKeyWithValue("status", ""),
			)))
		},
	)
})

// readoutNode returns a schematic node with the key value that reads ch.
func readoutNode(ch channel.Key) schematic.Node {
	var value schematic.ReadoutNodeConfig
	value.SetDefaults()
	value.Channel = ch
	return schematic.Node{Key: "value", Config: schematic.NodeConfig{Variant: value}}
}
