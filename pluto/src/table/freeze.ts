// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, type direction, record, type xy } from "@synnaxlabs/x";

import { useSingleDispatch } from "@/table/dispatch";
import { setFrozen } from "@/table/format";
import { createSelector, type KeyParams, useColumns, useRows } from "@/table/queries";
import { Scope } from "@/table/scope";

// The keys of the last column and the last row that stay in view.
const useLast = createSelector(
  ({ frozenRow, frozenColumn }) => ({ x: frozenColumn, y: frozenRow }),
  deep.equal,
);

export interface UseFreezeReturn {
  /** How many of the first columns (x) and rows (y) stay in view. */
  count: xy.XY;
  /** The most columns and rows that can stay in view: all but one. */
  most: xy.XY;
  /**
   * Keeps the first columns (x) or rows (y) in view. Zero lets all of them scroll.
   */
  freeze: (dir: direction.Direction, count: number) => void;
}

const useFreezeBase = ({ key }: KeyParams): UseFreezeReturn => {
  const rows = useRows({ key });
  const columns = useColumns({ key });
  const last = useLast({ key });
  const dispatch = useSingleDispatch({ key });
  return {
    count: {
      x: last.x == null ? 0 : record.indexOfKey(columns, last.x) + 1,
      y: last.y == null ? 0 : record.indexOfKey(rows, last.y) + 1,
    },
    most: { x: Math.max(columns.length - 1, 0), y: Math.max(rows.length - 1, 0) },
    freeze: (dir, count) =>
      dispatch(setFrozen(dir, (dir === "x" ? columns : rows)[count - 1]?.key)),
  };
};

/** Keeps the first rows and columns of the table in scope in view. */
export const useFreeze = Scope.bindHook(useFreezeBase);
