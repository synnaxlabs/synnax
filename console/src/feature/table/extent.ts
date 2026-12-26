// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { Table } from "@synnaxlabs/pluto";
import { math } from "@synnaxlabs/x";

/** A row or a column, with its height or its width. */
export interface Sized {
  key: string;
  size: number;
}

/** The rows and the columns that hold some cells. */
export interface Extent {
  rows: Table.RowLayout[];
  columns: table.Column[];
}

/** @returns the rows and the columns that hold the cells. */
export const useExtent = (cellKeys: string[]): Extent => {
  const rows = Table.useRows();
  const columns = Table.useColumns();
  const { touched } = Table.coverageOf(rows, cellKeys);
  return {
    rows: rows.filter((_, y) => touched.rows.includes(y)),
    columns: columns.filter((_, x) => touched.columns.includes(x)),
  };
};

/** @returns the rows or columns, all at their mean size. */
export const equalize = (items: Sized[]): Sized[] => {
  const size = Math.round(math.sum(items.map(({ size }) => size)) / items.length);
  return items.map(({ key }) => ({ key, size }));
};
