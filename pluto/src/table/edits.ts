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
import { useSingleDispatch } from "@/table/dispatch";
import { insert, type InsertOptions } from "@/table/insert";
import { Merge } from "@/table/merge";
import { useCells, useRead, useSetChanged } from "@/table/queries";
import { Text } from "@/text";

const REGULAR = 400;
const BOLD = 600;

/** @returns whether the cells are one text cell, which a person can edit in place. */
export const useCanEditText = (cells: string[]): boolean => {
  const shown = Merge.useShown({ cellKeys: cells });
  const configs = useCells({ cellKeys: shown.length === 1 ? shown : [] });
  return configs.get(shown[0])?.variant === "text";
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
  /**
   * Makes the selected text bold, or regular when all of it is bold. It does nothing
   * while the text style of a cell is not loaded.
   */
  toggleBold: () => void;
}

/** @returns the edits of the table in scope. Each reads the table as it is then. */
export const useEdits = ({ selected, onSelect }: UseEditsProps): UseEditsReturn => {
  const getCurrent = useRead();
  const dispatch = useSingleDispatch();
  const setChanged = useSetChanged();
  const readText = Text.useRead();
  const apply = Text.useApply();
  const merges = (): Merge.Merges => {
    const current = getCurrent();
    return Merge.mergesOf(current ?? { rows: [] });
  };
  // The cells that show.
  const cells = (): table.Cell[] => {
    const all = merges();
    return (getCurrent()?.rows ?? [])
      .flatMap(({ cells }) => cells)
      .filter(({ key }) => !Merge.isCovered(all, key));
  };
  const selectedCells = (): table.Cell[] => {
    const keys = new Set(selected);
    return cells().filter(({ key }) => keys.has(key));
  };
  return {
    insert: (dir, options) => {
      const current = getCurrent();
      if (current != null) dispatch(insert(current, dir, options));
    },
    remove: (dir, keys) => {
      const action = dir === "y" ? table.removeRow : table.removeCol;
      dispatch(keys.map((key) => action({ key })));
    },
    erase: (cells) => {
      if (cells.length === 0) return;
      const [first] = cells;
      const merged = Merge.heldIn(merges(), cells).get(first);
      // An erase removes a row or a column that the cells fill, and one merged cell can
      // fill it.
      if (merged?.cells.length === cells.length)
        dispatch([Merge.clear(merged.cells[0])]);
      else
        dispatch([table.eraseCells({ cells, template: Cell.defaultConfig("text") })]);
    },
    selectVariant: () => {
      const variants = new Set(selectedCells().map(({ config }) => config.variant));
      const same = cells().filter(({ config }) => variants.has(config.variant));
      onSelect(
        Merge.allOf(
          merges(),
          same.map(({ key }) => key),
        ),
      );
    },
    toggleBold: () => {
      const texts = selectedCells().flatMap(({ key, config }) =>
        config.variant === "text" ? [{ key, config }] : [],
      );
      const looks = texts.map(({ config }) => readText(config.textStyle));
      if (looks.includes(undefined)) return;
      const isBold = looks.every((look) => look != null && look.weight >= BOLD);
      const weight = isBold ? REGULAR : BOLD;
      const actions = setChanged(
        texts.map(({ key, config }) => ({
          key,
          base: config,
          next: apply(config, { type: "fixed", weight }),
        })),
      );
      if (actions.length > 0) dispatch(actions);
    },
  };
};
