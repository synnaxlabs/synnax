// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni_test

import (
	"fmt"
	"maps"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

// pfi wires the given fields to PFI0, PFI1, and on.
func pfi(names ...string) map[string]any {
	terminals := make(map[string]any, len(names))
	for i, name := range names {
		terminals[name] = fmt.Sprintf("PFI%d", i)
	}
	return terminals
}

var _ = Describe("Points", func() {
	var (
		node     testutil.Node
		svc      *ni.Service
		tasks    *tasktestutil.Tasks
		channels channel.Keys
		dev      device.Device
		devID    resource.ID
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		env := racktestutil.OpenServicesOn(ctx, node.DB, node.Identity.HostKey)
		channelSvc := channeltestutil.OpenService(ctx, node, env.Status, env.Group)
		channels = MustSucceed(channeltestutil.CreateVirtual(
			ctx,
			node.DB,
			channelSvc,
			2,
		))
		svc = MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     node.DB,
			Status: env.Status,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: node.DB})),
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     node.DB,
			Status: env.Status,
			Rack:   env.Rack,
			Stores: svc.Stores(),
		}))
		dev = device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "Dev1",
			ResourceName: "Dev1",
			Model:        "NI 9205",
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		devID = device.ResourceID(dev.Key)
	})

	DescribeTable(
		"Should name the port that a cold junction reads",
		func(ctx SpecContext, cjc map[string]any, needs []string) {
			key := MustSucceed(tasks.Create(ctx, svc.AnalogRead, msgpack.EncodedJSON{
				"channels": []any{map[string]any{
					"key": "a", "type": "ai_thermocouple", "device": dev.Key, "port": 1,
					"channel": channels[0], "cjc": cjc,
				}},
			}))
			points := MustSucceed(svc.AnalogRead.Points(ctx, node.DB, key))
			Expect(points).To(HaveLen(1))
			Expect(points[0].Needs).To(Equal(needs))
		},
		Entry(
			"a channel",
			map[string]any{"source": "chan", "port": 4},
			[]string{"ai4"},
		),
		Entry("the sensor of the device", map[string]any{"source": "builtin"}, nil),
	)

	DescribeTable(
		"Should name the terminals that a counter reads",
		func(ctx SpecContext, kind string, terminals map[string]any, needs ...string) {
			ch := map[string]any{
				"key": "a", "type": kind, "device": dev.Key, "port": 1,
				"channel": channels[0],
			}
			maps.Copy(ch, terminals)
			key := MustSucceed(tasks.Create(ctx, svc.CounterRead, msgpack.EncodedJSON{
				"channels": []any{ch},
			}))
			points := MustSucceed(svc.CounterRead.Points(ctx, node.DB, key))
			Expect(points).To(HaveLen(1))
			Expect(points[0].Needs).To(HaveExactElements(needs))
		},
		Entry("a frequency", "ci_frequency", pfi("terminal"), "PFI0"),
		Entry("a count of edges", "ci_edge_count", pfi("terminal"), "PFI0"),
		Entry("a period", "ci_period", pfi("terminal"), "PFI0"),
		Entry("a pulse width", "ci_pulse_width", pfi("terminal"), "PFI0"),
		Entry("a semi period", "ci_semi_period", pfi("terminal"), "PFI0"),
		Entry("a duty cycle", "ci_duty_cycle", pfi("terminal"), "PFI0"),
		Entry("a time between two edges", "ci_two_edge_sep",
			pfi("first_terminal", "second_terminal"), "PFI0", "PFI1"),
		Entry("a linear velocity", "ci_velocity_linear",
			pfi("terminal_a", "terminal_b"), "PFI0", "PFI1"),
		Entry("an angular velocity", "ci_velocity_angular",
			pfi("terminal_a", "terminal_b"), "PFI0", "PFI1"),
		Entry("a linear position", "ci_position_linear",
			pfi("terminal_a", "terminal_b", "terminal_z"), "PFI0", "PFI1", "PFI2"),
		Entry("an angular position", "ci_position_angular",
			pfi("terminal_a", "terminal_b", "terminal_z"), "PFI0", "PFI1", "PFI2"),
		Entry("only the terminals that the entry sets", "ci_velocity_linear",
			pfi("terminal_a"), "PFI0"),
		Entry("no terminal, so DAQmx picks it", "ci_frequency", nil),
	)

	DescribeTable("Should return the port that a read task reads a channel from",
		func(
			ctx SpecContext,
			store func() config.Store,
			ch map[string]any,
			address string,
		) {
			enabled := maps.Clone(ch)
			enabled["key"] = "a"
			enabled["device"], enabled["channel"] = dev.Key, channels[0]
			disabled := maps.Clone(enabled)
			disabled["key"] = "b"
			disabled["channel"], disabled["disabled"] = channels[1], true
			ch["key"] = "c"
			key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
				"channels": []any{enabled, disabled, ch},
			}))
			Expect(store().Points(ctx, node.DB, key)).To(Equal([]config.Point{
				{Entry: "a", Channel: channels[0], Device: devID, Address: address},
				{
					Entry:    "b",
					Channel:  channels[1],
					Device:   devID,
					Address:  address,
					Disabled: true,
				},
				{Entry: "c", Address: address},
			}))
		},
		Entry(
			"analog input",
			func() config.Store { return svc.AnalogRead },
			map[string]any{"type": "ai_voltage", "port": 3},
			"ai3",
		),
		Entry(
			"built-in temperature sensor, which has no port",
			func() config.Store { return svc.AnalogRead },
			map[string]any{"type": "ai_temp_builtin"},
			"",
		),
		Entry(
			"counter input",
			func() config.Store { return svc.CounterRead },
			map[string]any{"type": "ci_frequency", "port": 1},
			"ctr1",
		),
		Entry(
			"digital input",
			func() config.Store { return svc.DigitalRead },
			map[string]any{"port": 0, "line": 7},
			"port0/line7",
		),
	)

	DescribeTable("Should return the port of the raw readings of a channel",
		func(
			ctx SpecContext,
			store func() config.Store,
			ch map[string]any,
			address string,
		) {
			ch["key"], ch["device"], ch["channel"] = "a", dev.Key, channels[0]
			ch["raw"] = map[string]any{"channel": channels[1]}
			key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
				"channels": []any{ch},
			}))
			Expect(store().Points(ctx, node.DB, key)).To(Equal([]config.Point{
				{Entry: "a", Channel: channels[0], Device: devID, Address: address},
				{Entry: "a", Channel: channels[1], Device: devID, Address: address},
			}))
		},
		Entry(
			"analog input",
			func() config.Store { return svc.AnalogRead },
			map[string]any{"type": "ai_voltage", "port": 3},
			"ai3",
		),
		Entry(
			"built-in temperature sensor",
			func() config.Store { return svc.AnalogRead },
			map[string]any{"type": "ai_temp_builtin"},
			"",
		),
		Entry(
			"counter input",
			func() config.Store { return svc.CounterRead },
			map[string]any{"type": "ci_frequency", "port": 1},
			"ctr1",
		),
	)

	DescribeTable("Should return the port that a write task drives for the command "+
		"channel and the state channel",
		func(
			ctx SpecContext,
			store func() config.Store,
			ch map[string]any,
			address string,
		) {
			enabled := maps.Clone(ch)
			enabled["key"], enabled["device"] = "a", dev.Key
			enabled["cmd_channel"], enabled["state_channel"] = channels[0], channels[1]
			key := MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
				"channels": []any{enabled},
			}))
			Expect(store().Points(ctx, node.DB, key)).To(Equal([]config.Point{
				{Entry: "a", Channel: channels[0], Device: devID, Address: address},
				{Entry: "a", Channel: channels[1], Device: devID, Address: address},
			}))
			disabled := maps.Clone(ch)
			disabled["disabled"] = true
			key = MustSucceed(tasks.Create(ctx, store(), msgpack.EncodedJSON{
				"channels": []any{disabled},
			}))
			Expect(store().Points(ctx, node.DB, key)).To(Equal([]config.Point{
				{Address: address, Disabled: true},
				{Address: address, Disabled: true},
			}))
		},
		Entry(
			"analog voltage output",
			func() config.Store { return svc.AnalogWrite },
			map[string]any{"type": "ao_voltage", "port": 2},
			"ao2",
		),
		Entry(
			"analog current output",
			func() config.Store { return svc.AnalogWrite },
			map[string]any{"type": "ao_current", "port": 4},
			"ao4",
		),
		Entry(
			"digital output",
			func() config.Store { return svc.DigitalWrite },
			map[string]any{"port": 1, "line": 3},
			"port1/line3",
		),
	)

	It("Should return no points for a function generator, which has no channels", func(
		ctx SpecContext,
	) {
		key := MustSucceed(tasks.Create(ctx, svc.AnalogWrite, msgpack.EncodedJSON{
			"channels": []any{map[string]any{"type": "ao_func_gen", "frequency": 10}},
		}))
		Expect(svc.AnalogWrite.Points(ctx, node.DB, key)).To(BeEmpty())
	})
})
