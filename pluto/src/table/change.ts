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
import { useSingleDispatch } from "@/table/dispatch";
import { Merge } from "@/table/merge";
import { useRead } from "@/table/queries";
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

/** A pasted list in which each line names one channel. */
export interface NameList {
  /** How many channels it names. */
  count: number;
  /** @returns the content that cells lose when the list goes in as channels. */
  read: () => Loss[];
}

/**
 * Asks whether a pasted list of names goes in as channels or as text.
 * @returns the answer, or null when the person cancels the paste.
 */
export type ChooseList = (list: NameList) => Promise<"channels" | "text" | null>;

interface Placed extends xy.XY, Pick<table.Cell, "key" | "config"> {}

// find returns the cells that show.
const find = (t: table.Table, cellKeys: string[]): Placed[] => {
  const keys = new Set(Merge.shownOf(Merge.mergesOf(t), cellKeys));
  return t.rows.flatMap(({ cells }, y) =>
    cells.flatMap(({ key, config }, x) =>
      keys.has(key) ? [{ x, y, key, config }] : [],
    ),
  );
};

const lossesIn = (
  current: table.Table,
  cellKeys: string[],
  variant: Cell.Variant,
): Loss[] =>
  find(current, cellKeys)
    .map(({ x, y, config }) => ({ x, y, lost: Cell.lossesOf(config, variant) }))
    .filter(({ lost }) => lost.length > 0);

// A column that is too narrow for the new type widens.
const changeActions = (
  current: table.Table,
  cellKeys: string[],
  variant: Cell.Variant,
): table.Action[] => {
  const changed = find(current, cellKeys)
    .filter(({ config }) => config.variant !== variant)
    .map((cell) => ({ ...cell, config: Cell.changeConfig(cell.config, variant) }));
  const { columns } = current;
  const merges = Merge.mergesOf(current);
  return [
    ...widen(
      columns,
      changed.map(({ key, x, config }) =>
        Merge.needOf(merges, columns, key, { x, width: Cell.minWidthOf(config) }),
      ),
    ),
    ...changed.map(({ key, config }) => table.setCell({ cell: { key, config } })),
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
  const getCurrent = useRead();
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
