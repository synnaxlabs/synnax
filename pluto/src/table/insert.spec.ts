// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { addCols, addRows, type InsertOptions } from "@/table/insert";

const RED = { type: "fixed", value: [255, 0, 0, 255] } as const;

// A table of two by two cells, with a fill on the first one.
const TABLE = table.tableZ.parse({
  key: "00000000-0000-4000-8000-000000000001",
  name: "t",
  columns: [60, 90].map((size, x) => ({ key: `c${x}`, size })),
  rows: [40, 50].map((size, y) => ({
    key: `r${y}`,
    size,
    cells: [0, 1].map((x) => ({
      key: `${y}${x}`,
      config: { variant: "text" },
      fillColor: x === 0 && y === 0 ? RED : undefined,
    })),
  })),
});

type Add = (t: table.Table, options: InsertOptions) => table.Action[];

const add = (fn: Add, options: InsertOptions): table.Table =>
  table.reduceAll(TABLE, fn(TABLE, options)).next;

const isFilled = ({ fillColor }: table.Cell): boolean => fillColor != null;

describe("insert", () => {
  it("should add a row with the size and the format of the one it is like", () => {
    const { rows } = add(addRows, { index: 1, like: 0 });
    expect(rows.map(({ size }) => size)).toEqual([40, 40, 50]);
    expect(rows[1].cells.map(isFilled)).toEqual([true, false]);
  });

  it("should add a column with the size and the format of the one it is like", () => {
    const { rows, columns } = add(addCols, { index: 0, like: 0 });
    expect(columns.map(({ size }) => size)).toEqual([60, 60, 90]);
    expect(rows.map(({ cells }) => isFilled(cells[0]))).toEqual([true, false]);
  });
});
