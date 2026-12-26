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

import { addCols, addRows, growTo, type InsertOptions } from "@/table/insert";

const RED = { type: "fixed", value: [255, 0, 0, 255] } as const;

const LINE = table.lineZ.parse({ width: 2 });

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

const drawn = (borders: table.Borders): table.Borders =>
  Object.fromEntries(Object.entries(borders).filter(([, line]) => line != null));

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

  it.each<[string, Add]>([
    ["row", addRows],
    ["column", addCols],
  ])("should keep the units of the cells in a new %s, but no channel", (_, fn) => {
    const config = { variant: "readout", channel: 9, units: "psi" };
    const t = table.tableZ.parse({
      ...TABLE,
      rows: [{ ...TABLE.rows[0], cells: [{ key: "a", config }] }],
      columns: TABLE.columns.slice(0, 1),
    });
    const { rows } = table.reduceAll(t, fn(t, {})).next;
    expect(rows.flatMap(({ cells }) => cells).map(({ config }) => config)).toEqual([
      expect.objectContaining({ channel: 9, units: "psi" }),
      expect.objectContaining({ channel: 0, units: "psi" }),
    ]);
  });

  it.each<[string, Add, Add]>([
    ["a row", addRows, addCols],
    ["a column", addCols, addRows],
  ])("should fit %s into a table that grew before it arrived", (_, fn, grow) => {
    const { rows, columns } = table.reduceAll(TABLE, [
      ...grow(TABLE, {}),
      ...fn(TABLE, {}),
    ]).next;
    expect(columns).toHaveLength(3);
    expect(rows.map(({ cells }) => cells.length)).toEqual([3, 3, 3]);
  });

  it.each<[string, Add]>([
    ["rows", addRows],
    ["columns", addCols],
  ])("should give an empty table a full grid when it adds %s", (_, fn) => {
    const empty = { ...TABLE, rows: [], columns: [] };
    const { rows, columns } = table.reduceAll(empty, fn(empty, { count: 2 })).next;
    expect(rows).toHaveLength(fn === addRows ? 2 : 1);
    expect(columns).toHaveLength(fn === addRows ? 1 : 2);
    expect(new Set(rows.map(({ cells }) => cells.length))).toEqual(
      new Set([columns.length]),
    );
  });

  it("should grow an empty table to the size it is given", () => {
    const { rows, columns } = growTo({ ...TABLE, rows: [], columns: [] }, 2, 3).grown;
    expect(columns).toHaveLength(3);
    expect(rows.map(({ cells }) => cells.length)).toEqual([3, 3]);
  });

  it.each<[string, Add, "rows" | "columns"]>([
    ["rows", addRows, "rows"],
    ["columns", addCols, "columns"],
  ])("should add %s after the ones someone else adds at the end", (_, fn, axis) => {
    const ours = fn(TABLE, { count: 2 });
    const keysOf = (t: table.Table): string[] => t[axis].map(({ key }) => key);
    const added = keysOf(table.reduceAll(TABLE, ours).next).slice(2);
    const { next } = table.reduceAll(TABLE, [...fn(TABLE, {}), ...ours]);
    expect(keysOf(next)).toHaveLength(5);
    expect(keysOf(next).slice(3)).toEqual(added);
  });

  it.each<[string, Add, table.Borders, table.Borders]>([
    ["row", addRows, { top: LINE }, { bottom: LINE, left: LINE }],
    ["column", addCols, { left: LINE }, { right: LINE, top: LINE }],
  ])("should move the outer line to a new first %s", (_, fn, outer, rest) => {
    const t = table.tableZ.parse({
      ...TABLE,
      rows: [
        {
          ...TABLE.rows[0],
          cells: [{ ...TABLE.rows[0].cells[0], borders: { ...outer, ...rest } }],
        },
      ],
      columns: TABLE.columns.slice(0, 1),
    });
    const { rows } = table.reduceAll(t, fn(t, { index: 0, like: 0 })).next;
    const [added, old] = rows
      .flatMap(({ cells }) => cells)
      .map(({ borders }) => borders);
    expect(added).toMatchObject(outer);
    expect(drawn(old)).toEqual(drawn(rest));
  });
});
