// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";

/** Reads each row of a table. */
export type RowsReader<T> = (t: Pick<table.Table, "rows">) => T[];

/**
 * @returns a function that reads each row of a table. A row that did not change gives
 * the same result again, so a comparison of two results skips its cells.
 */
export const readRows = <T extends object>(
  read: (row: table.Row) => T,
): RowsReader<T> => {
  // A row never changes in place, so its identity stands for its content.
  const known = new WeakMap<table.Row, T>();
  return ({ rows }) =>
    rows.map((row) => {
      let result = known.get(row);
      if (result == null) {
        result = read(row);
        known.set(row, result);
      }
      return result;
    });
};
