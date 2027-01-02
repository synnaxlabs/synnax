// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import type { Group } from "@/schematic/node/group";

/** PREFIX starts the key of each ISO group, before the key of its twin in the full
 * set. */
export const PREFIX = "iso_";

const group = (key: string, name: string, Icon: Icon.FC, symbols: string[]): Group => ({
  key: `${PREFIX}${key}`,
  handle: `${PREFIX}${key}`,
  scope: "schematic_symbol",
  name,
  Icon,
  symbols,
});

/**
 * GROUPS are the groups of the ISO set, in the order of their twins in the full set,
 * and by label in each group.
 */
export const GROUPS: Group[] = [
  group("vessels", "Vessels", Icon.Tank, [
    "iso_tank",
    "iso_cylinder",
    "iso_horizontal_cylinder",
  ]),
  group("valves", "Valves", Icon.Valve, [
    "iso_angled_relief_valve",
    "iso_angled_spring_loaded_relief_valve",
    "iso_angled_valve",
    "iso_ball_valve",
    "iso_breather_valve",
    "iso_butterfly_valve_two",
    "iso_butterfly_valve_one",
    "iso_check_valve",
    "iso_electric_regulator",
    "iso_electric_regulator_motorized",
    "iso_four_way_valve",
    "iso_gate_valve",
    "iso_regulator_manual",
    "iso_manual_valve",
    "iso_needle_valve",
    "iso_normally_open_solenoid_valve",
    "iso_regulator",
    "iso_relief_valve",
    "iso_solenoid_valve",
    "iso_spring_loaded_relief_valve",
    "iso_three_way_valve",
    "iso_three_way_ball_valve",
    "iso_valve",
  ]),
  group("pumps", "Pumps and compressors", Icon.Pump, [
    "iso_cavity_pump",
    "iso_centrifugal_compressor",
    "iso_compressor",
    "iso_diaphragm_pump",
    "iso_ejection_pump",
    "iso_ejector_compressor",
    "iso_liquid_ring_compressor",
    "iso_piston_pump",
    "iso_pump",
    "iso_roller_vane_compressor",
    "iso_screw_pump",
    "iso_turbo_compressor",
    "iso_vacuum_pump",
  ]),
  group("fittings", "Fittings", Icon.Fitting, [
    "iso_cap",
    "iso_filter",
    "iso_flow_straightener",
    "iso_nozzle",
    "iso_orifice",
    "iso_orifice_plate",
    "iso_strainer",
    "iso_strainer_cone",
    "iso_thruster",
    "iso_vent",
  ]),
  group("meters", "Flowmeters", Icon.Flowmeter, [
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
  ]),
  group("safety", "Safety", Icon.Safety, [
    "iso_burst_disc",
    "iso_flame_arrestor",
    "iso_flame_arrestor_detonation",
    "iso_flame_arrestor_explosion",
    "iso_flame_arrestor_fire_res_detonation",
    "iso_flame_arrestor_fire_res",
  ]),
  group("exchangers", "Heat exchangers", Icon.HeatExchanger, [
    "iso_heat_exchanger_general",
    "iso_heat_exchanger_m",
    "iso_heat_exchanger_straight_tube",
    "iso_heater_element",
  ]),
  group("agitators", "Mixers and agitators", Icon.Agitator, [
    "iso_agitator",
    "iso_cross_beam_agitator",
    "iso_flat_blade_agitator",
    "iso_helical_agitator",
    "iso_paddle_agitator",
    "iso_propeller_agitator",
    "iso_rotary_mixer",
    "iso_static_mixer",
  ]),
];
