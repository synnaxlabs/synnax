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
	"maps"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Placement", func() {
	var (
		db    *gorp.DB
		svc   *ni.Service
		tasks *tasktestutil.Tasks
		// from holds the entries, scanned lists its ports, and bare does not.
		from, scanned, bare device.Device
	)
	create := func(ctx SpecContext, d *device.Device) {
		GinkgoHelper()
		d.Rack, d.Model = from.Rack, "NI 9205"
		d.ResourceName = d.Name
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Devices.NewWriter(tx).Create(ctx, d)
		})).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		svc = MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     db,
			Status: env.Status,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Status: env.Status,
			Rack:   env.Rack,
			Stores: svc.Stores(),
		}))
		from = device.Device{Rack: env.Rack.EmbeddedKey, Name: "Mod1"}
		create(ctx, &from)
		scanned = device.Device{Name: "Mod2", Hardware: &device.Hardware{
			AnalogInputs:  []device.AnalogInputPort{{Port: 0}, {Port: 4}},
			AnalogOutputs: []device.AnalogOutputPort{{Port: 1}},
			CounterInputs: []device.CounterPort{{Port: 2}},
			DigitalPorts: []device.DigitalPort{
				{Port: 0, Lines: 8, Input: true},
				{Port: 1, Lines: 8, Output: true},
			},
		}}
		create(ctx, &scanned)
		bare = device.Device{Name: "Mod3"}
		create(ctx, &bare)
	})

	store := func(name string) config.Store {
		return map[string]config.Store{
			"analog read":   svc.AnalogRead,
			"analog write":  svc.AnalogWrite,
			"counter read":  svc.CounterRead,
			"digital read":  svc.DigitalRead,
			"digital write": svc.DigitalWrite,
		}[name]
	}
	entries := map[string]map[string]any{
		"analog read":   {"type": "ai_voltage", "port": 3},
		"analog write":  {"type": "ao_voltage", "port": 3},
		"counter read":  {"type": "ci_frequency", "port": 3},
		"digital read":  {"port": 3, "line": 5},
		"digital write": {"port": 3, "line": 5},
	}
	configure := func(ctx SpecContext, s config.Store, entry map[string]any) uuid.UUID {
		GinkgoHelper()
		ch := map[string]any{"key": "a", "device": from.Key}
		maps.Copy(ch, entry)
		return MustSucceed(tasks.Create(ctx, s, msgpack.EncodedJSON{
			"channels": []any{ch},
		}))
	}
	place := func(
		ctx SpecContext,
		name string,
		to device.Device,
		address string,
	) ([]patch.Set, error) {
		GinkgoHelper()
		s := store(name)
		fit, err := s.Place(ctx, db, configure(ctx, s, entries[name]), config.Point{
			Entry: "a", Device: device.ResourceID(to.Key), Address: address,
		})
		return fit.Edits, err
	}
	set := func(field string, value any) patch.Set {
		return patch.Set{Path: []string{field}, Value: value}
	}

	Describe("Place", func() {
		DescribeTable("Should return the edits that move an entry on its device",
			func(ctx SpecContext, name, address string, edits ...patch.Set) {
				Expect(place(ctx, name, from, address)).To(Equal(edits))
			},
			Entry("an analog input", "analog read", "ai9", set("port", uint16(9))),
			Entry("an analog output", "analog write", "ao9", set("port", uint16(9))),
			Entry("a counter", "counter read", "ctr9", set("port", uint16(9))),
			Entry("a number alone", "analog read", "9", set("port", uint16(9))),
			Entry("a digital input to another line", "digital read", "port3/line1",
				set("line", uint8(1))),
			Entry("a digital output to another port", "digital write", "port0/line1",
				set("port", uint16(0)), set("line", uint8(1))),
		)

		DescribeTable("Should return the edits that move an entry to a scanned device",
			func(ctx SpecContext, name, address string, edits ...patch.Set) {
				Expect(place(ctx, name, scanned, address)).To(Equal(
					append([]patch.Set{set("device", scanned.Key.String())}, edits...),
				))
			},
			Entry("an analog input", "analog read", "ai4", set("port", uint16(4))),
			Entry("an analog output", "analog write", "ao1", set("port", uint16(1))),
			Entry("a counter", "counter read", "ctr2", set("port", uint16(2))),
			Entry("a digital input", "digital read", "port0/line5",
				set("port", uint16(0))),
			Entry("a digital output", "digital write", "port1/line5",
				set("port", uint16(1))),
		)

		It("Should accept every port of a device that no scan has described", func(
			ctx SpecContext,
		) {
			Expect(place(ctx, "analog read", bare, "ai3")).
				To(Equal([]patch.Set{set("device", bare.Key.String())}))
		})

		DescribeTable("Should return no edits for an entry that is already there",
			func(ctx SpecContext, name string) {
				s := store(name)
				key := configure(ctx, s, entries[name])
				for _, p := range MustSucceed(s.Points(ctx, db, key)) {
					Expect(s.Place(ctx, db, key, p)).To(HaveField("Edits", BeEmpty()))
				}
			},
			Entry("an analog input", "analog read"),
			Entry("an analog output", "analog write"),
			Entry("a counter", "counter read"),
			Entry("a digital input", "digital read"),
			Entry("a digital output", "digital write"),
		)

		DescribeTable("Should refuse a port that the scanned device lacks",
			func(ctx SpecContext, name, address string) {
				Expect(place(ctx, name, scanned, address)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(address)),
				))
			},
			Entry("an analog input", "analog read", "ai1"),
			Entry("an analog output", "analog write", "ao0"),
			Entry("a counter", "counter read", "ctr0"),
			Entry("a digital line past the last one", "digital read", "port0/line8"),
			Entry("a digital input on an output port", "digital read", "port1/line0"),
			Entry("a digital output on an input port", "digital write", "port0/line0"),
		)

		Describe("A device whose ports take only some channels", func() {
			var partial device.Device
			BeforeEach(func(ctx SpecContext) {
				volts := []spatial.ClosedBounds{{Lower: -5, Upper: 5}}
				amps := []spatial.ClosedBounds{{Lower: 0, Upper: 0.02}}
				partial = device.Device{Name: "Mod4", Hardware: &device.Hardware{
					AnalogInputs: []device.AnalogInputPort{
						{
							Port:            0,
							Types:           []device.AIChannelType{"ai_voltage"},
							TerminalConfigs: []device.TerminalConfig{"Diff"},
						},
						{
							Port: 1,
							Types: []device.AIChannelType{
								"ai_voltage", "ai_current", "ai_accel", "ai_rtd",
							},
							TerminalConfigs: []device.TerminalConfig{"RSE"},
						},
					},
					AnalogOutputs: []device.AnalogOutputPort{
						{Port: 0, Types: []device.AOChannelType{
							"ao_voltage", "ao_current",
						}},
						{Port: 1, Types: []device.AOChannelType{"ao_current"}},
					},
					CounterInputs: []device.CounterPort{
						{Port: 0, Types: []device.CIChannelType{"ci_edge_count"}},
					},
					AIVoltageRanges: volts, AOVoltageRanges: volts,
					AICurrentRanges: amps, AOCurrentRanges: amps,
				}}
				create(ctx, &partial)
			})
			put := func(
				ctx SpecContext,
				name, address string,
				entry map[string]any,
			) (config.Fit, error) {
				GinkgoHelper()
				s := store(name)
				return s.Place(ctx, db, configure(ctx, s, entry), config.Point{
					Entry:   "a",
					Device:  device.ResourceID(partial.Key),
					Address: address,
				})
			}
			rng := func(lower, upper float64) map[string]any {
				return map[string]any{"lower": lower, "upper": upper}
			}

			DescribeTable("Should take a channel that the port takes",
				func(ctx SpecContext, name, address string, entry map[string]any) {
					Expect(put(ctx, name, address, entry)).To(SatisfyAll(
						HaveField("Edits", ContainElement(
							set("device", partial.Key.String()),
						)),
						HaveField("Notes", BeEmpty()),
						HaveField("Confirm", BeEmpty()),
					))
				},
				Entry("a voltage input", "analog read", "ai0", map[string]any{
					"type":            "ai_voltage",
					"terminal_config": "Diff",
					"range":           rng(-5, 5),
				}),
				Entry("the default terminal configuration", "analog read", "ai1",
					map[string]any{
						"type": "ai_voltage", "terminal_config": "Cfg_Default",
						"range": rng(0, 1),
					}),
				Entry("a type with no terminal configuration", "analog read", "ai1",
					map[string]any{"type": "ai_rtd"}),
				Entry("a current input with an external shunt, whatever its range",
					"analog read", "ai1", map[string]any{
						"type": "ai_current", "terminal_config": "RSE",
						"shunt_resistor_loc": "External", "range": rng(0, 5),
					}),
				Entry("a voltage output", "analog write", "ao0", map[string]any{
					"type": "ao_voltage", "range": rng(-5, 5),
				}),
				Entry("a counter", "counter read", "ctr0", map[string]any{
					"type": "ci_edge_count",
				}),
			)

			DescribeTable("Should refuse a channel that the port does not take",
				func(
					ctx SpecContext,
					name, address string,
					entry map[string]any,
					message string,
					none bool,
				) {
					matchers := []OmegaMatcher{
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					}
					noAddress := MatchError(config.ErrNoAddress)
					if !none {
						noAddress = Not(noAddress)
					}
					Expect(put(ctx, name, address, entry)).Error().
						To(SatisfyAll(append(matchers, noAddress)...))
				},
				Entry("a type that only another port takes", "analog read", "ai0",
					map[string]any{
						"type": "ai_current", "shunt_resistor_loc": "External",
					}, "port ai0 does not take current channels", false),
				Entry("a type that no port takes", "analog read", "ai0",
					map[string]any{"type": "ai_thermocouple"},
					"the device does not take thermocouple channels", true),
				Entry("a terminal configuration that only another port takes",
					"analog read", "ai1", map[string]any{
						"type": "ai_voltage", "terminal_config": "Diff",
						"range": rng(0, 1),
					}, "port ai1 does not take Diff inputs", false),
				Entry("a terminal configuration that no port takes", "analog read",
					"ai1", map[string]any{
						"type": "ai_voltage", "terminal_config": "NRSE",
						"range": rng(0, 1),
					}, "the device does not take NRSE inputs", true),
				Entry("a voltage input past the ranges", "analog read", "ai0",
					map[string]any{"type": "ai_voltage", "range": rng(-10, 10)},
					"the device has no range from -10 to 10 V", true),
				Entry("a current input past the ranges", "analog read", "ai1",
					map[string]any{
						"type": "ai_current", "shunt_resistor_loc": "Internal",
						"range": rng(0, 0.05),
					}, "the device has no range from 0 to 0.05 A", true),
				Entry("a voltage output past the ranges", "analog write", "ao0",
					map[string]any{"type": "ao_voltage", "range": rng(0, 10)},
					"the device has no range from 0 to 10 V", true),
				Entry("a current output past the ranges", "analog write", "ao1",
					map[string]any{"type": "ao_current", "range": rng(0, 1)},
					"the device has no range from 0 to 1 A", true),
				Entry("an output that only another port takes", "analog write", "ao1",
					map[string]any{"type": "ao_voltage", "range": rng(0, 1)},
					"port ao1 does not take voltage channels", false),
				Entry("a counter that no port takes", "counter read", "ctr0",
					map[string]any{"type": "ci_frequency"},
					"the device does not take frequency channels", true),
				Entry("a digital input on a device with no lines", "digital read",
					"port0/line0", map[string]any{},
					"the device has no digital line for the channel", true),
			)

			It("Should refuse every channel of a kind that the device lacks", func(
				ctx SpecContext,
			) {
				partial = device.Device{Name: "Mod5", Hardware: &device.Hardware{}}
				create(ctx, &partial)
				Expect(put(ctx, "analog read", "ai0", entries["analog read"])).Error().
					To(SatisfyAll(
						MatchError(config.ErrNoAddress),
						MatchError(ContainSubstring("the device has no analog inputs")),
					))
			})
		})

		DescribeTable("Should refuse an address of another kind",
			func(ctx SpecContext, name, address, example string) {
				Expect(place(ctx, name, from, address)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(example)),
				))
			},
			Entry("an analog input on an output", "analog read", "ao0", "ai0"),
			Entry("an analog output on an input", "analog write", "ai0", "ao0"),
			Entry("a counter on an input", "counter read", "ai0", "ctr0"),
			Entry("a digital input on an analog port", "digital read", "ai0",
				"port0/line0"),
			Entry("a digital output on a port with no line", "digital write", "port0",
				"port0/line0"),
			Entry("a port number that is too large", "analog read", "ai70000", "ai0"),
			Entry("a digital port that is too large", "digital read", "port70000/line0",
				"port0/line0"),
			Entry("a line that is too large", "digital read", "port0/line300",
				"port0/line0"),
		)

		It(
			"Should move the temperature sensor of a device only to another device",
			func(
				ctx SpecContext,
			) {
				key := configure(
					ctx,
					svc.AnalogRead,
					map[string]any{"type": "ai_temp_builtin"},
				)
				at := config.Point{Entry: "a", Device: device.ResourceID(bare.Key)}
				Expect(svc.AnalogRead.Place(ctx, db, key, at)).To(HaveField(
					"Edits", Equal([]patch.Set{set("device", bare.Key.String())}),
				))
				at.Address = "ai0"
				Expect(svc.AnalogRead.Place(ctx, db, key, at)).Error().
					To(MatchError(ContainSubstring("inside a device has no port")))
			},
		)

		DescribeTable("Should return an error for an entry that the config lacks",
			func(ctx SpecContext, name string) {
				s := store(name)
				key := configure(ctx, s, entries[name])
				Expect(s.Place(ctx, db, key, config.Point{Entry: "gone"})).Error().
					To(MatchError(query.ErrNotFound))
			},
			Entry("an analog input", "analog read"),
			Entry("an analog output", "analog write"),
			Entry("a counter", "counter read"),
			Entry("a digital input", "digital read"),
			Entry("a digital output", "digital write"),
		)

		It("Should return an error for a device that does not exist", func(
			ctx SpecContext,
		) {
			Expect(place(ctx, "analog read", device.Device{Key: uuid.New()}, "ai3")).
				Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Beside", func() {
		It("Should let one task use the modules of one chassis", func(ctx SpecContext) {
			one := chassis.Chassis{
				Rack:         from.Rack,
				Name:         "cDAQ1",
				ResourceName: "cDAQ1",
				Model:        "cDAQ-9178",
			}
			other := chassis.Chassis{
				Rack:         from.Rack,
				Name:         "cDAQ2",
				ResourceName: "cDAQ2",
				Model:        "cDAQ-9178",
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.Chassis.NewWriter(tx)
				if err := w.Create(ctx, &one); err != nil {
					return err
				}
				return w.Create(ctx, &other)
			})).To(Succeed())
			a := device.Device{Name: "A", Chassis: &one.Key}
			b := device.Device{Name: "B", Chassis: &one.Key}
			c := device.Device{Name: "C", Chassis: &other.Key}
			create(ctx, &a)
			create(ctx, &b)
			create(ctx, &c)
			id := func(d device.Device) resource.ID { return device.ResourceID(d.Key) }
			for _, name := range []string{"analog read", "digital write"} {
				s := store(name)
				Expect(s.Beside(ctx, db, id(a), id(b))).To(BeTrue())
				Expect(s.Beside(ctx, db, id(a), id(c))).To(BeFalse())
				Expect(s.Beside(ctx, db, id(a), id(bare))).To(BeFalse())
				Expect(s.Beside(ctx, db, id(from), id(bare))).To(BeFalse())
			}
		})
	})
})
