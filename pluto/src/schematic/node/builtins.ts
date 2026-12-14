// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, schematic } from "@synnaxlabs/client";

import type { Custom } from "@/schematic/node/common/custom";
import { Fittings } from "@/schematic/node/fittings";
import { Flowmeters } from "@/schematic/node/flowmeters";
import { General } from "@/schematic/node/general";
import { Process } from "@/schematic/node/process";
import { Pumps } from "@/schematic/node/pumps";
import { Safety } from "@/schematic/node/safety";
import { Valves } from "@/schematic/node/valves";
import { Vessels } from "@/schematic/node/vessels";

/** BUILTINS maps the name of each built-in symbol to its spec. */
export const BUILTINS: ReadonlyMap<string, schematic.symbol.Spec> = new Map(
  Object.entries({
    ...Fittings.BUILTINS,
    ...Flowmeters.BUILTINS,
    ...General.BUILTINS,
    ...Process.BUILTINS,
    ...Pumps.BUILTINS,
    ...Safety.BUILTINS,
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
 * given outer width. A line part sits on a pipe, sizes itself to it, and takes the pipe
 * to its center. BUILTINS holds each part at the default width.
 */
export const PARTS: ReadonlyMap<string, (tube: number) => schematic.symbol.Spec> =
  new Map(Object.entries({ ...Fittings.PARTS, ...Process.PARTS, ...Safety.PARTS }));

/**
 * FRAMED maps the name of each valve and pump that draws for the width of its pipe,
 * inside a box of a fixed size, to how it draws.
 */
export const FRAMED: ReadonlyMap<string, Custom.Sized> = new Map(
  Object.entries({ ...Pumps.SIZED, ...Valves.SIZED }),
);

/**
 * frameOf returns the box that a node of the built-in symbol with the given name keeps,
 * with its drawing at the frame's anchor, or undefined for a symbol that draws at its
 * own size.
 */
export const frameOf = (name: string): Custom.Frame | undefined =>
  FRAMED.get(name)?.frame;

/**
 * fixedEnds returns whether the drawing of the built-in symbol with the given name sets
 * its ends: a line part draws its own, and an olet or block tee draws a body in their
 * place.
 */
export const fixedEnds = (name: string): boolean =>
  PARTS.has(name) || Vessels.TEE_BODIES.has(name);

/**
 * flangeFaced returns whether the ends of the built-in symbol with the given name are
 * flange faces, as the flat ends of each valve's body are. A flanged pipe adds only its
 * own ring there.
 */
export const flangeFaced = (name: string): boolean =>
  Object.hasOwn(Valves.BUILTINS, name);

/** Names holds the name that the symbols toolbar shows and the label of a new node. */
export interface Names {
  name: string;
  label: string;
}

/** NAMES maps the name of each built-in symbol to its names. */
export const NAMES: ReadonlyMap<string, Names> = new Map(
  Object.entries({
    ...Fittings.NAMES,
    ...Flowmeters.NAMES,
    ...General.NAMES,
    ...Process.NAMES,
    ...Pumps.NAMES,
    ...Safety.NAMES,
    ...Valves.NAMES,
    ...Vessels.NAMES,
  }),
);

/**
 * changeBuiltin returns the config of a symbol node changed to draw the built-in with
 * the name. The node keeps each binding whose state or command the new symbol has, and
 * drops the rest. A label that reads the label of the old built-in takes the label of
 * the new one.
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
  const label = spec.type === "builtin" ? NAMES.get(spec.name)?.label : undefined;
  if (label == null || config.label.label !== label) return changed;
  return {
    ...changed,
    label: { ...changed.label, label: NAMES.get(name)?.label ?? label },
  };
};
