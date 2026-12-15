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
import type { Sketch } from "@/schematic/node/common/sketch";
import {
  type Behavior,
  drawFixed,
  drawOnLine,
  type FixedKindName,
  type LineKindName,
} from "@/schematic/node/sensors/drawing";

const INLINE: readonly Sketch.Port[] = [
  ["1", "left"],
  ["2", "right"],
];

/** ON_LINE maps the name of each sensor that stands on a pipe to the kind it draws,
 * its handles, and what it shows. Each draws for the width of its pipe. */
const ON_LINE = {
  pressure_transmitter: ["pressure", INLINE, "reading"],
  differential_pressure_transmitter: ["differential", INLINE, "reading"],
  temperature_transmitter: ["temperature", INLINE, "reading"],
  humidity_transmitter: ["humidity", INLINE, "reading"],
  process_switch: ["process", INLINE, "contact"],
  level_transmitter: ["level", [["1", "bottom"]], "reading"],
} as const satisfies Record<
  string,
  readonly [kind: LineKindName, ports: readonly Sketch.Port[], behavior: Behavior]
>;

/** FIXED maps the name of each other sensor to the kind it draws and what it shows. */
const FIXED = {
  instrument_bubble: ["fieldBubble", "reading"],
  instrument_bubble_panel: ["panelBubble", "reading"],
  instrument_bubble_dcs: ["dcsBubble", "reading"],
  instrument_bubble_computer: ["computerBubble", "reading"],
  instrument_bubble_sis: ["sisBubble", "reading"],
  gas_analyzer: ["analyzer", "reading"],
  position_switch: ["proximity", "contact"],
  gas_detector: ["gas", "reading"],
  flame_detector: ["flame", "reading"],
  load_cell: ["load", "reading"],
  strain_gauge: ["strain", "reading"],
  accelerometer: ["accel", "reading"],
  displacement_sensor: ["lvdt", "reading"],
  speed_sensor: ["speed", "reading"],
  torque_sensor: ["torque", "reading"],
  current_sensor: ["current", "reading"],
  voltage_sensor: ["voltage", "reading"],
} as const satisfies Record<string, readonly [kind: FixedKindName, behavior: Behavior]>;

/** PARTS maps the name of each sensor that stands on a pipe to the function that draws
 * it for a pipe of a given outer width. */
export const PARTS: Record<
  keyof typeof ON_LINE,
  (tube: number, tubes?: Custom.Tubes, scale?: number) => schematic.symbol.Spec
> = record.map(
  ON_LINE,
  ([kind, ports, behavior]) =>
    (tube: number, tubes?: Custom.Tubes, scale?: number) =>
      drawOnLine(kind, ports, behavior, tube, tubes, scale),
);

/** BUILTINS maps the name of each built-in sensor to its spec, a sensor on a line
 * drawn for a pipe of the default width. */
export const BUILTINS: Record<
  keyof typeof ON_LINE | keyof typeof FIXED,
  schematic.symbol.Spec
> = {
  ...record.map(ON_LINE, ([kind, ports, behavior]) =>
    drawOnLine(kind, ports, behavior),
  ),
  ...record.map(FIXED, ([kind, behavior]) => drawFixed(kind, behavior)),
};

/** LABELED_INSIDE holds the name of each sensor whose node's label sits on its face. */
export const LABELED_INSIDE: ReadonlySet<string> = new Set([
  "instrument_bubble",
  "instrument_bubble_panel",
  "instrument_bubble_dcs",
  "instrument_bubble_computer",
  "instrument_bubble_sis",
]);

/** NAMES maps the name of each built-in sensor to its names. A bubble's label is a tag
 * as ISA 5.1 writes one for its host. */
export const NAMES = {
  instrument_bubble: { name: "Field bubble", label: "PT 101" },
  instrument_bubble_panel: { name: "Panel bubble", label: "PI 101" },
  instrument_bubble_dcs: { name: "DCS bubble", label: "PIC 101" },
  instrument_bubble_computer: { name: "Computer bubble", label: "PY 101" },
  instrument_bubble_sis: { name: "Safety bubble", label: "PZT 102" },
  pressure_transmitter: { name: "Pressure", label: "Pressure transmitter" },
  differential_pressure_transmitter: {
    name: "Differential pressure",
    label: "Differential pressure transmitter",
  },
  temperature_transmitter: { name: "Temperature", label: "Temperature transmitter" },
  level_transmitter: { name: "Level", label: "Level transmitter" },
  humidity_transmitter: { name: "Humidity", label: "Humidity transmitter" },
  gas_analyzer: { name: "Gas analyzer", label: "Gas analyzer" },
  process_switch: { name: "Process switch", label: "Process switch" },
  position_switch: { name: "Position switch", label: "Position switch" },
  gas_detector: { name: "Gas detector", label: "Gas detector" },
  flame_detector: { name: "Flame detector", label: "Flame detector" },
  load_cell: { name: "Load cell", label: "Load cell" },
  strain_gauge: { name: "Strain gauge", label: "Strain gauge" },
  accelerometer: { name: "Accelerometer", label: "Accelerometer" },
  displacement_sensor: { name: "Displacement", label: "Displacement sensor" },
  speed_sensor: { name: "Speed", label: "Speed sensor" },
  torque_sensor: { name: "Torque", label: "Torque sensor" },
  current_sensor: { name: "Current", label: "Current sensor" },
  voltage_sensor: { name: "Voltage", label: "Voltage sensor" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
