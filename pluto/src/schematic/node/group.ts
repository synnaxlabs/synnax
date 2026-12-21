// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import * as z from "zod";

import { Controls } from "@/schematic/node/controls";
import { Iso } from "@/schematic/node/iso";
import { Power } from "@/schematic/node/power";
import { Valves } from "@/schematic/node/valves";

/**
 * Kind is what a part is, which sets the type of its name: a reading, a valve, a piece
 * of equipment such as a pump or a switch, a vessel or another large part, or a
 * reference to another page.
 */
export type Kind = "reading" | "valve" | "equipment" | "vessel" | "reference";

export interface Group extends group.Group {
  Icon: Icon.FC;
  /** The keys of the toolbar symbols in the group: built-in names and node variants. */
  symbols: string[];
  /** The kind of each part in the group. Absent for a group of mixed parts. */
  kind?: Kind;
}

const createGroup = (
  key: string,
  name: string,
  Icon: Icon.FC,
  kind: Kind | undefined,
  symbols: string[],
): Group => ({
  key,
  scope: "schematic_symbol",
  name,
  Icon,
  symbols,
  kind,
});

const GENERAL = createGroup("general", "General", Icon.Widgets, undefined, [
  "box",
  "button",
  "circle",
  "gauge",
  "input",
  "line",
  "off_page_reference",
  "polygon",
  "readout",
  "scale",
  "select",
  "setpoint",
  "switch",
  "text_box",
]);

/**
 * FULL are the groups of the full set. A group holds one kind of part, such as a
 * vessel or a sensor, whatever field uses it. Propulsion, Test equipment, and
 * Cryogenics hold only the parts that their field alone uses.
 */
const FULL: Group[] = [
  GENERAL,
  createGroup("vessels", "Vessels", Icon.Tank, "vessel", [
    "tank",
    "cylinder",
    "composite_bottle",
    "steel_bottle",
    "vacuum_chamber",
  ]),
  createGroup(
    "valves",
    "Valves",
    Icon.Valve,
    "valve",
    Object.keys(Valves.BUILTINS).filter((name) => !Object.hasOwn(Valves.ALIASES, name)),
  ),
  createGroup("pumps", "Pumps and compressors", Icon.Pump, "equipment", [
    "cavity_pump",
    "centrifugal_compressor",
    "compressor",
    "diaphragm_pump",
    "ejection_pump",
    "ejector_compressor",
    "liquid_ring_compressor",
    "piston_pump",
    "pump",
    "roller_vane_compressor",
    "screw_pump",
    "turbo_compressor",
    "vacuum_pump",
    "cryopump",
    "ion_pump",
    "axial_fan",
  ]),
  createGroup("fittings", "Fittings", Icon.Fitting, undefined, [
    "t_junction",
    "cross_junction",
    "olet_tee",
    "block_tee",
    "flange",
    "blind_flange",
    "union",
    "spectacle_blind",
    "spectacle_blind_closed",
    "bellows",
    "sight_glass",
    "quick_connect",
    "quick_disconnect",
    "instrument_tap",
    "thermowell",
    "drain",
    "spray_nozzle",
    "bell_nozzle",
    "cap",
    "filter",
    "flow_straightener",
    "nozzle",
    "orifice",
    "orifice_plate",
    "strainer",
    "strainer_cone",
    "vent",
  ]),
  createGroup("meters", "Flowmeters", Icon.Flowmeter, "reading", [
    "flowmeter_general",
    "flowmeter_coriolis",
    "flowmeter_electromagnetic",
    "flowmeter_turbine",
    "flowmeter_pulse",
    "flowmeter_ultrasonic",
    "flowmeter_thermal_mass",
    "flowmeter_positive_displacement",
    "flowmeter_ring_piston",
    "flowmeter_float_sensor",
    "flowmeter_variable_area",
    "flowmeter_orifice",
    "flowmeter_nozzle",
    "flowmeter_venturi",
  ]),
  createGroup("sensors", "Sensors", Icon.Waveform, "reading", [
    "instrument_bubble",
    "instrument_bubble_panel",
    "instrument_bubble_dcs",
    "instrument_bubble_computer",
    "instrument_bubble_sis",
    "pressure_transmitter",
    "differential_pressure_transmitter",
    "vacuum_gauge",
    "temperature_transmitter",
    "level_transmitter",
    "humidity_transmitter",
    "gas_analyzer",
    "residual_gas_analyzer",
    "process_switch",
    "position_switch",
    "gas_detector",
    "flame_detector",
    "leak_detector",
    "load_cell",
    "strain_gauge",
    "accelerometer",
    "displacement_sensor",
    "speed_sensor",
    "torque_sensor",
    "current_sensor",
    "voltage_sensor",
  ]),
  createGroup("safety", "Safety", Icon.Safety, undefined, [
    "burst_disc",
    "flame_arrestor",
    "flame_arrestor_detonation",
    "flame_arrestor_explosion",
    "flame_arrestor_fire_res",
    "flame_arrestor_fire_res_detonation",
    "vent_stack",
    "flare_stack",
  ]),
  createGroup("exchangers", "Heat exchangers", Icon.HeatExchanger, "vessel", [
    "heat_exchanger_general",
    "heat_exchanger_m",
    "heat_exchanger_straight_tube",
    "heat_exchanger_floating_head",
    "heat_exchanger_plate",
    "heat_exchanger_plate_fin",
    "heat_exchanger_spiral",
    "heat_exchanger_kettle",
    "heat_exchanger_coil",
    "immersion_coil",
    "heat_exchanger_jacketed",
    "heat_exchanger_pipe_in_pipe",
    "heat_exchanger_air_cooled",
    "heat_exchanger_ambient_vaporizer",
    "heater_element",
    "bake_out_heater",
  ]),
  createGroup("agitators", "Mixers and agitators", Icon.Agitator, undefined, [
    "agitator",
    "propeller_agitator",
    "flat_blade_agitator",
    "paddle_agitator",
    "cross_beam_agitator",
    "anchor_agitator",
    "helical_agitator",
    "sawtooth_disperser",
    "two_impeller_agitator",
    "side_entry_agitator",
    "rotary_mixer",
    "static_mixer",
  ]),
  createGroup(
    "control",
    "Control hardware",
    Icon.Device,
    "equipment",
    Object.keys(Controls.BUILTINS),
  ),
  createGroup("power", "Power", Icon.Bolt, "equipment", [
    ...Object.keys(Power.BUILTINS),
    "electric_machine",
  ]),
  createGroup("propulsion", "Propulsion", Icon.Rocket, "vessel", [
    "thruster",
    "injector",
    "igniter",
    "gas_generator",
    "turbopump",
    "solid_rocket_motor",
    "hybrid_rocket_motor",
  ]),
  createGroup("test_equipment", "Test equipment", Icon.Flask, "vessel", [
    "environmental_chamber",
    "temperature_bath",
    "chiller",
    "dynamometer",
    "linear_actuator",
  ]),
  createGroup("cryogenics", "Cryogenics", Icon.Snowflake, "vessel", [
    "cold_trap",
    "cold_head",
    "temperature_stage",
    "heat_switch",
    "dilution_unit",
    "superconducting_magnet",
    "radiation_shield",
    "dewar",
    "phase_separator",
  ]),
];

/** ISO are the groups of the ISO set, each of the kind of its twin in the full set. */
const ISO: Group[] = Iso.GROUPS.map((g) => ({
  ...g,
  kind: FULL.find(({ key }) => `${Iso.PREFIX}${key}` === g.key)?.kind,
}));

/**
 * symbolSetZ names a set of built-in symbols. The library holds two: the full design,
 * which is the default, and the ISO symbols. A person picks one when placing a symbol.
 */
export const symbolSetZ = z.enum(["full", "iso"]);
export type SymbolSet = z.infer<typeof symbolSetZ>;

/** SET_NAMES maps each set to the name the symbols toolbar shows for it. */
export const SET_NAMES: Record<SymbolSet, string> = { full: "Full", iso: "ISO" };

/**
 * SET_GROUPS maps each set to the groups the symbols toolbar shows while it is picked.
 * Both sets start with the general group, whose widgets have no ISO drawing.
 */
export const SET_GROUPS: Record<SymbolSet, Group[]> = {
  full: FULL,
  iso: [GENERAL, ...ISO],
};

/** GROUPS are the groups of every set. */
export const GROUPS: Group[] = [...FULL, ...ISO];

/**
 * KINDS maps the key of each toolbar symbol that has a kind to its kind. The general
 * group holds widgets of many kinds, so only its readout and off-page reference have
 * one.
 */
export const KINDS: ReadonlyMap<string, Kind> = new Map<string, Kind>([
  ...GROUPS.flatMap(({ symbols, kind }) =>
    kind == null ? [] : symbols.map((key) => [key, kind] as const),
  ),
  ["readout", "reading"],
  ["off_page_reference", "reference"],
]);

const STATIC_KEYS: ReadonlySet<string> = new Set(GROUPS.map(({ key }) => key));

/**
 * @returns the key of the group the symbols toolbar shows when a person picks set with
 * the group of key selected. A group the set holds, or a group of custom symbols,
 * stays. Another group of built-ins gives way to its twin in the set, else to the set's
 * first group.
 */
export const groupIn = (set: SymbolSet, key: string): string => {
  const groups = SET_GROUPS[set];
  if (!STATIC_KEYS.has(key) || groups.some((g) => g.key === key)) return key;
  const twin =
    set === "iso"
      ? `${Iso.PREFIX}${key}`
      : key.startsWith(Iso.PREFIX)
        ? key.slice(Iso.PREFIX.length)
        : key;
  return groups.find((g) => g.key === twin)?.key ?? groups[0].key;
};
