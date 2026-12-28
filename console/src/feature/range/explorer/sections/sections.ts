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
import { TimeStamp } from "@synnaxlabs/x";

import type { Tree } from "@/feature/range/tree";
import { Origin } from "@/platform/origin";

/** A heading of the list, with the ranges under it. */
export interface Section {
  key: string;
  name: string;
  /** The Core, when the section is one. */
  core?: Origin.Core;
  /** The day, when the section is one. */
  day?: string;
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

const MONTH = new Intl.DateTimeFormat(undefined, { month: "long" });
const MONTH_AND_YEAR = new Intl.DateTimeFormat(undefined, {
  month: "long",
  year: "numeric",
});

// The Monday some weeks before the week of the given time.
const mondayOf = (now: TimeStamp, weeksBefore: number): TimeStamp => {
  const day = Telem.Text.startOfDay(now).date();
  day.setDate(day.getDate() - ((day.getDay() + 6) % 7) - 7 * weeksBefore);
  return new TimeStamp(day);
};

/** The headings that name one day, so that a line below them needs only the time. */
const DAYS = ["Today", "Yesterday"];

// The heading of a range: near ones by day, then by week, then by month.
const headingOf = (start: TimeStamp, now: TimeStamp): string => {
  const day = Telem.Text.describeDay(start, now);
  if (DAYS.includes(day)) return day;
  if (start.after(now)) return "Planned";
  if (!start.before(mondayOf(now, 0))) return "This week";
  if (!start.before(mondayOf(now, 1))) return "Last week";
  const date = start.date();
  const sameYear = date.getFullYear() === now.date().getFullYear();
  return (sameYear ? MONTH : MONTH_AND_YEAR).format(date);
};

/** @returns the ranges by day, week, and month, in the order in which they come. */
export const byDay = (
  ranges: ranger.Range[],
  now: TimeStamp,
  { open }: Choices,
): Section[] => {
  const headings = new Map<string, ranger.Range[]>();
  ranges.forEach((r) => {
    const heading = headingOf(startOf(r), now);
    headings.set(heading, [...(headings.get(heading) ?? []), r]);
  });
  return [...headings].map(([name, under]) => ({
    key: name,
    name,
    day: DAYS.includes(name) ? name : undefined,
    ranges: under,
    open: open.get(name) ?? true,
    shown: under.length,
  }));
};

// How many ranges a Core shows before the user asks for all.
const NEWEST = 3;

/**
 * @returns the ranges by Core, in the order of the Cores, with the ranges made on this
 * Core last.
 */
export const byCore = (
  ranges: ranger.Range[],
  cores: Origin.Core[],
  self: string,
  { open, all }: Choices,
): Section[] => {
  const sectionFor = (key: string, name: string, core?: Origin.Core): Section => {
    const own = ranges.filter((r) => Origin.ofRange(r) === core?.key);
    return {
      key,
      name,
      core,
      ranges: own,
      open: open.get(key) ?? true,
      shown: all.has(key) ? own.length : NEWEST,
    };
  };
  const others = cores.map((core) => sectionFor(core.key, core.name, core));
  const here = sectionFor("here", self);
  return here.ranges.length === 0 ? others : [...others, here];
};

/** @returns the ranges that show, in the order of the sections. */
export const rootsOf = (sections: Section[]): ranger.Key[] =>
  sections.flatMap(({ open, ranges, shown }) =>
    open ? ranges.slice(0, shown).map(({ key }) => key) : [],
  );

// The lines of the tree under each of its roots, the root itself included.
const linesByRoot = (nodes: Tree.Node[]): Map<ranger.Key, string[]> => {
  const under = new Map<ranger.Key, string[]>();
  let root = "";
  nodes.forEach(({ key, depth }) => {
    if (depth === 0) root = key;
    under.set(root, [...(under.get(root) ?? []), key]);
  });
  return under;
};

/** @returns the day that the heading above each line names, for headings that name one. */
export const daysOf = (
  sections: Section[],
  nodes: Tree.Node[],
): Map<string, string> => {
  const under = linesByRoot(nodes);
  return new Map(
    sections.flatMap(({ day, ranges }) =>
      day == null
        ? []
        : ranges
            .flatMap(({ key }) => under.get(key) ?? [])
            .map((key): [string, string] => [key, day]),
    ),
  );
};

/** @returns the keys of the list: each heading, then the lines of the tree under it. */
export const entriesOf = (sections: Section[], nodes: Tree.Node[]): string[] => {
  const under = linesByRoot(nodes);
  return sections.flatMap(({ key, open, ranges, shown }) => {
    if (!open) return [`${HEADING}${key}`];
    const lines = ranges.slice(0, shown).flatMap((r) => under.get(r.key) ?? []);
    const more = ranges.length > shown ? [`${MORE}${key}`] : [];
    return [`${HEADING}${key}`, ...lines, ...more];
  });
};
