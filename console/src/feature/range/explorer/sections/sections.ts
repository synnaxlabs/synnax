// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import { Telem } from "@synnaxlabs/lyra/telem";
import type { TimeStamp } from "@synnaxlabs/x";

import type { Tree } from "@/feature/range/tree";
import { Origin } from "@/platform/origin";

/** A heading of the list, with the ranges under it. */
export interface Section {
  key: string;
  name: string;
  /** The Core, when the section is one. */
  core?: Origin.Core;
  /** Every range of the section, newest first. */
  ranges: ranger.Range[];
  open: boolean;
  /** How many of the ranges show while the section is open. */
  shown: number;
}

const HEADING = "heading/";
const MORE = "more/";

export const isRangeKey = (key: string): boolean =>
  !key.startsWith(HEADING) && !key.startsWith(MORE);

/** @returns the key of the section that a heading or a "Show all" line belongs to. */
export const sectionOf = (key: string): string => key.slice(key.indexOf("/") + 1);

export const isMoreKey = (key: string): boolean => key.startsWith(MORE);

/** Which sections the user opened or closed, and of which ones they asked for all. */
export interface Choices {
  open: ReadonlyMap<string, boolean>;
  all: ReadonlySet<string>;
}

const startOf = (r: ranger.Range): TimeStamp => r.timeRange.makeValid().start;

/** Direction B: the ranges of all Cores by day. */
export const byDay = (
  ranges: ranger.Range[],
  now: TimeStamp,
  { open }: Choices,
): Section[] => {
  const days = new Map<string, ranger.Range[]>();
  ranges.forEach((r) => {
    const day = Telem.Text.describeDay(startOf(r), now);
    days.set(day, [...(days.get(day) ?? []), r]);
  });
  return [...days].map(([name, inDay]) => ({
    key: name,
    name,
    ranges: inDay,
    open: open.get(name) ?? true,
    shown: inDay.length,
  }));
};

const isNew = (r: ranger.Range, now: TimeStamp): boolean =>
  ["Today", "Yesterday"].includes(Telem.Text.describeDay(startOf(r), now));

// How many ranges a Core with no new range shows once it is opened by hand.
const OLDER = 3;

/** Direction A: a section for each Core, open when it has ranges since yesterday. */
export const byCore = (
  ranges: ranger.Range[],
  cores: Origin.Core[],
  now: TimeStamp,
  { open, all }: Choices,
): Section[] =>
  cores.map((core) => {
    const own = ranges.filter((r) => Origin.ofRange(r) === core.key);
    const recent = own.filter((r) => isNew(r, now)).length;
    return {
      key: core.key,
      name: core.name,
      core,
      ranges: own,
      open: open.get(core.key) ?? recent > 0,
      shown: all.has(core.key) ? own.length : recent > 0 ? recent : OLDER,
    };
  });

/** @returns the ranges that show, in the order of the sections. */
export const rootsOf = (sections: Section[]): ranger.Key[] =>
  sections.flatMap(({ open, ranges, shown }) =>
    open ? ranges.slice(0, shown).map(({ key }) => key) : [],
  );

/** @returns the keys of the list: each heading, then the lines of the tree under it. */
export const entriesOf = (sections: Section[], nodes: Tree.Node[]): string[] => {
  const under = new Map<ranger.Key, string[]>();
  let root = "";
  nodes.forEach(({ key, depth }) => {
    if (depth === 0) root = key;
    under.set(root, [...(under.get(root) ?? []), key]);
  });
  return sections.flatMap(({ key, open, ranges, shown }) => {
    if (!open) return [`${HEADING}${key}`];
    const lines = ranges.slice(0, shown).flatMap((r) => under.get(r.key) ?? []);
    const more = ranges.length > shown ? [`${MORE}${key}`] : [];
    return [`${HEADING}${key}`, ...lines, ...more];
  });
};
