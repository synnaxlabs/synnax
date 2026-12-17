// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DisconnectedError, query, table } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { id, math } from "@synnaxlabs/x";

import { Synnax } from "@/synnax";
import { Cell } from "@/table/cells";
import { useDispatch } from "@/table/queries";
import { Scope } from "@/table/scope";

const BASE_ROW_SIZE = table.rowZ.parse({}).size;
const BASE_COL_SIZE = table.columnZ.parse({}).size;

const valueCell = (ch: channel.Key): table.Cell => ({
  key: id.create(),
  config: { ...Cell.defaultConfig("value"), channel: ch },
});

const textCell = (): table.Cell => ({
  key: id.create(),
  config: Cell.defaultConfig("text"),
});

// valueColumn returns the column of the last row's first value cell, or the first
// column.
const valueColumn = (t: table.Table): number =>
  Math.max(0, t.rows.at(-1)?.cells.findIndex((c) => c.config.variant === "value") ?? 0);

// newRow returns a row whose value cell, bound to the channel, sits in the column.
const newRow = (t: table.Table, ch: channel.Key, at: number): table.Row => {
  const last = t.rows.at(-1);
  const count = Math.max(1, t.columns.length);
  const cells = Array.from({ length: count }, (_, x) =>
    x === at ? valueCell(ch) : textCell(),
  );
  return { key: id.create(), size: last?.size ?? BASE_ROW_SIZE, cells };
};

interface Drop {
  actions: table.Action[];
  /** The keys of the cells that the drop binds. */
  bound: string[];
}

// addColumn adds a column at the end whose cells, from the top row down, are value
// cells bound to the channels. Rows are added at the end when there are more channels
// than rows.
const addColumn = (t: table.Table, keys: channel.Key[]): Drop => {
  const actions: table.Action[] = [];
  const size = t.rows.at(-1)?.size ?? BASE_ROW_SIZE;
  if (t.rows.length > 0)
    for (let y = t.rows.length; y < keys.length; y++)
      actions.push(
        table.addRow({
          index: math.MAX_UINT32,
          size,
          cells: t.columns.map(textCell),
        }),
      );
  const count = Math.max(t.rows.length, keys.length);
  const cells = Array.from({ length: count }, (_, y) =>
    y < keys.length ? valueCell(keys[y]) : textCell(),
  );
  actions.push(
    table.addCol({
      index: math.MAX_UINT32,
      size: t.columns.at(-1)?.size ?? BASE_COL_SIZE,
      cells,
    }),
  );
  return { actions, bound: cells.slice(0, keys.length).map((c) => c.key) };
};

/** Where a drop outside the cells goes: new rows, or a new column. */
export type DropArea = "rows" | "column";

/** The cell under a drop, or the area outside the cells that it goes to. */
export type DropTarget = { cell: string } | DropArea;

/**
 * Drops channels on the table. On a cell, the first channel binds it, and a text cell
 * becomes a value cell. Each other channel adds a row at the end with a value cell
 * bound to it, in the column of the bound cell or else of the last row's first value
 * cell. On the column area, the channels fill a new column at the end from the top
 * row down. The drop is one undo step, and it selects the cells it binds.
 */
export type DropChannels = (keys: channel.Key[], target: DropTarget) => void;

export interface UseDropChannelsParams {
  /** Called with the keys of the cells that a drop binds. */
  onSelectionChange?: (keys: string[]) => void;
}

/** @returns a function that drops channels on the table in scope. */
export const useDropChannels = ({
  onSelectionChange,
}: UseDropChannelsParams): DropChannels => {
  const key = Scope.use();
  const client = Synnax.use();
  const { dispatch } = useDispatch();
  const handleError = Status.useErrorHandler();
  return (keys, target) =>
    handleError(async () => {
      if (client == null)
        throw new DisconnectedError("Cannot drop channels: no Core connected.");
      const t = client.tables.watch(key).getCached();
      if (!query.isLive(t) || keys.length === 0) return;
      if (target === "column") {
        const { actions, bound } = addColumn(t, keys);
        dispatch({ key, actions });
        onSelectionChange?.(bound);
        return;
      }
      const cell = target === "rows" ? undefined : target.cell;
      const row = t.rows.find((r) => r.cells.some((c) => c.key === cell));
      const base = row?.cells.find((c) => c.key === cell)?.config;
      const actions: table.Action[] = [];
      const selected: string[] = [];
      let column = valueColumn(t);
      if (row != null && cell != null && base != null) {
        if (base.variant === "value") {
          const next = { ...base, channel: keys[0] };
          actions.push(...table.setChanged({ row: row.key, key: cell, base, next }));
        } else {
          const config = { ...Cell.changeVariant(base, "value"), channel: keys[0] };
          actions.push(table.setCell({ cell: { key: cell, config } }));
        }
        selected.push(cell);
        column = row.cells.findIndex((c) => c.key === cell);
      }
      for (const ch of selected.length > 0 ? keys.slice(1) : keys) {
        const { key: rowKey, size, cells } = newRow(t, ch, column);
        actions.push(
          table.addRow({ index: math.MAX_UINT32, key: rowKey, size, cells }),
        );
        selected.push(
          ...cells.filter((c) => c.config.variant === "value").map((c) => c.key),
        );
      }
      dispatch({ key, actions });
      onSelectionChange?.(selected);
    }, "Failed to drop channels");
};
