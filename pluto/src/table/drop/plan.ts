// Copyright 2026 Synnax Labs, Inc.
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
import { Cell } from "@/table/cells";
import { bindEntry, variantOf } from "@/table/drop/bind";
import { growTo } from "@/table/insert";
import { blockOf, findCellPosition, layoutOf } from "@/table/layout";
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
  { target, selected }: PlanOptions,
): Start => {
  const { rows } = t;
  const layout = layoutOf(t);
  const at = target == null ? null : findCellPosition(layout, target);
  if (target == null || at == null)
    // A new table has empty rows, which take the channels before any new row.
    return { x: 0, y: rows.every(isEmptyRow) ? 0 : rows.length, right: false };
  const block =
    count > 1 && selected.length > 1 && selected.includes(target)
      ? blockOf(layout, selected)
      : null;
  if (block == null) return { ...at, right: false };
  return { ...block.start, right: block.start.y === block.end.y };
};

/**
 * @returns what a drop of the entries does to a table. It fills one cell for each, down
 * from the cell under the pointer, and adds the rows it needs at the end. A null entry
 * leaves its cell as it is. Several
 * entries on a selected block start at its first cell, and go to the right when the
 * block is one row. In an empty row, the first column takes the name. A new cell takes
 * the type that its channel makes and the look of the one beside it, without its units,
 * redline, and enumeration. A column widens for a name, or for a new cell type, that
 * needs the room.
 */
export const planOf = (
  t: table.Table,
  entries: (Channel.DropEntry | null)[],
  options: PlanOptions,
): Plan => {
  const { x: startX, y, right } = startOf(t, entries.length, options);
  const { actions: added, grown } = growTo(
    t,
    right ? y + 1 : y + entries.length,
    right ? startX + entries.length : startX + 1,
  );
  const { rows, columns } = grown;

  // Whether the first cell of a row takes the name of the channel beside it.
  const takesName = (row: table.Row): boolean =>
    !right &&
    columns.length > 1 &&
    row.cells[0].config.variant === "text" &&
    isEmptyRow(row);
  const x = startX === 0 && entries.length > 0 && takesName(rows[y]) ? 1 : startX;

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
    needs.push({ x: at.x, width });
  };
  entries.forEach((entry, i) => {
    if (entry == null) return;
    const at = right ? { x: x + i, y } : { x, y: y + i };
    const row = rows[at.y];
    const isNew = at.y >= t.rows.length || at.x >= t.columns.length;
    const { config: old } = row.cells[at.x];
    const base = isNew ? Cell.changeConfig(old, variantOf(entry)) : old;
    const { config, lost } = bindEntry(base, entry);
    const { minWidth = 0, name } = Cell.REGISTRY[config.variant];
    const [{ config: first }] = row.cells;
    const isNamed = at.x > 0 && first.variant === "text" && takesName(row);
    set(at, config, config.variant === old.variant ? 0 : minWidth, {
      label: isNamed ? name : entry.name,
      lost: isNew ? [] : lost,
    });
    if (!isNamed) return;
    const named = { ...first, value: entry.name };
    set({ x: 0, y: at.y }, named, options.widthOf?.(named) ?? 0, {
      label: entry.name,
      lost: [],
    });
  });
  const resizes = widen(columns, needs);
  return {
    actions: [...added, ...changes, ...resizes],
    grown: table.reduceAll(grown, resizes).next,
    cells,
  };
};
