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

import { Cell } from "@/table/cells";
import { useGetCurrent, useSingleDispatch } from "@/table/queries";
import { Scope } from "@/table/scope";
import { widen } from "@/table/sizing";

/** The place of a cell, and the words for the content that it loses. */
export interface Loss extends xy.XY {
  lost: string[];
}

/**
 * Asks whether cells can lose content. It reads the losses again after the answer,
 * because the table can change while it asks.
 * @returns whether they can, which is true when no cell loses any.
 */
export type ConfirmLosses = (read: () => Loss[]) => Promise<boolean>;

const lossesIn = (
  { rows }: table.Table,
  cellKeys: string[],
  variant: Cell.Variant,
): Loss[] =>
  rows.flatMap(({ cells }, y) =>
    cells.flatMap(({ key, config }, x) => {
      if (!cellKeys.includes(key)) return [];
      const lost = Cell.lossesOf(config, variant);
      return lost.length === 0 ? [] : [{ x, y, lost }];
    }),
  );

// A column that is too narrow for the new type widens.
const changeActions = (
  { rows, columns }: table.Table,
  cellKeys: string[],
  variant: Cell.Variant,
): table.Action[] => {
  const changed = rows.flatMap(({ cells }) =>
    cells.flatMap(({ key, config }, x) =>
      config.variant === variant || !cellKeys.includes(key) ? [] : [{ x, key, config }],
    ),
  );
  const { minWidth = 0 } = Cell.REGISTRY[variant];
  return [
    ...widen(
      columns,
      changed.map(({ x }) => ({ x, width: minWidth })),
    ),
    ...changed.map(({ key, config }) =>
      table.setCell({ cell: { key, config: Cell.changeConfig(config, variant) } }),
    ),
  ];
};

export interface UseChangeVariantParams {
  confirm: ConfirmLosses;
}

/**
 * @returns a function that changes cells of the table in scope to a type, in one undo
 * step. It resolves false when the user keeps the old type.
 */
export const useChangeVariant = ({
  confirm,
}: UseChangeVariantParams): ((
  cellKeys: string[],
  variant: Cell.Variant,
) => Promise<boolean>) => {
  const getCurrent = useGetCurrent({ key: Scope.use() });
  const dispatch = useSingleDispatch();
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
