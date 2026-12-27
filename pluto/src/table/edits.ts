// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import type { direction } from "@synnaxlabs/x";

import { Cell } from "@/table/cells";
import { insert, type InsertOptions } from "@/table/insert";
import { coverageOf, layoutOf, type RowLayout } from "@/table/layout";
import {
  useCells,
  useGetCurrent,
  useSetChanged,
  useSingleDispatch,
} from "@/table/queries";

const REGULAR = 400;
const BOLD = 600;

/** @returns whether the cells are one text cell, which a person can edit in place. */
export const useCanEditText = (cells: string[]): boolean => {
  const configs = useCells({ cellKeys: cells.length === 1 ? cells : [] });
  return configs.get(cells[0])?.variant === "text";
};

export interface UseEditsProps {
  selected: string[];
  onSelect: (cells: string[]) => void;
}

/** The edits of a table that its keys, its menu, and its buttons share. */
export interface UseEditsReturn {
  /** Adds columns (x) or rows (y). */
  insert: (dir: direction.Direction, options: InsertOptions) => void;
  /** Removes the columns (x) or rows (y) with the keys. */
  remove: (dir: direction.Direction, keys: string[]) => void;
  erase: (cells: string[]) => void;
  /** Selects every cell of the types in the selection. */
  selectVariant: () => void;
  /** Makes the selected text bold, or regular when all of it is bold. */
  toggleBold: () => void;
}

/** @returns the edits of the table in scope. Each reads the table as it is then. */
export const useEdits = ({ selected, onSelect }: UseEditsProps): UseEditsReturn => {
  const getCurrent = useGetCurrent();
  const dispatch = useSingleDispatch();
  const setChanged = useSetChanged();
  const cells = (): table.Cell[] =>
    getCurrent()?.rows.flatMap(({ cells }) => cells) ?? [];
  const selectedCells = (): table.Cell[] => {
    const keys = new Set(selected);
    return cells().filter(({ key }) => keys.has(key));
  };
  const layout = (): RowLayout[] => {
    const current = getCurrent();
    return current == null ? [] : layoutOf(current);
  };
  // A removal keeps the selected cells that are left. When none is, it selects the cell
  // now at the place of their top left corner, so the keys go on from there.
  const dispatchRemoval = (actions: table.Action | table.Action[]): void => {
    const { touched } = coverageOf(layout(), selected);
    dispatch(actions);
    const kept = new Set(cells().map(({ key }) => key));
    const left = selected.filter((key) => kept.has(key));
    if (touched.rows.length === 0 || left.length === selected.length) return;
    if (left.length > 0) return onSelect(left);
    const rows = layout();
    const row = rows.at(Math.min(touched.rows[0], rows.length - 1));
    const cell = row?.cells.at(Math.min(touched.columns[0], row.cells.length - 1));
    onSelect(cell == null ? [] : [cell]);
  };
  return {
    insert: (dir, options) => {
      const current = getCurrent();
      if (current != null) dispatch(insert(current, dir, options));
    },
    remove: (dir, keys) => {
      const action = dir === "y" ? table.removeRow : table.removeCol;
      dispatchRemoval(keys.map((key) => action({ key })));
    },
    erase: (cells) => {
      if (cells.length === 0) return;
      dispatchRemoval(
        table.eraseCells({ cells, template: Cell.defaultConfig("text") }),
      );
    },
    selectVariant: () => {
      const variants = new Set(selectedCells().map(({ config }) => config.variant));
      const same = cells().filter(({ config }) => variants.has(config.variant));
      onSelect(same.map(({ key }) => key));
    },
    toggleBold: () => {
      const texts = selectedCells().flatMap(({ key, config }) =>
        config.variant === "text" ? [{ key, config }] : [],
      );
      const isBold = texts.every(({ config }) => config.weight >= BOLD);
      const weight = isBold ? REGULAR : BOLD;
      const actions = setChanged(
        texts.map(({ key, config }) => ({
          key,
          base: config,
          next: { ...config, weight },
        })),
      );
      if (actions.length > 0) dispatch(actions);
    },
  };
};
