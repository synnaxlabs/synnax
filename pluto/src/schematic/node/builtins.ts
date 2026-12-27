// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { bounds, xy } from "@synnaxlabs/x";

import { Agitators } from "@/schematic/node/agitators";
import { Custom } from "@/schematic/node/common/custom";
import { Form } from "@/schematic/node/common/form";
import { Controls } from "@/schematic/node/controls";
import { Cryogenics } from "@/schematic/node/cryogenics";
import { Exchangers } from "@/schematic/node/exchangers";
import { Fittings } from "@/schematic/node/fittings";
import { Flowmeters } from "@/schematic/node/flowmeters";
import { General } from "@/schematic/node/general";
import { GroupBox } from "@/schematic/node/groupBox";
import { Iso } from "@/schematic/node/iso";
import { Power } from "@/schematic/node/power";
import { Process } from "@/schematic/node/process";
import { Pumps } from "@/schematic/node/pumps";
import { Safety } from "@/schematic/node/safety";
import { Sensors } from "@/schematic/node/sensors";
import { Stands } from "@/schematic/node/stands";
import { Valves } from "@/schematic/node/valves";
import { Vessels } from "@/schematic/node/vessels";

/** DEFINITIONS holds each built-in symbol by its name. */
export const DEFINITIONS: ReadonlyMap<string, Custom.Definition> = new Map(
  Object.entries<Custom.Definition>({
    ...Agitators.DEFINITIONS,
    ...Controls.DEFINITIONS,
    ...Cryogenics.DEFINITIONS,
    ...Exchangers.DEFINITIONS,
    ...Fittings.DEFINITIONS,
    ...Flowmeters.DEFINITIONS,
    ...General.DEFINITIONS,
    ...GroupBox.DEFINITIONS,
    ...Iso.DEFINITIONS,
    ...Power.DEFINITIONS,
    ...Process.DEFINITIONS,
    ...Pumps.DEFINITIONS,
    ...Safety.DEFINITIONS,
    ...Sensors.DEFINITIONS,
    ...Stands.DEFINITIONS,
    ...Valves.DEFINITIONS,
    ...Vessels.DEFINITIONS,
  }),
);

/** definitionOf returns the definition of the built-in symbol that ref names, or
 * undefined for any other symbol. */
export const definitionOf = (
  ref: schematic.symbol.Ref,
): Custom.Definition | undefined =>
  ref.type === "builtin" ? DEFINITIONS.get(ref.name) : undefined;

/** BUILTINS maps the name of each built-in symbol to its spec, drawn with no pipes. */
export const BUILTINS: ReadonlyMap<string, schematic.symbol.Spec> = new Map(
  [...DEFINITIONS].map(([name, { spec }]) => [name, spec]),
);

/**
 * ALIASES maps each old built-in name that draws the same symbol as another built-in to
 * that built-in. The symbols toolbar offers only the built-in that an alias stands for.
 */
export const ALIASES: ReadonlyMap<string, string> = new Map(
  Object.entries(Valves.ALIASES),
);

/**
 * ownsEnds returns whether the drawing of ref sets the end of a pipe at the given port.
 * Without a port it returns whether the drawing sets the end of every pipe.
 */
export const ownsEnds = (ref: schematic.symbol.Ref, port?: string): boolean => {
  const { ownEnds } = definitionOf(ref) ?? {};
  return ownEnds === true || (port != null && ownEnds?.includes(port) === true);
};

/** The mount point of an agitator in its unturned frame at unit scale. */
export const mountOf = (ref: schematic.symbol.Ref): xy.XY | undefined => {
  const { mounted, frame } = definitionOf(ref) ?? {};
  if (mounted !== true || frame?.anchor == null) return undefined;
  const { dimensions, anchor } = frame;
  return { x: dimensions.width * anchor.x, y: dimensions.height * anchor.y };
};

/** The pipe sets the size of a fitting. A tank sets the size of its fitted coil. */
export const scalable = (
  { spec }: schematic.SymbolNodeConfig,
  fitted = false,
): boolean => {
  if (spec.type !== "builtin") return true;
  const { junction, pipeSized } = definitionOf(spec) ?? {};
  return !fitted && junction == null && pipeSized !== true;
};

/** hasSetting returns whether the drawing of ref reads a setting of its node. */
export const hasSetting = (
  ref: schematic.symbol.Ref,
  setting: Custom.Setting,
): boolean => definitionOf(ref)?.settings?.includes(setting) === true;

/** dropUnusedSettings deletes each setting that the drawing of config does not read. */
export const dropUnusedSettings = (config: schematic.SymbolNodeConfig): void => {
  if (!scalable(config)) config.scale = 1;
  for (const key of Custom.SETTINGS)
    if (!hasSetting(config.spec, key)) delete config[key];
};

/** minimumScale returns the least scale that a node takes, or undefined for any. */
export const minimumScale = (config: schematic.ElementConfig): number | undefined =>
  config.variant === "symbol" ? definitionOf(config.spec)?.minScale : undefined;

/** clampScale returns the scale nearest to the given one that a node takes. */
export const clampScale = (config: schematic.ElementConfig, scale: number): number => {
  const minimum = minimumScale(config);
  return minimum == null ? scale : Math.max(minimum, scale);
};

/** scaleBounds returns the percentages that at least one of the nodes takes. */
export const scaleBounds = (
  configs: Iterable<schematic.ElementConfig>,
): bounds.Bounds => {
  let lower: number | undefined;
  for (const config of configs) {
    if (!("scale" in config)) continue;
    const minimum = minimumScale(config);
    if (minimum == null) return Form.SCALE_BOUNDS;
    const percent = Math.round(minimum * 100);
    lower = Math.min(lower ?? percent, percent);
  }
  return lower == null ? Form.SCALE_BOUNDS : { ...Form.SCALE_BOUNDS, lower };
};
