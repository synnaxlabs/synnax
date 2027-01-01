// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import type { direction } from "@synnaxlabs/x";

import { useDispatch } from "@/table/dispatch";
import { useFit } from "@/table/fit";
import type { Indicator } from "@/table/indicator";
import { coverageOf, type RowLayout } from "@/table/layout";
import { Scope } from "@/table/scope";
import { grow, keysAt, type Sized } from "@/table/sizing";

export interface UseResizeProps {
  rows: RowLayout[];
  columns: Sized[];
  selected: string[];
}

export interface UseResizeReturn {
  /** Starts a drag of the edge of a row. */
  startRow: (key: string) => Indicator.Resize;
  /** Starts a drag of the edge of a column. */
  startColumn: (key: string) => Indicator.Resize;
  /** Fits a column to its content. */
  fitColumn: (key: string) => void;
}

/**
 * Drives the sizes of rows and columns from their edges. The edge of one of several
 * selected rows or columns acts on all of them.
 */
export const useResize = (props: UseResizeProps): UseResizeReturn => {
  const key = Scope.use();
  const { dispatch, beginTransaction } = useDispatch();
  const fit = useFit();
  // Each handler reads the table at the press, so a new selection makes no new handler.
  const propsRef = useSyncedRef(props);

  const groupOf = (dir: direction.Direction, itemKey: string): Sized[] => {
    const { rows, columns, selected } = propsRef.current;
    const { whole } = coverageOf(rows, selected);
    const [items, indices] =
      dir === "y" ? [rows, whole.rows] : [columns, whole.columns];
    const keys = keysAt(items, indices);
    const group = keys.includes(itemKey) ? keys : [itemKey];
    return items.filter(({ key }) => group.includes(key));
  };

  // The transaction only shows the sizes. A release sends the last ones as one undo
  // step, and a cancel leaves no step.
  const start = (dir: direction.Direction, itemKey: string): Indicator.Resize => {
    const group = groupOf(dir, itemKey);
    const resize = dir === "y" ? table.resizeRow : table.resizeCol;
    const tx = beginTransaction({ key });
    let last: table.Action[] = [];
    return {
      show: (by) => {
        last = grow(group, by).map(resize);
        tx.add(last);
      },
      commit: () => {
        tx.abort();
        if (last.length > 0) dispatch({ key, actions: last });
      },
      cancel: tx.abort,
    };
  };

  return {
    startRow: (itemKey) => start("y", itemKey),
    startColumn: (itemKey) => start("x", itemKey),
    fitColumn: (itemKey) => fit(groupOf("x", itemKey).map(({ key }) => key)),
  };
};
