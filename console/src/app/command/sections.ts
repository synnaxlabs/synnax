// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { search } from "@synnaxlabs/x";

import { COMMANDS } from "@/app/command/commands";
import { Command } from "@/feature/command";

/** A command or gesture of the sheet, with the bindings that run it now. */
export interface Entry {
  key: string;
  name: string;
  /** Other words that a search finds the command by. */
  aliases?: string[];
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
  const live = COMMANDS.map(({ key, commandName, aliases, job }) => ({
    key,
    name: commandName,
    aliases,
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
  const unavailable = COMMANDS.flatMap((command) => {
    const { key, commandName: name, aliases, requires } = command;
    const bindings = ctx.bindings(key);
    const running = bindings.map((b) => ctx.commandOf(b));
    if (bindings.length === 0 || running.includes(key)) return [];
    if (requires != null)
      return { key, name, aliases, bindings, heading: `${requires} to use:` };
    const other = COMMANDS.find((c) => running.includes(c.key));
    if (other == null) return [];
    const heading = `${other.commandName} uses these keys here:`;
    return { key, name, aliases, bindings, heading };
  });
  const sections = Map.groupBy(unavailable, ({ heading }) => heading);
  return Array.from(sections, ([name, entries]) => ({ name, entries }));
};

/** @returns whether each word of the term starts a word of one of the texts. */
export const matches = (texts: string[], term: string): boolean =>
  texts.some((text) => search.matches(text, term, { typos: false }));
