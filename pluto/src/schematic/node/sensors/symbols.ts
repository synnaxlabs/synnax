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
import { Part } from "@/schematic/node/common/part";
import { Primitive } from "@/schematic/node/common/primitive";
import { Region } from "@/schematic/node/common/region";
import type { Sketch } from "@/schematic/node/common/sketch";
import {
  type Behavior,
  differential,
  drawFixed,
  drawOnLine,
  type FixedKindName,
  type LineKindName,
  MOUNT,
  PROBE_TIP,
} from "@/schematic/node/sensors/drawing";
import { Tube } from "@/schematic/tube";

const INLINE: readonly Sketch.Port[] = [
  ["1", "left"],
  ["2", "right"],
];

/** ON_LINE maps the name of each sensor that stands on a pipe to the kind it draws,
 * its handles, and what it shows. Each draws for the width of its pipe. */
const ON_LINE = {
  pressure_transmitter: ["pressure", INLINE, "reading"],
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
  (tube: number, scale?: number) => schematic.symbol.Spec
> = record.map(
  ON_LINE,
  ([kind, ports, behavior]) =>
    (tube: number, scale?: number) =>
      drawOnLine(kind, ports, behavior, tube, scale),
);

export const SIZED = { differential_pressure_transmitter: differential(INLINE) };

/** BUILTINS maps the name of each built-in sensor to its spec, a sensor on a line
 * drawn for a pipe of the default width. */
export const BUILTINS: Record<
  keyof typeof ON_LINE | keyof typeof FIXED | keyof typeof SIZED,
  schematic.symbol.Spec
> = {
  ...record.map(ON_LINE, ([kind, ports, behavior]) =>
    drawOnLine(kind, ports, behavior),
  ),
  ...record.map(SIZED, (s) => s.draw()),
  ...record.map(FIXED, ([kind, behavior]) => drawFixed(kind, behavior)),
};

type Mountable = "pressure_transmitter" | "process_switch" | "level_transmitter";

export const isMountable = (name: string): name is Mountable =>
  name === "pressure_transmitter" ||
  name === "process_switch" ||
  name === "level_transmitter";

const mountSize = (name: Mountable, config: schematic.SymbolNodeConfig) => {
  const min = MOUNT[ON_LINE[name][0]];
  return { min, value: Math.max(min, config.mountingHeight ?? min) };
};

/** The head rises from the near pipe wall or the seam of the level flange. */
export const mountingDimension = (
  name: Mountable,
  base: schematic.symbol.Spec,
  config: schematic.SymbolNodeConfig,
  tube?: number,
): Custom.Dimension => {
  const box = Region.measure(base.drawing.markup)!;
  const { value, min } = mountSize(name, config);
  const width =
    tube == null ? Tube.DEFAULT_WIDTH : tube / Primitive.resolveScale(config.scale);
  const mount = name === "level_transmitter" ? 0 : width / 2;
  return {
    key: "mountingHeight",
    label: "Mounting height",
    value,
    min,
    max: 10000,
    at: { x: box.width / 2, y: box.height / 2 - mount - value },
    axis: "y",
    multiplier: -1,
  };
};

export const drawMounted = (
  name: Mountable,
  config: schematic.SymbolNodeConfig,
  tube?: number,
  scale = config.scale,
): schematic.symbol.Spec => {
  const [kind, ports, behavior] = ON_LINE[name];
  return drawOnLine(
    kind,
    ports,
    behavior,
    tube,
    tube == null ? 1 : scale,
    mountSize(name, config).value,
  );
};

type Probe = "temperature_transmitter" | "humidity_transmitter" | "thermowell";

export const isProbe = (name: string): name is Probe =>
  name === "temperature_transmitter" ||
  name === "humidity_transmitter" ||
  name === "thermowell";

const probeSize = (
  name: Probe,
  config: schematic.SymbolNodeConfig,
  tube?: number,
  scale = config.scale,
) => {
  const width =
    tube == null ? Tube.DEFAULT_WIDTH : tube / Primitive.resolveScale(scale);
  const max = tube == null ? 10000 : Math.max(0.1, Math.min(10000, width));
  const min = Math.min(max, 1);
  // A saved drawing without a depth keeps its tip even on a narrow pipe.
  const value =
    config.probeDepth == null
      ? width / 2 +
        (name === "thermowell" ? Part.WELL_TIP : PROBE_TIP[ON_LINE[name][0]])
      : Math.min(max, Math.max(min, config.probeDepth));
  return { width, value, min, max };
};

/** A probe measures from the near wall. On a pipe it stops at the far wall. */
export const probeDimension = (
  name: Probe,
  base: schematic.symbol.Spec,
  config: schematic.SymbolNodeConfig,
  tube?: number,
): Custom.Dimension => {
  const box = Region.measure(base.drawing.markup)!;
  const { width, value, min, max } = probeSize(name, config, tube);
  return {
    key: "probeDepth",
    label: "Probe depth",
    value,
    min,
    max,
    at: { x: box.width / 2, y: (box.height - width) / 2 + value },
    axis: "y",
    multiplier: 1,
  };
};

export const drawProbe = (
  name: Probe,
  config: schematic.SymbolNodeConfig,
  tube?: number,
  scale = config.scale,
): schematic.symbol.Spec => {
  const { width, value: depth } = probeSize(name, config, tube, scale);
  if (name === "thermowell") return Part.drawWell(width / 2, depth);
  const [kind, ports, behavior] = ON_LINE[name];
  return drawOnLine(kind, ports, behavior, tube, tube == null ? 1 : scale, depth);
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
