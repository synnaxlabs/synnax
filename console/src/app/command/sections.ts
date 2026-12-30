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
import { Command } from "@/feature/command";

/** A command or gesture of the sheet, with the bindings that run it now. */
export interface Entry {
  key: string;
  name: string;
  bindings: Shortcut.Binding[];
}

/** The entries under one heading, such as the job "Arrange" or the mouse gestures. */
export interface Section {
  name: string;
  entries: Entry[];
}

/**
 * @returns the commands that a key runs now, one section for each job that has one. The
 * gestures follow the jobs of a view, before the jobs that every view has.
 */
export const collect = (ctx: Shortcut.ContextValue, gestures: Entry[]): Section[] => {
  const live = COMMANDS.map(({ key, commandName, job }) => ({
    key,
    name: commandName,
    job,
    bindings: ctx.bindings(key).filter((b) => ctx.commandOf(b) === key),
  })).filter(({ bindings }) => bindings.length > 0);
  const sections: Section[] = Command.JOBS.map((name) => ({
    name,
    entries: live.filter(({ job }) => job === name),
  }));
  sections.splice(Command.JOBS.indexOf("Tabs"), 0, {
    name: "Mouse",
    entries: gestures,
  });
  return sections.filter(({ entries }) => entries.length > 0);
};

/**
 * @returns the commands with keys that do not run now, one section for each thing that
 * a person does first to use them.
 */
export const collectUnavailable = (ctx: Shortcut.ContextValue): Section[] => {
  const sections = new Map<string, Entry[]>();
  for (const { key, commandName, requires } of COMMANDS) {
    const bindings = ctx.bindings(key);
    const running = bindings.map((b) => ctx.commandOf(b));
    if (bindings.length === 0 || running.includes(key)) continue;
    let name: string;
    if (requires != null) name = `${requires} to use:`;
    else {
      const other = COMMANDS.find((c) => running.includes(c.key));
      if (other == null) continue;
      name = `${other.commandName} uses these keys here:`;
    }
    const entries = sections.get(name) ?? [];
    entries.push({ key, name: commandName, bindings });
    sections.set(name, entries);
  }
  return [...sections].map(([name, entries]) => ({ name, entries }));
};

/** @returns whether the name holds every word of the term, in any case. */
export const matches = (name: string, term: string): boolean => {
  const lower = name.toLowerCase();
  return term
    .toLowerCase()
    .split(/\s+/)
    .every((word) => lower.includes(word));
};
