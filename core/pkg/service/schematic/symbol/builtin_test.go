// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
)

func builtin(name string) symbol.Builtin {
	GinkgoHelper()
	return MustBeOk(lo.Find(symbol.Builtins(), func(b symbol.Builtin) bool {
		return b.Name == name
	}))
}

type shipped struct {
	enumeration          enumeration.Key
	deactivate, activate string
}

func enumerationOf(st symbol.State) *enumeration.Key {
	GinkgoHelper()
	enum, ok := st.Variant.(symbol.EnumerationState)
	Expect(ok).To(BeTrue())
	return enum.Enumeration
}

func commandNames(b symbol.Builtin) []string {
	return lo.Map(b.Commands, func(c symbol.Command, _ int) string { return c.Name })
}

var _ = Describe("On and off state", func() {
	It(
		"Should use the enumeration of its built-in and match values around one",
		func() {
			Expect(builtin("light").States).To(Equal([]symbol.State{{
				Variant: symbol.EnumerationState{
					BaseState:   symbol.BaseState{Key: "active", Name: "State"},
					Enumeration: &enumeration.LightKey,
					Match: symbol.Matcher{Variant: symbol.WithinMatcher{
						Bounds: spatial.Bounds{Lower: 0.9, Upper: 1.1},
					}},
				},
			}}))
		},
	)
})

var _ = Describe("BuiltinNumber", func() {
	It("Should keep the key and name and default the bounds to 0 and 100", func() {
		Expect(symbol.BuiltinNumber("speed", "Rotor speed")).To(Equal(symbol.State{
			Variant: symbol.NumberState{
				BaseState: symbol.BaseState{Key: "speed", Name: "Rotor speed"},
				Bounds:    spatial.ClosedBounds{Lower: 0, Upper: 100},
			},
		}))
	})
})

var _ = Describe("Builtins", func() {
	everyBuiltin := lo.Map(symbol.Builtins(), func(b symbol.Builtin, _ int) TableEntry {
		return Entry(b.Name, b)
	})

	It("Should name each built-in once", func() {
		names := lo.Map(symbol.Builtins(), func(b symbol.Builtin, _ int) string {
			return b.Name
		})
		Expect(names).To(HaveLen(370))
		Expect(lo.Uniq(names)).To(HaveLen(len(names)))
	})

	DescribeTable("Should ship each valve of a body and an actuator as a valve",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(HaveLen(1))
			Expect(commandNames(b)).To(Equal([]string{"Close", "Open"}))
		},
		Entry("a body alone", "globe_valve"),
		Entry("a solenoid on a gate kept its name", "solenoid_valve"),
		Entry("a pneumatic globe", "globe_valve_pneumatic"),
		Entry("a cryogenic three way ball", "three_way_ball_valve_cryogenic"),
		Entry("a hand wheel on an angle", "angled_valve_manual"),
		Entry("a piston on a globe", "globe_valve_piston"),
		Entry("a positioner on a butterfly", "butterfly_valve_positioner"),
	)

	DescribeTable("Should ship the controllers as static symbols", func(name string) {
		b := builtin(name)
		Expect(b.States).To(BeEmpty())
		Expect(b.Commands).To(BeEmpty())
	},
		Entry("back pressure regulator", "back_pressure_regulator"),
		Entry("mass flow controller", "mass_flow_controller"),
	)

	DescribeTable("Should ship the line parts as static symbols", func(name string) {
		b := builtin(name)
		Expect(b.States).To(BeEmpty())
		Expect(b.Commands).To(BeEmpty())
	},
		Entry("flange", "flange"),
		Entry("blind flange", "blind_flange"),
		Entry("union", "union"),
		Entry("spectacle blind", "spectacle_blind"),
		Entry("shut spectacle blind", "spectacle_blind_closed"),
		Entry("bellows", "bellows"),
		Entry("sight glass", "sight_glass"),
		Entry("quick connect", "quick_connect"),
		Entry("instrument tap", "instrument_tap"),
		Entry("thermowell", "thermowell"),
		Entry("drain", "drain"),
		Entry("spray nozzle", "spray_nozzle"),
		Entry("bell nozzle", "bell_nozzle"),
		Entry("olet tee", "olet_tee"),
		Entry("block tee", "block_tee"),
	)

	DescribeTable("Should ship the test stand parts that show no state as static",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(BeEmpty())
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("injector", "injector"),
		Entry("composite bottle", "composite_bottle"),
		Entry("steel bottle", "steel_bottle"),
		Entry("vent stack", "vent_stack"),
	)

	DescribeTable(
		"Should ship the vacuum and cryogenic parts that show no state as static",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(BeEmpty())
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("vacuum chamber", "vacuum_chamber"),
		Entry("cold trap", "cold_trap"),
		Entry("radiation shield", "radiation_shield"),
		Entry("dewar", "dewar"),
		Entry("phase separator", "phase_separator"),
	)

	DescribeTable("Should ship the heat exchangers that show no state as static",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(BeEmpty())
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("general", "heat_exchanger_general"),
		Entry("U tube, under its old name", "heat_exchanger_m"),
		Entry("fixed tube sheet, under its old name", "heat_exchanger_straight_tube"),
		Entry("floating head", "heat_exchanger_floating_head"),
		Entry("kettle reboiler", "heat_exchanger_kettle"),
		Entry("plate and frame", "heat_exchanger_plate"),
		Entry("plate fin", "heat_exchanger_plate_fin"),
		Entry("spiral", "heat_exchanger_spiral"),
		Entry("coil in a bath", "heat_exchanger_coil"),
		Entry("immersion coil", "immersion_coil"),
		Entry("jacketed vessel", "heat_exchanger_jacketed"),
		Entry("pipe in pipe", "heat_exchanger_pipe_in_pipe"),
		Entry("ambient vaporizer", "heat_exchanger_ambient_vaporizer"),
	)

	It("Should ship the air cooler as a machine whose fan starts and stops", func() {
		b := builtin("heat_exchanger_air_cooled")
		Expect(b.States).To(HaveLen(1))
		Expect(commandNames(b)).To(Equal([]string{"Stop", "Start"}))
	})

	DescribeTable(
		"Should keep every rule of the symbol model",
		func(ctx SpecContext, b symbol.Builtin) {
			tx := DeferClose(db.OpenTx())
			sym := symbol.Symbol{Name: b.Name, Data: symbol.Spec{
				Drawing:  svg(`<svg/>`),
				Scale:    1,
				States:   b.States,
				Commands: b.Commands,
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &sym)).To(Succeed())
		},
		everyBuiltin,
	)

	DescribeTable(
		"Should give each enumeration state a built-in enumeration",
		func(b symbol.Builtin) {
			keys := lo.Map(
				enumeration.Builtins(),
				func(e enumeration.Enumeration, _ int) enumeration.Key { return e.Key },
			)
			for _, st := range b.States {
				enum, ok := st.Variant.(symbol.EnumerationState)
				if !ok {
					continue
				}
				Expect(enum.Enumeration).ToNot(BeNil())
				Expect(keys).To(ContainElement(*enum.Enumeration))
			}
		},
		everyBuiltin,
	)

	DescribeTable(
		"Should ship each sensor that measures a value with one number state",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(Equal([]symbol.State{{Variant: symbol.NumberState{
				BaseState: symbol.BaseState{Key: "value", Name: "Value"},
				Bounds:    spatial.ClosedBounds{Lower: 0, Upper: 100},
			}}}))
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("field instrument bubble", "instrument_bubble"),
		Entry("panel instrument bubble", "instrument_bubble_panel"),
		Entry("DCS instrument bubble", "instrument_bubble_dcs"),
		Entry("computer instrument bubble", "instrument_bubble_computer"),
		Entry("safety instrument bubble", "instrument_bubble_sis"),
		Entry("pressure transmitter", "pressure_transmitter"),
		Entry("differential pressure", "differential_pressure_transmitter"),
		Entry("temperature transmitter", "temperature_transmitter"),
		Entry("level transmitter", "level_transmitter"),
		Entry("humidity transmitter", "humidity_transmitter"),
		Entry("gas analyzer", "gas_analyzer"),
		Entry("gas detector", "gas_detector"),
		Entry("flame detector", "flame_detector"),
		Entry("load cell", "load_cell"),
		Entry("strain gauge", "strain_gauge"),
		Entry("accelerometer", "accelerometer"),
		Entry("displacement sensor", "displacement_sensor"),
		Entry("speed sensor", "speed_sensor"),
		Entry("torque sensor", "torque_sensor"),
		Entry("current sensor", "current_sensor"),
		Entry("voltage sensor", "voltage_sensor"),
		Entry("vacuum gauge", "vacuum_gauge"),
	)

	DescribeTable(
		"Should ship each flowmeter with one number state that holds its flow",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(Equal([]symbol.State{{Variant: symbol.NumberState{
				BaseState: symbol.BaseState{Key: "value", Name: "Value"},
				Bounds:    spatial.ClosedBounds{Lower: 0, Upper: 100},
			}}}))
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("general", "flowmeter_general"),
		Entry("Coriolis", "flowmeter_coriolis"),
		Entry("electromagnetic", "flowmeter_electromagnetic"),
		Entry("turbine", "flowmeter_turbine"),
		Entry("vortex, under its old name", "flowmeter_pulse"),
		Entry("ultrasonic", "flowmeter_ultrasonic"),
		Entry("thermal mass", "flowmeter_thermal_mass"),
		Entry("oval gear, under its old name", "flowmeter_positive_displacement"),
		Entry("ring piston", "flowmeter_ring_piston"),
		Entry("rotameter, under its old name", "flowmeter_float_sensor"),
		Entry("variable area", "flowmeter_variable_area"),
		Entry("orifice", "flowmeter_orifice"),
		Entry("flow nozzle", "flowmeter_nozzle"),
		Entry("venturi", "flowmeter_venturi"),
	)

	DescribeTable(
		"Should ship each part that reports a switch state with no command",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(HaveLen(1))
			Expect(enumerationOf(b.States[0])).
				To(HaveValue(Equal(enumeration.SwitchKey)))
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("process switch", "process_switch"),
		Entry("position switch", "position_switch"),
		Entry("quick disconnect, on while mated", "quick_disconnect"),
		Entry("flare stack, on while lit", "flare_stack"),
		Entry("magnet, on while it carries current", "superconducting_magnet"),
	)

	It("Should hold the position of a linear actuator in one number state", func() {
		b := builtin("linear_actuator")
		Expect(b.States).To(Equal([]symbol.State{{Variant: symbol.NumberState{
			BaseState: symbol.BaseState{Key: "value", Name: "Value"},
			Bounds:    spatial.ClosedBounds{Lower: 0, Upper: 100},
		}}}))
		Expect(b.Commands).To(BeEmpty())
	})

	DescribeTable("Should report both state and rate on pumps", func(name string) {
		b := builtin(name)
		Expect(b.States).To(HaveLen(2))
		Expect(enumerationOf(b.States[0])).To(HaveValue(Equal(enumeration.PumpKey)))
		Expect(b.States[1]).To(Equal(symbol.BuiltinNumber("rate", "Rate")))
		Expect(commandNames(b)).To(Equal([]string{"Stop", "Start"}))
		for i, c := range b.Commands {
			Expect(c.State).To(HaveValue(Equal("active")))
			Expect(
				c.Value.Variant,
			).To(Equal(symbol.FixedCommandValue{Value: float64(i)}))
		}
	}, Entry("pump", "pump"), Entry("compressor", "turbo_compressor"))

	DescribeTable(
		"Should name the commands of each family",
		func(name string, want shipped) {
			b := builtin(name)
			Expect(b.States).To(HaveLen(1))
			Expect(enumerationOf(b.States[0])).To(HaveValue(Equal(want.enumeration)))
			Expect(commandNames(b)).To(Equal([]string{want.deactivate, want.activate}))
			for i, c := range b.Commands {
				Expect(c.State).To(HaveValue(Equal("active")))
				Expect(c.Value.Variant).
					To(Equal(symbol.FixedCommandValue{Value: float64(i)}))
			}
		},
		Entry("valve", "valve", shipped{enumeration.ValveKey, "Close", "Open"}),
		Entry(
			"local valve",
			"manual_valve",
			shipped{enumeration.ValveKey, "Close", "Open"},
		),
		Entry(
			"normally open valve",
			"normally_open_solenoid_valve",
			shipped{enumeration.NormallyOpenValveKey, "Open", "Close"},
		),
		Entry(
			"agitator",
			"rotary_mixer",
			shipped{enumeration.PumpKey, "Stop", "Start"},
		),
		Entry(
			"switch",
			"thruster",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"igniter",
			"igniter",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"rocket motor",
			"solid_rocket_motor",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"turbopump",
			"turbopump",
			shipped{enumeration.PumpKey, "Stop", "Start"},
		),
		Entry(
			"machine on a test bed",
			"dynamometer",
			shipped{enumeration.PumpKey, "Stop", "Start"},
		),
		Entry(
			"thermal test machine",
			"environmental_chamber",
			shipped{enumeration.PumpKey, "Stop", "Start"},
		),
		Entry("vacuum pump", "cryopump", shipped{enumeration.PumpKey, "Stop", "Start"}),
		Entry("ion pump", "ion_pump", shipped{enumeration.PumpKey, "Stop", "Start"}),
		Entry(
			"leak detector",
			"leak_detector",
			shipped{enumeration.PumpKey, "Stop", "Start"},
		),
		Entry("cold head", "cold_head", shipped{enumeration.PumpKey, "Stop", "Start"}),
		Entry(
			"analyzer filament",
			"residual_gas_analyzer",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"heater",
			"bake_out_heater",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"stage heater",
			"temperature_stage",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"heat switch",
			"heat_switch",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"still heater",
			"dilution_unit",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"contactor, whose coil closes it",
			"contactor",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"circuit breaker",
			"circuit_breaker",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
		Entry(
			"drawout circuit breaker",
			"circuit_breaker_drawout",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
	)

	DescribeTable(
		"Should start and stop each agitator and mixer as a pump does",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(HaveLen(1))
			Expect(enumerationOf(b.States[0])).
				To(HaveValue(Equal(enumeration.PumpKey)))
			Expect(commandNames(b)).To(Equal([]string{"Stop", "Start"}))
		},
		Entry("pitched blade turbine", "agitator"),
		Entry("propeller", "propeller_agitator"),
		Entry("flat blade turbine", "flat_blade_agitator"),
		Entry("paddle", "paddle_agitator"),
		Entry("gate", "cross_beam_agitator"),
		Entry("anchor", "anchor_agitator"),
		Entry("helical ribbon", "helical_agitator"),
		Entry("sawtooth disperser", "sawtooth_disperser"),
		Entry("two impellers", "two_impeller_agitator"),
		Entry("side entry", "side_entry_agitator"),
		Entry("inline rotor stator", "rotary_mixer"),
	)

	Describe("ISO set", func() {
		isoNames := lo.FilterMap(symbol.Builtins(), func(b symbol.Builtin, _ int) (
			string,
			bool,
		) {
			return b.Name, strings.HasPrefix(b.Name, "iso_")
		})

		It("Should ship the 79 symbols of the set under one prefix", func() {
			Expect(isoNames).To(HaveLen(79))
		})

		It("Should keep the names of the ISO symbols that a release shipped", func() {
			Expect(isoNames).To(ContainElements(
				"iso_check_valve", "iso_cap", "iso_filter", "iso_burst_disc",
			))
		})

		DescribeTable(
			"Should open and close each ISO valve as a valve does",
			func(name string, want shipped) {
				b := builtin(name)
				Expect(b.States).To(HaveLen(1))
				Expect(
					enumerationOf(b.States[0]),
				).To(HaveValue(Equal(want.enumeration)))
				Expect(commandNames(b)).
					To(Equal([]string{want.deactivate, want.activate}))
			},
			Entry(
				"generic",
				"iso_valve",
				shipped{enumeration.ValveKey, "Close", "Open"},
			),
			Entry(
				"solenoid",
				"iso_solenoid_valve",
				shipped{enumeration.ValveKey, "Close", "Open"},
			),
			Entry(
				"spring loaded relief",
				"iso_spring_loaded_relief_valve",
				shipped{enumeration.ValveKey, "Close", "Open"},
			),
			Entry(
				"normally open solenoid",
				"iso_normally_open_solenoid_valve",
				shipped{enumeration.NormallyOpenValveKey, "Open", "Close"},
			),
			Entry("pump", "iso_pump", shipped{enumeration.PumpKey, "Stop", "Start"}),
			Entry(
				"agitator",
				"iso_agitator",
				shipped{enumeration.PumpKey, "Stop", "Start"},
			),
			Entry(
				"thruster",
				"iso_thruster",
				shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
			),
		)

		DescribeTable("Should hold the level of each ISO vessel in one number state",
			func(name string) {
				b := builtin(name)
				Expect(b.States).To(Equal([]symbol.State{{Variant: symbol.NumberState{
					BaseState: symbol.BaseState{Key: "value", Name: "Value"},
					Bounds:    spatial.ClosedBounds{Lower: 0, Upper: 100},
				}}}))
				Expect(b.Commands).To(BeEmpty())
			},
			Entry("tank", "iso_tank"),
			Entry("cylinder", "iso_cylinder"),
			Entry("horizontal cylinder", "iso_horizontal_cylinder"),
		)

		DescribeTable("Should ship the ISO symbols that show no state as static",
			func(name string) {
				b := builtin(name)
				Expect(b.States).To(BeEmpty())
				Expect(b.Commands).To(BeEmpty())
			},
			Entry("check valve", "iso_check_valve"),
			Entry("regulator", "iso_regulator"),
			Entry("flowmeter", "iso_flowmeter_general"),
			Entry("heat exchanger", "iso_heat_exchanger_m"),
			Entry("nozzle", "iso_nozzle"),
			Entry("flame arrestor", "iso_flame_arrestor"),
		)
	})

	It("Should give a static picture no state or command", func() {
		b := builtin("t_junction")
		Expect(b.States).To(BeEmpty())
		Expect(b.Commands).To(BeEmpty())
	})

	DescribeTable(
		"Should ship each control device with a switch state and no command",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(HaveLen(1))
			st, ok := b.States[0].Variant.(symbol.EnumerationState)
			Expect(ok).To(BeTrue())
			Expect(st.Key).To(Equal("active"))
			Expect(enumerationOf(b.States[0])).
				To(HaveValue(Equal(enumeration.SwitchKey)))
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("DAQ chassis, on while it runs", "daq_chassis"),
		Entry("DAQ module", "daq_module"),
		Entry("PLC", "plc"),
		Entry("remote I/O node", "remote_io"),
		Entry("network switch", "network_switch"),
		Entry("computer", "computer"),
		Entry("emergency stop, on while pressed", "emergency_stop"),
		Entry("interlock, on while it trips", "interlock"),
		Entry("arm switch, on while armed", "arm_switch"),
		Entry("safety controller, on while it trips", "safety_controller"),
		Entry("guard switch, on while its door is open", "guard_switch"),
		Entry("horn, on while it sounds", "horn"),
	)

	DescribeTable(
		"Should ship each power device that reports with a switch state and no command",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(HaveLen(1))
			st, ok := b.States[0].Variant.(symbol.EnumerationState)
			Expect(ok).To(BeTrue())
			Expect(st.Key).To(Equal("active"))
			Expect(enumerationOf(b.States[0])).
				To(HaveValue(Equal(enumeration.SwitchKey)))
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("BMS, on while energized", "bms"),
		Entry("battery cycler channel", "battery_cycler_channel"),
		Entry("DC power supply", "dc_power_supply"),
		Entry("electronic load", "electronic_load"),
		Entry("inverter", "inverter"),
		Entry("DC-DC converter", "dc_dc_converter"),
		Entry("load bank", "load_bank"),
		Entry("disconnect switch, on while closed", "disconnect_switch"),
		Entry("fuse, on while blown", "fuse"),
		Entry("UPS", "ups"),
		Entry("drive", "drive"),
		Entry("power meter", "power_meter"),
		Entry("insulation monitor", "insulation_monitor"),
	)

	It("Should give a battery one number state that holds its charge", func() {
		b := builtin("battery")
		Expect(b.States).To(Equal([]symbol.State{{Variant: symbol.NumberState{
			BaseState: symbol.BaseState{Key: "value", Name: "Value"},
			Bounds:    spatial.ClosedBounds{Lower: 0, Upper: 100},
		}}}))
		Expect(b.Commands).To(BeEmpty())
	})

	DescribeTable("Should ship the power equipment that shows no state as static",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(BeEmpty())
			Expect(b.Commands).To(BeEmpty())
		},
		Entry("utility source", "utility_source"),
		Entry("transformer", "transformer"),
		Entry("bus", "bus"),
		Entry("ground", "ground"),
	)

	It("Should give the beacon a light state and no command", func() {
		b := builtin("beacon")
		Expect(b.States).To(HaveLen(1))
		Expect(enumerationOf(b.States[0])).To(HaveValue(Equal(enumeration.LightKey)))
		Expect(b.Commands).To(BeEmpty())
	})

	It("Should give each lamp of a stack light its own light state", func() {
		b := builtin("stack_light")
		keys := lo.Map(b.States, func(st symbol.State, _ int) string {
			enum, ok := st.Variant.(symbol.EnumerationState)
			Expect(ok).To(BeTrue())
			return enum.Key
		})
		Expect(keys).To(Equal([]string{"red", "amber", "green"}))
		for _, st := range b.States {
			Expect(enumerationOf(st)).To(HaveValue(Equal(enumeration.LightKey)))
		}
		Expect(b.Commands).To(BeEmpty())
	})

	It("Should give the light a state and no command", func() {
		b := builtin("light")
		Expect(b.States).To(HaveLen(1))
		Expect(enumerationOf(b.States[0])).To(HaveValue(Equal(enumeration.LightKey)))
		Expect(b.Commands).To(BeEmpty())
	})

	It("Should ship each outline of a container as a built-in with no state", func() {
		Expect(symbol.Outlines()).To(Equal([]string{
			"outline_box", "outline_can", "outline_cabinet",
		}))
		for _, name := range symbol.Outlines() {
			b := builtin(name)
			Expect(b.States).To(BeEmpty())
			Expect(b.Commands).To(BeEmpty())
		}
	})
})
