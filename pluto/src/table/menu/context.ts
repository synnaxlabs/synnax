// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import type { direction } from "@synnaxlabs/x";

import type { InsertOptions } from "@/table/insert";

export interface ContextValue {
  /** Whether the table is in edit mode. */
  editable: boolean;
  /**
   * The keys of the cells that the menu acts on: the selection in edit mode, or the
   * cell under the pointer in view mode. Empty when the menu opens beside the cells.
   */
  cells: string[];
  selectAll: () => void;
  /** Adds every cell of the types in the selection to it. */
  selectVariant: () => void;
  /** Edits the text of the selected cell in place. */
  editText: () => void;
  cut: () => void;
  copy: () => void;
  paste: () => void;
  /** Erases the content of the cells. */
  erase: () => void;
  /** Adds columns (x) or rows (y). */
  insert: (direction: direction.Direction, options: InsertOptions) => void;
  /** Removes the columns (x) or rows (y) with the keys. */
  remove: (direction: direction.Direction, keys: string[]) => void;
}

const [Context, useContextBase] = context.create<ContextValue>({
  displayName: "Table.Menu.Context",
  providerName: "Table.Table",
});

export { Context };

/**
 * @returns what the open table menu acts on.
 * @throws if the caller renders outside the menu of a table.
 */
export const useContext = (): ContextValue => useContextBase("Table.Menu");
