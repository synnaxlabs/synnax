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
  type Behavior,
  drawFixed,
  drawOnLine,
  type FixedKindName,
  type LineKindName,
  sized,
} from "@/schematic/node/stands/drawing";

/** ON_LINE maps the name of each test stand part that sits on a pipe to the kind it
 * draws and what it shows. Each draws for the width of its pipe. */
const ON_LINE = {
  quick_disconnect: ["disconnect", "report"],
  axial_fan: ["fan", "machine"],
} as const satisfies Record<string, readonly [kind: LineKindName, behavior: Behavior]>;

/** FIXED maps the name of each other test stand part to the kind it draws and what it
 * shows. */
const FIXED = {
  solid_rocket_motor: ["solidMotor", "fire"],
  hybrid_rocket_motor: ["hybridMotor", "fire"],
  composite_bottle: ["composite", "still"],
  steel_bottle: ["steel", "still"],
  linear_actuator: ["actuator", "position"],
  environmental_chamber: ["climate", "machine"],
  temperature_bath: ["bath", "machine"],
  electric_machine: ["electric", "machine"],
  dynamometer: ["dyno", "machine"],
} as const satisfies Record<string, readonly [kind: FixedKindName, behavior: Behavior]>;

const FITTED = {
  thruster: ["thrust", "fire"],
  injector: ["injector", "still"],
  igniter: ["igniter", "fire"],
  gas_generator: ["generator", "fire"],
  turbopump: ["turbopump", "machine"],
  vent_stack: ["vent", "still"],
  flare_stack: ["flare", "report"],
  chiller: ["chiller", "machine"],
} as const satisfies Record<string, readonly [kind: FixedKindName, behavior: Behavior]>;

export const SIZED = record.map(FITTED, ([kind, behavior]) => sized(kind, behavior));

/** PARTS maps the name of each test stand part that sits on a pipe to the function
 * that draws it for a pipe of a given outer width. */
export const PARTS: Record<
  keyof typeof ON_LINE,
  (tube: number, scale?: number, tubes?: Custom.Tubes) => schematic.symbol.Spec
> = record.map(
  ON_LINE,
  ([kind, behavior]) =>
    (tube: number, scale?: number, tubes?: Custom.Tubes) =>
      drawOnLine(kind, behavior, tube, scale, tubes),
);

/** BUILTINS maps the name of each built-in test stand part to its spec, a part on a
 * line drawn for a pipe of the default width. */
export const BUILTINS: Record<
  keyof typeof ON_LINE | keyof typeof FIXED | keyof typeof FITTED,
  schematic.symbol.Spec
> = {
  ...record.map(ON_LINE, ([kind, behavior]) => drawOnLine(kind, behavior)),
  ...record.map(SIZED, (symbol) => symbol.draw()),
  ...record.map(FIXED, ([kind, behavior]) => drawFixed(kind, behavior)),
};

/** NAMES maps the name of each built-in test stand part to its names. */
export const NAMES = {
  thruster: { name: "Thruster", label: "Thruster" },
  injector: { name: "Injector", label: "Injector" },
  igniter: { name: "Igniter", label: "Igniter" },
  gas_generator: { name: "Gas generator", label: "Gas generator" },
  turbopump: { name: "Turbopump", label: "Turbopump" },
  solid_rocket_motor: { name: "Solid motor", label: "Solid rocket motor" },
  hybrid_rocket_motor: { name: "Hybrid motor", label: "Hybrid rocket motor" },
  composite_bottle: { name: "Composite bottle", label: "Composite bottle" },
  steel_bottle: { name: "Steel bottle", label: "Steel bottle" },
  quick_disconnect: { name: "Quick disconnect", label: "Quick disconnect" },
  vent_stack: { name: "Vent stack", label: "Vent stack" },
  flare_stack: { name: "Flare stack", label: "Flare stack" },
  linear_actuator: { name: "Linear actuator", label: "Linear actuator" },
  environmental_chamber: {
    name: "Environmental chamber",
    label: "Environmental chamber",
  },
  temperature_bath: { name: "Temperature bath", label: "Temperature bath" },
  chiller: { name: "Chiller", label: "Chiller" },
  axial_fan: { name: "Axial fan", label: "Axial fan" },
  electric_machine: { name: "Electric machine", label: "Electric machine" },
  dynamometer: { name: "Dynamometer", label: "Dynamometer" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
