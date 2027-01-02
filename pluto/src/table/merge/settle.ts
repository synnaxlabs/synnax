// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { deep, location, type xy } from "@synnaxlabs/x";

import { after } from "@/table/after";
import { Cell } from "@/table/cells";
import { setCellLine, setCellMerge } from "@/table/format";
import { type Block, boundsOf, countOf } from "@/table/layout";
import {
  clear,
  give,
  type Merged,
  mergesOf,
  type Place,
  placesIn,
  placesOf,
  unmark,
} from "@/table/merge/merge";

/** What a list of actions does to the merged cells of a table. */
interface Outcome {
  /** The actions, and the ones that keep each merged cell right after them. */
  actions: table.Action[];
  /** Whether a merged cell comes apart because of a cell that cannot join it. */
  cuts: boolean;
}

/** A merged cell from before an edit, with the cells that are still in it. */
interface Kept {
  merged: Merged;
  cells: string[];
  outline: Outline;
}

// movedBy returns whether a move carried the row or the column of a cell.
const movedBy = (actions: table.Action[]): ((place: Place) => boolean) => {
  const keys = new Set(
    actions.flatMap((a) => {
      if (a.type === "move_row") return [a.moveRow.key];
      return a.type === "move_col" ? [a.moveCol.key] : [];
    }),
  );
  return ({ row, column }) => keys.has(row) || keys.has(column);
};

// stayingOf returns the cells that are still in their merged cell. When they fill no
// rectangle, the ones that moved leave. One that is between two that did not joins them
// again, as any empty cell there does.
const stayingOf = (places: Place[], isMoved: (place: Place) => boolean): Place[] => {
  if (places.length === 0 || countOf(boundsOf(places)) === places.length) return places;
  return places.filter((place) => !isMoved(place));
};

const isAt = (side: location.Outer, { x, y }: xy.XY, { start, end }: Block): boolean =>
  ({
    left: x === start.x,
    right: x === end.x,
    top: y === start.y,
    bottom: y === end.y,
  })[side];

/** The lines along one side of a merged cell, by the row or the column of each. */
type Lines = ReadonlyMap<string, table.Line | undefined>;

/** The lines of each side of a merged cell. */
type Outline = [side: location.Outer, lines: Lines][];

const laneOf = (side: location.Outer, { row, column }: Place): string =>
  location.direction(side) === "x" ? row : column;

const outlineOf = (places: Place[]): Outline => {
  const block = boundsOf(places);
  return location.OUTER_LOCATIONS.map((side) => {
    const at = places.filter((place) => isAt(side, place, block));
    return [
      side,
      new Map(at.map((place) => [laneOf(side, place), place.cell.borders[side]])),
    ];
  });
};

// lineAt returns the line of a cell that is now at a side. One in a new row or column
// takes the line of the others, or keeps its own when they have more than one.
const lineAt = (
  side: location.Outer,
  lines: Lines,
  place: Place,
): table.Line | undefined => {
  const lane = laneOf(side, place);
  if (lines.has(lane)) return lines.get(lane);
  const [line, ...others] = lines.values();
  const isSame = others.every((other) => deep.equal(other, line));
  return isSame ? line : place.cell.borders[side];
};

// reline returns the actions that give the lines of a merged cell to the cells at its
// sides, and take them from its cells that were at one. With no block, none of the
// places is in it any more.
const reline = (
  { merged, outline }: Kept,
  before: ReadonlyMap<string, Place>,
  places: Place[],
  block?: Block,
): table.Action[] =>
  places.flatMap((place) => {
    const { row, cell } = place;
    const old = merged.cells.includes(cell.key) ? before.get(cell.key) : undefined;
    return outline.flatMap(([side, lines]) => {
      if (block != null && isAt(side, place, block))
        return setCellLine(row, cell, side, lineAt(side, lines, place));
      return old != null && isAt(side, old, merged) ? setCellLine(row, cell, side) : [];
    });
  });

const isErasedBy = (actions: table.Action[], { cells }: Merged): boolean =>
  actions.some(
    (a) =>
      a.type === "erase_cells" &&
      cells.every((key) => a.eraseCells.cells.includes(key)),
  );

const resolve = (t: table.Table, actions: table.Action[]): Outcome => {
  const merges = new Set(mergesOf(t).values());
  if (merges.size === 0) return { actions, cuts: false };
  const edited = after(t, actions);
  const isMoved = movedBy(actions);
  const placesBefore = placesOf(t);
  const placesAfter = placesOf(edited);
  const kept: Kept[] = [];
  const changes: table.Action[] = [];
  for (const merged of merges) {
    const places = merged.cells.flatMap((key) => placesAfter.get(key) ?? []);
    // The edit gave a mark to some of the cells, or took it. The rest are not merged.
    if (places.some(({ cell }) => cell.merge !== merged.mark)) {
      changes.push(...unmark(places.filter(({ cell }) => cell.merge === merged.mark)));
      continue;
    }
    const staying = stayingOf(places, isMoved);
    const leaving = places.filter((place) => !staying.includes(place));
    changes.push(...unmark(leaving));
    if (staying.length === 0) continue;
    // Where all of its cells were, with the lines that the edit gave them.
    const before = placesIn(t, merged).map((place) => ({
      ...place,
      cell: placesAfter.get(place.cell.key)?.cell ?? place.cell,
    }));
    const cells = staying.map(({ cell }) => cell.key);
    const each = { merged, cells, outline: outlineOf(before) };
    kept.push(each);
    changes.push(...reline(each, placesBefore, leaving));
    const [first] = staying.toSorted((a, b) => a.y - b.y || a.x - b.x);
    const [key] = merged.cells;
    if (first.cell.key === key || !Cell.isEmpty(first.cell.config)) continue;
    const old = placesAfter.get(key);
    const source = old ?? placesBefore.get(key);
    if (source == null) continue;
    // The look passes on also when the edit erased the content.
    const { config } = isErasedBy(actions, merged) ? first.cell : source.cell;
    changes.push(...give(first, { ...source.cell, config }));
    if (old != null) changes.push(clear(key));
  }

  // A merged cell can wait for a cell that another one leaves in the same edit.
  const left = after(edited, changes);
  const ready = placesOf(left);
  let cuts = false;
  for (const each of kept) {
    const { mark } = each.merged;
    const places = each.cells.flatMap((key) => ready.get(key) ?? []);
    const block = boundsOf(places);
    const inside = placesIn(left, block);
    const isWhole = inside.every(
      ({ cell }, i) =>
        (cell.merge == null || cell.merge === mark) &&
        (i === 0 || Cell.isEmpty(cell.config)),
    );
    cuts ||= !isWhole;
    changes.push(
      ...(isWhole && inside.length > 1
        ? inside.flatMap(({ row, cell }) => setCellMerge(row, cell, mark))
        : unmark(places)),
      ...(isWhole ? reline(each, placesBefore, inside, block) : []),
    );
  }
  return { actions: [...actions, ...changes], cuts };
};

/**
 * @returns the actions of an edit, and the ones that keep each merged cell of the table
 * right after it. A new row or column inside a merged cell joins it, its lines stay
 * round it, and the content passes on when the first cell goes. A merged cell comes
 * apart when a cell in it gets content of its own.
 */
export const settle = (t: table.Table, actions: table.Action[]): table.Action[] =>
  resolve(t, actions).actions;

/**
 * @returns whether an edit takes a merged cell apart, because a cell with content or a
 * part of another merged cell comes between its cells.
 */
export const cuts = (t: table.Table, actions: table.Action[]): boolean =>
  resolve(t, actions).cuts;
