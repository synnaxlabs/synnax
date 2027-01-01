// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, table } from "@synnaxlabs/client";
import { box, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import type { Table } from "@/table";
import { Borders } from "@/table/borders";
import { Merge } from "@/table/merge";
import { lanesOf } from "@/table/testutil";

const line = (l: Partial<table.Line> = {}): table.Line => table.lineZ.parse(l);

const SOLID = line();
const THICK = line({ width: 6 });
const NONE = line({ style: "none" });

const fixed = (r: number, g: number, b: number, a: number): color.Ref =>
  table.cellZ.parse({
    key: "k",
    config: { variant: "text" },
    fillColor: { type: "fixed", value: [r, g, b, a] },
  }).fillColor!;
const RED = fixed(255, 0, 0, 255);
const CLEAR = fixed(255, 0, 0, 0);
const NAMED: color.Ref = { type: "named", key: "00000000-0000-4000-8000-000000000001" };

type Format = Partial<Omit<Table.CellFormat, "key">>;

// Cells of two columns, named by the column and then the row.
const createRows = (
  formats: Record<string, Format> = {},
  count = 2,
): Table.RowFormat[] =>
  Array.from({ length: count }, (_, y) => ({
    key: `r${y + 1}`,
    cells: ["a", "b"].map((x) => ({
      key: `${x}${y + 1}`,
      borders: {},
      ...formats[`${x}${y + 1}`],
    })),
  }));

const ON = { gridlines: true, indicators: false, merges: Merge.NONE };
const OFF = { ...ON, gridlines: false };
const SIZES = { x: [100, 50], y: [40, 30] };
const SQUARE: Borders.Corners = {
  topLeft: 0,
  topRight: 0,
  bottomLeft: 0,
  bottomRight: 0,
};

const isGrid = (
  strokes: Array<Borders.Stroke | null | undefined>,
): Array<boolean | null> => Array.from(strokes, (s) => s?.grid ?? null);

describe("Borders", () => {
  describe("construct", () => {
    it("should draw a gridline on every edge", () => {
      const { x, y } = lanesOf(Borders.construct(createRows(), ON));
      expect(x.map(isGrid)).toEqual([
        [true, true],
        [true, true],
        [true, true],
      ]);
      expect(y.map(isGrid)).toEqual([
        [true, true],
        [true, true],
        [true, true],
      ]);
    });

    it("should leave the first gridlines to the letters and numbers", () => {
      const { x, y } = lanesOf(
        Borders.construct(createRows(), { ...ON, indicators: true }),
      );
      expect(x.map(isGrid)).toEqual([
        [null, null],
        [true, true],
        [true, true],
      ]);
      expect(y.map(isGrid)).toEqual([
        [null, null],
        [true, true],
        [true, true],
      ]);
    });

    it("should draw a set line beside the letters", () => {
      const rows = createRows({ a1: { borders: { top: THICK } } });
      const { x } = lanesOf(Borders.construct(rows, { ...ON, indicators: true }));
      expect(x[0][0]).toEqual({ ...THICK, grid: false });
    });

    it("should draw only the set lines with the gridlines off", () => {
      const rows = createRows({ a1: { borders: { bottom: SOLID } } });
      const { x, y } = lanesOf(Borders.construct(rows, OFF));
      expect(x.map(isGrid)).toEqual([
        [null, null],
        [false, null],
        [null, null],
      ]);
      expect(y.flat().every((s) => s == null)).toBe(true);
    });

    it("should hide the gridline of an edge set to none", () => {
      const rows = createRows({ a1: { borders: { bottom: NONE } } });
      expect(isGrid(lanesOf(Borders.construct(rows, ON)).x[1])).toEqual([null, true]);
    });

    it.each([
      ["a fixed color", RED],
      ["a named color", NAMED],
    ])("should hide the gridlines round a cell with %s", (_, fillColor) => {
      const { x, y } = lanesOf(
        Borders.construct(createRows({ a1: { fillColor } }), ON),
      );
      expect(x.map(isGrid)).toEqual([
        [null, true],
        [null, true],
        [true, true],
      ]);
      expect(y.map(isGrid)).toEqual([
        [null, true],
        [null, true],
        [true, true],
      ]);
    });

    it("should keep the gridlines round a cell with a clear fill", () => {
      const rows = createRows({ a1: { fillColor: CLEAR } });
      expect(lanesOf(Borders.construct(rows, ON))).toEqual(
        lanesOf(Borders.construct(createRows(), ON)),
      );
    });

    it("should hide the gridlines all round a merged cell with a fill", () => {
      const merges = Merge.construct([
        ["a1", "b1"].map((key, x) => ({ key, x, mark: "m", isEmpty: true })),
      ]);
      const rows = createRows({ a1: { fillColor: RED } });
      const { x, y } = lanesOf(Borders.construct(rows, { ...ON, merges }));
      expect(x.map(isGrid)).toEqual([
        [null, null],
        [null, null],
        [true, true],
      ]);
      expect(y.map((strokes) => strokes[0]?.grid ?? null)).toEqual([null, null, null]);
    });

    it("should draw a set line beside a filled cell", () => {
      const rows = createRows({ a1: { fillColor: RED, borders: { bottom: SOLID } } });
      expect(lanesOf(Borders.construct(rows, ON)).x[1][0]).toEqual({
        ...SOLID,
        grid: false,
      });
    });

    it.each([
      ["rows", []],
      ["columns", [{ key: "r1", cells: [] }]],
    ])("should draw nothing for a table with no %s", (_, rows) => {
      const { x, y } = lanesOf(Borders.construct(rows, ON));
      expect([...x, ...y].flat().every((stroke) => stroke == null)).toBe(true);
    });

    it("should draw nothing past the last cell", () => {
      const { at } = Borders.construct(createRows(), ON);
      expect([at("x", 0, 2), at("y", 0, -1)]).toEqual([undefined, undefined]);
    });
  });

  describe("outline", () => {
    it("should keep a lane for each edge when no cell is selected", () => {
      const { x, y } = lanesOf(Borders.outline(createRows(), []));
      const empty = [
        [null, null],
        [null, null],
        [null, null],
      ];
      expect(x.map(isGrid)).toEqual(empty);
      expect(y.map(isGrid)).toEqual(empty);
    });

    it("should draw one line round neighbors", () => {
      const { x, y } = lanesOf(Borders.outline(createRows(), ["a1", "b1"]));
      expect(x.map(isGrid)).toEqual([
        [false, false],
        [false, false],
        [null, null],
      ]);
      expect(y.map(isGrid)).toEqual([
        [false, null],
        [null, null],
        [false, null],
      ]);
    });

    it("should draw a line round each of two cells that touch at a corner", () => {
      const { x, y } = lanesOf(Borders.outline(createRows(), ["a1", "b2"]));
      expect(x.map(isGrid)).toEqual([
        [false, null],
        [false, false],
        [null, false],
      ]);
      expect(y.map(isGrid)).toEqual([
        [false, null],
        [false, false],
        [null, false],
      ]);
    });

    it("should draw nothing with no selected cell", () => {
      const { x, y } = lanesOf(Borders.outline(createRows(), []));
      expect([...x, ...y].flat().every((stroke) => stroke == null)).toBe(true);
    });

    it("should leave the near edge of a covered cell open", () => {
      const { x, y } = lanesOf(Borders.outline(createRows(), ["b2"], { x: 1, y: 1 }));
      const none = [null, null];
      expect(x.map(isGrid)).toEqual([none, none, [null, false]]);
      expect(y.map(isGrid)).toEqual([none, none, [null, false]]);
    });
  });

  describe("showEdges", () => {
    const edgesOf = (covered: Borders.Covered) => {
      const rows = createRows({ a2: { borders: { top: THICK } } });
      const { x, y } = lanesOf(
        Borders.showEdges(Borders.construct(rows, OFF), covered),
      );
      const isEdge = (lanes: typeof x) =>
        lanes.map((lane) => lane.map((stroke) => stroke?.edge === true));
      return { x: isEdge(x), y: isEdge(y) };
    };
    const NOWHERE = [
      [false, false],
      [false, false],
      [false, false],
    ];

    it("should draw no edge while nothing is out of view", () => {
      expect(edgesOf({})).toEqual({ x: NOWHERE, y: NOWHERE });
    });

    it("should draw an edge with no gridlines", () => {
      const y = [
        [false, false],
        [true, true],
        [false, false],
      ];
      expect(edgesOf({ x: 1 })).toEqual({ x: NOWHERE, y });
    });

    it("should leave out the inside of a merged cell", () => {
      const merges = Merge.construct([
        ["a1", "b1"].map((key, x) => ({ key, x, mark: "m", isEmpty: true })),
      ]);
      const rows = createRows({ a1: { borders: { right: THICK } } });
      const { y } = lanesOf(
        Borders.showEdges(Borders.construct(rows, { ...ON, merges }), { x: 1 }),
      );
      expect(y[1][0]).toBeNull();
      expect(y[1][1]?.edge).toBe(true);
    });

    it("should keep a line that a person set", () => {
      const x = [
        [false, false],
        [false, true],
        [false, false],
      ];
      expect(edgesOf({ y: 1 })).toEqual({ x, y: NOWHERE });
    });
  });

  describe("bottomInsetOf", () => {
    const insetsOf = (strokes: Borders.Strokes, frozen?: number): number[][] => {
      const insetOf = Borders.bottomInsetOf(strokes, frozen);
      return [0, 1].map((row) => [0, 1].map((column) => insetOf(row, column)));
    };

    it("should give half of an inner line and all of an outer line", () => {
      const rows = createRows({
        a1: { borders: { bottom: THICK } },
        b2: { borders: { bottom: THICK } },
      });
      expect(insetsOf(Borders.construct(rows, OFF))).toEqual([
        [3, 0],
        [0, 6],
      ]);
    });

    it("should give all of the line under the last frozen row", () => {
      const rows = createRows({ a1: { borders: { bottom: THICK } } });
      const [[inset]] = insetsOf(Borders.construct(rows, OFF), 1);
      expect(inset).toBe(6);
    });

    it("should leave room for the edge under the last frozen row", () => {
      expect(insetsOf(Borders.construct(createRows(), ON), 1)).toEqual([
        [2, 2],
        [1, 1],
      ]);
    });

    it("should give all of a gridline to the cell above it", () => {
      expect(insetsOf(Borders.construct(createRows(), ON))).toEqual([
        [1, 1],
        [1, 1],
      ]);
    });
  });

  describe("corners", () => {
    const OPTIONS = { indicators: false, radius: 3 };
    const cornersOf = (
      formats: Record<string, Format>,
      options = OPTIONS,
    ): Borders.Corners =>
      Borders.corners(
        Borders.construct(createRows(formats), {
          ...ON,
          indicators: options.indicators,
        }),
        options,
      );

    it("should round every corner of a plain table", () => {
      expect(cornersOf({})).toEqual({
        topLeft: 3,
        topRight: 3,
        bottomLeft: 3,
        bottomRight: 3,
      });
    });

    it("should round only the free corner beside the letters and numbers", () => {
      expect(cornersOf({}, { ...OPTIONS, indicators: true })).toEqual({
        ...SQUARE,
        bottomRight: 3,
      });
    });

    it("should round the corner of a filled cell with no lines", () => {
      expect(cornersOf({ a1: { fillColor: RED } }).topLeft).toBe(3);
    });

    it.each<[string, table.Borders, number]>([
      ["round for one solid line", { top: SOLID, left: SOLID }, 3],
      ["square for a line wider than the radius", { top: THICK, left: THICK }, 0],
      ["square for a line on one side only", { top: line({ width: 2 }) }, 0],
      [
        "square for a dashed line",
        { top: line({ style: "dashed" }), left: line({ style: "dashed" }) },
        0,
      ],
    ])("should be %s", (_, borders, expected) => {
      expect(cornersOf({ a1: { borders } }).topLeft).toBe(expected);
    });

    it.each<[string, Borders.Covered, Partial<Borders.Corners>]>([
      ["columns", { x: 1 }, { topRight: 3, bottomRight: 3 }],
      ["rows", { y: 1 }, { bottomLeft: 3, bottomRight: 3 }],
      ["both", { x: 1, y: 1 }, { bottomRight: 3 }],
    ])("should be square where %s go under it", (_, covered, round) => {
      const strokes = Borders.construct(createRows(), ON);
      expect(Borders.corners(strokes, { ...OPTIONS, covered })).toEqual({
        ...SQUARE,
        ...round,
      });
    });

    it("should be square for a table with no cells", () => {
      expect(Borders.corners(Borders.construct([], ON), OPTIONS)).toEqual(SQUARE);
    });
  });

  describe("segments", () => {
    const segmentsOf = (
      formats: Record<string, Format>,
      options = OFF,
      corners = SQUARE,
      frozen = xy.ZERO,
    ): Borders.Segment[] =>
      Borders.segments(
        Borders.construct(createRows(formats), options),
        SIZES,
        corners,
        frozen,
      );

    it("should draw one segment along neighbors with the same line", () => {
      const borders = { bottom: line({ style: "dashed", width: 2 }) };
      expect(segmentsOf({ a1: { borders }, b1: { borders } })).toMatchObject([
        { direction: "x", center: 40, start: 0, end: 150, outer: false },
      ]);
    });

    it("should split where the line changes", () => {
      const all = segmentsOf({
        a1: { borders: { bottom: SOLID } },
        b1: { borders: { bottom: line({ width: 2 }) } },
      });
      expect(all).toMatchObject([
        { start: 0, end: 100, stroke: { width: 1 } },
        { start: 100, end: 150, stroke: { width: 2 } },
      ]);
    });

    it("should keep an outer line inside the table", () => {
      const all = segmentsOf({
        a1: { borders: { top: THICK } },
        a2: { borders: { bottom: THICK } },
      });
      expect(all.map(({ center }) => center)).toEqual([3, 67]);
    });

    it("should keep a line at the edge of the frozen cells inside them", () => {
      const formats = { a1: { borders: { right: THICK, bottom: THICK } } };
      expect(segmentsOf(formats, OFF, SQUARE, { x: 1, y: 1 })).toMatchObject([
        { direction: "x", center: 37, start: 0, end: 100 },
        { direction: "y", center: 97, start: 0, end: 40 },
      ]);
    });

    it("should close the corner where two thick lines meet", () => {
      const all = segmentsOf({ a1: { borders: { right: THICK, bottom: THICK } } });
      expect(all).toMatchObject([
        { direction: "x", center: 40, start: 0, end: 103 },
        { direction: "y", center: 100, start: 0, end: 43 },
      ]);
    });

    it("should draw thicker lines over thinner ones, and those over gridlines", () => {
      const all = segmentsOf({ a1: { borders: { right: THICK, bottom: SOLID } } }, ON);
      const last = all.slice(-2);
      expect(last.map(({ stroke }) => stroke.width)).toEqual([1, 6]);
      expect(all.slice(0, -2).every(({ stroke }) => stroke.grid)).toBe(true);
    });

    it("should stop short of a round corner", () => {
      const corners = { topLeft: 3, topRight: 3, bottomLeft: 3, bottomRight: 3 };
      const [top] = segmentsOf({}, ON, corners).filter(
        ({ direction, center }) => direction === "x" && center < 1,
      );
      expect(top).toMatchObject({ start: 3, end: 147 });
    });

    describe("in a zone", () => {
      const COUNT = { x: 2, y: 200 };
      const sizes = { x: [100, 50], y: Array.from({ length: COUNT.y }, () => 30) };
      const zone = box.construct({ x: 0, y: 3000 }, { width: 150, height: 300 });
      const linesOf = (format: Format, options = ON) => {
        const keys = Array.from({ length: COUNT.y }, (_, i) => `a${i + 1}`);
        const formats = Object.fromEntries(keys.map((key) => [key, format]));
        const strokes = Borders.construct(createRows(formats, COUNT.y), options);
        const at = vi.fn(strokes.at);
        const all = Borders.segments(strokes, sizes, SQUARE);
        const near = Borders.segments({ ...strokes, at }, sizes, SQUARE, xy.ZERO, zone);
        return { at, all, near };
      };

      it("should draw each line across it whole, and no other", () => {
        const { all, near } = linesOf({ borders: { bottom: THICK } });
        const inZone = all.filter(
          (s) => s.direction === "x" && s.center > 3000 && s.center < 3300,
        );
        expect(near.filter((s) => s.direction === "x")).toEqual(inZone);
      });

      it("should reach over the zone with a solid line along it", () => {
        const { near } = linesOf({ borders: { left: SOLID } }, OFF);
        expect(near).toHaveLength(1);
        expect(near[0].start).toBeLessThanOrEqual(3000);
        expect(near[0].end).toBeGreaterThanOrEqual(3300);
      });

      it("should start a dashed line where the whole one starts", () => {
        const dashed = line({ style: "dashed" });
        const { all, near } = linesOf({ borders: { left: dashed } }, OFF);
        expect(near).toHaveLength(1);
        expect(near[0].start).toBe(all[0].start);
      });

      it("should not read the edges far from it", () => {
        const { at } = linesOf({});
        const far = at.mock.calls.filter(([dir, index, span]) => {
          const y = (dir === "x" ? index : span) * 30;
          return y < 2900 || y > 3400;
        });
        expect(far).toEqual([]);
      });
    });
  });

  describe("arcs", () => {
    it("should join the lines at each round corner", () => {
      const strokes = Borders.construct(createRows(), ON);
      const corners = { topLeft: 3, topRight: 3, bottomLeft: 3, bottomRight: 3 };
      expect(Borders.arcs(strokes, SIZES, corners).map(({ path }) => path)).toEqual([
        "M0.5 3A2.5 2.5 0 0 1 3 0.5",
        "M149.5 3A2.5 2.5 0 0 0 147 0.5",
        "M0.5 67A2.5 2.5 0 0 0 3 69.5",
        "M149.5 67A2.5 2.5 0 0 1 147 69.5",
      ]);
    });

    it("should draw no arc at a square corner or one with no line", () => {
      const corners = { ...SQUARE, topLeft: 3 };
      expect(Borders.arcs(Borders.construct(createRows(), ON), SIZES, SQUARE)).toEqual(
        [],
      );
      expect(
        Borders.arcs(Borders.construct(createRows(), OFF), SIZES, corners),
      ).toEqual([]);
    });
  });
});
