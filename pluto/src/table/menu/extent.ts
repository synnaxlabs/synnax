// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { RowLayout } from "@/table/queries";

/** The indices of some rows and columns. */
export interface Extent {
  rows: number[];
  columns: number[];
}

/**
 * @returns the indices of the rows and columns that a menu acts on for a selection.
 * Whole rows stand for rows alone, and whole columns for columns alone.
 */
export const extentOf = (rows: RowLayout[], cells: string[]): Extent => {
  const keys = new Set(cells);
  const width = Math.max(0, ...rows.map((r) => r.cells.length));
  const ys: number[] = [];
  const xs = new Set<number>();
  let count = 0;
  rows.forEach((row, y) => {
    const at = row.cells.flatMap((key, x) => (keys.has(key) ? [x] : []));
    if (at.length === 0) return;
    ys.push(y);
    at.forEach((x) => xs.add(x));
    count += at.length;
  });
  const columns = [...xs].sort((a, b) => a - b);
  // In a table of one row or one column, all of its cells are whole rows and columns.
  const all = count === rows.length * width;
  const wholeRows = width > 1 && count === ys.length * width;
  const wholeColumns = rows.length > 1 && count === columns.length * rows.length;
  return {
    rows: wholeColumns && !all ? [] : ys,
    columns: wholeRows && !all ? [] : columns,
  };
};
