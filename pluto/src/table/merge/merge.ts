// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { id, math, unique, type xy } from "@synnaxlabs/x";

import { Cell } from "@/table/cells";
import { setCellLook, setCellMerge } from "@/table/format";
import {
  type Block,
  blockOf,
  boundsOf,
  countOf,
  layoutOf,
  type RowLayout,
} from "@/table/layout";
import { readRows, type RowsReader } from "@/table/readRows";
import type { Need } from "@/table/sizing";

/** Cells that show as one cell. The first one holds the content. */
export interface Merged extends Block {
  /** What the cells share. */
  mark: string;
  /** The keys of the cells, row by row from the top left. */
  cells: string[];
}

/** The merged cells of a table, by the key of each cell in them. */
export type Merges = ReadonlyMap<string, Merged>;

/** A table with no merged cell. */
export const NONE: Merges = new Map();

/** A cell with a mark. */
export interface Marked {
  key: string;
  /** The column of the cell. */
  x: number;
  mark: string;
  isEmpty: boolean;
}

/** @returns the cells of each row that have a mark, without the cell configs. */
export const marksOf: RowsReader<Marked[]> = readRows(({ cells }) =>
  cells.flatMap(({ key, merge: mark, config }, x) =>
    mark == null ? [] : [{ key, x, mark, isEmpty: Cell.isEmpty(config) }],
  ),
);

/**
 * @returns the merged cells among the marked cells of each row. The cells with one mark
 * show as one cell when they fill a rectangle and only the first one has content.
 */
export const construct = (marks: Marked[][]): Merges => {
  const groups = new Map<string, (Marked & xy.XY)[]>();
  marks.forEach((cells, y) =>
    cells.forEach((cell) => {
      const group = groups.get(cell.mark);
      if (group == null) groups.set(cell.mark, [{ ...cell, y }]);
      else group.push({ ...cell, y });
    }),
  );
  const merges = new Map<string, Merged>();
  for (const [mark, [first, ...covered]] of groups) {
    const block = boundsOf([first, ...covered]);
    const isWhole = countOf(block) === covered.length + 1;
    if (covered.length === 0 || !isWhole || covered.some((c) => !c.isEmpty)) continue;
    const cells = [first, ...covered].map(({ key }) => key);
    const merged: Merged = { ...block, mark, cells };
    cells.forEach((key) => merges.set(key, merged));
  }
  return merges;
};

/** @returns the merged cells of a table. */
export const mergesOf = (t: Pick<table.Table, "rows">): Merges => construct(marksOf(t));

/** @returns whether a merged cell shows in the place of the cell. */
export const isCovered = (merges: Merges, cell: string): boolean => {
  const merged = merges.get(cell);
  return merged != null && merged.cells[0] !== cell;
};

/** @returns the cells that show: all but the ones that a merged cell covers. */
export const shownOf = (merges: Merges, cells: string[]): string[] =>
  cells.filter((cell) => !isCovered(merges, cell));

/** @returns the first cell of the merged cell that holds a cell, or the cell itself. */
export const firstOf = (merges: Merges, cell: string): string =>
  merges.get(cell)?.cells[0] ?? cell;

/** @returns the cells, with all of each merged cell that holds one of them. */
export const allOf = (merges: Merges, cells: string[]): string[] =>
  unique.unique(cells.flatMap((cell) => merges.get(cell)?.cells ?? [cell]));

/** @returns the merged cells that the cells hold whole. */
export const heldIn = (merges: Merges, cells: string[]): Merges => {
  const held = new Set(cells);
  return new Map(
    [...merges].filter(([, merged]) => merged.cells.every((key) => held.has(key))),
  );
};

/** @returns what a cell needs of its last column, for all of it to have a width. */
export const needOf = (
  merges: Merges,
  columns: { size: number }[],
  cell: string,
  { x, width }: Need,
): Need => {
  const merged = merges.get(cell);
  if (merged == null) return { x, width };
  const { start, end } = merged;
  const others = columns.slice(start.x, end.x).map(({ size }) => size);
  return { x: end.x, width: width - math.sum(others) };
};

/** A copy of a cell that goes somewhere else. */
export interface Copied {
  /** What the cell shares with the cells it is merged with, if it is merged. */
  mark?: string;
  /** Tells the copies of the cell from each other. */
  copy: number;
}

/**
 * @returns the mark of each copied cell. Each copy of a merged cell gets a new one. A
 * copy that lacks a part of the merged cell gets none.
 * @param sizeOf - Returns how many cells the merged cell with a mark has.
 */
export const remark = (
  copied: Copied[],
  sizeOf: (mark: string) => number,
): (string | undefined)[] => {
  const idOf = ({ mark, copy }: Copied): string => `${copy} ${mark}`;
  const groups = Map.groupBy(
    copied.filter(({ mark }) => mark != null),
    idOf,
  );
  const marks = new Map(
    [...groups].flatMap(([group, cells]) =>
      cells.length === sizeOf(cells[0].mark ?? "") ? [[group, id.create()]] : [],
    ),
  );
  return copied.map((cell) => marks.get(idOf(cell)));
};

const meets = (a: Block, b: Block): boolean =>
  a.start.x <= b.end.x &&
  b.start.x <= a.end.x &&
  a.start.y <= b.end.y &&
  b.start.y <= a.end.y;

/** @returns the least block that holds a block and all of each merged cell it meets. */
export const wholeOf = (merges: Merges, block: Block): Block => {
  const met = [...new Set(merges.values())].filter((merged) => meets(block, merged));
  if (met.length === 0) return block;
  const whole = boundsOf([block, ...met].flatMap(({ start, end }) => [start, end]));
  return countOf(whole) === countOf(block) ? block : wholeOf(merges, whole);
};

/**
 * @returns the block that the cells can merge into, or null when they are no block, are
 * one cell already, or hold only a part of a merged cell.
 */
export const mergeableOf = (
  rows: RowLayout[],
  merges: Merges,
  cells: string[],
): Block | null => {
  const block = blockOf(rows, cells);
  if (block == null || shownOf(merges, cells).length < 2) return null;
  return wholeOf(merges, block) === block ? block : null;
};

/** A cell, and the keys of the row and the column that hold it. */
export interface Place extends xy.XY {
  row: string;
  column: string;
  cell: table.Cell;
}

/** @returns the actions that take cells out of their merged cells. */
export const unmark = (places: Place[]): table.Action[] =>
  places.flatMap(({ row, cell }) => setCellMerge(row, cell));

/** @returns the action that leaves a cell with no content, and keeps its format. */
export const clear = (cell: string): table.Action =>
  table.setCell({ cell: { key: cell, config: Cell.defaultConfig("text") } });

/** @returns the actions that give a cell the content and the look of another. */
export const give = (
  { row, cell }: Place,
  source: Omit<table.Cell, "key">,
): table.Action[] => [
  table.setCell({ cell: { key: cell.key, config: source.config } }),
  ...setCellLook(row, cell, source),
];

/** @returns the places in a block, row by row from the top left. */
export const placesIn = (
  { rows, columns }: table.Table,
  { start, end }: Block,
): Place[] =>
  rows.slice(start.y, end.y + 1).flatMap(({ key: row, cells }, i) =>
    cells.slice(start.x, end.x + 1).map((cell, j) => {
      const [x, y] = [start.x + j, start.y + i];
      return { x, y, row, column: columns[x].key, cell };
    }),
  );

// The cell that gives a new merged cell its content.
const sourceOf = (places: Place[]): Place =>
  places.find(({ cell }) => !Cell.isEmpty(cell.config)) ?? places[0];

const placesToMerge = (t: table.Table, cells: string[]): Place[] => {
  const block = mergeableOf(layoutOf(t), mergesOf(t), cells);
  return block == null ? [] : placesIn(t, block);
};

/**
 * @returns the actions that make a block of cells one cell. The first cell with content
 * gives the content and the look, and the others lose their content. None when the
 * cells cannot merge.
 */
export const merge = (t: table.Table, cells: string[]): table.Action[] => {
  const places = placesToMerge(t, cells);
  if (places.length === 0) return [];
  const [first, ...covered] = places;
  const source = sourceOf(places);
  const mark = id.create();
  return [
    ...(source === first ? [] : give(first, source.cell)),
    ...covered.flatMap(({ cell }) =>
      Cell.isEmpty(cell.config) ? [] : clear(cell.key),
    ),
    ...places.flatMap(({ row, cell }) => setCellMerge(row, cell, mark)),
  ];
};

/** @returns the cells that lose their content when the cells merge. */
export const lostIn = (t: table.Table, cells: string[]): Place[] => {
  const places = placesToMerge(t, cells);
  if (places.length === 0) return [];
  const source = sourceOf(places);
  return places.filter((place) => place !== source && !Cell.isEmpty(place.cell.config));
};

// sharedMarks returns the marks of the cells that another cell has too.
const sharedMarks = (marks: Marked[][], cells: string[]): Set<string> => {
  const keys = new Set(cells);
  const all = marks.flat();
  const counts = new Map<string, number>();
  for (const { mark } of all) counts.set(mark, (counts.get(mark) ?? 0) + 1);
  return new Set(
    all.flatMap(({ key, mark }) =>
      keys.has(key) && (counts.get(mark) ?? 0) > 1 ? [mark] : [],
    ),
  );
};

/** @returns whether one of the cells can go back to a cell of its own. */
export const canUnmerge = (marks: Marked[][], cells: string[]): boolean =>
  sharedMarks(marks, cells).size > 0;

/**
 * @returns the actions that take apart each merged cell that holds one of the cells.
 * The first cell keeps the content.
 */
export const unmerge = (t: table.Table, cells: string[]): table.Action[] => {
  const marks = sharedMarks(marksOf(t), cells);
  return t.rows.flatMap(({ key, cells }) =>
    cells.flatMap((cell) =>
      cell.merge != null && marks.has(cell.merge) ? setCellMerge(key, cell) : [],
    ),
  );
};

/** @returns the place of each cell of a table, by the key of the cell. */
export const placesOf = ({ rows, columns }: table.Table): Map<string, Place> =>
  new Map(
    rows.flatMap(({ key: row, cells }, y) =>
      cells.map((cell, x) => [cell.key, { x, y, row, column: columns[x].key, cell }]),
    ),
  );
