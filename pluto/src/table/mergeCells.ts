// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Cell } from "@/table/cells";
import type { ConfirmLosses } from "@/table/change";
import { useSingleDispatch } from "@/table/dispatch";
import { Merge } from "@/table/merge";
import { type CellsParams, useRead, useRows } from "@/table/queries";
import { Scope } from "@/table/scope";

export interface UseMergeCellsParams extends CellsParams {
  /** Asks before more than one cell with content merge, as only one keeps it. */
  confirm: ConfirmLosses;
}

export interface UseMergeCellsReturn {
  /** Whether the cells can become one cell. */
  canMerge: boolean;
  /** Whether one of the cells can go back to a cell of its own. */
  canUnmerge: boolean;
  merge: () => Promise<void>;
  unmerge: () => void;
}

const useMergeCellsBase = ({
  key,
  cellKeys,
  confirm,
}: UseMergeCellsParams): UseMergeCellsReturn => {
  const rows = useRows({ key });
  const marks = Merge.useMarks({ key });
  const getCurrent = useRead({ key });
  const dispatch = useSingleDispatch({ key });
  return {
    canMerge: Merge.mergeableOf(rows, Merge.construct(marks), cellKeys) != null,
    canUnmerge: Merge.canUnmerge(marks, cellKeys),
    merge: async () => {
      const isKept = await confirm(() => {
        const current = getCurrent();
        if (current == null) return [];
        return Merge.lostIn(current, cellKeys).map(({ x, y, cell }) => ({
          x,
          y,
          lost: Cell.contentOf(cell.config),
        }));
      });
      const current = getCurrent();
      if (!isKept || current == null) return;
      const actions = Merge.merge(current, cellKeys);
      if (actions.length > 0) dispatch(actions);
    },
    unmerge: () => {
      const current = getCurrent();
      if (current == null) return;
      const actions = Merge.unmerge(current, cellKeys);
      if (actions.length > 0) dispatch(actions);
    },
  };
};

/** Merges cells of the table in scope, and takes merged cells apart. */
export const useMergeCells = Scope.bindHook(useMergeCellsBase);
