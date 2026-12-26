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
import type { Sketch } from "@/schematic/node/common/sketch";
import {
  drawFixed,
  drawOnLine,
  type FixedKindName,
  type LineKindName,
  sized,
} from "@/schematic/node/cryogenics/drawing";

/** ON_LINE maps the name of each vacuum or cryogenic part that sits on a pipe to the
 * kind it draws and what it shows. Each draws for the width of its pipe. */
const ON_LINE = {
  bake_out_heater: ["bakeOut", "switch"],
} as const satisfies Record<
  string,
  readonly [kind: LineKindName, behavior: Sketch.Behavior]
>;

/** FIXED maps the name of each other vacuum or cryogenic part to the kind it draws and
 * what it shows. */
const FIXED = {
  cold_head: ["coldHead", "machine"],
  temperature_stage: ["stage", "switch"],
  heat_switch: ["heatSwitch", "switch"],
  superconducting_magnet: ["magnet", "report"],
  dewar: ["dewar", "still"],
} as const satisfies Record<
  string,
  readonly [kind: FixedKindName, behavior: Sketch.Behavior]
>;

const FITTED = {
  radiation_shield: ["shield", "still"],
  leak_detector: ["leakDetector", "machine"],
  vacuum_chamber: ["chamber", "still"],
  vacuum_gauge: ["gauge", "reading"],
  cryopump: ["cryopump", "machine"],
  ion_pump: ["ionPump", "machine"],
  cold_trap: ["coldTrap", "still"],
  residual_gas_analyzer: ["rga", "switch"],
  dilution_unit: ["dilution", "switch"],
  phase_separator: ["separator", "still"],
} as const satisfies Record<
  string,
  readonly [kind: FixedKindName, behavior: Sketch.Behavior]
>;

export const SIZED = record.map(FITTED, ([kind, behavior]) => sized(kind, behavior));

/** FIXED_ENDS lists symbols that draw both flange faces at every pipe connection. */
const FIXED_ENDS: ReadonlySet<string> = new Set<keyof typeof SIZED>([
  "vacuum_chamber",
  "ion_pump",
  "vacuum_gauge",
  "residual_gas_analyzer",
  "leak_detector",
]);

/** fixedEnds returns whether the drawing flanges the given port, or all pipe
 * connections if the caller omits the port. */
export const fixedEnds = (name: string, port?: string): boolean => {
  if (name === "cryopump") return port === "1";
  if (name === "cold_trap") return port === "1" || port === "2";
  return FIXED_ENDS.has(name);
};

/** PARTS maps the name of each vacuum or cryogenic part that sits on a pipe to the
 * function that draws it for a pipe of a given outer width. */
export const PARTS: Record<
  keyof typeof ON_LINE,
  (tube: number, scale?: number) => schematic.symbol.Spec
> = record.map(
  ON_LINE,
  ([kind, behavior]) =>
    (tube: number, scale?: number) =>
      drawOnLine(kind, behavior, tube, scale),
);

/** BUILTINS maps the name of each built-in vacuum or cryogenic part to its spec, a
 * part on a line drawn for a pipe of the default width. */
export const BUILTINS: Record<
  keyof typeof ON_LINE | keyof typeof FIXED | keyof typeof FITTED,
  schematic.symbol.Spec
> = {
  ...record.map(ON_LINE, ([kind, behavior]) => drawOnLine(kind, behavior)),
  ...record.map(SIZED, (symbol) => symbol.draw()),
  ...record.map(FIXED, ([kind, behavior]) => drawFixed(kind, behavior)),
};

/** NAMES maps the name of each built-in vacuum or cryogenic part to its names. */
export const NAMES = {
  vacuum_chamber: { name: "Vacuum chamber", label: "Vacuum chamber" },
  vacuum_gauge: { name: "Vacuum gauge", label: "Vacuum gauge" },
  cryopump: { name: "Cryopump", label: "Cryopump" },
  ion_pump: { name: "Ion pump", label: "Ion pump" },
  cold_trap: { name: "Cold trap", label: "Cold trap" },
  residual_gas_analyzer: {
    name: "Residual gas analyzer",
    label: "Residual gas analyzer",
  },
  leak_detector: { name: "Leak detector", label: "Leak detector" },
  bake_out_heater: { name: "Bake-out heater", label: "Bake-out heater" },
  cold_head: { name: "Cold head", label: "Cold head" },
  temperature_stage: { name: "Stage", label: "Temperature stage" },
  heat_switch: { name: "Heat switch", label: "Heat switch" },
  dilution_unit: { name: "Dilution unit", label: "Dilution unit" },
  superconducting_magnet: { name: "Magnet", label: "Superconducting magnet" },
  radiation_shield: { name: "Shield", label: "Radiation shield" },
  dewar: { name: "Dewar", label: "Dewar" },
  phase_separator: { name: "Phase separator", label: "Phase separator" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
