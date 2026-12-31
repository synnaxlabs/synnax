// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { direction, xy } from "@synnaxlabs/x";
import type { RefObject } from "react";

import { useSingleDispatch } from "@/table/dispatch";
import type { Indices, RowLayout } from "@/table/layout";
import { Merge } from "@/table/merge";
import {
  actionsOf,
  type Landing,
  landingOf,
  type Plan,
  useDirection,
  type UseDirectionReturn,
} from "@/table/move/move";
import { useRead } from "@/table/queries";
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
  const getCurrent = useRead();
  const dispatch = useSingleDispatch();
  // Cell keys travel with their row or column, so the keys read before the dispatch
  // name the cells at their new position.
  const finish = (cells: string[], dir: direction.Direction, move: Plan): void => {
    dispatch(actionsOf({ rows, columns }, dir, move));
    onSelect(cells);
  };
  const landIn = (dir: direction.Direction, move: Plan): Landing => {
    const current = getCurrent();
    return current == null ? move : landingOf(current, dir, move);
  };
  return {
    rows: useDirection({
      direction: "y",
      items: rows,
      selected: keysAt(rows, selected.rows),
      ref,
      frozen,
      land: (move) => landIn("y", move),
      onMove: (move) =>
        finish(
          move.indices.flatMap((y) => rows[y].cells),
          "y",
          move,
        ),
    }),
    columns: useDirection({
      direction: "x",
      items: columns,
      selected: keysAt(columns, selected.columns),
      ref,
      frozen,
      land: (move) => landIn("x", move),
      onMove: (move) =>
        finish(
          rows.flatMap(({ cells }) => move.indices.map((x) => cells[x])),
          "x",
          move,
        ),
    }),
  };
};

const NONE: string[] = [];

/**
 * @returns the cells that moves of rows and columns slide out of place, with all of
 * each merged cell that holds one of them.
 */
export const displaced = (
  rows: RowLayout[],
  merges: Merge.Merges,
  byRow: number[] | undefined,
  byColumn: number[] | undefined,
): string[] => {
  // One array for no move, so a resize does not check the table's state twice a frame.
  if (byRow == null && byColumn == null) return NONE;
  const cells = rows.flatMap(({ cells }, y) =>
    cells.filter((_, x) => (byRow?.[y] ?? 0) !== 0 || (byColumn?.[x] ?? 0) !== 0),
  );
  return Merge.allOf(merges, cells);
};
