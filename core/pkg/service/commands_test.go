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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Commands", Ordered, func() {
	var (
		n     testutil.Node
		layer *service.Layer
		proj  project.Project
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		n = testutil.NewNode(ctx)
		layer = MustOpenContext(svclayer.Open(ctx, n))
		proj = project.Project{Name: "Commands"}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	// use stores a record that uses a channel.
	type use func(ctx context.Context, tx gorp.Tx, ch channel.Channel) error
	// inTask uses the channel in the one entry, under field, of a task of typ.
	inTask := func(typ, list, field string, entry map[string]any) use {
		return func(ctx context.Context, tx gorp.Tx, ch channel.Channel) error {
			held := map[string]any{"key": "a", field: ch.Key()}
			for k, v := range entry {
				held[k] = v
			}
			return layer.Task.NewWriter(tx).Create(ctx, &task.Task{
				Name:   typ,
				Type:   typ,
				Config: msgpack.EncodedJSON{list: []any{held}},
			})
		}
	}
	modbusWrite := inTask(
		"modbus_write", "channels", "channel",
		map[string]any{"type": "coil", "address": 1},
	)
	mqttWrite := func(ctx context.Context, tx gorp.Tx, ch channel.Channel) error {
		return layer.Task.NewWriter(tx).Create(ctx, &task.Task{
			Name: "mqtt_write",
			Type: "mqtt_write",
			Config: msgpack.EncodedJSON{"targets": []any{map[string]any{
				"key":     "a",
				"type":    "sparkplug",
				"group":   "plant",
				"tag":     "valve",
				"command": map[string]any{"type": "channel", "channel": ch.Key()},
			}}},
		})
	}
	inSetpoint := func(ctx context.Context, tx gorp.Tx, state, cmd channel.Key) error {
		var setpoint schematic.SetpointNodeConfig
		setpoint.SetDefaults()
		setpoint.StateChannel, setpoint.CommandChannel = state, cmd
		return layer.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
			Name:    "valves",
			Project: &proj.Key,
			Nodes: []schematic.Node{{
				Key:    "setpoint",
				Config: schematic.NodeConfig{Variant: setpoint},
			}},
		})
	}
	schematicCommand := func(
		ctx context.Context, tx gorp.Tx, ch channel.Channel,
	) error {
		return inSetpoint(ctx, tx, 0, ch.Key())
	}
	// calculated creates a calculation of ch and returns its output.
	calculated := func(
		ctx context.Context, tx gorp.Tx, ch channel.Channel,
	) (channel.Channel, error) {
		outs, err := layer.Calculation.NewWriter(tx).CreateOutput(
			ctx,
			&calculation.Calculation{Expression: "return " + ch.Name},
			channel.Channel{Name: UniqueChannelName(), Virtual: true},
		)
		if err != nil {
			return channel.Channel{}, err
		}
		return outs[0], nil
	}

	// createValve creates a valve and another channel on one index, and stores uses of
	// the valve.
	createValve := func(
		ctx context.Context, uses ...use,
	) (index, valve, other channel.Channel) {
		GinkgoHelper()
		index = channel.Channel{
			Name: UniqueChannelName(), DataType: telem.TimestampT, IsIndex: true,
		}
		valve = channel.Channel{Name: UniqueChannelName(), DataType: telem.Uint8T}
		other = channel.Channel{Name: UniqueChannelName(), DataType: telem.Uint8T}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &index); err != nil {
				return err
			}
			valve.LocalIndex, other.LocalIndex = index.LocalKey, index.LocalKey
			if err := w.Create(ctx, &valve); err != nil {
				return err
			}
			return w.Create(ctx, &other)
		})).To(Succeed())
		for _, u := range uses {
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return u(ctx, tx, valve)
			})).To(Succeed())
		}
		return index, valve, other
	}
	// storedAt returns the stored times of index.
	storedAt := func(
		ctx context.Context, index channel.Channel,
	) (stamps []telem.TimeStamp) {
		GinkgoHelper()
		key := cesium.ChannelKey(index.Key())
		fr := MustSucceed(n.Storage.TS.Read(ctx, telem.TimeRangeMax, key))
		for _, series := range fr.Get(key).Series {
			stamps = append(stamps, series.Unmarshal[telem.TimeStamp]()...)
		}
		return stamps
	}

	DescribeTable("Should move only a late command of a writer that skips late samples",
		func(ctx SpecContext, moves bool, uses ...use) {
			index, valve, other := createValve(ctx, uses...)
			last := telem.Now()
			write := func(ch channel.Channel, at telem.TimeStamp) {
				GinkgoHelper()
				keys := channel.Keys{index.Key(), ch.Key()}
				w := MustSucceed(layer.Framer.OpenWriter(ctx, framer.WriterConfig{
					ControlSubject: control.Subject{Key: ch.Name, Name: ch.Name},
					Keys:           keys,
					Start:          at,
					SkipsLate:      new(true),
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV(at), telem.NewSeriesV[uint8](1),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			own := last - 5*telem.MillisecondTS
			write(other, last)
			write(valve, own)
			stored := storedAt(ctx, index)
			if moves {
				Expect(stored).To(Equal([]telem.TimeStamp{last, last + 1}))
			} else {
				Expect(stored).To(Equal([]telem.TimeStamp{own, last}))
			}
		},
		Entry("that nothing uses", false),
		Entry("of an NI analog write task", true, inTask(
			"ni_analog_write", "channels", "cmd_channel",
			map[string]any{"type": "ao_voltage", "port": 0},
		)),
		Entry("of an NI digital write task", true, inTask(
			"ni_digital_write", "channels", "cmd_channel",
			map[string]any{"port": 0, "line": 1},
		)),
		Entry("of a LabJack write task", true, inTask(
			"labjack_write", "channels", "cmd_channel",
			map[string]any{"type": "digital", "port": "FIO4"},
		)),
		Entry("of a Modbus write task", true, modbusWrite),
		Entry("of an OPC UA write task", true, inTask(
			"opc_write", "channels", "cmd_channel",
			map[string]any{"node_id": "NS=2;I=8"},
		)),
		Entry("of an EtherCAT write task", true, inTask(
			"ethercat_write", "channels", "cmd_channel",
			map[string]any{"type": "entry", "index": 0x7000, "sub_index": 1},
		)),
		Entry("of a CAN bus", true, func(
			ctx context.Context, tx gorp.Tx, ch channel.Channel,
		) error {
			return layer.CAN.Buses.NewWriter(tx).Create(ctx, &bus.Bus{
				Rack:    layer.Rack.EmbeddedKey,
				Name:    ch.Name,
				Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: ch.Name}},
				Bitrate: 500_000,
				Writes:  map[string]bus.WriteChannel{"target#cmd": {Channel: ch.Key()}},
			})
		}),
		Entry("of a serial port", true, func(
			ctx context.Context, tx gorp.Tx, ch channel.Channel,
		) error {
			return layer.Serial.Ports.NewWriter(tx).Create(ctx, &port.Port{
				Rack: layer.Rack.EmbeddedKey,
				Name: ch.Name,
				Path: "/dev/" + ch.Name,
				Line: port.Line{
					BaudRate:    9600,
					DataBits:    8,
					Parity:      port.ParityNone,
					StopBits:    port.StopBitsOne,
					FlowControl: port.FlowControlNone,
				},
				Writes: map[string]port.WriteChannel{"target#cmd": {Channel: ch.Key()}},
			})
		}),
		Entry("of a TCP server", true, func(
			ctx context.Context, tx gorp.Tx, ch channel.Channel,
		) error {
			return layer.TCP.Servers.NewWriter(tx).Create(ctx, &server.Server{
				Rack:    layer.Rack.EmbeddedKey,
				Name:    ch.Name,
				Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
				Writes: map[string]server.WriteChannel{
					"target#cmd": {Channel: ch.Key()},
				},
			})
		}),
		Entry("of a UDP socket", true, func(
			ctx context.Context, tx gorp.Tx, ch channel.Channel,
		) error {
			return layer.UDP.Sockets.NewWriter(tx).Create(ctx, &socket.Socket{
				Rack:   layer.Rack.EmbeddedKey,
				Name:   ch.Name,
				Local:  net.BindAddress{Port: new(uint16(5020))},
				Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
				Writes: map[string]socket.WriteChannel{
					"target#cmd": {Channel: ch.Key()},
				},
			})
		}),
		Entry("of a schematic", true, schematicCommand),
		Entry("that a schematic only shows", false, func(
			ctx context.Context, tx gorp.Tx, ch channel.Channel,
		) error {
			return inSetpoint(ctx, tx, ch.Key(), 0)
		}),
		Entry("of a CAN bus that reads into it", false, func(
			ctx context.Context, tx gorp.Tx, ch channel.Channel,
		) error {
			return layer.CAN.Buses.NewWriter(tx).Create(ctx, &bus.Bus{
				Rack:    layer.Rack.EmbeddedKey,
				Name:    ch.Name,
				Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: ch.Name}},
				Bitrate: 500_000,
				Reads: map[string]bus.ReadChannels{
					"entry#message": {Channels: map[string]channel.Key{"/a": ch.Key()}},
				},
			})
		}),
		Entry("of an MQTT write task", false, mqttWrite),
		Entry(
			"of an MQTT write task and a schematic", true, mqttWrite, schematicCommand,
		),
		Entry("that calculations pass on to a write task", true, func(
			ctx context.Context, tx gorp.Tx, ch channel.Channel,
		) error {
			first, err := calculated(ctx, tx, ch)
			if err != nil {
				return err
			}
			second, err := calculated(ctx, tx, first)
			if err != nil {
				return err
			}
			return modbusWrite(ctx, tx, second)
		}),
		Entry("that only a calculation reads", false, func(
			ctx context.Context, tx gorp.Tx, ch channel.Channel,
		) error {
			_, err := calculated(ctx, tx, ch)
			return err
		}),
	)

	It("Should move a late command of an Arc, whose writer names no mode", func(
		ctx SpecContext,
	) {
		index, valve, other := createValve(ctx, schematicCommand)
		last := telem.Now()
		script := MustSucceed(layer.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: control.Subject{Key: "script", Name: "script"},
			Keys:           channel.Keys{index.Key(), other.Key()},
			Start:          last,
		}))
		Expect(script.Write(frame.NewMulti(
			channel.Keys{index.Key(), other.Key()},
			[]telem.Series{telem.NewSeriesV(last), telem.NewSeriesV[uint8](1)},
		))).To(BeTrue())
		Expect(script.Close()).To(Succeed())
		keys := channel.Keys{index.Key(), valve.Key()}
		w := MustSucceed(layer.Framer.NewStreamWriter(ctx, framer.WriterConfig{
			ControlSubject: control.Subject{Key: "arc", Name: "arc"},
			Keys:           keys,
			SkipsLate:      new(true),
		}))
		sCtx, cancel := signal.Isolated()
		defer cancel()
		in, out := confluencetestutil.Attach(w, 1)
		w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		in.Inlet() <- framer.WriterRequest{
			Command: framer.WriterCommandWrite,
			Frame: frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV(last - telem.MillisecondTS),
				telem.NewSeriesV[uint8](1),
			}),
		}
		in.Close()
		Eventually(ctx, out.Outlet()).Should(BeClosed())
		Expect(sCtx.Wait()).To(Succeed())
		Expect(storedAt(ctx, index)).To(Equal([]telem.TimeStamp{last, last + 1}))
	})
})
