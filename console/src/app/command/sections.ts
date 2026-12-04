// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Shortcut } from "@synnaxlabs/lyra/shortcut";

import { COMMANDS } from "@/app/command/commands";

/** A command or gesture of the sheet, with the bindings that run it now. */
export interface Entry {
  key: string;
  name: string;
  bindings: Shortcut.Binding[];
}

/** The entries of one area, such as the focused schematic. */
export interface Section {
  name: string;
  entries: Entry[];
}

/** The section of the commands that no named area holds. */
export const EVERYWHERE = "Everywhere";

/**
 * @returns the commands a key runs now, one section per named area that holds them,
 * the areas first and the commands of the window last.
 */
export const collect = (ctx: Shortcut.ContextValue): Section[] => {
  const byArea = new Map<string, Entry[]>();
  for (const { key, commandName } of COMMANDS) {
    const bindings = ctx.bindings(key).filter((b) => ctx.commandOf(b) === key);
    if (bindings.length === 0) continue;
    const area = ctx.areaOf(key) ?? EVERYWHERE;
    byArea.set(area, [
      ...(byArea.get(area) ?? []),
      { key, name: commandName, bindings },
    ]);
  }
  const sections = [...byArea].map(([name, entries]) => ({ name, entries }));
  return [
    ...sections.filter(({ name }) => name !== EVERYWHERE),
    ...sections.filter(({ name }) => name === EVERYWHERE),
  ];
};

/** @returns whether the name holds every word of the term, in any case. */
export const matches = (name: string, term: string): boolean => {
  const lower = name.toLowerCase();
  return term
    .toLowerCase()
    .split(/\s+/)
    .every((word) => lower.includes(word));
};
