// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, map, patch, record } from "@synnaxlabs/x";
import type { Draft } from "immer";

import { actions } from "@/actions";
import {
  type Action,
  addCol,
  type AddColPayload,
  addRow,
  type AddRowPayload,
  createReduceAll,
  type HandlerResult,
  type Handlers,
  moveCol,
  moveRow,
  removeCol,
  removeRow,
  resizeCol,
  resizeRow,
  set,
  setCell,
} from "@/table/actions.gen";
import {
  type Cell,
  type CellConfig,
  cellConfigZ,
  cellZ,
  type Row,
  type Table,
  tableZ,
} from "@/table/types.gen";

/** The least size in px of a row or a column. */
export const MIN_CELL_DIM = 32;

// deriveKey returns the index-th key derived from base. Both reducers run the same
// scheme so optimistic client state agrees with the server.
const deriveKey = (base: string, index: number): string => {
  const suffix = index.toString(16).padStart(4, "0");
  if (base.length < 36) return `${base}-${suffix}`;
  return base.slice(0, 32) + suffix;
};

// move relocates the element at from to index to, shifting the elements between them by
// one.
const move = <T>(items: T[], from: number, to: number): void => {
  items.splice(to, 0, ...items.splice(from, 1));
};

// cellsAcross returns the cells of a new row or column, one for each of the columns or
// rows that it crosses. Each copy of the template is its own, as an edit to one changes
// it in place.
const cellsAcross = (
  axis: Array<{ key: string }>,
  { cells, cellTemplate }: Pick<AddRowPayload, "cells" | "cellTemplate">,
): Cell[] =>
  axis.map(
    ({ key }, i) =>
      cells[key] ?? {
        ...structuredClone(cellTemplate),
        key: deriveKey(cellTemplate.key, i),
      },
  );

// blankCell returns a cell with a new key, for an inverse to copy into a row or column
// that arrives before the undo.
const blankCell = (): Cell =>
  cellZ.parse({ key: id.create(), config: { variant: "text" } });

const ROWS_FIELD = "rows";
const CELLS_FIELD = "cells";
const CONFIG_FIELD = "config";
const CELL_FIELDS = new Set([CONFIG_FIELD, "fill_color", "borders", "align", "merge"]);

// A path into the rows goes into the config or format of one cell. The result targets
// the cell.
const applyPath = (state: Draft<Table>, action: patch.Action): HandlerResult => {
  const path = patch.pathOf(action);
  const [root, , list, key, field] = path;
  if (root !== ROWS_FIELD) return actions.applyPath(state, action, tableZ);
  if (key == null || field == null || list !== CELLS_FIELD || !CELL_FIELDS.has(field))
    throw new Error(
      "[Table] - a path into rows must go into the config or format of one cell",
    );
  const result = actions.applyPath(state, action, tableZ);
  if (result.inverse.length === 0) return result;
  return { ...result, targets: [key] };
};

const keysOf = (items: Array<{ key: string }>): string[] => items.map((i) => i.key);

// frozenAfterMove returns the key of the last frozen row or column once the one at
// index from has moved to index to, or undefined when none is left. The frozen ones are
// the first of items, up to the one with the key frozen. One that moves in among them
// joins them, and one that moves out leaves them. A key that no item has stays.
const frozenAfterMove = (
  items: Array<{ key: string }>,
  frozen: string | undefined,
  from: number,
  to: number,
): string | undefined => {
  if (frozen == null) return undefined;
  let count = record.indexOfKey(items, frozen) + 1;
  if (count === 0) return frozen;
  const wasFrozen = from < count;
  const isFrozen = to < count;
  if (wasFrozen && !isFrozen) count--;
  else if (isFrozen && !wasFrozen) count++;
  const keys = keysOf(items);
  move(keys, from, to);
  return count === 0 ? undefined : keys[count - 1];
};

const freezeRow = (key: string): Action => set({ path: ["frozen_row"], value: key });

const freezeCol = (key: string): Action => set({ path: ["frozen_column"], value: key });

interface CellPosition {
  row: number;
  col: number;
}

interface CellSearch {
  /** rows is a plain copy, because each read of a cell through a draft is slow. */
  rows: Row[];
  /** found holds the first position of each cell that the searches have read. */
  found: Map<string, CellPosition>;
  /** next is the position of the first cell that no search has read. */
  next: CellPosition;
}

// SEARCHES holds the search of each table draft, so a batch of actions reads each cell
// once. An action that adds, removes, or moves a cell deletes the search.
const SEARCHES = new WeakMap<Draft<Table>, CellSearch>();

const findCell = (state: Draft<Table>, key: string): CellPosition | undefined => {
  let search = SEARCHES.get(state);
  if (search == null) {
    const rows = actions.snapshotDraft(state.rows);
    search = { rows, found: new Map(), next: { row: 0, col: 0 } };
    SEARCHES.set(state, search);
  }
  const { rows, found, next } = search;
  const known = found.get(key);
  if (known != null) return known;
  for (let row = rows[next.row]; row != null; row = rows[next.row]) {
    for (let cell = row.cells[next.col]; cell != null; cell = row.cells[next.col]) {
      const position = { ...next };
      next.col++;
      if (!found.has(cell.key)) found.set(cell.key, position);
      if (cell.key === key) return position;
    }
    next.row++;
    next.col = 0;
  }
  return undefined;
};

// setConfig replaces the config of the cell with the key, and returns the replaced
// config. Returns undefined when no row holds the cell.
const setConfig = (
  state: Draft<Table>,
  key: string,
  config: CellConfig,
): CellConfig | undefined => {
  const position = findCell(state, key);
  if (position == null) return undefined;
  const cell = state.rows[position.row]?.cells[position.col];
  if (cell == null) return undefined;
  const prev = actions.snapshotDraft(cell.config);
  cell.config = config;
  return prev;
};

// removeRowAt removes the row at index, and returns the action that adds it back.
// Returns undefined when no row is at index.
const removeRowAt = (state: Draft<Table>, index: number): AddRowPayload | undefined => {
  const { rows, frozenRow } = state;
  const row = rows[index];
  if (row == null) return undefined;
  SEARCHES.delete(state);
  // A removed row leaves the frozen rows as one that moves past the last row does.
  state.frozenRow = frozenAfterMove(rows, frozenRow, index, rows.length);
  const { key, size, cells } = actions.snapshotDraft(row);
  state.rows.splice(index, 1);
  return {
    index,
    key,
    size,
    cells: Object.fromEntries(
      state.columns.flatMap((c, i) => {
        const cell = cells[i];
        return cell == null ? [] : [[c.key, cell]];
      }),
    ),
    cellTemplate: blankCell(),
  };
};

// removeColAt removes the column at index with its cell in each row, and returns the
// action that adds it back. Returns undefined when no column is at index.
const removeColAt = (state: Draft<Table>, index: number): AddColPayload | undefined => {
  const { columns, frozenColumn } = state;
  const column = columns[index];
  if (column == null) return undefined;
  SEARCHES.delete(state);
  state.frozenColumn = frozenAfterMove(columns, frozenColumn, index, columns.length);
  const { key, size } = column;
  columns.splice(index, 1);
  const cells = Object.fromEntries(
    state.rows.flatMap((row) => {
      const [cell] = row.cells.splice(index, 1);
      return cell == null ? [] : [[row.key, actions.snapshotDraft(cell)]];
    }),
  );
  return { index, key, size, cells, cellTemplate: blankCell() };
};

// refreeze returns the actions that bring back the frozen row and column of a table
// that a removal changed.
const refreeze = (
  state: Draft<Table>,
  { frozenRow, frozenColumn }: Pick<Table, "frozenRow" | "frozenColumn">,
): Action[] => {
  const inverse: Action[] = [];
  if (frozenRow != null && frozenRow !== state.frozenRow)
    inverse.push(freezeRow(frozenRow));
  if (frozenColumn != null && frozenColumn !== state.frozenColumn)
    inverse.push(freezeCol(frozenColumn));
  return inverse;
};

const handlers: Handlers = {
  create: (state, payload) => {
    SEARCHES.delete(state);
    Object.assign(state, payload.table);
    return { inverse: [], targets: [payload.table.key] };
  },

  addRow: (state, payload) => {
    const { key, size } = payload;
    const cells = cellsAcross(state.columns, payload);
    const index = Math.min(payload.index, state.rows.length);
    SEARCHES.delete(state);
    state.rows.splice(index, 0, { key, size: Math.max(size, MIN_CELL_DIM), cells });
    return {
      inverse: [removeRow({ key })],
      targets: [key, ...keysOf(cells), ...keysOf(state.columns)],
    };
  },

  removeRow: (state, { key }) => {
    const { frozenRow, frozenColumn } = state;
    const removed = removeRowAt(state, record.indexOfKey(state.rows, key));
    if (removed == null) return actions.NO_OP_RESULT;
    return {
      inverse: [addRow(removed), ...refreeze(state, { frozenRow, frozenColumn })],
      targets: [key, ...keysOf(Object.values(removed.cells))],
    };
  },

  addCol: (state, payload) => {
    const { key, size } = payload;
    const cells = cellsAcross(state.rows, payload);
    const index = Math.min(payload.index, state.columns.length);
    SEARCHES.delete(state);
    state.columns.splice(index, 0, { key, size: Math.max(size, MIN_CELL_DIM) });
    for (const [i, row] of state.rows.entries()) row.cells.splice(index, 0, cells[i]);
    return {
      inverse: [removeCol({ key })],
      targets: [key, ...keysOf(cells), ...keysOf(state.rows)],
    };
  },

  removeCol: (state, { key }) => {
    const { frozenRow, frozenColumn } = state;
    const removed = removeColAt(state, record.indexOfKey(state.columns, key));
    if (removed == null) return actions.NO_OP_RESULT;
    return {
      inverse: [addCol(removed), ...refreeze(state, { frozenRow, frozenColumn })],
      targets: [key, ...keysOf(Object.values(removed.cells))],
    };
  },

  resizeRow: (state, { key, size }) => {
    const row = state.rows[record.indexOfKey(state.rows, key)];
    if (row == null) return actions.NO_OP_RESULT;
    const oldSize = row.size;
    row.size = Math.max(size, MIN_CELL_DIM);
    return { inverse: [resizeRow({ key, size: oldSize })], targets: [key] };
  },

  resizeCol: (state, { key, size }) => {
    const column = state.columns[record.indexOfKey(state.columns, key)];
    if (column == null) return actions.NO_OP_RESULT;
    const oldSize = column.size;
    column.size = Math.max(size, MIN_CELL_DIM);
    return { inverse: [resizeCol({ key, size: oldSize })], targets: [key] };
  },

  moveRow: (state, { key, to }) => {
    const from = record.indexOfKey(state.rows, key);
    if (from === -1) return actions.NO_OP_RESULT;
    const { rows, frozenRow } = state;
    const clamped = Math.min(to, rows.length - 1);
    SEARCHES.delete(state);
    state.frozenRow = frozenAfterMove(rows, frozenRow, from, clamped);
    move(rows, from, clamped);
    const inverse = [moveRow({ key, to: from })];
    // The undo sets the edge only when the move back leaves another one, so it keeps a
    // freeze that someone else made after this move.
    const restored = frozenAfterMove(rows, state.frozenRow, clamped, from);
    if (frozenRow != null && restored !== frozenRow) inverse.push(freezeRow(frozenRow));
    return { inverse, targets: [key] };
  },

  moveCol: (state, { key, to }) => {
    const from = record.indexOfKey(state.columns, key);
    if (from === -1) return actions.NO_OP_RESULT;
    const { columns, frozenColumn } = state;
    const clamped = Math.min(to, columns.length - 1);
    SEARCHES.delete(state);
    state.frozenColumn = frozenAfterMove(columns, frozenColumn, from, clamped);
    move(columns, from, clamped);
    for (const row of state.rows) move(row.cells, from, clamped);
    const inverse = [moveCol({ key, to: from })];
    const restored = frozenAfterMove(columns, state.frozenColumn, clamped, from);
    if (frozenColumn != null && restored !== frozenColumn)
      inverse.push(freezeCol(frozenColumn));
    return { inverse, targets: [key] };
  },

  setCell: (state, { cell: { key, config } }) => {
    const oldConfig = setConfig(state, key, config);
    if (oldConfig == null) return actions.NO_OP_RESULT;
    return {
      inverse: [setCell({ cell: { key, config: oldConfig } })],
      targets: [key],
    };
  },

  eraseCells: (state, payload) => {
    if (payload.cells.length === 0) return actions.NO_OP_RESULT;
    const { frozenRow, frozenColumn } = state;
    const selected = new Set(payload.cells);
    const rowPosOf = new Map<string, { row: number; col: number }>();
    for (const [row, { cells }] of state.rows.entries())
      for (const [col, { key }] of cells.entries()) rowPosOf.set(key, { row, col });
    const rowTally = new Map<number, number>();
    const colTally = new Map<number, number>();
    for (const k of selected) {
      const pos = rowPosOf.get(k);
      if (pos == null) continue;
      map.increment(rowTally, pos.row);
      map.increment(colTally, pos.col);
    }
    const fullRowIdx: number[] = [];
    for (const [rowIdx, tally] of rowTally)
      if (tally === state.rows[rowIdx]?.cells.length) fullRowIdx.push(rowIdx);
    fullRowIdx.sort((a, b) => b - a);
    const fullColIdx: number[] = [];
    for (const [colIdx, tally] of colTally)
      if (tally === state.rows.length) fullColIdx.push(colIdx);
    fullColIdx.sort((a, b) => b - a);
    const inverse: Action[] = [];
    const targets: string[] = [];
    // Iterate highest-first so earlier removals don't shift later indices;
    // unshift the inverse so undo replays it in ascending order.
    for (const index of fullRowIdx) {
      const removed = removeRowAt(state, index);
      if (removed == null) continue;
      inverse.unshift(addRow(removed));
      targets.push(removed.key, ...keysOf(Object.values(removed.cells)));
    }
    for (const index of fullColIdx) {
      const removed = removeColAt(state, index);
      if (removed == null) continue;
      inverse.unshift(addCol(removed));
      targets.push(removed.key, ...keysOf(Object.values(removed.cells)));
    }
    for (const key of selected) {
      const oldConfig = setConfig(state, key, structuredClone(payload.template));
      if (oldConfig == null) continue;
      inverse.push(setCell({ cell: { key, config: oldConfig } }));
      targets.push(key);
    }
    inverse.push(...refreeze(state, { frozenRow, frozenColumn }));
    return { inverse, targets };
  },
  ...actions.createPathHandlers(applyPath),
};

export const reduceAll = createReduceAll(handlers);

export interface SetChangedArgs {
  /** The key of the row that holds the cell. */
  row: string;
  /** The key of the cell. */
  key: string;
  base: CellConfig;
  next: CellConfig;
}

/**
 * Writes only the fields of a cell's config that differ between base and next, so a
 * concurrent edit to another field of the cell survives.
 * @returns the actions to dispatch, with none when nothing differs.
 */
export const setChanged = ({ row, key, base, next }: SetChangedArgs): Action[] =>
  patch
    .diff(cellConfigZ, base, next)
    .map((a) => patch.prefix(a, [ROWS_FIELD, row, CELLS_FIELD, key, CONFIG_FIELD]));

/**
 * Converts a path action from the camelCase form of the cached table into the
 * snake_case form that the Core stores. Other actions keep their form.
 */
export const encode = (state: Table, action: Action): Action => {
  switch (action.type) {
    case "set":
    case "remove":
    case "insert":
    case "move":
      return patch.camelToSnake(action, { schema: tableZ, data: state });
    default:
      return action;
  }
};

export const createOf = (action: Action) =>
  action.type === "create" ? action.create.table : undefined;

// editedCellOf returns the key of the cell whose field the action writes.
const editedCellOf = (action: Action): string | undefined => {
  if (action.type !== "set" && action.type !== "remove") return undefined;
  const [root, , , cell] = patch.pathOf(action);
  return root === ROWS_FIELD ? cell : undefined;
};

// kindOf classifies an action batch for the undoable store's per-kind coalesce window.
// Continuous resize gestures (a stream of resize_row or resize_col actions) collapse
// into a single undo step; successive edits to the fields of one cell coalesce, so
// typing inside one cell collapses to one undo step but switching cells starts a fresh
// entry; everything else, such as a paste that replaces a cell, is treated as a
// discrete user action.
export const kindOf = (actions: Action[]): string => {
  const [first] = actions;
  if (first == null) return "default";
  if (actions.every((a) => a.type === "resize_row" || a.type === "resize_col"))
    return "resize";
  const cell = editedCellOf(first);
  if (cell != null && actions.every((a) => editedCellOf(a) === cell))
    return `edit_cell:${cell}`;
  if (actions.length === 1) return first.type;
  return "transaction";
};
