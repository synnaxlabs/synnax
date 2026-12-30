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
import type { RefObject } from "react";

import type { Indices, RowLayout } from "@/table/layout";
import { steps, useDirection, type UseDirectionReturn } from "@/table/move/move";
import { useSingleDispatch } from "@/table/queries";
import { keysAt, type Sized } from "@/table/sizing";

export interface UseProps {
  rows: RowLayout[];
  columns: Sized[];
  /** The rows and columns that are selected whole. */
  selected: Indices;
  /** The table element. */
  ref: RefObject<HTMLElement | null>;
  /** The size of the first columns and rows that stay in view, in px. */
  frozen: xy.XY;
  /** Receives the cells that a move carried. */
  onSelect: (cells: string[]) => void;
}

/** Drives the moves of the rows and the columns of the table in scope. */
export const use = ({
  rows,
  columns,
  selected,
  ref,
  frozen,
  onSelect,
}: UseProps): Record<"rows" | "columns", UseDirectionReturn> => {
  const dispatch = useSingleDispatch();
  // Cell keys travel with their row or column, so the keys read before the dispatch
  // name the cells at their new position.
  const finish = (cells: string[], actions: table.Action[]): void => {
    if (actions.length > 0) dispatch(actions);
    onSelect(cells);
  };
  return {
    rows: useDirection({
      direction: "y",
      items: rows,
      selected: keysAt(rows, selected.rows),
      ref,
      frozen,
      onMove: (move) =>
        finish(
          move.indices.flatMap((y) => rows[y].cells),
          steps(move).map(({ from, to }) => table.moveRow({ key: rows[from].key, to })),
        ),
    }),
    columns: useDirection({
      direction: "x",
      items: columns,
      selected: keysAt(columns, selected.columns),
      ref,
      frozen,
      onMove: (move) =>
        finish(
          rows.flatMap(({ cells }) => move.indices.map((x) => cells[x])),
          steps(move).map(({ from, to }) =>
            table.moveCol({ key: columns[from].key, to }),
          ),
        ),
    }),
  };
};

const NONE: string[] = [];

/** @returns the cells that moves of rows and columns slide out of place. */
export const displaced = (
  rows: RowLayout[],
  byRow: number[] | undefined,
  byColumn: number[] | undefined,
): string[] => {
  // One array for no move, so a resize does not check the table's state twice a frame.
  if (byRow == null && byColumn == null) return NONE;
  return rows.flatMap(({ cells }, y) =>
    cells.filter((_, x) => (byRow?.[y] ?? 0) !== 0 || (byColumn?.[x] ?? 0) !== 0),
  );
};
