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

import { Synnax } from "@/synnax";
import { Cell } from "@/table/cells";
import { addCols, addRows } from "@/table/insert";
import { useDispatch } from "@/table/queries";
import { Scope } from "@/table/scope";

const readout = (ch: channel.Key): table.CellConfig => ({
  ...Cell.defaultConfig("readout"),
  channel: ch,
});

const text = (): table.CellConfig => Cell.defaultConfig("text");

// readoutColumn returns the column of the last row's first readout, or the first
// column.
const readoutColumn = (t: table.Table): number =>
  Math.max(
    0,
    t.rows.at(-1)?.cells.findIndex((c) => c.config.variant === "readout") ?? 0,
  );

interface Drop {
  actions: table.Action[];
  /** The keys of the cells that the drop binds. */
  bound: string[];
}

// addBoundRows adds a row at the end for each channel, with a readout bound to it in
// the column.
const addBoundRows = (t: table.Table, keys: channel.Key[], column: number): Drop => {
  if (keys.length === 0) return { actions: [], bound: [] };
  const actions = addRows(t, {
    count: keys.length,
    configOf: (i, x) => (x === column ? readout(keys[i]) : text()),
  });
  const { rows } = table.reduceAll(t, actions).next;
  return { actions, bound: rows.slice(t.rows.length).map((r) => r.cells[column].key) };
};

// addBoundColumn adds a column at the end whose cells, from the top row down, are
// readouts bound to the channels. Rows are added at the end when there are more
// channels than rows.
const addBoundColumn = (t: table.Table, keys: channel.Key[]): Drop => {
  const missing = keys.length - t.rows.length;
  const rowActions = missing > 0 ? addRows(t, { count: missing, configOf: text }) : [];
  const grown = table.reduceAll(t, rowActions).next;
  const colActions = addCols(grown, {
    configOf: (_, y) => (y < keys.length ? readout(keys[y]) : text()),
  });
  const { rows } = table.reduceAll(grown, colActions).next;
  return {
    actions: [...rowActions, ...colActions],
    bound: rows.slice(0, keys.length).map((r) => r.cells[t.columns.length].key),
  };
};

/** Where a drop outside the cells goes: new rows, or a new column. */
export type DropArea = "rows" | "column";

/** The cell under a drop, or the area outside the cells that it goes to. */
export type DropTarget = { cell: string } | DropArea;

/**
 * Drops channels on the table. On a cell, {@link Cell.dropChannel} binds the first
 * channel, and a cell that cannot take one ignores the drop. Each other channel adds a
 * row at the end with a readout bound to it, in the column of the bound cell or else of
 * the last row's first readout. On the column area, the channels fill a new column at
 * the end from the top row down. A new row or column takes the format of the last one.
 * The drop is one undo step, and it selects the cells it binds.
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
      // A table with no columns has no cell to bind in a new row.
      if (target === "column" || t.columns.length === 0) {
        const { actions, bound } = addBoundColumn(t, keys);
        dispatch({ key, actions });
        onSelectionChange?.(bound);
        return;
      }
      const cell = target === "rows" ? undefined : target.cell;
      const row = t.rows.find((r) => r.cells.some((c) => c.key === cell));
      const base = row?.cells.find((c) => c.key === cell)?.config;
      const actions: table.Action[] = [];
      const selected: string[] = [];
      let column = readoutColumn(t);
      if (row != null && cell != null && base != null) {
        const next = Cell.dropChannel(base, keys[0]);
        if (next == null) return;
        if (next.variant === base.variant)
          actions.push(...table.setChanged({ row: row.key, key: cell, base, next }));
        else actions.push(table.setCell({ cell: { key: cell, config: next } }));
        selected.push(cell);
        column = row.cells.findIndex((c) => c.key === cell);
      }
      const rest = selected.length > 0 ? keys.slice(1) : keys;
      const added = addBoundRows(t, rest, column);
      actions.push(...added.actions);
      selected.push(...added.bound);
      dispatch({ key, actions });
      onSelectionChange?.(selected);
    }, "Failed to drop channels");
};
