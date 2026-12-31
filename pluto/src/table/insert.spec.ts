// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import type { direction, location } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { growTo, insert, type InsertOptions } from "@/table/insert";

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

const add = (dir: direction.Direction, options: InsertOptions): table.Table =>
  table.reduceAll(TABLE, insert(TABLE, dir, options)).next;

const isFilled = ({ fillColor }: table.Cell): boolean => fillColor != null;

const drawn = (borders: table.Borders): table.Borders =>
  Object.fromEntries(Object.entries(borders).filter(([, line]) => line != null));

describe("insert", () => {
  it("should add a row with the size and the format of the one it is like", () => {
    const { rows } = add("y", { index: 1, like: 0 });
    expect(rows.map(({ size }) => size)).toEqual([40, 40, 50]);
    expect(rows[1].cells.map(isFilled)).toEqual([true, false]);
  });

  it("should add a column with the size and the format of the one it is like", () => {
    const { rows, columns } = add("x", { index: 0, like: 0 });
    expect(columns.map(({ size }) => size)).toEqual([60, 60, 90]);
    expect(rows.map(({ cells }) => isFilled(cells[0]))).toEqual([true, false]);
  });

  it.each<[string, direction.Direction]>([
    ["row", "y"],
    ["column", "x"],
  ])("should align the cells of a new %s as the one it is like", (_, dir) => {
    const align: location.XY = { x: "right", y: "bottom" };
    const [first, ...rest] = TABLE.rows;
    const [cell, ...cells] = first.cells;
    const t = {
      ...TABLE,
      rows: [{ ...first, cells: [{ ...cell, align }, ...cells] }, ...rest],
    };
    const { rows } = table.reduceAll(t, insert(t, dir, { index: 1, like: 0 })).next;
    const added = dir === "y" ? rows[1].cells : rows.map(({ cells }) => cells[1]);
    expect(added.map(({ align }) => align)).toEqual([align, undefined]);
  });

  it.each<[string, direction.Direction]>([
    ["row", "y"],
    ["column", "x"],
  ])("should keep the units of the cells in a new %s, but no channel", (_, dir) => {
    const config = { variant: "readout", channel: 9, units: "psi" };
    const t = table.tableZ.parse({
      ...TABLE,
      rows: [{ ...TABLE.rows[0], cells: [{ key: "a", config }] }],
      columns: TABLE.columns.slice(0, 1),
    });
    const { rows } = table.reduceAll(t, insert(t, dir, {})).next;
    expect(rows.flatMap(({ cells }) => cells).map(({ config }) => config)).toEqual([
      expect.objectContaining({ channel: 9, units: "psi" }),
      expect.objectContaining({ channel: 0, units: "psi" }),
    ]);
  });

  it.each<[string, direction.Direction, direction.Direction]>([
    ["a row", "y", "x"],
    ["a column", "x", "y"],
  ])("should fit %s into a table that grew before it arrived", (_, dir, other) => {
    const { rows, columns } = table.reduceAll(TABLE, [
      ...insert(TABLE, other, {}),
      ...insert(TABLE, dir, {}),
    ]).next;
    expect(columns).toHaveLength(3);
    expect(rows.map(({ cells }) => cells.length)).toEqual([3, 3, 3]);
  });

  it.each<[string, direction.Direction]>([
    ["rows", "y"],
    ["columns", "x"],
  ])("should give an empty table a full grid when it adds %s", (_, dir) => {
    const empty = { ...TABLE, rows: [], columns: [] };
    const { rows, columns } = table.reduceAll(
      empty,
      insert(empty, dir, { count: 2 }),
    ).next;
    expect(rows).toHaveLength(dir === "y" ? 2 : 1);
    expect(columns).toHaveLength(dir === "y" ? 1 : 2);
    expect(new Set(rows.map(({ cells }) => cells.length))).toEqual(
      new Set([columns.length]),
    );
  });

  it("should grow an empty table to the size it is given", () => {
    const { rows, columns } = growTo({ ...TABLE, rows: [], columns: [] }, 2, 3).grown;
    expect(columns).toHaveLength(3);
    expect(rows.map(({ cells }) => cells.length)).toEqual([3, 3]);
  });

  it.each<[string, direction.Direction, "rows" | "columns"]>([
    ["rows", "y", "rows"],
    ["columns", "x", "columns"],
  ])("should add %s after the ones someone else adds at the end", (_, dir, axis) => {
    const ours = insert(TABLE, dir, { count: 2 });
    const keysOf = (t: table.Table): string[] => t[axis].map(({ key }) => key);
    const added = keysOf(table.reduceAll(TABLE, ours).next).slice(2);
    const { next } = table.reduceAll(TABLE, [...insert(TABLE, dir, {}), ...ours]);
    expect(keysOf(next)).toHaveLength(5);
    expect(keysOf(next).slice(3)).toEqual(added);
  });

  it.each<[string, direction.Direction, table.Borders, table.Borders]>([
    ["row", "y", { top: LINE }, { bottom: LINE, left: LINE }],
    ["column", "x", { left: LINE }, { right: LINE, top: LINE }],
  ])("should move the outer line to a new first %s", (_, dir, outer, rest) => {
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
    const { rows } = table.reduceAll(t, insert(t, dir, { index: 0, like: 0 })).next;
    const [added, old] = rows
      .flatMap(({ cells }) => cells)
      .map(({ borders }) => borders);
    expect(added).toMatchObject(outer);
    expect(drawn(old)).toEqual(drawn(rest));
  });
});
