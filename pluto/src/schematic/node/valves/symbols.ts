// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import type { Names } from "@/schematic/node/builtins";
import type { Custom } from "@/schematic/node/common/custom";
import {
  type ActuatorKind,
  type BodyKind,
  sized,
  type Valve,
} from "@/schematic/node/valves/drawing";
import { SYMBOL as ISO_CHECK } from "@/schematic/node/valves/IsoCheck";

/** GRID are the bodies that take every actuator, with the name each shows. */
const GRID = {
  gate: "Gate",
  ball: "Ball",
  globe: "Globe",
  butterfly: "Butterfly",
  plug: "Plug",
  diaphragm: "Diaphragm",
  needle: "Needle",
  angle: "Angled",
  three: "Three way",
  threeBall: "Three way ball",
} as const satisfies Partial<Record<BodyKind, string>>;

/** DRIVES are the actuators every grid body takes, with the name each shows. */
const DRIVES = {
  none: "",
  solenoid: "Solenoid",
  pneumatic: "Pneumatic",
  motor: "Motor",
  proportional: "Proportional",
  cryogenic: "Cryogenic",
  manual: "Hand wheel",
} as const satisfies Partial<Record<ActuatorKind, string>>;

type GridBody = keyof typeof GRID;
type Drive = keyof typeof DRIVES;

const BASES: Record<GridBody, string> = {
  gate: "gate_valve",
  ball: "ball_valve",
  globe: "globe_valve",
  butterfly: "butterfly_valve",
  plug: "plug_valve",
  diaphragm: "diaphragm_valve",
  needle: "needle_valve",
  angle: "angled_valve",
  three: "three_way_valve",
  threeBall: "three_way_ball_valve",
};

/** NAMED are the pairs that kept the name of the valve they draw for. */
const NAMED: Partial<Record<`${GridBody}.${Drive}`, string>> = {
  "gate.solenoid": "solenoid_valve",
  "gate.manual": "manual_valve",
  "butterfly.none": "butterfly_valve_one",
};

/** nameOf returns the built-in name of the valve with the body and the actuator. */
const nameOf = (body: GridBody, drive: Drive): string =>
  NAMED[`${body}.${drive}`] ??
  (drive === "none" ? BASES[body] : `${BASES[body]}_${drive}`);

const GRID_VALVES: Record<string, Valve> = Object.fromEntries(
  (Object.keys(GRID) as GridBody[]).flatMap((body) =>
    (Object.keys(DRIVES) as Drive[]).map((actuator) => [
      nameOf(body, actuator),
      { body, actuator, behavior: "valve" },
    ]),
  ),
);

const GRID_NAMES: Record<string, Names> = Object.fromEntries(
  (Object.keys(GRID) as GridBody[]).flatMap((body) =>
    (Object.keys(DRIVES) as Drive[]).map((actuator) => {
      const drive = DRIVES[actuator];
      const name = drive === "" ? GRID[body] : `${GRID[body]}, ${drive.toLowerCase()}`;
      return [nameOf(body, actuator), { name, label: `${GRID[body]} valve` }];
    }),
  ),
);

/**
 * VALVES are the valves that are not a plain pair of the grid: the self-acting valves,
 * the controllers, and the names that draw a pair of the grid but keep their own
 * states or handle keys.
 */
const VALVES: Record<string, Valve> = {
  ...GRID_VALVES,
  valve: { body: "gate", actuator: "none", behavior: "valve" },
  normally_open_solenoid_valve: {
    body: "gate",
    actuator: "solenoid",
    behavior: "normallyOpenValve",
  },
  butterfly_valve_two: { body: "butterfly", actuator: "none", behavior: "valve" },
  four_way_valve: { body: "four", actuator: "none", behavior: "valve" },
  check_valve: { body: "check", actuator: "none", behavior: "static" },
  check_valve_with_arrow: { body: "check", actuator: "none", behavior: "static" },
  relief_valve: { body: "gate", actuator: "spring", behavior: "valve" },
  spring_loaded_relief_valve: { body: "gate", actuator: "spring", behavior: "valve" },
  angled_relief_valve: { body: "angle", actuator: "spring", behavior: "valve" },
  angled_spring_loaded_relief_valve: {
    body: "angle",
    actuator: "spring",
    behavior: "valve",
  },
  breather_valve: { body: "breather", actuator: "none", behavior: "valve" },
  regulator: { body: "gate", actuator: "regulator", behavior: "static" },
  back_pressure_regulator: {
    body: "gate",
    actuator: "backPressure",
    behavior: "static",
  },
  regulator_manual: {
    body: "gate",
    actuator: "manualRegulator",
    behavior: "static",
    keys: { top: "1", in: "2", out: "3" },
  },
  electric_regulator: { body: "gate", actuator: "electronic", behavior: "static" },
  electric_regulator_motorized: {
    body: "gate",
    actuator: "electronic",
    behavior: "static",
    keys: { in: "6", out: "7", left: "1", top: "4", right: "5" },
    extra: { "2": "topLeft", "3": "topRight" },
  },
  mass_flow_controller: { body: "mfc", actuator: "head", behavior: "static" },
};

/** SIZED maps the name of each valve that draws for the width of its pipe to how it
 * draws. */
export const SIZED: Record<string, Custom.Sized> = Object.fromEntries(
  Object.entries(VALVES).map(([name, v]) => [name, sized(v)]),
);

/** BUILTINS maps the name of each built-in symbol to its spec, drawn for a pipe of the
 * default width. */
export const BUILTINS: Record<string, schematic.symbol.Spec> = {
  ...Object.fromEntries(Object.entries(SIZED).map(([name, s]) => [name, s.draw()])),
  iso_check_valve: ISO_CHECK,
};

/** NAMES maps the name of each built-in symbol to its names. */
export const NAMES: Record<string, Names> = {
  ...GRID_NAMES,
  angled_relief_valve: { name: "Angled relief", label: "Angled relief valve" },
  angled_spring_loaded_relief_valve: {
    name: "Angled spring loaded relief",
    label: "Angled spring loaded relief valve",
  },
  angled_valve: { name: "Angled", label: "Angled valve" },
  ball_valve: { name: "Ball", label: "Ball valve" },
  breather_valve: { name: "Breather", label: "Breather valve" },
  butterfly_valve_one: {
    name: "Butterfly (remote)",
    label: "Butterfly valve (remote)",
  },
  butterfly_valve_two: {
    name: "Butterfly (manual)",
    label: "Butterfly valve (manual)",
  },
  check_valve: { name: "Check", label: "Check valve" },
  check_valve_with_arrow: { name: "Check (arrow)", label: "Check valve" },
  electric_regulator: { name: "Electric", label: "Electric regulator" },
  electric_regulator_motorized: {
    name: "Motorized",
    label: "Electric regulator motorized",
  },
  four_way_valve: { name: "Four way", label: "Four way valve" },
  gate_valve: { name: "Gate", label: "Gate valve" },
  iso_check_valve: { name: "ISO check", label: "ISO check valve" },
  manual_valve: { name: "Manual", label: "Manual valve" },
  needle_valve: { name: "Needle", label: "Needle valve" },
  normally_open_solenoid_valve: {
    name: "Normally open solenoid",
    label: "Normally open solenoid",
  },
  regulator: { name: "Regulator", label: "Regulator" },
  regulator_manual: { name: "Manual", label: "Manual regulator" },
  relief_valve: { name: "Relief", label: "Relief valve" },
  solenoid_valve: { name: "Solenoid", label: "Solenoid" },
  spring_loaded_relief_valve: {
    name: "Spring loaded relief",
    label: "Spring loaded relief valve",
  },
  three_way_ball_valve: { name: "Three-way ball", label: "Three-way ball valve" },
  three_way_valve: { name: "Three way", label: "Three way" },
  valve: { name: "Generic", label: "Valve" },
  back_pressure_regulator: { name: "Back pressure", label: "Back pressure regulator" },
  mass_flow_controller: { name: "Mass flow controller", label: "Mass flow controller" },
};
