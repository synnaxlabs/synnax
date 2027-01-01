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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	logix "github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcua "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channels of a task", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		rk    rack.Key
		// devices holds the key of the device of each integration.
		devices map[string]uuid.UUID
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		r := rack.Rack{
			Name: "Stand", Integrations: []rack.Integration{rack.IntegrationLogix},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			rk = r.Key
			card := defaults.Fill(ni.Device{
				Rack:         rk,
				Name:         "Card",
				Serial:       new("01BB4F2A"),
				ResourceName: "Dev1",
				Model:        "PXI-6255",
			})
			if err := layer.NI.Devices.NewWriter(tx).Create(ctx, &card); err != nil {
				return err
			}
			bus := master.Master{Rack: rk, Name: "Bus", Interface: "eth0"}
			if err := layer.EtherCAT.Masters.NewWriter(tx).
				Create(ctx, &bus); err != nil {
				return err
			}
			module := defaults.Fill(slave.Slave{
				Rack:        rk,
				Name:        "Module",
				Serial:      1,
				VendorID:    2,
				ProductCode: 0x0C1E3052,
				Master:      bus.Key,
			})
			if err := layer.EtherCAT.Slaves.NewWriter(tx).
				Create(ctx, &module); err != nil {
				return err
			}
			server := defaults.Fill(opcua.Server{
				Rack:       rk,
				Name:       "Server",
				Connection: opcua.Connection{Endpoint: "opc.tcp://stand:4840"},
			})
			if err := layer.OPCUA.Servers.NewWriter(tx).
				Create(ctx, &server); err != nil {
				return err
			}
			skid := modbustestutil.NewServer(rk)
			if err := layer.Modbus.Servers.NewWriter(tx).
				Create(ctx, &skid); err != nil {
				return err
			}
			plc := defaults.Fill(logix.Controller{
				Rack: rk, Name: "PLC", Address: net.Address{Host: "plc.example.com"},
			})
			if err := layer.Logix.Controllers.NewWriter(tx).
				Create(ctx, &plc); err != nil {
				return err
			}
			devices = map[string]uuid.UUID{
				"ni": card.Key, "ethercat": module.Key, "opcua": server.Key,
				"modbus": skid.Key, "logix": plc.Key,
			}
			return nil
		})).To(Succeed())
	})

	createVirtual := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		channeltestutil.Create(ctx, db, layer.Channel, &ch)
		return ch
	}

	// create stores a task with entries on the device.
	create := func(
		ctx context.Context,
		device, taskType string,
		entries ...any,
	) task.Key {
		GinkgoHelper()
		t := task.Task{
			Name: uuid.New().String(),
			Rack: new(rk),
			Type: taskType,
			Config: msgpack.EncodedJSON{
				"device": devices[device].String(), "channels": entries,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.TaskProvision.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t.Key
	}

	// deploy gives the task its channels, and returns its stored entries.
	deploy := func(ctx context.Context, key task.Key) []any {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.TaskProvision.NewWriter(tx).Apply(ctx, key)
			return err
		})).To(Succeed())
		var stored task.Task
		Expect(layer.Task.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		channels, ok := stored.Config["channels"].([]any)
		Expect(ok).To(BeTrue())
		return channels
	}

	// The Driver takes a state channel that two outputs share.
	It("Should deploy an EtherCAT task with two outputs on one state channel", func(
		ctx SpecContext,
	) {
		first, second, state := createVirtual(
			ctx,
		), createVirtual(
			ctx,
		), createVirtual(
			ctx,
		)
		output := func(key string, subIndex int, cmd channel.Channel) map[string]any {
			return map[string]any{
				"key":           key,
				"type":          "entry",
				"device":        devices["ethercat"].String(),
				"index":         0x7000,
				"sub_index":     subIndex,
				"data_type":     "float32",
				"bit_length":    32,
				"cmd_channel":   cmd.Key(),
				"state_channel": state.Key(),
			}
		}
		holds := func(cmd channel.Channel) OmegaMatcher {
			return SatisfyAll(
				HaveKeyWithValue("cmd_channel", BeEquivalentTo(cmd.Key())),
				HaveKeyWithValue("state_channel", BeEquivalentTo(state.Key())),
			)
		}
		key := create(
			ctx, "ethercat", "ethercat_write",
			output("a", 1, first), output("b", 2, second),
		)
		for range 2 {
			Expect(deploy(ctx, key)).To(HaveExactElements(holds(first), holds(second)))
		}
	})

	DescribeTable("Should deploy an OPC UA task of an imported file on a text channel",
		func(ctx SpecContext, version imex.Version, kept, deployed OmegaMatcher) {
			held := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.StringT,
				Virtual:  true,
			}
			t := task.Task{
				Name: uuid.New().String(), Rack: new(rk), Type: "opc_read",
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Channel.NewWriter(tx).Create(ctx, &held); err != nil {
					return err
				}
				file := MustSucceed(layer.OPCUA.Read.Decode(
					ctx, version, msgpack.EncodedJSON{"channels": []any{map[string]any{
						"key": "a", "name": "label", "node_name": "Label",
						"node_id": "ns=2;s=label", "channel": held.Key(),
						"data_type": "float64",
					}}},
				))
				t.Config = MustSucceed(file.Import(
					ctx, tx, t.Name, imex.ImportOptions{},
				))
				t.Config["device"] = devices["opcua"].String()
				return layer.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			Expect(t.Config["channels"]).To(HaveExactElements(kept))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.TaskProvision.NewWriter(tx).Apply(ctx, t.Key)
				return err
			})).To(deployed)
			var got channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(held.Key())).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got).To(Equal(held))
		},
		Entry("of v0.62, whose type it drops", imex.Version(2),
			Not(HaveKey("data_type")), Succeed()),
		Entry("but not of this version, whose type it keeps", imex.Version(3),
			HaveKeyWithValue("data_type", "float64"),
			MatchError(ContainSubstring("holds string, but"))),
	)

	// A script may give a task a virtual channel, as the NI write examples of v0.62.1
	// do with a command.
	DescribeTable("Should keep a virtual channel at a deploy",
		func(
			ctx SpecContext,
			device, taskType string,
			entry map[string]any,
			fields ...string,
		) {
			held := make(map[string]channel.Channel, len(fields))
			entry["key"], entry["device"] = "a", devices[device].String()
			for _, f := range fields {
				held[f] = createVirtual(ctx)
				entry[f] = held[f].Key()
			}
			channels := deploy(ctx, create(ctx, device, taskType, entry))
			Expect(channels).To(HaveLen(1))
			for f, ch := range held {
				Expect(channels[0]).To(HaveKeyWithValue(f, BeEquivalentTo(ch.Key())))
				var got channel.Channel
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Entry(&got).
					Exec(ctx, db)).To(Succeed())
				// A deploy gives the channel the unit of its port.
				got.Unit, got.Units = ch.Unit, ch.Units
				Expect(got).To(Equal(ch))
			}
		},
		Entry("NI analog read", "ni", "ni_analog_read",
			map[string]any{"type": "ai_voltage"}, "channel"),
		Entry("NI analog write", "ni", "ni_analog_write",
			map[string]any{"type": "ao_voltage"}, "cmd_channel", "state_channel"),
		Entry("NI counter read", "ni", "ni_counter_read",
			map[string]any{"type": "ci_frequency"}, "channel"),
		Entry("NI digital read", "ni", "ni_digital_read", map[string]any{}, "channel"),
		Entry("NI digital write", "ni", "ni_digital_write",
			map[string]any{}, "cmd_channel", "state_channel"),
		Entry("OPC UA read", "opcua", "opc_read",
			map[string]any{"node_id": "ns=2;i=1", "data_type": "float32"}, "channel"),
		Entry(
			"OPC UA write",
			"opcua",
			"opc_write",
			map[string]any{
				"node_id":   "ns=2;i=1",
				"data_type": "float32",
			},
			"cmd_channel",
		),
		Entry("EtherCAT read", "ethercat", "ethercat_read",
			map[string]any{
				"type":       "entry",
				"index":      0x6000,
				"sub_index":  1,
				"data_type":  "float32",
				"bit_length": 32,
			}, "channel"),
		Entry("EtherCAT write", "ethercat", "ethercat_write",
			map[string]any{
				"type":       "entry",
				"index":      0x7000,
				"sub_index":  1,
				"data_type":  "float32",
				"bit_length": 32,
			}, "cmd_channel", "state_channel"),
		Entry(
			"Modbus read",
			"modbus",
			"modbus_read",
			map[string]any{
				"type":      "holding_register",
				"data_type": "float32",
			},
			"channel",
		),
		Entry(
			"Modbus write",
			"modbus",
			"modbus_write",
			map[string]any{
				"type":      "holding_register",
				"data_type": "float32",
			},
			"channel",
		),
		Entry("Logix read", "logix", "logix_read",
			map[string]any{"tag": "Level", "data_type": "float32"}, "channel"),
		Entry("Logix write", "logix", "logix_write",
			map[string]any{"tag": "Level", "data_type": "float32"}, "cmd_channel"),
	)
})
