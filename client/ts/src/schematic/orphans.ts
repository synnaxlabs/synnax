// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { record } from "@synnaxlabs/x";

import type { symbol } from "@/schematic/symbol";
import type { ControlKey, NodeConfig, SymbolNodeConfig } from "@/schematic/types.gen";

/** A field of a state binding that replaces a default of its state. */
export type Override = "bounds" | "enumeration" | "match" | "default";

const LACKED_OVERRIDES: Record<symbol.State["type"], Override[]> = {
  number: ["enumeration", "match", "default"],
  enumeration: ["bounds"],
};

/** The bindings and overrides of a symbol node that a symbol orphans. */
export interface Orphans {
  /** The keys of the state bindings whose state the symbol lacks. */
  states: string[];
  /** The overrides that the type of their state lacks, by state binding key. */
  overrides: { key: string; fields: Override[] }[];
  /** The keys of the bindings of commands that are missing or that have a state. */
  commands: string[];
}

/**
 * @returns the bindings and overrides of config that a symbol with states and commands
 * orphans. A save of the symbol removes them from each node that draws it.
 */
export const orphans = (
  config: Pick<SymbolNodeConfig, "states" | "commands">,
  states: symbol.State[],
  commands: symbol.Command[],
): Orphans => {
  const result: Orphans = { states: [], overrides: [], commands: [] };
  for (const b of config.states) {
    const st = states.find((s) => s.key === b.key);
    if (st == null) {
      result.states.push(b.key);
      continue;
    }
    const fields = LACKED_OVERRIDES[st.type].filter((f) => b[f] != null);
    if (fields.length > 0) result.overrides.push({ key: b.key, fields });
  }
  for (const b of config.commands) {
    const cmd = commands.find((c) => c.key === b.key);
    if (cmd == null || cmd.state != null) result.commands.push(b.key);
  }
  return result;
};

/**
 * @returns config without the bindings and overrides that a symbol with states and
 * commands orphans.
 */
export const dropOrphans = (
  config: SymbolNodeConfig,
  states: symbol.State[],
  commands: symbol.Command[],
): SymbolNodeConfig => {
  const lost = orphans(config, states, commands);
  return {
    ...config,
    states: config.states.flatMap((b) => {
      if (lost.states.includes(b.key)) return [];
      const fields = lost.overrides.find((o) => o.key === b.key)?.fields ?? [];
      return [record.omit(b, ...fields)];
    }),
    commands: config.commands.filter((b) => !lost.commands.includes(b.key)),
  };
};

// presses reports whether a node with config, whose custom symbol has interactions,
// can press k. An unknown custom symbol presses every key, since nothing can check it.
const presses = (
  k: ControlKey,
  config: NodeConfig,
  interactions?: symbol.Interaction[],
): boolean => {
  if (config.variant === "button") return k.interaction == null;
  if (config.variant !== "symbol") return false;
  if (config.spec.type === "builtin") return k.interaction == null;
  if (config.spec.type === "missing" || interactions == null) return true;
  return interactions.some((i) =>
    k.interaction == null ? i.part == null : i.key === k.interaction && i.part != null,
  );
};

/**
 * @returns the control keys of the node with key node that the node cannot press once
 * it has config. A key on a node that is neither a button nor a symbol is orphaned, as
 * is a key that names a part interaction of a button or a built-in symbol. For a custom
 * symbol, a key is orphaned when the symbol lacks the part interaction that the key
 * names, or lacks a whole-drawing interaction when the key names none.
 * @param interactions - The interactions of the custom symbol that config draws, or
 * undefined when they are not known. A save of the symbol removes the keys it orphans
 * from each schematic that draws it.
 */
export const keyOrphans = (
  keys: ControlKey[],
  node: string,
  config: NodeConfig,
  interactions?: symbol.Interaction[],
): ControlKey[] =>
  keys.filter((k) => k.node === node && !presses(k, config, interactions));
