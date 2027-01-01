// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { record } from "@synnaxlabs/x";

import type { Custom } from "@/schematic/node/common/custom";
import {
  type ActuatorKind,
  type BodyKind,
  sized,
  type Valve,
} from "@/schematic/node/valves/drawing";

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
};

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

/** define returns how a valve draws. The flat ends of its body are flange faces. */
const define = (valve: Valve) => ({ ...sized(valve), flangeFaced: true });

/** KEPT_NAMES are the names that valves of the grid kept from before it. */
const KEPT_NAMES: Record<string, Pick<Custom.Definition, "name" | "label">> = {
  butterfly_valve_one: {
    name: "Butterfly (remote)",
    label: "Butterfly valve (remote)",
  },
  manual_valve: { name: "Manual", label: "Manual valve" },
  solenoid_valve: { name: "Solenoid" },
  three_way_ball_valve: { name: "Three-way ball", label: "Three-way ball valve" },
  three_way_valve: { name: "Three way" },
};

const defineGrid = ([key, { body, actuator }]: [string, Pair]): [
  string,
  Custom.Definition,
] => {
  const base = GRID_BODIES[body];
  const names = KEPT_NAMES[key] ?? {
    name:
      actuator === "none" ? base : `${base}, ${GRID_ACTUATORS[actuator].toLowerCase()}`,
    label: `${base} valve`,
  };
  return [key, { ...names, ...define({ body, actuator, family: "valve" }) }];
};

/**
 * DEFINITIONS holds each valve by its name: the pairs of the grid, then the
 * self-acting valves, the controllers, and the names that draw a pair of the grid but
 * keep their own states or handle keys.
 */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  ...Object.fromEntries([...GRID_PAIRS].map(defineGrid)),
  valve: {
    name: "Generic",
    label: "Valve",
    ...define({ body: "gate", actuator: "none", family: "valve" }),
  },
  normally_open_solenoid_valve: {
    name: "Normally open solenoid",
    ...define({ body: "gate", actuator: "solenoid", family: "normallyOpenValve" }),
  },
  butterfly_valve_two: {
    name: "Butterfly (manual)",
    label: "Butterfly valve (manual)",
    ...define({ body: "butterfly", actuator: "none", family: "valve" }),
  },
  four_way_valve: {
    name: "Four way",
    label: "Four way valve",
    ...define({ body: "four", actuator: "none", family: "valve" }),
  },
  check_valve: {
    name: "Check",
    label: "Check valve",
    ...define({ body: "check", actuator: "none" }),
    inline: true,
  },
  check_valve_with_arrow: {
    name: "Check (arrow)",
    label: "Check valve",
    ...define({ body: "check", actuator: "none" }),
    inline: true,
  },
  relief_valve: {
    name: "Relief",
    label: "Relief valve",
    ...define({ body: "gate", actuator: "spring", family: "valve" }),
  },
  spring_loaded_relief_valve: {
    name: "Spring loaded relief",
    label: "Spring loaded relief valve",
    ...define({ body: "gate", actuator: "spring", family: "valve" }),
  },
  angled_relief_valve: {
    name: "Angled relief",
    label: "Angled relief valve",
    ...define({ body: "angle", actuator: "spring", family: "valve" }),
  },
  angled_spring_loaded_relief_valve: {
    name: "Angled spring loaded relief",
    label: "Angled spring loaded relief valve",
    ...define({ body: "angle", actuator: "spring", family: "valve" }),
  },
  breather_valve: {
    name: "Breather",
    label: "Breather valve",
    ...define({ body: "breather", actuator: "none", family: "valve" }),
  },
  regulator: {
    name: "Regulator",
    ...define({ body: "gate", actuator: "regulator" }),
    inline: true,
  },
  back_pressure_regulator: {
    name: "Back pressure",
    label: "Back pressure regulator",
    ...define({ body: "gate", actuator: "backPressure" }),
    inline: true,
  },
  regulator_manual: {
    name: "Manual",
    label: "Manual regulator",
    ...define({
      body: "gate",
      actuator: "manualRegulator",
      keys: { top: "1", in: "2", out: "3" },
    }),
    inline: true,
  },
  electric_regulator: {
    name: "Electric",
    label: "Electric regulator",
    ...define({ body: "gate", actuator: "electronic" }),
    inline: true,
  },
  electric_regulator_motorized: {
    name: "Motorized",
    label: "Electric regulator motorized",
    ...define({
      body: "gate",
      actuator: "electronic",
      keys: { in: "6", out: "7", left: "1", top: "4", right: "5" },
      extra: { "2": "topLeft", "3": "topRight" },
    }),
    inline: true,
  },
  mass_flow_controller: {
    name: "Mass flow controller",
    ...define({ body: "mfc", actuator: "head" }),
    inline: true,
  },
};

// PORTS holds the key and side of each pipe port of each grid body. A pipe holds its
// port by key, so bodies with the same ports swap without moving a pipe.
const PORTS: Record<GridBody, string> = record.map(GRID_BODIES, (_, body) =>
  DEFINITIONS[nameOf(body, "none")].spec.handles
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
