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

import { Borders } from "@/table/borders";
import { Merge } from "@/table/merge";

const line = (l: Partial<table.Line> = {}): table.Line => table.lineZ.parse(l);

const SOLID = line();
const THICK = line({ width: 3 });
const DASHED = line({ style: "dashed", width: 2 });
// Wider than the others, so its width never decides which line shows.
const NONE = line({ style: "none", width: 8 });
const RED = { type: "fixed" as const, value: [255, 0, 0, 255] as const };

// A table of three by three cells: a1 is in the first column and the first row.
const createTable = (borders: Record<string, table.Borders> = {}): table.Table =>
  table.tableZ.parse({
    key: "00000000-0000-4000-8000-000000000001",
    name: "t",
    gridlines: "always",
    columns: ["a", "b", "c"].map((key) => ({ key, size: 100 })),
    rows: [1, 2, 3].map((y) => ({
      key: `r${y}`,
      size: 40,
      cells: ["a", "b", "c"].map((x) => ({
        key: `${x}${y}`,
        config: { variant: "text" },
        borders: borders[`${x}${y}`] ?? {},
      })),
    })),
  });

const apply = (t: table.Table, actions: table.Action[]): table.Table =>
  table.reduceAll(t, actions).next;

const bordersOf = (t: table.Table): Record<string, table.Borders> =>
  Object.fromEntries(
    t.rows
      .flatMap(({ cells }) => cells)
      .map(({ key, borders }) => [
        key,
        Object.fromEntries(Object.entries(borders).filter(([, l]) => l != null)),
      ])
      .filter(([, borders]) => Object.keys(borders).length > 0),
  );

const shownOf = (t: table.Table, key: string): table.Borders | undefined =>
  Borders.shown(t.rows).get(key);

describe("Borders", () => {
  describe("shown", () => {
    const cases: [string, table.Line?, table.Line?, table.Line?][] = [
      ["nothing when neither cell holds a line"],
      ["the line of the cell above", SOLID, undefined, SOLID],
      ["the line of the cell below", undefined, SOLID, SOLID],
      ["none when one cell hides the gridline", undefined, NONE, NONE],
      ["a drawn line over none above it", NONE, SOLID, SOLID],
      ["a drawn line over none below it", SOLID, NONE, SOLID],
      ["the thicker line above", THICK, SOLID, THICK],
      ["the thicker line below", SOLID, THICK, THICK],
      ["the line above when both are as wide", DASHED, line({ width: 2 }), DASHED],
    ];

    it.each(cases)("should show %s", (_, above, below, expected) => {
      const t = createTable({ b1: { bottom: above }, b2: { top: below } });
      expect(shownOf(t, "b1")?.bottom).toEqual(expected);
      expect(shownOf(t, "b2")?.top).toEqual(expected);
    });

    it.each(cases)("should show %s on an upright edge", (_, left, right, expected) => {
      const t = createTable({ a2: { right: left }, b2: { left: right } });
      expect(shownOf(t, "a2")?.right).toEqual(expected);
      expect(shownOf(t, "b2")?.left).toEqual(expected);
    });
  });

  describe("set", () => {
    const set = (
      t: table.Table,
      selected: string[],
      group: Borders.Group,
      l?: table.Line,
    ): table.Table => apply(t, Borders.set(t.rows, Merge.NONE, selected, group, l));

    const BLOCK = ["a1", "b1", "a2", "b2"];

    it.each<[Borders.Group, Record<string, table.Borders>]>([
      [
        "outside",
        {
          a1: { top: SOLID, left: SOLID },
          b1: { top: SOLID, right: SOLID },
          a2: { bottom: SOLID, left: SOLID },
          b2: { bottom: SOLID, right: SOLID },
        },
      ],
      ["between_rows", { a1: { bottom: SOLID }, b1: { bottom: SOLID } }],
      ["between_columns", { a1: { right: SOLID }, a2: { right: SOLID } }],
      ["top", { a1: { top: SOLID }, b1: { top: SOLID } }],
      ["bottom", { a2: { bottom: SOLID }, b2: { bottom: SOLID } }],
      ["left", { a1: { left: SOLID }, a2: { left: SOLID } }],
      ["right", { b1: { right: SOLID }, b2: { right: SOLID } }],
    ])("should draw the %s edges of a block", (group, expected) => {
      expect(bordersOf(set(createTable(), BLOCK, group, SOLID))).toEqual(expected);
    });

    it("should draw every edge of a cell on the cell itself", () => {
      expect(bordersOf(set(createTable(), ["b2"], "all", SOLID))).toEqual({
        b2: { top: SOLID, right: SOLID, bottom: SOLID, left: SOLID },
      });
    });

    it("should draw round each part of a selection with a gap", () => {
      expect(bordersOf(set(createTable(), ["a1", "c1"], "left", SOLID))).toEqual({
        a1: { left: SOLID },
        c1: { left: SOLID },
      });
    });

    it("should replace a thicker line that any cell beside it holds", () => {
      const t = createTable({
        b1: { bottom: THICK },
        a2: { right: THICK },
        c2: { left: THICK },
        b3: { top: THICK },
      });
      expect(bordersOf(set(t, ["b2"], "all", SOLID))).toEqual({
        b2: { top: SOLID, right: SOLID, bottom: SOLID, left: SOLID },
      });
    });

    it("should clear the lines on both sides of an edge", () => {
      const t = createTable({ b1: { bottom: THICK }, b2: { top: SOLID } });
      expect(bordersOf(set(t, ["b2"], "all"))).toEqual({});
    });

    it("should write nothing for a line that is already there", () => {
      const t = createTable({ b2: { top: SOLID } });
      expect(Borders.set(t.rows, Merge.NONE, ["b2"], "top", SOLID)).toEqual([]);
    });

    it("should come back whole on undo", () => {
      const t = createTable({ b1: { bottom: THICK }, b2: { top: SOLID } });
      const actions = Borders.set(t.rows, Merge.NONE, BLOCK, "all", DASHED);
      const { next, inverse } = table.reduceAll(t, actions);
      expect(next).not.toEqual(t);
      expect(table.reduceAll(next, inverse).next).toEqual(t);
    });
  });

  describe("restyle", () => {
    const restyle = (
      t: table.Table,
      selected: string[],
      change: Partial<table.Line>,
      only?: Set<string>,
    ): table.Table =>
      apply(t, Borders.restyle(t.rows, Merge.NONE, selected, change, only));

    it("should change only the lines that are there", () => {
      const t = createTable({ b2: { top: SOLID, left: NONE } });
      expect(bordersOf(restyle(t, ["b2"], { width: 4 }))).toEqual({
        b2: { top: line({ width: 4 }), left: NONE },
      });
    });

    it("should keep what differs between the lines", () => {
      const t = createTable({ b2: { top: DASHED, bottom: SOLID } });
      expect(bordersOf(restyle(t, ["b2"], { width: 5 }))).toEqual({
        b2: { top: line({ style: "dashed", width: 5 }), bottom: line({ width: 5 }) },
      });
    });

    it("should bring a line of the cell beside it to the selected cell", () => {
      const t = createTable({ b1: { bottom: SOLID } });
      expect(bordersOf(restyle(t, ["b2"], { width: 2 }))).toEqual({
        b2: { top: line({ width: 2 }) },
      });
    });

    it("should clear the color of a line", () => {
      const colored = table.lineZ.parse({ color: RED });
      const t = createTable({ b2: { top: colored } });
      expect(bordersOf(restyle(t, ["b2"], { color: undefined }))).toEqual({
        b2: { top: SOLID },
      });
    });

    it("should change only the edges it is given", () => {
      const t = createTable({ b2: { top: SOLID, bottom: SOLID } });
      const [{ edge }] = Borders.summarize(t.rows, Merge.NONE, ["b2"]).lines;
      expect(bordersOf(restyle(t, ["b2"], { width: 2 }, new Set([edge])))).toEqual({
        b2: { top: line({ width: 2 }), bottom: SOLID },
      });
    });
  });

  describe("a merged cell", () => {
    // a1 and b1 show as one cell.
    const merges = Merge.construct([
      ["a1", "b1"].map((key, x) => ({ key, x, mark: "m", isEmpty: true })),
    ]);
    const CELLS = ["a1", "b1"];

    it("should show the lines at both of its ends", () => {
      const { rows } = createTable({
        a1: { top: SOLID, bottom: SOLID, left: THICK },
        b1: { top: SOLID, bottom: SOLID },
        c1: { left: DASHED },
      });
      expect(Borders.around(rows, merges, "a1")).toEqual({
        top: SOLID,
        right: DASHED,
        bottom: SOLID,
        left: THICK,
      });
    });

    it("should get no line inside it", () => {
      const { rows } = createTable();
      const actions = Borders.set(rows, merges, CELLS, "all", SOLID);
      expect(bordersOf(apply(createTable(), actions))).toEqual({
        a1: { top: SOLID, bottom: SOLID, left: SOLID },
        b1: { top: SOLID, bottom: SOLID, right: SOLID },
      });
      expect(Borders.set(rows, merges, CELLS, "between_columns", SOLID)).toEqual([]);
    });

    it("should not count or change a stored line inside it", () => {
      const { rows } = createTable({ a1: { right: SOLID } });
      const { has, lines } = Borders.summarize(rows, merges, CELLS);
      expect(has("between_columns")).toBeUndefined();
      expect(lines).toEqual([]);
      expect(Borders.restyle(rows, merges, CELLS, { width: 3 })).toEqual([]);
    });

    it("should take lines from another cell only round it", () => {
      const { rows } = createTable();
      const box = { top: SOLID, bottom: SOLID, left: SOLID, right: SOLID };
      const borders = new Map(CELLS.map((key) => [key, box]));
      const actions = Borders.replace(rows, merges, borders);
      expect(bordersOf(apply(createTable(), actions))).toEqual({
        a1: { top: SOLID, bottom: SOLID, left: SOLID },
        b1: { top: SOLID, bottom: SOLID, right: SOLID },
      });
    });
  });

  describe("replace", () => {
    const replace = (
      t: table.Table,
      borders: Record<string, table.Borders>,
    ): table.Table =>
      apply(t, Borders.replace(t.rows, Merge.NONE, new Map(Object.entries(borders))));

    it("should put the lines on the cells and take them from the ones beside", () => {
      const t = createTable({ b1: { bottom: THICK }, b2: { left: DASHED } });
      expect(bordersOf(replace(t, { b2: { top: SOLID } }))).toEqual({
        b2: { top: SOLID },
      });
    });

    it("should keep the line of a cell beside it where it brings none", () => {
      const t = createTable({ b1: { bottom: THICK } });
      expect(bordersOf(replace(t, { b2: {} }))).toEqual({ b1: { bottom: THICK } });
    });

    it("should draw a line that two cells bring only once", () => {
      const next = replace(createTable(), {
        b1: { bottom: SOLID },
        b2: { top: SOLID },
      });
      expect(bordersOf(next)).toEqual({ b1: { bottom: SOLID } });
    });
  });

  describe("summarize", () => {
    const summarize = (t: table.Table, selected: string[]): Borders.Summary =>
      Borders.summarize(t.rows, Merge.NONE, selected);

    it("should tell which edges are all drawn", () => {
      const t = createTable({ a1: { top: SOLID, bottom: SOLID }, b1: { top: SOLID } });
      const { has } = summarize(t, ["a1", "b1", "a2", "b2"]);
      expect(has("top")).toBe(true);
      expect(has("between_rows")).toBe(false);
      expect(has("outside")).toBe(false);
    });

    it("should have no edges between the rows and the columns of one cell", () => {
      const { has } = summarize(createTable(), ["b2"]);
      expect(has("between_rows")).toBeUndefined();
      expect(has("between_columns")).toBeUndefined();
      expect(has("top")).toBe(false);
    });

    it("should read a line that the cell beside it holds", () => {
      const { has, lines } = summarize(createTable({ b1: { bottom: THICK } }), ["b2"]);
      expect(has("top")).toBe(true);
      expect(lines.map(({ line }) => line)).toEqual([THICK]);
    });

    it("should tell when every edge is hidden", () => {
      const hidden = { top: NONE, right: NONE, bottom: NONE, left: NONE };
      expect(summarize(createTable({ b2: hidden }), ["b2"]).none).toBe(true);
      const { top: _, ...rest } = hidden;
      expect(summarize(createTable({ b2: rest }), ["b2"]).none).toBe(false);
      expect(summarize(createTable(), []).none).toBe(false);
    });

    it("should name the same edge after its line changes", () => {
      const t = createTable({ b1: { bottom: SOLID } });
      const [{ edge }] = summarize(t, ["b2"]).lines;
      const next = apply(
        t,
        Borders.restyle(t.rows, Merge.NONE, ["b2"], { style: "dotted" }),
      );
      expect(summarize(next, ["b2"]).lines).toEqual([
        { edge, line: line({ style: "dotted" }) },
      ]);
    });
  });
});
