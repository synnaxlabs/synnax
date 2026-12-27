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

import { Table } from "@/table";

describe("layoutOf", () => {
  it("should leave out the cells past the last column", () => {
    const rows = [
      table.rowZ.parse({
        key: "r0",
        size: 30,
        cells: ["a", "b", "c"].map((key) => ({ key, config: { variant: "text" } })),
      }),
    ];
    const columns = ["c0", "c1"].map((key) => ({ key, size: 80 }));
    expect(Table.layoutOf({ rows, columns })).toEqual([
      { key: "r0", size: 30, cells: ["a", "b"] },
    ]);
  });
});

describe("findCellPosition", () => {
  const rows: Table.RowLayout[] = [
    { key: "r0", size: 30, cells: ["a", "b", "c"] },
    { key: "r1", size: 30, cells: ["d", "e", "f"] },
  ];

  it("returns the (x, y) coordinates of a known cell", () => {
    expect(Table.findCellPosition(rows, "a")).toEqual({ x: 0, y: 0 });
    expect(Table.findCellPosition(rows, "e")).toEqual({ x: 1, y: 1 });
    expect(Table.findCellPosition(rows, "f")).toEqual({ x: 2, y: 1 });
  });

  it("returns null when the cell is absent from every row", () => {
    expect(Table.findCellPosition(rows, "ghost")).toBeNull();
  });

  it("returns null for empty rows", () => {
    expect(Table.findCellPosition([], "a")).toBeNull();
  });
});

describe("nextCellPosition", () => {
  const rows: Table.RowLayout[] = [
    { key: "r0", size: 30, cells: ["a", "b"] },
    { key: "r1", size: 30, cells: ["c", "d"] },
  ];

  it("steps forward within a row", () => {
    expect(Table.nextCellPosition(rows, { x: 0, y: 0 }, 1)).toEqual({ x: 1, y: 0 });
  });

  it("wraps forward to the start of the next row at row-end", () => {
    expect(Table.nextCellPosition(rows, { x: 1, y: 0 }, 1)).toEqual({ x: 0, y: 1 });
  });

  it("returns null when stepping forward past the last cell", () => {
    expect(Table.nextCellPosition(rows, { x: 1, y: 1 }, 1)).toBeNull();
  });

  it("steps backward within a row", () => {
    expect(Table.nextCellPosition(rows, { x: 1, y: 1 }, -1)).toEqual({ x: 0, y: 1 });
  });

  it("wraps backward to the end of the previous row at row-start", () => {
    expect(Table.nextCellPosition(rows, { x: 0, y: 1 }, -1)).toEqual({ x: 1, y: 0 });
  });

  it("returns null when stepping backward past the first cell", () => {
    expect(Table.nextCellPosition(rows, { x: 0, y: 0 }, -1)).toBeNull();
  });

  it("returns null when pos's row is out of range", () => {
    expect(Table.nextCellPosition(rows, { x: 0, y: 5 }, 1)).toBeNull();
  });

  it("skips empty neighbor rows when wrapping", () => {
    const ragged: Table.RowLayout[] = [
      { key: "r0", size: 30, cells: ["a"] },
      { key: "r1", size: 30, cells: [] },
    ];
    expect(Table.nextCellPosition(ragged, { x: 0, y: 0 }, 1)).toBeNull();
  });
});

describe("blockOf", () => {
  const rows = [
    { key: "r0", size: 0, cells: ["a", "b", "c"] },
    { key: "r1", size: 0, cells: ["d", "e", "f"] },
  ];

  it("returns the corners of cells that fill a block, in any order", () => {
    expect(Table.blockOf(rows, ["f", "b", "e", "c"])).toEqual({
      start: { x: 1, y: 0 },
      end: { x: 2, y: 1 },
    });
  });

  it("returns one cell as a block", () => {
    expect(Table.blockOf(rows, ["e"])).toEqual({
      start: { x: 1, y: 1 },
      end: { x: 1, y: 1 },
    });
  });

  it.each([
    ["cells with a gap", ["a", "c"]],
    ["cells with a corner missing", ["a", "b", "d"]],
    ["no cells", []],
    ["cells that the table does not have", ["z"]],
  ])("returns null for %s", (_, cells) => {
    expect(Table.blockOf(rows, cells)).toBeNull();
  });
});

describe("cellsInRegion", () => {
  const rows: Table.RowLayout[] = [
    { key: "r0", size: 30, cells: ["a", "b", "c"] },
    { key: "r1", size: 30, cells: ["d", "e", "f"] },
    { key: "r2", size: 30, cells: ["g", "h", "i"] },
  ];

  it("returns the inclusive rectangle of cell keys", () => {
    expect(Table.cellsInRegion(rows, { x: 0, y: 0 }, { x: 1, y: 1 })).toEqual([
      "a",
      "b",
      "d",
      "e",
    ]);
  });

  it("normalizes start and end so order does not matter", () => {
    expect(Table.cellsInRegion(rows, { x: 2, y: 2 }, { x: 1, y: 1 })).toEqual([
      "e",
      "f",
      "h",
      "i",
    ]);
  });

  it("returns a single cell when start equals end", () => {
    expect(Table.cellsInRegion(rows, { x: 1, y: 1 }, { x: 1, y: 1 })).toEqual(["e"]);
  });

  it("skips rows past the bottom of the table", () => {
    expect(Table.cellsInRegion(rows, { x: 0, y: 0 }, { x: 0, y: 10 })).toEqual([
      "a",
      "d",
      "g",
    ]);
  });

  it("skips column slots past the right of a ragged row", () => {
    const ragged: Table.RowLayout[] = [
      { key: "r0", size: 30, cells: ["a", "b"] },
      { key: "r1", size: 30, cells: ["c"] },
    ];
    expect(Table.cellsInRegion(ragged, { x: 0, y: 0 }, { x: 1, y: 1 })).toEqual([
      "a",
      "b",
      "c",
    ]);
  });
});

describe("coverageOf", () => {
  const NONE: Table.Indices = { rows: [], columns: [] };
  const ALL: Table.Indices = { rows: [0, 1], columns: [0, 1, 2] };
  const rows: Table.RowLayout[] = [
    { key: "r0", size: 0, cells: ["a", "b", "c"] },
    { key: "r1", size: 0, cells: ["d", "e", "f"] },
  ];

  it.each<[string, string[], Table.Coverage]>([
    ["no cells", [], { touched: NONE, whole: NONE }],
    ["a cell that is gone", ["ghost"], { touched: NONE, whole: NONE }],
    [
      "a row short of one cell, and a cell that is gone",
      ["d", "e", "ghost"],
      { touched: { rows: [1], columns: [0, 1] }, whole: NONE },
    ],
    ["one cell", ["e"], { touched: { rows: [1], columns: [1] }, whole: NONE }],
    [
      "a whole row",
      ["f", "d", "e"],
      { touched: { rows: [1], columns: [0, 1, 2] }, whole: { rows: [1], columns: [] } },
    ],
    [
      "a whole column and a cell beside it",
      ["a", "d", "b"],
      { touched: { rows: [0, 1], columns: [0, 1] }, whole: { rows: [], columns: [0] } },
    ],
    ["every cell", ["a", "b", "c", "d", "e", "f"], { touched: ALL, whole: ALL }],
  ])("should give the rows and columns of %s", (_, cells, coverage) => {
    expect(Table.coverageOf(rows, cells)).toEqual(coverage);
  });

  it("should not call a column whole when a row is short of its cell", () => {
    const ragged = [rows[0], { key: "r1", size: 0, cells: ["d"] }];
    expect(Table.coverageOf(ragged, ["b", "d"])).toEqual({
      touched: { rows: [0, 1], columns: [0, 1] },
      whole: { rows: [1], columns: [] },
    });
  });
});
