// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import type { direction, location } from "@synnaxlabs/x";

import { type CellFormat, type RowFormat, setCellLine } from "@/table/format";

interface Place {
  row: string;
  cell: CellFormat;
}

/** The edge between two cells, or between a cell and the outside of the table. */
export interface Edge {
  /** Which way the edge goes. An edge along x is the top or bottom of a cell. */
  direction: direction.Direction;
  /** Counts the edges across the direction, from the top or the left of the table. */
  index: number;
  /** The column of an edge along x, or the row of an edge along y. */
  span: number;
  /** The cell above or to the left. */
  before?: Place;
  /** The cell below or to the right. */
  after?: Place;
}

const placeAt = (rows: RowFormat[], y: number, x: number): Place | undefined => {
  const row = rows[y];
  const cell = row?.cells[x];
  return cell == null ? undefined : { row: row.key, cell };
};

/** @returns every edge of the table, in order along each line of edges. */
export const edges = (rows: RowFormat[]): Edge[] => {
  const height = rows.length;
  const width = Math.max(0, ...rows.map(({ cells }) => cells.length));
  const all: Edge[] = [];
  const add = (edge: Edge): void => {
    if (edge.before != null || edge.after != null) all.push(edge);
  };
  for (let index = 0; index <= height; index++)
    for (let span = 0; span < width; span++)
      add({
        direction: "x",
        index,
        span,
        before: placeAt(rows, index - 1, span),
        after: placeAt(rows, index, span),
      });
  for (let index = 0; index <= width; index++)
    for (let span = 0; span < height; span++)
      add({
        direction: "y",
        index,
        span,
        before: placeAt(rows, span, index - 1),
        after: placeAt(rows, span, index),
      });
  return all;
};

// The side of each cell that an edge is.
const SIDES = {
  x: { before: "bottom", after: "top" },
  y: { before: "right", after: "left" },
} as const satisfies Record<
  direction.Direction,
  Record<"before" | "after", location.Outer>
>;

// Both cells of an edge can hold a line. A drawn line beats none, a thicker line beats
// a thinner one, and else the cell above or to the left wins.
const pick = (first?: table.Line, second?: table.Line): table.Line | undefined => {
  if (first == null || second == null) return first ?? second;
  if (second.style === "none") return first;
  if (first.style === "none") return second;
  return second.width > first.width ? second : first;
};

/** @returns the line that an edge shows, or undefined when it shows the gridline. */
export const lineOf = ({ direction, before, after }: Edge): table.Line | undefined =>
  pick(
    before?.cell.borders[SIDES[direction].before],
    after?.cell.borders[SIDES[direction].after],
  );

/** @returns true if a line draws something, and does not just hide the gridline. */
export const isDrawn = (line?: table.Line): line is table.Line =>
  line != null && line.style !== "none";

/** A set of edges of the selected cells. */
export type Group =
  "all" | "outside" | "between_rows" | "between_columns" | location.Outer;

const inGroup =
  (group: Group, keys: Set<string>) =>
  ({ direction, before, after }: Edge): boolean => {
    const first = before != null && keys.has(before.cell.key);
    const second = after != null && keys.has(after.cell.key);
    switch (group) {
      case "all":
        return first || second;
      case "outside":
        return first !== second;
      case "between_rows":
        return direction === "x" && first && second;
      case "between_columns":
        return direction === "y" && first && second;
      case "top":
      case "left":
        return !first && second && SIDES[direction].after === group;
      case "bottom":
      case "right":
        return first && !second && SIDES[direction].before === group;
    }
  };

const idOf = ({ direction, index, span }: Edge): string =>
  `${direction}-${index}-${span}`;

type Holder = "before" | "after";

const holderOf = ({ before }: Edge, keys: ReadonlySet<string>): Holder =>
  before != null && keys.has(before.cell.key) ? "before" : "after";

const setSide = (edge: Edge, holder: Holder, line?: table.Line): table.Action[] => {
  const place = edge[holder];
  if (place == null) return [];
  return setCellLine(place.row, place.cell, SIDES[edge.direction][holder], line);
};

// The line goes on one cell, and the one that the other cell holds goes away, so the
// newest line shows.
const setLine = (edge: Edge, holder: Holder, line?: table.Line): table.Action[] => [
  ...setSide(edge, "before", holder === "before" ? line : undefined),
  ...setSide(edge, "after", holder === "after" ? line : undefined),
];

/**
 * @returns the actions that give a set of edges a line. With no line, the edges show
 * the gridline again.
 */
export const set = (
  rows: RowFormat[],
  selected: string[],
  group: Group,
  line?: table.Line,
): table.Action[] => {
  const keys = new Set(selected);
  return edges(rows)
    .filter(inGroup(group, keys))
    .flatMap((edge) => setLine(edge, holderOf(edge, keys), line));
};

/**
 * @returns the actions that change the lines that the selected cells show.
 * @param only - The edges to change, from {@link Summary}. All of them when absent.
 */
export const restyle = (
  rows: RowFormat[],
  selected: string[],
  change: Partial<table.Line>,
  only?: ReadonlySet<string>,
): table.Action[] => {
  const keys = new Set(selected);
  return edges(rows)
    .filter(inGroup("all", keys))
    .flatMap((edge) => {
      const line = lineOf(edge);
      if (!isDrawn(line) || only?.has(idOf(edge)) === false) return [];
      const next = { ...line, ...change };
      if (next.color == null) delete next.color;
      return setLine(edge, holderOf(edge, keys), next);
    });
};

/**
 * @returns the lines that each cell shows, by its key. A line that two cells share is
 * on both.
 */
export const shown = (rows: RowFormat[]): Map<string, table.Borders> => {
  const all = new Map<string, table.Borders>();
  for (const { cells } of rows) for (const { key } of cells) all.set(key, {});
  for (const edge of edges(rows)) {
    const line = lineOf(edge);
    if (line == null) continue;
    for (const holder of ["before", "after"] as const) {
      const borders = all.get(edge[holder]?.cell.key ?? "");
      if (borders != null) borders[SIDES[edge.direction][holder]] = line;
    }
  }
  return all;
};

/**
 * @returns the actions that replace the lines of cells, by cell key. Where a cell gets
 * no line, the one that the cell beside it holds stays.
 */
export const replace = (
  rows: RowFormat[],
  borders: ReadonlyMap<string, table.Borders>,
): table.Action[] =>
  edges(rows).flatMap((edge) => {
    const sides = SIDES[edge.direction];
    const before = borders.get(edge.before?.cell.key ?? "");
    const after = borders.get(edge.after?.cell.key ?? "");
    const line = pick(before?.[sides.before], after?.[sides.after]);
    if (line != null) return setLine(edge, before == null ? "after" : "before", line);
    return [
      ...(before == null ? [] : setSide(edge, "before")),
      ...(after == null ? [] : setSide(edge, "after")),
    ];
  });

/** A line that the selected cells draw. */
export interface DrawnLine extends table.Line {
  /** Identifies the edge. It stays the same when the line changes. */
  edge: string;
}

/** What the borders of the selected cells are. */
export interface Summary {
  /**
   * @returns true if every edge of the set draws a line, or undefined when the
   * selection has no such edge.
   */
  has: (group: Group) => boolean | undefined;
  /** Whether every edge hides its gridline and draws nothing. */
  none: boolean;
  /** Every line that the selected cells draw. */
  lines: DrawnLine[];
}

export const summarize = (rows: RowFormat[], selected: string[]): Summary => {
  const keys = new Set(selected);
  const all = edges(rows).filter(inGroup("all", keys));
  return {
    has: (group) => {
      const mine = all.filter(inGroup(group, keys));
      return mine.length === 0 ? undefined : mine.every((e) => isDrawn(lineOf(e)));
    },
    none: all.length > 0 && all.every((edge) => lineOf(edge)?.style === "none"),
    lines: all.flatMap((edge) => {
      const line = lineOf(edge);
      return isDrawn(line) ? [{ ...line, edge: idOf(edge) }] : [];
    }),
  };
};
