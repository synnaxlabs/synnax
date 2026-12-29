// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { location } from "@synnaxlabs/x";

import { Cell } from "@/table/cells";
import { setCellAlign } from "@/table/format";
import {
  type CellsParams,
  useCells,
  useFormats,
  useSingleDispatch,
} from "@/table/queries";
import { Scope } from "@/table/scope";

export interface UseAlignReturn {
  /** Where each cell shows its content. A control has no place. */
  places: location.XY[];
  /**
   * Moves the content of the cells along one axis or both, as one edit. Each cell keeps
   * its place on an axis that the change leaves out.
   */
  align: (change: Partial<location.XY>) => void;
}

const useAlignBase = ({ key, cellKeys }: CellsParams): UseAlignReturn => {
  const rows = useFormats({ key });
  const configs = useCells({ key, cellKeys });
  const dispatch = useSingleDispatch({ key });
  const cells = rows.flatMap(({ key: row, cells }) =>
    cells.flatMap((cell) => {
      const config = configs.get(cell.key);
      if (config == null || !Cell.REGISTRY[config.variant].alignable) return [];
      return [{ row, cell, place: cell.align ?? Cell.defaultPlace(config) }];
    }),
  );
  return {
    places: cells.map(({ place }) => place),
    align: (change) => {
      const actions = cells.flatMap(({ row, cell, place }) =>
        setCellAlign(row, cell, { ...place, ...change }),
      );
      if (actions.length > 0) dispatch(actions);
    },
  };
};

/** Aligns the content of cells of the table in scope. */
export const useAlign = Scope.bindHook(useAlignBase);
