// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, schematic } from "@synnaxlabs/client";
import { record, type xy } from "@synnaxlabs/x";

import { Agitators } from "@/schematic/node/agitators";
import type { Custom } from "@/schematic/node/common/custom";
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

/** BUILTINS maps the name of each built-in symbol to its spec. */
export const BUILTINS: ReadonlyMap<string, schematic.symbol.Spec> = new Map(
  Object.entries({
    ...Agitators.BUILTINS,
    ...Controls.BUILTINS,
    ...Cryogenics.BUILTINS,
    ...Exchangers.BUILTINS,
    ...Fittings.BUILTINS,
    ...Flowmeters.BUILTINS,
    ...General.BUILTINS,
    ...GroupBox.BUILTINS,
    ...Iso.BUILTINS,
    ...Power.BUILTINS,
    ...Process.BUILTINS,
    ...Pumps.BUILTINS,
    ...Safety.BUILTINS,
    ...Sensors.BUILTINS,
    ...Stands.BUILTINS,
    ...Valves.BUILTINS,
    ...Vessels.BUILTINS,
  }),
);

/**
 * ALIASES maps each old built-in name that draws the same symbol as another built-in to
 * that built-in. The symbols toolbar offers only the built-in that an alias stands for.
 */
export const ALIASES: ReadonlyMap<string, string> = new Map(
  Object.entries(Valves.ALIASES),
);

/**
 * PARTS maps the name of each line part to the function that draws it for a pipe of a
 * given outer width. A line part takes each pipe to its center. BUILTINS holds each
 * part with no pipes.
 */
export const PARTS: ReadonlyMap<
  string,
  (tube: number, scale?: number, tubes?: Custom.Tubes) => schematic.symbol.Spec
> = new Map(
  Object.entries({
    ...Cryogenics.PARTS,
    ...Fittings.PARTS,
    ...Process.PARTS,
    ...Safety.PARTS,
    ...Sensors.PARTS,
    ...Stands.PARTS,
  }),
);

/**
 * FRAMED maps the name of each built-in that draws inside a box of a fixed size to how
 * it draws. Some fit the width of a pipe on each handle. Others keep the frame of an
 * earlier drawing.
 */
export const FRAMED: ReadonlyMap<string, Custom.Sized> = new Map(
  Object.entries({
    ...Agitators.SIZED,
    ...Controls.SIZED,
    ...Cryogenics.SIZED,
    ...Exchangers.SIZED,
    ...Flowmeters.SIZED,
    ...Pumps.SIZED,
    ...Sensors.SIZED,
    ...Stands.SIZED,
    ...Valves.SIZED,
  }),
);

/**
 * frameOf returns the box that a node of the built-in symbol with the given name keeps,
 * with its drawing at the frame's anchor, or undefined for a symbol that draws at its
 * own size.
 */
export const frameOf = (name: string): Custom.Frame | undefined =>
  FRAMED.get(name)?.frame;

/**
 * fixedEnds returns whether the drawing sets the ends at the given port. Without a
 * port it returns whether the drawing sets the ends at every pipe connection.
 */
export const fixedEnds = (name: string, port?: string): boolean =>
  PARTS.has(name) ||
  Object.hasOwn(Sensors.SIZED, name) ||
  Agitators.MOUNTED.has(name) ||
  Vessels.TEE_BODIES.has(name) ||
  Cryogenics.fixedEnds(name, port) ||
  Exchangers.FIXED_ENDS.has(name);

/**
 * mounted returns whether the built-in symbol with the given name stands on a vessel's
 * nozzle, as an agitator does. Its one handle joins the nozzle through a short pipe.
 */
export const mounted = (name: string): boolean => Agitators.MOUNTED.has(name);

/** The mount point of an agitator in its unturned frame at unit scale. */
export const mountOf = (name: string): xy.XY | undefined => {
  if (!mounted(name)) return undefined;
  const { dimensions, anchor } = frameOf(name)!;
  return { x: dimensions.width * anchor!.x, y: dimensions.height * anchor!.y };
};

/**
 * flangeFaced returns whether the ends of the built-in symbol with the given name are
 * flange faces, as the flat ends of each valve's body are. A flanged pipe adds only its
 * own ring there.
 */
export const flangeFaced = (name: string): boolean =>
  Object.hasOwn(Valves.BUILTINS, name);

/** LABELED_INSIDE holds the name of each built-in whose node's label sits inside its
 * drawing, as a tank's does. */
const LABELED_INSIDE: ReadonlySet<string> = new Set([...Sensors.LABELED_INSIDE]);

/**
 * labelInside returns whether the node of the built-in symbol with the given name takes
 * its label inside its drawing. A new node of it starts with its label there.
 */
export const labelInside = (name: string): boolean => LABELED_INSIDE.has(name);

/** Inside says whether a node starts its label inside its drawing, as an instrument
 * bubble does, and whether it can hold its label there, as a tank can. */
export interface Inside {
  starts: boolean;
  holds: boolean;
}

/**
 * placeLabel returns where a node's label sits once the node draws something new. A
 * label that reads the name of what the node draws moves inside a node that starts its
 * label there, and a label inside a node that cannot hold it moves above the node.
 */
export const placeLabel = (
  orientation: schematic.SymbolNodeConfig["label"]["orientation"],
  reads: boolean,
  { starts, holds }: Inside,
): schematic.SymbolNodeConfig["label"]["orientation"] => {
  if (reads && starts) return "center";
  if (orientation === "center" && !holds) return "top";
  return orientation;
};

/** Names holds the name that the symbols toolbar shows and the label of a new node. */
export interface Names {
  name: string;
  label: string;
}

// The names of the outlines that draw the walls of containers.
const OUTLINE_NAMES = Object.fromEntries(
  GroupBox.OUTLINES.map((outline): [string, Names] => {
    const name = GroupBox.OUTLINE_NAMES[outline];
    return [outline, { name, label: name }];
  }),
);

/** NAMES maps the name of each built-in symbol to its names. */
export const NAMES: ReadonlyMap<string, Names> = new Map(
  Object.entries({
    ...Agitators.NAMES,
    ...Controls.NAMES,
    ...Cryogenics.NAMES,
    ...Exchangers.NAMES,
    ...Fittings.NAMES,
    ...Flowmeters.NAMES,
    ...General.NAMES,
    ...OUTLINE_NAMES,
    ...Iso.NAMES,
    ...Power.NAMES,
    ...Process.NAMES,
    ...Pumps.NAMES,
    ...Safety.NAMES,
    ...Sensors.NAMES,
    ...Stands.NAMES,
    ...Valves.NAMES,
    ...Vessels.NAMES,
  }),
);

const PIPE_SIZED: ReadonlySet<string> = new Set([
  "vent",
  "cap",
  "blind_flange",
  "drain",
  "flange",
  "instrument_tap",
  "union",
]);

/** The pipe sets the size of a fitting. A tank sets the size of its fitted coil. */
export const scalable = (
  { spec }: schematic.SymbolNodeConfig,
  fitted = false,
): boolean =>
  spec.type !== "builtin" ||
  (!fitted && !Vessels.JUNCTIONS.has(spec.name) && !PIPE_SIZED.has(spec.name));

const agitator = (name: string): boolean => Agitators.MOUNTED.has(name);
const coil = (name: string): boolean => name === "immersion_coil";

export const DIMENSIONS = {
  shaftLength: agitator,
  impellerDiameter: agitator,
  impellerHeight: (name: string) => Agitators.HAS_BLADE_HEIGHT.has(name),
  mountingHeight: (name: string) =>
    Sensors.isMountable(name) || name === "differential_pressure_transmitter",
  portSpacing: (name: string) => name === "differential_pressure_transmitter",
  stackHeight: (name: string) => name === "vent_stack" || name === "flare_stack",
  coilDepth: coil,
  coilSpan: coil,
  impellerSpacing: (name: string) => name === "two_impeller_agitator",
  probeDepth: Sensors.isProbe,
  turns: coil,
  tubeSize: coil,
};
export const DIMENSION_KEYS = record.keys(DIMENSIONS);

export const dropUnusedDimensions = (config: schematic.SymbolNodeConfig): void => {
  const { spec } = config;
  if (!scalable(config)) config.scale = 1;
  for (const key of DIMENSION_KEYS)
    if (spec.type !== "builtin" || !DIMENSIONS[key](spec.name)) delete config[key];
};

/**
 * changeBuiltin returns the config of a symbol node changed to draw the built-in with
 * the name. The node keeps each binding whose state or command the new symbol has, and
 * drops the rest. A label that reads the label of the old built-in takes the label of
 * the new one, and the label takes its place for the new symbol (see placeLabel).
 * @throws {NotFoundError} if no built-in has the name.
 */
export const changeBuiltin = (
  config: schematic.SymbolNodeConfig,
  name: string,
): schematic.SymbolNodeConfig => {
  const { spec } = config;
  if (spec.type === "builtin" && spec.name === name) return config;
  const next = BUILTINS.get(name);
  if (next == null) throw new NotFoundError(`No built-in symbol is named ${name}`);
  const changed = schematic.dropOrphans(
    { ...config, spec: { type: "builtin", name } },
    next.states,
    next.commands,
  );
  dropUnusedDimensions(changed);
  const old = spec.type === "builtin" ? NAMES.get(spec.name)?.label : undefined;
  const reads = old != null && config.label.label === old;
  const inside = labelInside(name);
  const orientation = placeLabel(changed.label.orientation, reads, {
    starts: inside,
    holds: inside,
  });
  if (!reads && orientation === changed.label.orientation) return changed;
  return {
    ...changed,
    label: {
      ...changed.label,
      orientation,
      ...(reads ? { label: NAMES.get(name)?.label ?? old } : {}),
    },
  };
};
