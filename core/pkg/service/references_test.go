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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	logix "github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	modbus "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	schematicversions "github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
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
		t := task.Task{Name: typ, Type: typ, Config: cfg}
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

		It("Should keep and log a channel with no data type that a task config names",
			func(ctx SpecContext) {
				ch.DataType = ""
				Expect(
					gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &ch),
				).
					To(Succeed())
				core, logs := observer.New(zapcore.WarnLevel)
				logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core),
				}))
				ins := alamos.New("test", alamos.WithLogger(logger))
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

		// createBindingChannels creates a timestamp channel, a data channel, and a
		// virtual command channel.
		createBindingChannels := func(
			ctx SpecContext,
		) (idx, state, cmd channel.Channel) {
			GinkgoHelper()
			idx = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			state = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
			}
			cmd = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := layer.Channel.NewWriter(tx)
				if err := w.Create(ctx, &state); err != nil {
					return err
				}
				return w.Create(ctx, &cmd)
			})).To(Succeed())
			return idx, state, cmd
		}

		It("Should give an unresolved OPC UA read binding a write use and a write "+
			"binding a read use", func(ctx SpecContext) {
			_, state, cmd := createBindingChannels(ctx)
			var conn server.Connection
			conn.SetDefaults()
			conn.Endpoint = "opc.tcp://boiler:4840"
			s := server.Server{
				Rack:       layer.Rack.EmbeddedKey,
				Name:       "Boiler PLC",
				Connection: conn,
				Unresolved: []server.Unresolved{
					{Variant: server.ReadUnresolved{Read: server.Read{
						Key:     state.Key().String(),
						Node:    "ns=2;s=Temp",
						Channel: state.Key(),
					}}},
					{Variant: server.WriteUnresolved{Write: server.Write{
						Key:     cmd.Key().String(),
						Node:    "ns=2;s=Valve",
						Channel: cmd.Key(),
					}}},
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.OPCUA.Servers.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			holder := HaveField("Holder.Key", gorp.FormatKey(s.Key))
			Expect(layer.Channel.Uses(
				ctx,
				db,
				[]channel.Key{state.Key(), cmd.Key()},
			)).To(HaveExactElements(
				HaveExactElements(SatisfyAll(
					holder,
					HaveField("Direction", channel.DirectionWrite),
				)),
				HaveExactElements(SatisfyAll(
					holder,
					HaveField("Direction", channel.DirectionRead),
				)),
			))
		})

		It("Should drop the OPC UA server read of a deleted channel", func(
			ctx SpecContext,
		) {
			_, state, _ := createBindingChannels(ctx)
			var conn server.Connection
			conn.SetDefaults()
			conn.Endpoint = "opc.tcp://boiler:4840"
			s := server.Server{
				Rack:       layer.Rack.EmbeddedKey,
				Name:       "Boiler PLC",
				Connection: conn,
				Reads: []server.Read{{
					Key:     state.Key().String(),
					Node:    "nsu=urn:plc;s=Temp",
					Channel: state.Key(),
				}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.OPCUA.Servers.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, state.Key(), false)
			})).To(Succeed())
			var got server.Server
			Expect(layer.OPCUA.Servers.NewRetrieve().
				Where(server.MatchKeys(s.Key)).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Reads).To(BeEmpty())
		})

		// bindings is the index, read, and command channel of a record.
		type bindings struct{ idx, state, cmd channel.Key }

		DescribeTable("Should give a record's read channels and any index it holds a "+
			"write use and its command channel a read use",
			func(
				ctx SpecContext,
				create func(ctx SpecContext, tx gorp.Tx, b bindings) (string, error),
				holdsIndex, commands bool,
			) {
				idx, state, cmd := createBindingChannels(ctx)
				b := bindings{idx: idx.Key(), state: state.Key(), cmd: cmd.Key()}
				var key string
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					key, err = create(ctx, tx, b)
					return err
				})).To(Succeed())
				use := func(d channel.Direction) any {
					return SatisfyAll(
						HaveField("Holder.Key", key),
						HaveField("Direction", d),
					)
				}
				keys := []channel.Key{b.idx, b.state}
				var idxUses []any
				if holdsIndex {
					idxUses = append(idxUses, use(channel.DirectionWrite))
				}
				expected := []any{
					ConsistOf(idxUses...),
					HaveExactElements(use(channel.DirectionWrite)),
				}
				if commands {
					keys = append(keys, b.cmd)
					expected = append(
						expected,
						HaveExactElements(use(channel.DirectionRead)),
					)
				}
				Expect(layer.Channel.Uses(ctx, db, keys)).
					To(HaveExactElements(expected...))
			},
			Entry("EtherCAT slave", func(
				ctx SpecContext,
				tx gorp.Tx,
				b bindings,
			) (string, error) {
				bus := master.Master{
					Key:       uuid.New(),
					Rack:      layer.Rack.EmbeddedKey,
					Name:      "Bus",
					Interface: "eth0",
				}
				if err := gorp.NewCreate[master.Key, *master.Master]().
					Entry(&bus).
					Exec(ctx, tx); err != nil {
					return "", err
				}
				s := slave.Slave{
					Key:    uuid.New(),
					Rack:   layer.Rack.EmbeddedKey,
					Name:   "Valve",
					Serial: 1,
					Master: bus.Key,
					ReadBindings: []slave.ReadBinding{{
						Index:    0x6000,
						SubIndex: 1,
						Samples:  slave.SamplesRaw,
						Channel:  b.state,
					}},
					WriteBindings: []slave.WriteBinding{
						{Index: 0x7000, SubIndex: 1, Command: b.cmd},
					},
				}
				err := gorp.NewCreate[slave.Key, *slave.Slave]().
					Entry(&s).
					Exec(ctx, tx)
				return gorp.FormatKey(s.Key), err
			}, false, true),
			Entry("HTTP server", func(
				ctx SpecContext,
				tx gorp.Tx,
				b bindings,
			) (string, error) {
				var s httpserver.Server
				s.SetDefaults()
				s.Key = uuid.New()
				s.Rack = layer.Rack.EmbeddedKey
				s.Name = "Weather API"
				s.Address.Host = "weather.example.com"
				s.Reads = []httpserver.Read{{
					Key: "temp",
					Request: httpserver.ReadRequest{
						Method: xhttp.MethodGet,
						Path:   "/temp",
						Query:  []xhttp.QueryParam{},
					},
					Pointer: "/value",
					Channel: b.state,
				}}
				s.Writes = []httpserver.Write{{
					Key: "valve",
					Request: httpserver.Request{
						Method: xhttp.MethodPost,
						Path:   "/valve",
						Query:  []xhttp.QueryParam{},
					},
					Channel: b.cmd,
				}}
				err := gorp.NewCreate[httpserver.Key, *httpserver.Server]().
					Entry(&s).
					Exec(ctx, tx)
				return gorp.FormatKey(s.Key), err
			}, false, true),
			Entry("Kafka cluster", func(
				ctx SpecContext,
				tx gorp.Tx,
				b bindings,
			) (string, error) {
				c := cluster.Cluster{
					Key:       uuid.New(),
					Rack:      layer.Rack.EmbeddedKey,
					Name:      "Plant Cluster",
					Transport: cluster.Transport{Variant: cluster.PlaintextTransport{}},
					Brokers:   []net.Address{{Host: "kafka.example.com"}},
					Auth:      cluster.Auth{Variant: cluster.NoneAuth{}},
					Reads: []cluster.Read{{
						Topic:   "plant/temp",
						Message: uuid.New(),
						Channel: b.state,
					}},
				}
				err := gorp.NewCreate[cluster.Key, *cluster.Cluster]().
					Entry(&c).
					Exec(ctx, tx)
				return gorp.FormatKey(c.Key), err
			}, false, false),
			Entry("LabJack device", func(
				ctx SpecContext,
				tx gorp.Tx,
				b bindings,
			) (string, error) {
				outputs := map[labjack.T7DigitalPort]channel.CommandStatePair{
					labjack.T7DigitalPortDio1: {Command: b.cmd},
				}
				d := labjack.Device{
					Key:        uuid.New(),
					Rack:       layer.Rack.EmbeddedKey,
					Name:       "T7",
					Serial:     470010001,
					Connection: labjack.ConnectionWifi,
					Identifier: "lj",
					Model:      labjack.ModelT7,
					Ports: labjack.Ports{Variant: labjack.T7Ports{
						AnalogInput: map[labjack.T7AnalogInputPort]channel.Key{
							labjack.T7AnalogInputPortAin0: b.state,
						},
						DigitalOutput: outputs,
					}},
				}
				err := gorp.NewCreate[labjack.Key, *labjack.Device]().
					Entry(&d).
					Exec(ctx, tx)
				return gorp.FormatKey(d.Key), err
			}, false, true),
			Entry("Logix controller", func(
				ctx SpecContext,
				tx gorp.Tx,
				b bindings,
			) (string, error) {
				c := logix.Controller{
					Key:     uuid.New(),
					Rack:    layer.Rack.EmbeddedKey,
					Name:    "Turbine PLC",
					Address: net.Address{Host: "turbine"},
					Path:    "1,0",
					Reads:   []logix.Read{{Tag: "Speed", Channel: b.state}},
					Writes:  []logix.Write{{Tag: "Start", Channel: b.cmd}},
				}
				err := gorp.NewCreate[logix.Key, *logix.Controller]().
					Entry(&c).
					Exec(ctx, tx)
				return gorp.FormatKey(c.Key), err
			}, false, true),
			Entry("Modbus server", func(
				ctx SpecContext,
				tx gorp.Tx,
				b bindings,
			) (string, error) {
				s := modbus.Server{
					Key:  uuid.New(),
					Rack: layer.Rack.EmbeddedKey,
					Name: "Boiler PLC",
					Connection: modbus.Connection{Variant: modbus.TCPConnection{
						Timeout: telem.Second,
						Retries: 1,
						Address: net.Address{Host: "boiler"},
						UnitID:  255,
					}},
					Reads: []modbus.Read{{
						Location: modbus.Location{
							Variant: modbus.HoldingRegisterLocation{
								Address: 5,
								Value: modbus.Value{Variant: modbus.WholeValue{
									DataType: telem.NumericDataTypeFloat32,
								}},
							},
						},
						Channel: b.state,
					}},
					Writes: []modbus.Write{{
						Location: modbus.WriteLocation{
							Variant: modbus.CoilWriteLocation{Address: 1},
						},
						Channel: b.cmd,
					}},
				}
				err := gorp.NewCreate[modbus.Key, *modbus.Server]().
					Entry(&s).
					Exec(ctx, tx)
				return gorp.FormatKey(s.Key), err
			}, false, true),
			Entry("MQTT broker", func(
				ctx SpecContext,
				tx gorp.Tx,
				b bindings,
			) (string, error) {
				var br broker.Broker
				br.SetDefaults()
				br.Key = uuid.New()
				br.Rack = layer.Rack.EmbeddedKey
				br.Name = "Plant Broker"
				br.Address.Host = "mqtt.example.com"
				br.Reads = []broker.Read{{Variant: broker.SparkplugRead{
					Group:    "Plant",
					EdgeNode: "Line1",
					Tag:      "Pressure",
					Channel:  b.state,
				}}}
				br.Writes = []broker.Write{{Variant: broker.SparkplugWrite{
					Group:    "Plant",
					EdgeNode: "Line1",
					Tag:      "Valve",
					Channel:  b.cmd,
				}}}
				// An edge command writes its channel, as a read does.
				br.EdgeCommands = []broker.EdgeCommand{{
					Group:    "Plant",
					EdgeNode: "Synnax",
					Tag:      "Setpoint",
					Channel:  b.state,
				}}
				err := gorp.NewCreate[broker.Key, *broker.Broker]().
					Entry(&br).
					Exec(ctx, tx)
				return gorp.FormatKey(br.Key), err
			}, false, true),
		)

		DescribeTable("Should refuse deleting the channel of a record's read",
			func(
				ctx SpecContext,
				create func(
					ctx SpecContext,
					tx gorp.Tx,
					state channel.Key,
				) (gorp.Target, error),
			) {
				_, state, _ := createBindingChannels(ctx)
				var holder gorp.Target
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					holder, err = create(ctx, tx, state.Key())
					return err
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Delete(ctx, state.Key(), false)
				})).To(MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("channel", state.Key()),
					Holder:    holder,
					Reference: "reads.channel",
				}))
			},
			Entry("RTSP camera", func(
				ctx SpecContext,
				tx gorp.Tx,
				state channel.Key,
			) (gorp.Target, error) {
				var c camera.Camera
				c.SetDefaults()
				c.Key = uuid.New()
				c.Rack = layer.Rack.EmbeddedKey
				c.Name = "Test Stand Camera"
				c.Address.Host = "camera.example.com"
				c.Reads = []camera.Read{{Key: "live", Path: "/live", Channel: state}}
				err := gorp.NewCreate[camera.Key, *camera.Camera]().
					Entry(&c).
					Exec(ctx, tx)
				return gorp.NewTarget("rtsp_camera", c.Key), err
			}),
		)

		It("Should drop the read of a deleted channel from a Kafka cluster", func(
			ctx SpecContext,
		) {
			_, state, cmd := createBindingChannels(ctx)
			read := func(key channel.Key) cluster.Read {
				return cluster.Read{
					Topic:   "plant/temp",
					Message: uuid.New(),
					Channel: key,
				}
			}
			kept := read(cmd.Key())
			c := cluster.Cluster{
				Key:       uuid.New(),
				Rack:      layer.Rack.EmbeddedKey,
				Name:      "Plant Cluster",
				Transport: cluster.Transport{Variant: cluster.PlaintextTransport{}},
				Brokers:   []net.Address{{Host: "kafka.example.com"}},
				Auth:      cluster.Auth{Variant: cluster.NoneAuth{}},
				Reads:     []cluster.Read{read(state.Key()), kept},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := gorp.NewCreate[cluster.Key, *cluster.Cluster]().
					Entry(&c).
					Exec(ctx, tx); err != nil {
					return err
				}
				return layer.Channel.NewWriter(tx).Delete(ctx, state.Key(), false)
			})).To(Succeed())
			var got *cluster.Cluster
			Expect(gorp.NewRetrieve[cluster.Key, *cluster.Cluster]().
				Where(gorp.MatchKeys[cluster.Key, *cluster.Cluster](c.Key)).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Reads).To(Equal([]cluster.Read{kept}))
		})
	})

	Describe("Schematic and table channels", func() {
		var (
			ch   channel.Channel
			proj project.Project
		)
		BeforeEach(func(ctx SpecContext) {
			proj = project.Project{Name: "Visuals"}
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
