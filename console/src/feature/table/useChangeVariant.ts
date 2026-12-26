// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Table } from "@synnaxlabs/pluto";

import { useConfirmChange } from "@/feature/table/useConfirmLosses";

const lossesIn = (
  { rows }: table.Table,
  cellKeys: string[],
  variant: Table.Cell.Variant,
): Table.Drop.Loss[] =>
  rows.flatMap(({ cells }, y) =>
    cells.flatMap(({ key, config }, x) => {
      if (!cellKeys.includes(key)) return [];
      const lost = Table.Cell.lossesOf(config, variant);
      return lost.length === 0 ? [] : [{ x, y, lost }];
    }),
  );

// A column that is too narrow for the new type widens.
const changeActions = (
  { rows, columns }: table.Table,
  cellKeys: string[],
  variant: Table.Cell.Variant,
): table.Action[] => {
  const minWidth = Table.Cell.REGISTRY[variant].minWidth ?? 0;
  return columns.flatMap((column, x) => {
    const cells = rows.flatMap(({ cells }) => {
      const { key, config } = cells[x];
      if (config.variant === variant || !cellKeys.includes(key)) return [];
      const next = Table.Cell.changeConfig(config, variant);
      return [table.setCell({ cell: { key, config: next } })];
    });
    if (cells.length === 0 || column.size >= minWidth) return cells;
    return [table.resizeCol({ key: column.key, size: minWidth }), ...cells];
  });
};

/**
 * @returns a function that changes cells to a type. It asks first when a cell loses
 * content, asks again if what the cells lose changes while it asks, and resolves false
 * when the user keeps the old type.
 */
export const useChangeVariant = (): ((
  cellKeys: string[],
  variant: Table.Cell.Variant,
) => Promise<boolean>) => {
  const getCurrent = Table.useGetCurrent({ key: Table.useKey() });
  const dispatch = Table.useSingleDispatch();
  const confirm = useConfirmChange();
  return async (cellKeys, variant) => {
    const read = () => {
      const current = getCurrent();
      return current == null ? [] : lossesIn(current, cellKeys, variant);
    };
    if (!(await confirm(read))) return false;
    const current = getCurrent();
    if (current == null) return false;
    const actions = changeActions(current, cellKeys, variant);
    if (actions.length > 0) dispatch(actions);
    return true;
  };
};
