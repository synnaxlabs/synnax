// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { deep, type direction, location, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Table } from "@/table";
import { after } from "@/table/after";
import { Borders } from "@/table/borders";
import { formatOf, setCellLook } from "@/table/format";
import { Frozen } from "@/table/frozen";
import { ENDS, insert } from "@/table/insert";
import { Merge } from "@/table/merge";
import { Move } from "@/table/move";
import { place } from "@/table/place";
import { drawnOf, lanesOf } from "@/table/testutil";

const LETTERS = "ABCDEFGH";

// Each cell is its text. One that starts with a mark and a colon is part of a merged
// cell: "f:Fuel", "f:", "f:". A number is a setpoint with that channel, and "sp" one
// with none.
const tableOf = (rows: string[][]): table.Table =>
  table.tableZ.parse({
    key: "00000000-0000-4000-8000-000000000001",
    name: "t",
    columns: rows[0].map((_, x) => ({ key: LETTERS[x], size: 60 })),
    rows: rows.map((cells, y) => ({
      key: `${y + 1}`,
      size: 40,
      cells: cells.map((cell, x) => {
        const [text, merge] = cell.split(":").reverse();
        const isSetpoint = text === "sp" || /^\d+$/.test(text);
        return {
          key: `${LETTERS[x]}${y + 1}`,
          merge,
          config: isSetpoint
            ? { variant: "setpoint", commandChannel: text === "sp" ? 0 : Number(text) }
            : { variant: "text", value: text },
        };
      }),
    })),
  });

const textOf = ({ config }: table.Cell): string => {
  if (config.variant === "text") return config.value;
  if (config.variant !== "setpoint") return config.variant;
  return config.commandChannel === 0 ? "sp" : `${config.commandChannel}`;
};

// Draws a table as a person sees it. A merged cell shows its size, and "<" is a cell
// that it covers.
const draw = (t: table.Table): string[][] => {
  const merges = Merge.mergesOf(t);
  return t.rows.map(({ cells }) =>
    cells.map((cell) => {
      if (Merge.isCovered(merges, cell.key)) return "<";
      const merged = merges.get(cell.key);
      if (merged == null) return textOf(cell);
      const { start, end } = merged;
      return `${textOf(cell)} ${end.x - start.x + 1}x${end.y - start.y + 1}`;
    }),
  );
};

// Checks what an edit gives, that no mark is left on a cell that shows alone, and that
// its undo gives back the start.
const expectAfter = (
  t: table.Table,
  actions: table.Action[],
  expected: string[][],
): table.Table => {
  // As a dispatch does it.
  const encoded = actions.map((action) => table.encode(t, action));
  const { next, inverse } = table.reduceAll(t, encoded);
  expect(draw(next)).toEqual(expected);
  const merges = Merge.mergesOf(next);
  const marked = next.rows.flatMap(({ cells }) => cells.filter((c) => c.merge != null));
  expect(marked.map(({ key }) => key).filter((key) => !merges.has(key))).toEqual([]);
  expect(table.reduceAll(next, inverse).next).toEqual(t);
  return next;
};

const settled = (
  t: table.Table,
  actions: table.Action[],
  expected: string[][],
): table.Table => expectAfter(t, Merge.settle(t, actions), expected);

const moved = (
  t: table.Table,
  dir: direction.Direction,
  indices: number[],
  to: number,
  expected: string[][],
): table.Table => {
  const move = { indices, to };
  const { to: landing } = Move.landingOf(t, dir, move);
  return settled(t, Move.actionsOf(t, dir, { ...move, to: landing }), expected);
};

const configOf = (value: string): table.Cell["config"] =>
  table.cellConfigZ.parse({ variant: "text", value });

const setText = (key: string, value: string): table.Action =>
  table.setCell({ cell: { key, config: configOf(value) } });

const eraseOf = (...cells: string[]): table.Action =>
  table.eraseCells({ cells, template: { variant: "text" } });

const RED: table.Cell["fillColor"] = { type: "fixed", value: [255, 0, 0, 255] };
const RIGHT = { x: "right", y: "center" } as const;

const cellOf = ({ rows }: table.Table, key: string): table.Cell | undefined =>
  rows.flatMap(({ cells }) => cells).find((c) => c.key === key);

describe("merged cells", () => {
  describe("what shows as one cell", () => {
    it.each<[string, string[][], string[][]]>([
      ["cells side by side", [["f:Fuel", "f:", ""]], [["Fuel 2x1", "<", ""]]],
      ["cells below each other", [["f:Fuel"], ["f:"]], [["Fuel 1x2"], ["<"]]],
      [
        "a block",
        [
          ["f:Fuel", "f:"],
          ["f:", "f:"],
        ],
        [
          ["Fuel 2x2", "<"],
          ["<", "<"],
        ],
      ],
      ["no cells", [["f:", "f:"]], [[" 2x1", "<"]]],
      ["an empty setpoint under a title", [["f:Fuel", "f:sp"]], [["Fuel 2x1", "<"]]],
      [
        "two groups side by side",
        [["f:Fuel", "f:", "o:Ox", "o:"]],
        [["Fuel 2x1", "<", "Ox 2x1", "<"]],
      ],
    ])("should merge %s", (_, cells, expected) => {
      expect(draw(tableOf(cells))).toEqual(expected);
    });

    it.each<[string, string[][]]>([
      ["one cell with a mark", [["f:Fuel", ""]]],
      ["cells with a gap", [["f:Fuel", "", "f:"]]],
      [
        "cells that fill no rectangle",
        [
          ["f:Fuel", "f:"],
          ["f:", ""],
        ],
      ],
      ["a covered cell with text", [["f:Fuel", "f:x"]]],
      ["a covered setpoint with a channel", [["f:Fuel", "f:9"]]],
      ["content in a covered cell alone", [["f:", "f:Fuel"]]],
    ])("should show each cell on its own for %s", (_, cells) => {
      const t = tableOf(cells);
      expect(Merge.mergesOf(t).size).toEqual(0);
    });
  });

  describe("wholeOf", () => {
    const at = (x: number, y: number) => ({ x, y });
    const merges = Merge.mergesOf(
      tableOf([
        ["f:", "f:", "", ""],
        ["", "o:", "o:", ""],
        ["", "", "", ""],
      ]),
    );

    it("should leave a block that meets no merged cell", () => {
      const block = { start: at(0, 2), end: at(3, 2) };
      expect(Merge.wholeOf(merges, block)).toBe(block);
    });

    it("should grow until it holds each merged cell that it meets", () => {
      expect(Merge.wholeOf(merges, { start: at(0, 0), end: at(0, 1) })).toEqual({
        start: at(0, 0),
        end: at(2, 1),
      });
    });
  });

  describe("heldIn", () => {
    const merges = Merge.mergesOf(tableOf([["f:Fuel", "f:", "o:Ox", "o:", "x"]]));

    it.each<[string, string[], string[]]>([
      ["a merged cell with all of its cells", ["A1", "B1"], ["A1", "B1"]],
      ["none for a part of one", ["A1"], []],
      ["only the whole one of two", ["B1", "C1", "D1", "E1"], ["C1", "D1"]],
    ])("should give %s", (_, cells, expected) => {
      expect([...Merge.heldIn(merges, cells).keys()]).toEqual(expected);
    });
  });

  describe("drawnOf", () => {
    const TITLE = tableOf([["f:Fuel", "f:", "f:", "x", "x", "x"]]);
    const CORNERS = { topLeft: 0, topRight: 0, bottomLeft: 0, bottomRight: 0 };
    const VIEW = { width: 0, height: 0 };

    interface Options extends Pick<Partial<Merge.DrawnOfArgs>, "merges" | "landed"> {
      frozen?: number;
      scroll?: xy.XY;
    }

    const contentIn = (
      t: table.Table,
      {
        merges = Merge.mergesOf(t),
        landed,
        frozen = 0,
        scroll = xy.ZERO,
      }: Options = {},
    ) => {
      const sizes = {
        x: t.columns.map(({ size }) => size),
        y: t.rows.map(({ size }) => size),
      };
      const count = { x: frozen, y: 0 };
      const drawn = Merge.drawnOf({
        merges,
        landed,
        rows: formatOf(t),
        columns: t.columns.map(({ key }) => key),
        sizes,
        frozen: Frozen.construct({ sizes, count, view: VIEW, inset: 0 }),
        bottomInsetOf: () => 0,
        corners: CORNERS,
        offset: xy.ZERO,
        scroll: { subscribe: () => () => {}, get: () => scroll },
      });
      const content = drawn.get("A1")?.content;
      const { x, width, height, isShort } = content?.area.get() ?? {};
      return { last: content?.last.column, x, width, height, isShort: isShort?.x };
    };

    it("should put the content over all of the cells", () => {
      expect(contentIn(TITLE)).toEqual({
        last: "C",
        x: 0,
        width: 180,
        height: 40,
        isShort: false,
      });
    });

    it.each<[string, number, number, boolean]>([
      ["end with its last cell", 50, 130, false],
      ["end with the frozen cells", 500, 60, true],
    ])("should %s after a scroll of %s", (_, x, width, isShort) => {
      const scroll = { x, y: 0 };
      expect(contentIn(TITLE, { frozen: 1, scroll })).toMatchObject({ width, isShort });
    });

    describe("while its first column moves in it", () => {
      const merges = Merge.mergesOf(TITLE);
      const move = { indices: [0], to: 2 };
      const { merges: landed } = Move.landingOf(TITLE, "x", move);
      const moved = after(TITLE, Move.actionsOf(TITLE, "x", move));

      it("should stay in the place of the merged cell", () => {
        expect(contentIn(moved, { merges, landed })).toMatchObject({
          last: "A",
          x: -120,
          width: 180,
        });
      });

      it("should fit the cells that are left when another person deletes one", () => {
        const left = after(moved, [table.removeCol({ key: "C" })]);
        const now = Merge.mergesOf(after(TITLE, [table.removeCol({ key: "C" })]));
        expect(contentIn(left, { merges: now, landed })).toMatchObject({
          last: "A",
          x: -60,
          width: 120,
        });
      });

      it("should draw when another person deletes the last row", () => {
        const t = tableOf([["f:Fuel"], ["f:"], ["f:"]]);
        const less = after(t, [table.removeRow({ key: "3" })]);
        expect(
          contentIn(less, { merges: Merge.mergesOf(less), landed: Merge.mergesOf(t) }),
        ).toMatchObject({ height: 80 });
      });
    });
  });

  describe("merge", () => {
    it("should keep the content and the look of the first cell with content", () => {
      const t = tableOf([["", "Fuel", "Ox", ""]]);
      Object.assign(t.rows[0].cells[1], { fillColor: RED, align: RIGHT });
      expect(Merge.lostIn(t, ["A1", "B1", "C1"]).map(({ x }) => x)).toEqual([2]);
      const next = expectAfter(t, Merge.merge(t, ["A1", "B1", "C1"]), [
        ["Fuel 3x1", "<", "<", ""],
      ]);
      expect(cellOf(next, "A1")).toMatchObject({ fillColor: RED, align: RIGHT });
    });

    it("should lose nothing when one cell has content", () => {
      const t = tableOf([["", "Fuel", "sp"]]);
      expect(Merge.lostIn(t, ["A1", "B1", "C1"])).toEqual([]);
      const next = expectAfter(t, Merge.merge(t, ["A1", "B1", "C1"]), [
        ["Fuel 3x1", "<", "<"],
      ]);
      expectAfter(next, Merge.unmerge(next, ["A1"]), [["Fuel", "", "sp"]]);
    });

    it("should take in a merged cell that the block holds whole", () => {
      const t = tableOf([
        ["f:Fuel", "f:"],
        ["", ""],
      ]);
      expectAfter(t, Merge.merge(t, ["A1", "B1", "A2", "B2"]), [
        ["Fuel 2x2", "<"],
        ["<", "<"],
      ]);
    });

    it.each<[string, string[]]>([
      ["one cell", ["C1"]],
      ["one merged cell", ["A1", "B1"]],
      ["cells that are no block", ["A2", "C1"]],
      ["a part of a merged cell", ["B1", "C1"]],
    ])("should not merge %s", (_, cells) => {
      const t = tableOf([
        ["f:Fuel", "f:", ""],
        ["", "", ""],
      ]);
      expect(Merge.merge(t, cells)).toEqual([]);
      expect(Merge.lostIn(t, cells)).toEqual([]);
    });
  });

  describe("unmerge", () => {
    it.each(["A1", "B1"])("should take apart the merged cell that holds %s", (key) => {
      const t = tableOf([["f:Fuel", "f:", "o:Ox", "o:"]]);
      expect(Merge.canUnmerge(Merge.marksOf(t), [key])).toBe(true);
      expectAfter(t, Merge.unmerge(t, [key]), [["Fuel", "", "Ox 2x1", "<"]]);
    });

    it("should take the marks off cells that do not show as one", () => {
      const t = tableOf([["f:Fuel", "f:x"]]);
      expect(Merge.canUnmerge(Merge.marksOf(t), ["B1"])).toBe(true);
      expectAfter(t, Merge.unmerge(t, ["B1"]), [["Fuel", "x"]]);
    });

    it("should do nothing for a cell that shares no mark", () => {
      const t = tableOf([["f:Fuel", "f:", ""]]);
      expect(Merge.canUnmerge(Merge.marksOf(t), ["C1"])).toBe(false);
      expect(Merge.unmerge(t, ["C1"])).toEqual([]);
    });
  });

  describe("settle", () => {
    const TITLE = tableOf([
      ["f:Fuel", "f:", "f:", ""],
      ["a", "b", "c", "d"],
    ]);

    it("should leave the actions on a table with no merged cell", () => {
      const actions = [table.removeCol({ key: "A" })];
      expect(Merge.settle(tableOf([["a", "b"]]), actions)).toBe(actions);
    });

    it.each<[string, number, string[][]]>([
      [
        "grow for a column inside it",
        1,
        [
          ["Fuel 4x1", "<", "<", "<", ""],
          ["a", "", "b", "c", "d"],
        ],
      ],
      [
        "stay for a column before it",
        0,
        [
          ["", "Fuel 3x1", "<", "<", ""],
          ["", "a", "b", "c", "d"],
        ],
      ],
      [
        "stay for a column after it",
        3,
        [
          ["Fuel 3x1", "<", "<", "", ""],
          ["a", "b", "c", "", "d"],
        ],
      ],
    ])("should %s", (_, index, expected) => {
      settled(TITLE, insert(TITLE, "x", { index, like: 1 }), expected);
    });

    it("should grow a tall merged cell for a row inside it", () => {
      const t = tableOf([
        ["f:Fuel", "a"],
        ["f:", "b"],
      ]);
      settled(t, insert(t, "y", { index: 1, like: 0 }), [
        ["Fuel 1x3", "a"],
        ["<", ""],
        ["<", "b"],
      ]);
    });

    it("should shrink when a covered column goes", () => {
      settled(
        TITLE,
        [table.removeCol({ key: "B" })],
        [
          ["Fuel 2x1", "<", ""],
          ["a", "c", "d"],
        ],
      );
    });

    it("should pass the content and the look on when the first column goes", () => {
      const t = structuredClone(TITLE);
      Object.assign(t.rows[0].cells[0], { fillColor: RED, align: RIGHT });
      const next = settled(
        t,
        [table.removeCol({ key: "A" })],
        [
          ["Fuel 2x1", "<", ""],
          ["b", "c", "d"],
        ],
      );
      expect(cellOf(next, "B1")).toMatchObject({ fillColor: RED, align: RIGHT });
    });

    it("should leave a normal cell when one column is left", () => {
      settled(
        TITLE,
        [table.removeCol({ key: "A" }), table.removeCol({ key: "B" })],
        [
          ["Fuel", ""],
          ["c", "d"],
        ],
      );
    });

    it("should pass the look on, but no content, when an erase takes the first column", () => {
      const t = structuredClone(TITLE);
      t.rows[0].cells[0].fillColor = RED;
      const next = settled(
        t,
        [eraseOf("A1", "B1", "C1", "A2")],
        [
          [" 2x1", "<", ""],
          ["b", "c", "d"],
        ],
      );
      expect(cellOf(next, "B1")?.fillColor).toEqual(RED);
    });

    it("should get narrower when an erase takes a column that it covers", () => {
      const t = tableOf([
        ["f:Fuel", "f:", "f:"],
        ["f:", "f:", "f:"],
      ]);
      settled(
        t,
        [eraseOf("B1", "B2")],
        [
          ["Fuel 2x2", "<"],
          ["<", "<"],
        ],
      );
    });

    it("should come apart when a covered cell gets text", () => {
      settled(
        TITLE,
        [setText("A1", "x"), setText("B1", "y")],
        [
          ["x", "y", "", ""],
          ["a", "b", "c", "d"],
        ],
      );
    });

    it("should stay for a color, also beside another edit", () => {
      const next = settled(
        TITLE,
        [
          ...Table.setCellFillColor("1", TITLE.rows[0].cells[0], RED),
          setText("A2", "x"),
        ],
        [
          ["Fuel 3x1", "<", "<", ""],
          ["x", "b", "c", "d"],
        ],
      );
      expect(cellOf(next, "A1")?.fillColor).toEqual(RED);
    });

    it("should come apart, with no old content, when a paste takes a mark", () => {
      const t = tableOf([["f:Fuel", "f:", "f:", "f:"]]);
      const [, second] = t.rows[0].cells;
      settled(
        t,
        [
          setText("A1", "x"),
          setText("B1", "y"),
          ...Merge.unmark([{ x: 1, y: 0, row: "1", column: "B", cell: second }]),
        ],
        [["x", "y", "", ""]],
      );
    });
  });

  describe("moves", () => {
    it.each<[string, number, number, string[][]]>([
      [
        "its first column within it",
        0,
        2,
        [
          ["Fuel 3x1", "<", "<", "", ""],
          ["b", "c", "a", "d", "e"],
        ],
      ],
      [
        "a covered column within it",
        1,
        2,
        [
          ["Fuel 3x1", "<", "<", "", ""],
          ["a", "c", "b", "d", "e"],
        ],
      ],
      [
        "its first column out of it",
        0,
        3,
        [
          ["Fuel 2x1", "<", "", "", ""],
          ["b", "c", "d", "a", "e"],
        ],
      ],
      [
        "a covered column out of it",
        1,
        4,
        [
          ["Fuel 2x1", "<", "", "", ""],
          ["a", "c", "d", "e", "b"],
        ],
      ],
      [
        "a column with an empty cell into it",
        4,
        1,
        [
          ["Fuel 4x1", "<", "<", "<", ""],
          ["a", "e", "b", "c", "d"],
        ],
      ],
    ])("should keep a title for a move of %s", (_, from, to, expected) => {
      const t = tableOf([
        ["f:Fuel", "f:", "f:", "", ""],
        ["a", "b", "c", "d", "e"],
      ]);
      moved(t, "x", [from], to, expected);
    });

    it("should move all of a title as one", () => {
      const t = tableOf([["f:Fuel", "f:", "", "x"]]);
      moved(t, "x", [0, 1], 2, [["", "x", "Fuel 2x1", "<"]]);
    });

    it.each<[number, string[][]]>([
      [1, [["x", "Fuel 3x1", "<", "<"]]],
      [2, [["Fuel 3x1", "<", "<", "x"]]],
    ])(
      "should land a column with content beside a title, not at %s",
      (to, expected) => {
        moved(tableOf([["f:Fuel", "f:", "f:", "x"]]), "x", [3], to, expected);
      },
    );

    it("should not land a part of a tall merged cell in a title, also an empty one", () => {
      const t = tableOf([
        ["f:Fuel", "f:", "", "g:"],
        ["", "", "", "g:"],
      ]);
      moved(t, "x", [3], 1, [
        [" 1x2", "Fuel 2x1", "<", ""],
        ["<", "", "", ""],
      ]);
    });

    it("should find a place that cuts no title in any row", () => {
      const t = tableOf([
        ["f:Fuel", "f:", "f:", "", "x"],
        ["", "o:Ox", "o:", "o:", "y"],
      ]);
      moved(t, "x", [4], 2, [
        ["x", "Fuel 3x1", "<", "<", ""],
        ["y", "", "Ox 3x1", "<", "<"],
      ]);
    });

    it.each([0, 1])("should land at %s when every place cuts a title", (to) => {
      const t = tableOf([
        ["f:Fuel", "f:", "x"],
        ["y", "o:Ox", "o:"],
      ]);
      expect(Move.landingOf(t, "x", { indices: [0, 2], to }).to).toBe(to);
    });

    it("should let the first column of one title join another", () => {
      const t = tableOf([["f:Fuel", "f:", "f:", "o:Ox", "o:", "o:"]]);
      moved(t, "x", [0], 3, [["Fuel 2x1", "<", "Ox 4x1", "<", "<", "<"]]);
    });

    it("should keep a tall label for a move of rows", () => {
      const t = tableOf([
        ["f:Fuel", "a"],
        ["f:", "b"],
        ["x", "c"],
      ]);
      moved(t, "y", [2], 1, [
        ["x", "c"],
        ["Fuel 1x2", "a"],
        ["<", "b"],
      ]);
    });
  });

  describe("the lines round it", () => {
    const LINE: table.Line = { style: "solid", width: 3, color: RED };
    const PLAIN = tableOf([
      ["f:Fuel", "f:", "f:", "", ""],
      ["a", "b", "c", "d", "e"],
    ]);
    const TITLE = ["A1", "B1", "C1"];
    const { next: BOXED } = table.reduceAll(
      PLAIN,
      Borders.set(PLAIN.rows, Merge.mergesOf(PLAIN), TITLE, "outside", LINE),
    );

    // Applies an edit as a dispatch does, and checks that one undo takes it all back.
    const edit = (t: table.Table, actions: table.Action[]): table.Table => {
      const encoded = Merge.settle(t, actions).map((action) => table.encode(t, action));
      const { next, inverse } = table.reduceAll(t, encoded);
      expect(table.reduceAll(next, inverse).next).toEqual(t);
      return next;
    };

    // Which sides of the merged cell of the first row have a line, and if any edge has.
    const drawnBy = (t: table.Table) => {
      const merges = Merge.mergesOf(t);
      const [merged] = merges.values();
      const { has, lines } = Borders.summarize(t.rows, merges, merged.cells);
      const sides = location.OUTER_LOCATIONS.filter((side) => has(side));
      return { sides, any: lines.length > 0 };
    };
    const BOX = { sides: [...location.OUTER_LOCATIONS], any: true };

    const move = (from: number, to: number): table.Action[] =>
      Move.actionsOf(PLAIN, "x", { indices: [from], to });

    it.each<[string, table.Action[], string[]]>([
      ["its first column moves in it", move(0, 1), ["Fuel 3x1", "<", "<", "", ""]],
      ["its first column moves to its end", move(0, 2), ["Fuel 3x1", "<", "<", "", ""]],
      ["its last column moves out", move(2, 4), ["Fuel 2x1", "<", "", "", ""]],
      ["another column moves in", move(4, 1), ["Fuel 4x1", "<", "<", "<", ""]],
      [
        "its first column goes",
        [table.removeCol({ key: "A" })],
        ["Fuel 2x1", "<", "", ""],
      ],
      [
        "its last column goes",
        [table.removeCol({ key: "C" })],
        ["Fuel 2x1", "<", "", ""],
      ],
      [
        "a new column comes in",
        insert(BOXED, "x", { index: 1, like: 0 }),
        ["Fuel 4x1", "<", "<", "<", "", ""],
      ],
    ])("should stay round it when %s", (_, actions, expected) => {
      const next = edit(BOXED, actions);
      expect(draw(next)[0]).toEqual(expected);
      expect(drawnBy(next)).toEqual(BOX);
    });

    it("should stay round the one cell that is left", () => {
      const next = edit(BOXED, [
        table.removeCol({ key: "A" }),
        table.removeCol({ key: "B" }),
      ]);
      const { has } = Borders.summarize(next.rows, Merge.mergesOf(next), ["C1"]);
      expect(has("outside")).toBe(true);
    });

    it.each<[string, number]>([
      ["A1", 0],
      ["B1", 1],
      ["C1", 2],
    ])("should not go with %s when it moves out", (key, from) => {
      expect(cellOf(edit(BOXED, move(from, 4)), key)?.borders).toEqual({});
    });

    it("should leave none inside it, for a later unmerge or a move out", () => {
      const next = edit(BOXED, move(0, 1));
      const { left, right } = cellOf(next, "A1")?.borders ?? {};
      expect([left, right]).toEqual([undefined, undefined]);
      const out = edit(next, Move.actionsOf(next, "x", { indices: [1], to: 4 }));
      expect(cellOf(out, "A1")?.borders).toEqual({});
    });

    it("should show a line that it hid on a cell that moves out", () => {
      const t = structuredClone(PLAIN);
      t.rows[0].cells[1].borders = { left: LINE };
      expect(cellOf(edit(t, move(1, 4)), "B1")?.borders).toEqual({ left: LINE });
    });

    it("should not show a line from inside it", () => {
      const t = structuredClone(PLAIN);
      t.rows[0].cells[1].borders = { left: LINE };
      expect(drawnBy(edit(t, move(0, 1)))).toEqual({ sides: [], any: false });
    });

    it("should leave the side open that has none", () => {
      const t = structuredClone(BOXED);
      for (const { borders } of t.rows[0].cells) delete borders.bottom;
      const next = edit(t, insert(t, "x", { index: 1, like: 0 }));
      expect(drawnBy(next).sides).toEqual(BOX.sides.filter((s) => s !== "bottom"));
    });

    it("should keep its own line on each cell of a side that has two", () => {
      const t = structuredClone(BOXED);
      const thin: table.Line = { ...LINE, width: 1 };
      t.rows[0].cells[1].borders.top = thin;
      const next = edit(t, move(1, 2));
      expect(cellOf(next, "B1")?.borders.top).toEqual(thin);
      expect(cellOf(next, "C1")?.borders.top).toEqual(LINE);
    });

    // Two rows and three columns with a line on one row of the left side, on one column
    // of the bottom side, and hidden in the other row.
    const createBlock = (): table.Table => {
      const t = tableOf([
        ["f:Fuel", "f:", "f:", ""],
        ["f:", "f:", "f:", ""],
        ["", "", "", ""],
      ]);
      t.rows[0].cells[0].borders = { left: LINE };
      t.rows[1].cells[1].borders = { left: LINE };
      t.rows[1].cells[2].borders = { bottom: LINE };
      return t;
    };

    it.each<[string, table.Action[]]>([
      ["goes", [table.removeCol({ key: "A" })]],
      ["moves in it", move(0, 1)],
    ])("should keep a line in its row when the first column %s", (_, actions) => {
      const next = edit(createBlock(), actions);
      const lefts = ["B1", "B2", "A1"].map((key) => cellOf(next, key)?.borders.left);
      expect(lefts).toEqual([LINE, undefined, undefined]);
    });

    it("should not go with a cell that moves out from a side with two", () => {
      const next = edit(createBlock(), move(2, 3));
      expect(cellOf(next, "C2")?.borders).toEqual({});
    });

    it("should leave the line at the edge of the table to a new first column", () => {
      const next = edit(BOXED, insert(BOXED, "x", { index: 0, like: 0 }));
      expect(next.rows[0].cells[0].borders.left).toEqual(LINE);
      expect(cellOf(next, "A1")?.borders).toEqual({ top: LINE, bottom: LINE });
    });

    it.each<[string, number, number]>([
      ["thicker", 5, 5],
      ["thinner", 1, 3],
    ])("should show one line beside a cell with a %s one", (_, width, shown) => {
      const t = structuredClone(BOXED);
      t.rows[0].cells[3].borders.left = { ...LINE, width };
      const next = edit(t, move(0, 2));
      expect(next.rows[0].cells[3].borders.left?.width).toBe(width);
      const merges = Merge.mergesOf(next);
      const options = { gridlines: true, indicators: true, merges };
      const drawn = Borders.construct(next.rows, options).at("y", 3, 0);
      expect(drawn).toEqual({ ...LINE, width: shown, grid: false });
      const { lines } = Borders.summarize(next.rows, merges, TITLE);
      const widths = lines.filter(({ edge }) => edge === "y-3-0");
      expect(widths.map(({ line }) => line.width)).toEqual([shown]);
    });
  });

  describe("two people at once", () => {
    it("should show single cells, with all content, when a row and a column cross", () => {
      const t = tableOf([
        ["f:Fuel", "f:"],
        ["f:", "f:"],
      ]);
      const row = Merge.settle(t, insert(t, "y", { index: 1, like: 0 }));
      const column = Merge.settle(t, insert(t, "x", { index: 1, like: 0 }));
      const { next } = table.reduceAll(t, [...row, ...column]);
      expect(Merge.mergesOf(next).size).toEqual(0);
      expect(textOf(next.rows[0].cells[0])).toEqual("Fuel");
      const all = next.rows.flatMap(({ cells }) => cells.map(({ key }) => key));
      expect(draw(table.reduceAll(next, Merge.merge(next, all)).next)).toEqual([
        ["Fuel 3x3", "<", "<"],
        ["<", "<", "<"],
        ["<", "<", "<"],
      ]);
    });
  });

  describe("any mix of edits", () => {
    // Returns a function that gives numbers below n, the same on each run.
    const createBelow = (start: number): ((n: number) => number) => {
      let state = start * 7919;
      return (n) => {
        state = (state * 48271) % 2147483647;
        return Math.floor((state / 2147483647) * n);
      };
    };

    interface Edit {
      actions: table.Action[];
      /** The cells that lose their text on purpose. */
      lost?: string[];
      /** The sides of the table where new cells take over the line at its edge. */
      taken?: location.Outer[];
      move?: Partial<Record<direction.Direction, Move.Plan>>;
      /** The lines that a paste brings, by the key of the cell. */
      pasted?: Map<string, table.Borders>;
      /** Whether it changes only the format of cells, their lines included. */
      isFormat?: boolean;
    }

    // Makes random tables and edits. No two texts are the same.
    const createRandom = (start: number) => {
      const below = createBelow(start);
      let count = 0;
      const nextText = (): string => `t${count++}`;
      const lines = (): table.Borders =>
        Object.fromEntries(
          location.OUTER_LOCATIONS.filter(() => below(4) === 0).map((side) => [
            side,
            table.lineZ.parse({ width: 1 + below(3) }),
          ]),
        );
      const fillColor = (): table.Cell["fillColor"] =>
        below(4) === 0 ? RED : undefined;
      const placesOf = (t: table.Table): Merge.Place[] => {
        const [x, y] = [below(t.columns.length), below(t.rows.length)];
        const end = { x: x + below(3), y: y + below(3) };
        return Merge.placesIn(t, { start: { x, y }, end });
      };
      const cellsOf = (t: table.Table): string[] =>
        placesOf(t).map(({ cell }) => cell.key);

      const edits: ((t: table.Table, dir: direction.Direction) => Edit)[] = [
        (t, dir) => {
          const { length } = dir === "x" ? t.columns : t.rows;
          const index = below(length + 1);
          const like = Math.min(index, length - 1);
          const { first, last } = ENDS[dir];
          return {
            actions: insert(t, dir, { index, like, count: 1 + below(2) }),
            taken: index === 0 ? [first] : index === length ? [last] : [],
          };
        },
        (t, dir) => {
          const items = dir === "x" ? t.columns : t.rows;
          if (items.length === 1) return { actions: [] };
          const { key } = items[below(items.length)];
          const inIt = [...Merge.placesOf(t).values()].filter(
            ({ row, column }) => (dir === "x" ? column : row) === key,
          );
          const keys = inIt.map(({ cell }) => cell.key);
          return {
            actions: [
              dir === "x" ? table.removeCol({ key }) : table.removeRow({ key }),
            ],
            // A merged cell that keeps one of its cells keeps its text.
            lost: [...Merge.heldIn(Merge.mergesOf(t), keys).keys()].concat(
              keys.filter((cell) => !Merge.mergesOf(t).has(cell)),
            ),
          };
        },
        (t, dir) => {
          const { length } = dir === "x" ? t.columns : t.rows;
          const indices = Array.from({ length }, (_, i) => i).filter(
            () => below(3) === 0,
          );
          if (indices.length === 0) return { actions: [] };
          const move = { indices, to: below(length - indices.length + 1) };
          const plan = { ...move, ...Move.landingOf(t, dir, move) };
          const actions = Move.actionsOf(t, dir, plan);
          if (indices.length === 1) expect(Merge.cuts(t, actions)).toBe(false);
          return { actions, move: { [dir]: plan } };
        },
        (t) => {
          const [key] = cellsOf(t);
          return { actions: [setText(key, nextText())], lost: [key] };
        },
        (t) => {
          const places = placesOf(t);
          const merge = below(2) === 0 ? nextText() : undefined;
          const copies = places.map(({ x, y }, i) => ({
            x,
            y,
            config: configOf(merge != null && i > 0 ? "" : nextText()),
            borders: lines(),
            fillColor: fillColor(),
            merge: places.length > 1 ? merge : undefined,
            width: 0,
          }));
          const keys = places.map(({ cell }) => cell.key);
          const pasted = new Map(keys.map((key, i) => [key, copies[i].borders]));
          return { actions: place(t, copies), lost: keys, pasted };
        },
        (t) => {
          const cells = cellsOf(t);
          const lost = Merge.lostIn(t, cells).map(({ cell }) => cell.key);
          return { actions: Merge.merge(t, cells), lost };
        },
        (t) => ({ actions: Merge.unmerge(t, cellsOf(t).slice(0, 1)) }),
        (t) => {
          const line = table.lineZ.parse({ width: 1 + below(3) });
          const edge = below(2) === 0 ? "all" : "outside";
          const merges = Merge.mergesOf(t);
          const actions = Borders.set(t.rows, merges, cellsOf(t), edge, line);
          return { actions, isFormat: true };
        },
        (t) => {
          const look = {
            fillColor: fillColor(),
            align: below(2) === 0 ? RIGHT : undefined,
          };
          const actions = placesOf(t).flatMap(({ row, cell }) =>
            setCellLook(row, cell, look),
          );
          return { actions, isFormat: true };
        },
        (t) => {
          const lost = Merge.allOf(Merge.mergesOf(t), cellsOf(t));
          // An erase of all of its cells leaves a table with none.
          const isAll = lost.length === Merge.placesOf(t).size;
          return isAll ? { actions: [] } : { actions: [eraseOf(...lost)], lost };
        },
      ];

      const width = 3 + below(3);
      let t = tableOf(
        Array.from({ length: 2 + below(3) }, () =>
          Array.from({ length: width }, () => (below(2) === 0 ? "" : nextText())),
        ),
      );
      for (const cell of t.rows.flatMap(({ cells }) => cells))
        Object.assign(cell, { borders: lines(), fillColor: fillColor() });
      for (let i = 0; i < 2; i++) t = after(t, Merge.merge(t, cellsOf(t)));
      const editOf = (t: table.Table): Edit =>
        edits[below(edits.length)](t, below(2) === 0 ? "x" : "y");
      return { t, editOf };
    };

    // The lines along a side of a block, by the row or the column of each.
    const linesAt = (
      t: table.Table,
      { start, end }: Merge.Merged,
      side: location.Outer,
    ): Map<string, table.Line | undefined> => {
      const dir = location.direction(side);
      const at = side === ENDS[dir].first ? start : end;
      return new Map(
        Merge.placesIn(t, { start, end })
          .filter((place) => place[dir] === at[dir])
          .map(({ row, column, cell }) => [
            dir === "x" ? row : column,
            cell.borders[side],
          ]),
      );
    };

    const expectLinesStay = (
      t: table.Table,
      next: table.Table,
      taken: location.Outer[],
    ): void => {
      const after = [...Merge.mergesOf(next).values()];
      for (const merged of new Set(Merge.mergesOf(t).values())) {
        const now = after.find(({ mark }) => mark === merged.mark);
        if (now == null) continue;
        for (const side of location.OUTER_LOCATIONS) {
          const old = linesAt(t, merged, side);
          const dir = location.direction(side);
          const { length } = dir === "x" ? t.columns : t.rows;
          const isAtEdge =
            side === ENDS[dir].first
              ? merged.start[dir] === 0
              : merged.end[dir] === length - 1;
          const [line, ...others] = old.values();
          const isSame = others.every((other) => deep.equal(other, line));
          for (const [lane, shown] of linesAt(next, now, side))
            if (taken.includes(side) && isAtEdge) expect(shown).toBeUndefined();
            else if (old.has(lane)) expect(shown).toEqual(old.get(lane));
            else if (isSame) expect(shown).toEqual(line);
        }
      }
    };

    const textsOf = (t: table.Table, lost: string[] = []): string[] =>
      t.rows
        .flatMap(({ cells }) => cells)
        .filter((cell) => !lost.includes(cell.key) && textOf(cell) !== "")
        .map(textOf);

    const STARTS = Array.from({ length: 40 }, (_, i) => i + 1);
    it.each(STARTS)("should keep the merged cells right from start %i", (start) => {
      const random = createRandom(start);
      let { t } = random;
      for (let i = 0; i < 12; i++) {
        const { actions, lost, taken = [], ...edit } = random.editOf(t);
        const { move, pasted, isFormat = false } = edit;
        const settled = Merge.settle(t, actions);
        if (isFormat) expect(settled).toEqual(actions);
        const encoded = settled.map((a) => table.encode(t, a));
        const { next, inverse } = table.reduceAll(t, encoded);
        expect(table.tableZ.parse(next)).toEqual(next);
        expect(table.reduceAll(next, inverse).next).toEqual(t);

        const merges = Merge.mergesOf(next);
        const cells = next.rows.flatMap(({ cells }) => cells);
        const marked = cells.filter(({ merge }) => merge != null);
        expect(marked.filter(({ key }) => !merges.has(key))).toEqual([]);
        expect(textsOf(next)).toEqual(expect.arrayContaining(textsOf(t, lost)));

        if (pasted == null && !isFormat) expectLinesStay(t, next, taken);
        const shown = Borders.shown(next.rows);
        for (const [key, borders] of pasted ?? [])
          if (!merges.has(key))
            expect(Object.keys(shown.get(key) ?? {})).toEqual(
              expect.arrayContaining(Object.keys(borders)),
            );
        if (move != null) {
          const { strokes, formats } = drawnOf(t, move);
          expect({ strokes: lanesOf(strokes), formats }).toEqual({
            strokes: lanesOf(drawnOf(next).strokes),
            formats: formatOf(next),
          });
        }
        t = next;
      }
    });
  });
});
