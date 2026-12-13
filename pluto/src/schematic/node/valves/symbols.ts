// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";

import type { Names } from "@/schematic/node/builtins";
import type { Custom } from "@/schematic/node/common/custom";
import {
  type ActuatorKind,
  type BodyKind,
  sized,
  type Valve,
} from "@/schematic/node/valves/drawing";
import { SYMBOL as ISO_CHECK } from "@/schematic/node/valves/IsoCheck";

/** GRID_BODIES are the bodies that take every actuator, with the name each shows. */
export const GRID_BODIES = {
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

/** GRID_ACTUATORS are the actuators every grid body takes, with the name each shows. */
export const GRID_ACTUATORS = {
  none: "None",
  solenoid: "Solenoid",
  pneumatic: "Pneumatic",
  piston: "Piston",
  positioner: "Positioner",
  motor: "Motor",
  proportional: "Proportional",
  cryogenic: "Cryogenic",
  manual: "Hand wheel",
} as const satisfies Partial<Record<ActuatorKind, string>>;

type GridBody = keyof typeof GRID_BODIES;
type GridActuator = keyof typeof GRID_ACTUATORS;

/** Pair is the body and the actuator of a valve of the grid. */
export interface Pair {
  body: GridBody;
  actuator: GridActuator;
}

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
const NAMED: Partial<Record<`${GridBody}.${GridActuator}`, string>> = {
  "gate.solenoid": "solenoid_valve",
  "gate.manual": "manual_valve",
  "butterfly.none": "butterfly_valve_one",
};

/** nameOf returns the built-in name of the valve with the body and the actuator. */
const nameOf = (body: GridBody, actuator: GridActuator): string =>
  NAMED[`${body}.${actuator}`] ??
  (actuator === "none" ? BASES[body] : `${BASES[body]}_${actuator}`);

// GRID_PAIRS holds the pair that each name of the grid draws.
const GRID_PAIRS: ReadonlyMap<string, Pair> = new Map(
  record
    .keys(GRID_BODIES)
    .flatMap((body) =>
      record
        .keys(GRID_ACTUATORS)
        .map((actuator): [string, Pair] => [
          nameOf(body, actuator),
          { body, actuator },
        ]),
    ),
);

const GRID_VALVES: Record<string, Valve> = Object.fromEntries(
  [...GRID_PAIRS].map(([name, pair]) => [name, { ...pair, family: "valve" }]),
);

const GRID_NAMES: Record<string, Names> = Object.fromEntries(
  [...GRID_PAIRS].map(([key, { body, actuator }]) => {
    const name =
      actuator === "none"
        ? GRID_BODIES[body]
        : `${GRID_BODIES[body]}, ${GRID_ACTUATORS[actuator].toLowerCase()}`;
    return [key, { name, label: `${GRID_BODIES[body]} valve` }];
  }),
);

/**
 * ALIASES maps each old name that draws the same valve as another built-in to that
 * built-in. A node that stores an alias still draws, and the symbols toolbar offers
 * only the built-in it stands for.
 */
export const ALIASES: Record<string, string> = {
  valve: "gate_valve",
  butterfly_valve_two: "butterfly_valve_one",
  check_valve_with_arrow: "check_valve",
  spring_loaded_relief_valve: "relief_valve",
  angled_spring_loaded_relief_valve: "angled_relief_valve",
  electric_regulator_motorized: "electric_regulator",
};

// PAIRS holds the pair that each name of the grid draws, its aliases included.
const PAIRS: ReadonlyMap<string, Pair> = new Map([
  ...GRID_PAIRS,
  ...Object.entries(ALIASES).flatMap(([alias, name]): [string, Pair][] => {
    const pair = GRID_PAIRS.get(name);
    return pair == null ? [] : [[alias, pair]];
  }),
]);

/** @returns the body and the actuator of the built-in with the name, or undefined when
 * it draws no valve of the grid. */
export const pairOf = (name: string): Pair | undefined => PAIRS.get(name);

/**
 * @returns the name of the built-in that the valve with the name changes to when a
 * person picks a part of the change. The name stays when it draws no valve of the grid,
 * or when the change keeps its pair.
 */
export const pick = (name: string, change: Partial<Pair>): string => {
  const pair = PAIRS.get(name);
  if (pair == null) return name;
  const { body, actuator } = { ...pair, ...change };
  return body === pair.body && actuator === pair.actuator
    ? name
    : nameOf(body, actuator);
};

/**
 * VALVES are the valves that are not a plain pair of the grid: the self-acting valves,
 * the controllers, and the names that draw a pair of the grid but keep their own
 * states or handle keys.
 */
const VALVES: Record<string, Valve> = {
  ...GRID_VALVES,
  valve: { body: "gate", actuator: "none", family: "valve" },
  normally_open_solenoid_valve: {
    body: "gate",
    actuator: "solenoid",
    family: "normallyOpenValve",
  },
  butterfly_valve_two: { body: "butterfly", actuator: "none", family: "valve" },
  four_way_valve: { body: "four", actuator: "none", family: "valve" },
  check_valve: { body: "check", actuator: "none" },
  check_valve_with_arrow: { body: "check", actuator: "none" },
  relief_valve: { body: "gate", actuator: "spring", family: "valve" },
  spring_loaded_relief_valve: { body: "gate", actuator: "spring", family: "valve" },
  angled_relief_valve: { body: "angle", actuator: "spring", family: "valve" },
  angled_spring_loaded_relief_valve: {
    body: "angle",
    actuator: "spring",
    family: "valve",
  },
  breather_valve: { body: "breather", actuator: "none", family: "valve" },
  regulator: { body: "gate", actuator: "regulator" },
  back_pressure_regulator: {
    body: "gate",
    actuator: "backPressure",
  },
  regulator_manual: {
    body: "gate",
    actuator: "manualRegulator",
    keys: { top: "1", in: "2", out: "3" },
  },
  electric_regulator: { body: "gate", actuator: "electronic" },
  electric_regulator_motorized: {
    body: "gate",
    actuator: "electronic",
    keys: { in: "6", out: "7", left: "1", top: "4", right: "5" },
    extra: { "2": "topLeft", "3": "topRight" },
  },
  mass_flow_controller: { body: "mfc", actuator: "head" },
};

/** SIZED maps the name of each valve that draws for the width of its pipe to how it
 * draws. */
export const SIZED: Record<string, Custom.Sized> = record.map(VALVES, (v) => sized(v));

/** BUILTINS maps the name of each built-in symbol to its spec, drawn for a pipe of the
 * default width. */
export const BUILTINS: Record<string, schematic.symbol.Spec> = {
  ...record.map(SIZED, (s) => s.draw()),
  iso_check_valve: ISO_CHECK,
};

// PORTS holds the key and side of each pipe port of each grid body. A pipe holds its
// port by key, so bodies with the same ports swap without moving a pipe.
const PORTS: Record<GridBody, string> = record.map(GRID_BODIES, (_, body) =>
  BUILTINS[nameOf(body, "none")].handles
    .map(({ key, orientation }) => `${key}:${orientation}`)
    .join(" "),
);

/**
 * @returns the bodies that every valve with one of the pairs can take without moving a
 * pipe: those whose ports sit where the ports of each valve's body sit. The list is
 * empty when the valves' bodies put their ports in different places.
 */
export const bodiesFor = (pairs: Pair[]): GridBody[] => {
  const ports = new Set(pairs.map(({ body }) => PORTS[body]));
  if (ports.size !== 1) return [];
  const [shared] = ports;
  return record.keys(GRID_BODIES).filter((body) => PORTS[body] === shared);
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
