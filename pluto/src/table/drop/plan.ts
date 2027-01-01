// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import type { xy } from "@synnaxlabs/x";

import type { Channel } from "@/channel";
import { after } from "@/table/after";
import { Cell } from "@/table/cells";
import { bindEntry, variantOf } from "@/table/drop/bind";
import { growTo } from "@/table/insert";
import { blockOf, findCellPosition, layoutOf } from "@/table/layout";
import { Merge } from "@/table/merge";
import { type Need, widen } from "@/table/sizing";

/** A cell that a drop changes. */
export interface PlannedCell extends xy.XY {
  key: string;
  /** What the preview of the drop writes in the cell. */
  label: string;
  /** The words for the content that the cell loses. */
  lost: string[];
}

/** What a drop does to a table. */
export interface Plan {
  actions: table.Action[];
  /** The table with the new rows, columns, and widths, before any cell is filled. */
  grown: table.Table;
  cells: PlannedCell[];
}

export interface PlanOptions {
  /** The cell under the pointer. With none, the drop adds rows at the end. */
  target: string | null;
  selected: string[];
  /**
   * @returns the width in px that a column needs to show the text of a cell. Without
   * it, no column widens for a name.
   */
  widthOf?: (config: Cell.ConfigOf<"text">) => number;
}

const isEmptyRow = ({ cells }: table.Row): boolean =>
  cells.every(({ config }) => Cell.isEmpty(config));

// The first cell to fill, and whether the rest go to the right of it or down.
interface Start extends xy.XY {
  right: boolean;
}

const startOf = (
  t: table.Table,
  count: number,
  { target: pointed, selected }: PlanOptions,
): Start => {
  const { rows } = t;
  const layout = layoutOf(t);
  const merges = Merge.mergesOf(t);
  const target = pointed == null ? null : Merge.firstOf(merges, pointed);
  const at = target == null ? null : findCellPosition(layout, target);
  if (target == null || at == null)
    // A new table has empty rows, which take the channels before any new row.
    return { x: 0, y: rows.every(isEmptyRow) ? 0 : rows.length, right: false };
  const shown = Merge.shownOf(merges, selected);
  const block =
    count > 1 && shown.length > 1 && selected.includes(target)
      ? blockOf(layout, selected)
      : null;
  if (block == null) return { ...at, right: false };
  const right = shown.every(
    (key) => findCellPosition(layout, key)?.y === block.start.y,
  );
  return { ...block.start, right };
};

// placesFrom returns the cells for a number of entries. A merged cell takes one entry,
// so the cells that it covers take none.
const placesFrom = (t: table.Table, { x, y, right }: Start, count: number): xy.XY[] => {
  const merges = Merge.mergesOf(t);
  const places: xy.XY[] = [];
  for (let i = 0; places.length < count; i++) {
    const at = right ? { x: x + i, y } : { x, y: y + i };
    const cell = t.rows[at.y]?.cells[at.x];
    if (cell == null || !Merge.isCovered(merges, cell.key)) places.push(at);
  }
  return places;
};

/**
 * @returns what a drop of the entries does to a table. It fills one cell for each, down
 * from the cell under the pointer, and adds the rows it needs at the end. A null entry
 * leaves its cell as it is, and a merged cell takes one entry. Several entries on a
 * selected block of two or more shown cells start at its first cell, and go to the
 * right when the shown cells are in one row. In an empty row, the first column takes
 * the name. A new cell takes the type that its channel makes and the look of the one
 * beside it, without its units, redline, and enumeration. A column widens for a name,
 * or for a new cell type, that needs the room.
 */
export const planOf = (
  t: table.Table,
  entries: (Channel.DropEntry | null)[],
  options: PlanOptions,
): Plan => {
  const start = startOf(t, entries.length, options);
  const merges = Merge.mergesOf(t);
  // Whether the first cell of a row takes the name of the channel beside it.
  const takesName = (row: table.Row): boolean =>
    !start.right &&
    row.cells.length > 1 &&
    row.cells[0].config.variant === "text" &&
    !Merge.isCovered(merges, row.cells[0].key) &&
    isEmptyRow(row);
  const first = growTo(t, entries.length > 0 ? start.y + 1 : 0, start.x + 1);
  if (start.x === 0 && entries.length > 0) {
    const row = first.grown.rows[start.y];
    // A merged cell can cover the second cell, which then takes no channel.
    if (takesName(row) && !Merge.isCovered(merges, row.cells[1].key)) start.x = 1;
  }
  const places = placesFrom(first.grown, start, entries.length);
  const last = places.at(-1) ?? { x: 0, y: -1 };
  const rest = growTo(first.grown, last.y + 1, last.x + 1);
  const { grown } = rest;
  const { rows, columns } = grown;

  const cells: PlannedCell[] = [];
  const needs: Need[] = [];
  const changes: table.Action[] = [];
  const set = (
    at: xy.XY,
    config: Cell.Config,
    width: number,
    { label, lost }: Pick<PlannedCell, "label" | "lost">,
  ): void => {
    const { key } = rows[at.y].cells[at.x];
    changes.push(table.setCell({ cell: { key, config } }));
    cells.push({ ...at, key, label, lost });
    needs.push(Merge.needOf(merges, columns, key, { x: at.x, width }));
  };
  for (const [i, entry] of entries.entries()) {
    if (entry == null) continue;
    const at = places[i];
    const row = rows[at.y];
    const isNew = at.y >= t.rows.length || at.x >= t.columns.length;
    const { config: old } = row.cells[at.x];
    const base = isNew ? Cell.changeConfig(old, variantOf(entry)) : old;
    const { config, lost } = bindEntry(base, entry);
    const { name } = Cell.REGISTRY[config.variant];
    const [{ config: first }] = row.cells;
    const isNamed = at.x > 0 && first.variant === "text" && takesName(row);
    set(at, config, config.variant === old.variant ? 0 : Cell.minWidthOf(config), {
      label: isNamed ? name : entry.name,
      lost: isNew ? [] : lost,
    });
    if (!isNamed) continue;
    const named = { ...first, value: entry.name };
    set({ x: 0, y: at.y }, named, options.widthOf?.(named) ?? 0, {
      label: entry.name,
      lost: [],
    });
  }
  const resizes = widen(columns, needs);
  return {
    actions: [...first.actions, ...rest.actions, ...changes, ...resizes],
    grown: after(grown, resizes),
    cells,
  };
};
