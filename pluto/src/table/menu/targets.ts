// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { coverageOf, type Indices, type RowLayout } from "@/table/layout";

/**
 * @returns the rows and columns that a menu acts on for a selection. Whole rows stand
 * for rows alone, and whole columns for columns alone.
 */
export const targetsOf = (rows: RowLayout[], cells: string[]): Indices => {
  const { touched, whole } = coverageOf(rows, cells);
  // The cells of a whole table are both its rows and its columns.
  if (whole.rows.length === rows.length) return touched;
  const areWhole = (axis: keyof Indices, across: keyof Indices): boolean =>
    touched[across].length > 1 && whole[axis].length === touched[axis].length;
  return {
    rows: areWhole("columns", "rows") ? [] : touched.rows,
    columns: areWhole("rows", "columns") ? [] : touched.columns,
  };
};
