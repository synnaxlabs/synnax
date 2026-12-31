// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/x/spatial"
)

const (
	activeState = "active"
	valueState  = "value"
	deactivate  = "deactivate"
	activate    = "activate"
)

// family holds the enumeration and command names that one kind of equipment shares.
type family struct {
	enumeration          enumeration.Key
	deactivate, activate string
}

func static(name string) Builtin {
	return Builtin{Name: name, States: []State{}, Commands: []Command{}}
}

// active returns the on/off state of a built-in.
func active(enum enumeration.Key) State {
	return enumerated(BaseState{Key: activeState, Name: "State"}, enum)
}

// enumerated returns a state that shows the entry of enum that a value from 0.9 up to
// 1.1 reads as.
func enumerated(base BaseState, enum enumeration.Key) State {
	return State{Variant: EnumerationState{
		BaseState:   base,
		Enumeration: &enum,
		Match: Matcher{
			Variant: WithinMatcher{Bounds: spatial.Bounds{Lower: 0.9, Upper: 1.1}},
		},
	}}
}

func command(key, name string, value float64) Command {
	return Command{
		Key:   key,
		Name:  name,
		State: new(activeState),
		Value: CommandValue{Variant: FixedCommandValue{Value: value}},
	}
}

// indicator returns a built-in that shows the entries of enum and takes no command,
// such as a light or a switch that reports its contact.
func indicator(name string, enum enumeration.Key) Builtin {
	return Builtin{
		Name:     name,
		States:   []State{active(enum)},
		Commands: []Command{},
	}
}

// BuiltinNumber returns a number state with the default bounds for a symbol or line.
func BuiltinNumber(key, name string) State {
	return State{Variant: NumberState{
		BaseState: BaseState{Key: key, Name: name},
		Bounds:    spatial.ClosedBounds{Lower: 0, Upper: 100},
	}}
}

// reading returns a built-in whose number state holds the value that it measures, such
// as a pressure transmitter.
func reading(name string) Builtin {
	return Builtin{
		Name:     name,
		States:   []State{BuiltinNumber(valueState, "Value")},
		Commands: []Command{},
	}
}

// toggle returns a built-in whose two commands write 0 and 1 to its active state.
func toggle(name string, f family) Builtin {
	return Builtin{
		Name:   name,
		States: []State{active(f.enumeration)},
		Commands: []Command{
			command(deactivate, f.deactivate, 0),
			command(activate, f.activate, 1),
		},
	}
}

var (
	// gridBodies are the valve bodies that take every actuator, by the name of the
	// body with no actuator.
	gridBodies = []string{
		"gate_valve", "ball_valve", "globe_valve", "butterfly_valve", "plug_valve",
		"diaphragm_valve", "needle_valve", "angled_valve", "three_way_valve",
		"three_way_ball_valve",
	}
	// gridActuators are the actuators that every grid body takes.
	gridActuators = []string{
		"solenoid", "pneumatic", "piston", "positioner", "motor", "proportional",
		"cryogenic", "manual",
	}
	// sensors are the sensors and instrument bubbles whose number state holds the value
	// that they measure.
	sensors = []string{
		"instrument_bubble", "instrument_bubble_panel", "instrument_bubble_dcs",
		"instrument_bubble_computer", "instrument_bubble_sis", "pressure_transmitter",
		"differential_pressure_transmitter", "temperature_transmitter",
		"level_transmitter", "humidity_transmitter", "gas_analyzer", "gas_detector",
		"flame_detector", "load_cell", "strain_gauge", "accelerometer",
		"displacement_sensor", "speed_sensor", "torque_sensor", "current_sensor",
		"voltage_sensor", "vacuum_gauge",
	}
	// meters are the flowmeters whose number state holds the flow that they read.
	meters = []string{
		"flowmeter_general", "flowmeter_coriolis", "flowmeter_electromagnetic",
		"flowmeter_turbine", "flowmeter_pulse", "flowmeter_ultrasonic",
		"flowmeter_thermal_mass", "flowmeter_positive_displacement",
		"flowmeter_ring_piston", "flowmeter_float_sensor", "flowmeter_variable_area",
		"flowmeter_orifice", "flowmeter_nozzle", "flowmeter_venturi",
	}
	// contacts are the switches that report their contact and take no command.
	contacts = []string{"process_switch", "position_switch"}
	// reports are the parts that report a state of the switch enumeration and take no
	// command: a quick disconnect is on while mated, a flare stack while lit, and a
	// superconducting magnet while it carries current.
	reports = []string{"quick_disconnect", "flare_stack", "superconducting_magnet"}
	// devices are the control hardware and safety devices that report a state of the
	// switch enumeration and take no command. Hardware is on while it runs, an arm
	// switch while armed, a horn while it sounds, and every other safety device while
	// it trips: an emergency stop while pressed, a guard switch while its door is open.
	devices = []string{
		"daq_chassis", "daq_module", "plc", "remote_io", "network_switch", "computer",
		"emergency_stop", "interlock", "arm_switch", "safety_controller",
		"guard_switch", "horn",
	}
	// power are the power devices that report a state of the switch enumeration and
	// take no command. A disconnect switch is on while closed, a fuse while blown, and
	// every other device while it is energized.
	power = []string{
		"bms", "battery_cycler_channel", "dc_power_supply", "electronic_load",
		"inverter", "dc_dc_converter", "load_bank", "disconnect_switch", "fuse", "ups",
		"drive", "power_meter", "insulation_monitor",
	}
	// tiers are the lamps of a stack light from the top down, each a state of its own.
	tiers = []BaseState{
		{Key: "red", Name: "Red"},
		{Key: "amber", Name: "Amber"},
		{Key: "green", Name: "Green"},
	}
	// isoStatic are the symbols of the ISO set that show no state. The set's check
	// valve, cap, filter, and burst disc ship among the other static symbols, under the
	// names they had before the set.
	isoStatic = []string{
		"iso_electric_regulator",
		"iso_electric_regulator_motorized",
		"iso_regulator",
		"iso_regulator_manual",
		"iso_heat_exchanger_general",
		"iso_heat_exchanger_m",
		"iso_heat_exchanger_straight_tube",
		"iso_static_mixer",
		"iso_flowmeter_coriolis",
		"iso_flowmeter_electromagnetic",
		"iso_flowmeter_float_sensor",
		"iso_flowmeter_general",
		"iso_flowmeter_nozzle",
		"iso_flowmeter_orifice",
		"iso_flowmeter_positive_displacement",
		"iso_flowmeter_pulse",
		"iso_flowmeter_ring_piston",
		"iso_flowmeter_turbine",
		"iso_flowmeter_variable_area",
		"iso_flowmeter_venturi",
		"iso_flow_straightener",
		"iso_heater_element",
		"iso_nozzle",
		"iso_orifice",
		"iso_orifice_plate",
		"iso_strainer",
		"iso_strainer_cone",
		"iso_vent",
		"iso_flame_arrestor",
		"iso_flame_arrestor_detonation",
		"iso_flame_arrestor_explosion",
		"iso_flame_arrestor_fire_res",
		"iso_flame_arrestor_fire_res_detonation",
	}
	// isoValves are the valves of the ISO set that open and close.
	isoValves = []string{
		"iso_valve", "iso_angled_relief_valve", "iso_angled_spring_loaded_relief_valve",
		"iso_angled_valve", "iso_ball_valve", "iso_breather_valve",
		"iso_butterfly_valve_one", "iso_butterfly_valve_two", "iso_four_way_valve",
		"iso_gate_valve", "iso_manual_valve", "iso_needle_valve", "iso_relief_valve",
		"iso_solenoid_valve", "iso_spring_loaded_relief_valve",
		"iso_three_way_ball_valve", "iso_three_way_valve",
	}
	// isoMachines are the pumps, compressors, agitators, and mixer of the ISO set,
	// which start and stop.
	isoMachines = []string{
		"iso_pump", "iso_cavity_pump", "iso_diaphragm_pump", "iso_ejection_pump",
		"iso_piston_pump", "iso_screw_pump", "iso_vacuum_pump", "iso_compressor",
		"iso_centrifugal_compressor", "iso_ejector_compressor",
		"iso_liquid_ring_compressor", "iso_roller_vane_compressor",
		"iso_turbo_compressor", "iso_agitator", "iso_cross_beam_agitator",
		"iso_flat_blade_agitator", "iso_helical_agitator", "iso_paddle_agitator",
		"iso_propeller_agitator", "iso_rotary_mixer",
	}
	// isoVessels are the vessels of the ISO set, whose number state holds their level.
	isoVessels = []string{"iso_tank", "iso_cylinder", "iso_horizontal_cylinder"}
	// gridNamed are the body and actuator pairs that kept the name of the valve they
	// draw for.
	gridNamed = map[string]string{
		"butterfly_valve":     "butterfly_valve_one",
		"gate_valve_solenoid": "solenoid_valve",
		"gate_valve_manual":   "manual_valve",
	}
)

// gridValves returns the name of each valve that a grid body and an actuator draw.
func gridValves() []string {
	named := func(name string) string {
		if kept, ok := gridNamed[name]; ok {
			return kept
		}
		return name
	}
	out := make([]string, 0, len(gridBodies)*(len(gridActuators)+1))
	for _, body := range gridBodies {
		out = append(out, named(body))
		for _, actuator := range gridActuators {
			out = append(out, named(body+"_"+actuator))
		}
	}
	return out
}

// Outlines returns the names of the built-ins that draw the wall of a container: a box,
// a can, and a cabinet. Builtins lists each of them.
func Outlines() []string {
	return []string{"outline_box", "outline_can", "outline_cabinet"}
}

// statics holds the names of the symbols with no states.
var statics = []string{
	"bell_nozzle", "bellows", "blind_flange", "cap", "drain", "filter", "flange",
	"flow_straightener", "heater_element", "instrument_tap", "iso_cap", "iso_filter",
	"quick_connect", "sight_glass", "spectacle_blind", "spectacle_blind_closed",
	"spray_nozzle", "thermowell", "union",
	"nozzle", "orifice", "orifice_plate", "strainer", "strainer_cone", "vent",
	"heat_exchanger_general", "heat_exchanger_m", "heat_exchanger_straight_tube",
	"heat_exchanger_floating_head", "heat_exchanger_kettle", "heat_exchanger_plate",
	"heat_exchanger_plate_fin", "heat_exchanger_spiral", "heat_exchanger_coil",
	"heat_exchanger_jacketed", "heat_exchanger_pipe_in_pipe",
	"heat_exchanger_ambient_vaporizer", "immersion_coil",
	"static_mixer", "burst_disc", "flame_arrestor", "flame_arrestor_detonation",
	"flame_arrestor_explosion", "flame_arrestor_fire_res",
	"flame_arrestor_fire_res_detonation", "iso_burst_disc", "check_valve",
	"check_valve_with_arrow", "electric_regulator", "electric_regulator_motorized",
	"iso_check_valve", "regulator", "regulator_manual", "back_pressure_regulator",
	"mass_flow_controller", "cross_junction",
	"t_junction", "olet_tee", "block_tee",
	"injector", "composite_bottle", "steel_bottle", "vent_stack",
	"vacuum_chamber", "cold_trap", "radiation_shield", "dewar", "phase_separator",
	"utility_source", "transformer", "bus", "ground",
}

// pumps holds the names of the symbols with the states of a pump and a rate.
var pumps = []string{
	"pump", "cavity_pump", "diaphragm_pump", "ejection_pump", "piston_pump",
	"screw_pump", "vacuum_pump", "compressor", "centrifugal_compressor",
	"ejector_compressor", "liquid_ring_compressor", "roller_vane_compressor",
	"turbo_compressor",
}

// machines holds the names of the symbols, other than the pumps, with the states of a
// pump and no rate.
var machines = []string{
	"agitator", "cross_beam_agitator",
	"flat_blade_agitator", "helical_agitator", "paddle_agitator",
	"propeller_agitator", "rotary_mixer", "anchor_agitator",
	"sawtooth_disperser", "two_impeller_agitator", "side_entry_agitator",
	"turbopump", "axial_fan",
	"electric_machine", "dynamometer", "chiller", "temperature_bath",
	"environmental_chamber", "cryopump", "ion_pump", "leak_detector",
	"cold_head", "heat_exchanger_air_cooled",
}

// switched holds the names of the symbols with the states of a switch and commands.
var switched = []string{
	"switch", "thruster", "igniter", "gas_generator", "solid_rocket_motor",
	"hybrid_rocket_motor", "residual_gas_analyzer", "bake_out_heater",
	"temperature_stage", "heat_switch", "dilution_unit", "contactor",
	"circuit_breaker", "circuit_breaker_drawout", "iso_thruster",
}

// Builtins returns the symbols that the Core ships, by name, with their states and
// commands. Pluto holds their drawings.
func Builtins() []Builtin {
	var (
		valve             = family{enumeration.ValveKey, "Close", "Open"}
		normallyOpenValve = family{enumeration.NormallyOpenValveKey, "Open", "Close"}
		pump              = family{enumeration.PumpKey, "Stop", "Start"}
		switches          = family{enumeration.SwitchKey, "Turn off", "Turn on"}
		out               []Builtin
	)
	for _, name := range statics {
		out = append(out, static(name))
	}
	for _, name := range slices.Concat(isoStatic, Outlines()) {
		out = append(out, static(name))
	}
	for _, name := range pumps {
		b := toggle(name, pump)
		b.States = append(b.States, BuiltinNumber("rate", "Rate"))
		out = append(out, b)
	}
	for _, group := range []struct {
		family
		names []string
	}{
		{valve, append([]string{
			"valve", "butterfly_valve_two", "four_way_valve", "angled_relief_valve",
			"angled_spring_loaded_relief_valve", "breather_valve", "relief_valve",
			"spring_loaded_relief_valve",
		}, slices.Concat(gridValves(), isoValves)...)},
		{normallyOpenValve, []string{
			"normally_open_solenoid_valve", "iso_normally_open_solenoid_valve",
		}},
		{pump, slices.Concat(machines, isoMachines)},
		{switches, switched},
	} {
		for _, name := range group.names {
			out = append(out, toggle(name, group.family))
		}
	}
	for _, name := range slices.Concat(sensors, meters, isoVessels) {
		out = append(out, reading(name))
	}
	// A linear actuator's number state holds the position that its rod follows.
	out = append(out, reading("linear_actuator"))
	// A battery's number state holds its state of charge.
	out = append(out, reading("battery"))
	for _, name := range slices.Concat(contacts, reports, devices, power) {
		out = append(out, indicator(name, enumeration.SwitchKey))
	}
	lamps := make([]State, len(tiers))
	for i, tier := range tiers {
		lamps[i] = enumerated(tier, enumeration.LightKey)
	}
	return append(
		out,
		indicator("light", enumeration.LightKey),
		indicator("beacon", enumeration.LightKey),
		Builtin{Name: "stack_light", States: lamps, Commands: []Command{}},
	)
}
