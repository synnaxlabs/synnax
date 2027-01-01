// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, table } from "@synnaxlabs/client";
import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { Table } from "@/table";
import { Paste } from "@/table/paste";

const WIDTH = 60;
const NAME_WIDTH = 150;

const channelOf = (
  key: number,
  name: string,
  rest: Partial<channel.Payload> = {},
): channel.Payload =>
  channel.payloadZ.parse({
    key,
    name,
    dataType: DataType.FLOAT32,
    virtual: true,
    ...rest,
  });

const PRESSURE = channelOf(1, "pressure");
const FLOW = channelOf(2, "flow");
const VALVE = channelOf(3, "valve_cmd", { dataType: DataType.UINT8 });
const MESSAGE = channelOf(6, "message", { dataType: DataType.STRING });
const TWINS = [channelOf(4, "twin"), channelOf(5, "twin")];
const NAMED = new Map(
  Map.groupBy([PRESSURE, FLOW, VALVE, MESSAGE, ...TWINS], ({ name }) => name),
);

type Content = Partial<Table.Cell.Config> & Pick<Table.Cell.Config, "variant">;

const text = (value = ""): Content => ({ variant: "text", value });
const readout = (channel = 0): Content => ({ variant: "readout", channel });

// Cells are named by their column letter and row number, such as b2.
const tableOf = (rows: Content[][]): table.Table =>
  table.tableZ.parse({
    key: "00000000-0000-4000-8000-000000000001",
    name: "t",
    columns: rows[0].map((_, x) => ({ key: `c${x}`, size: WIDTH })),
    rows: rows.map((cells, y) => ({
      key: `r${y}`,
      size: 40,
      cells: cells.map((config, x) => ({ key: `${"abcdef"[x]}${y + 1}`, config })),
    })),
  });

const EMPTY = tableOf([
  [text(), text()],
  [text(), text()],
]);

// What each cell shows: its text, or its type and its channel.
const shown = (t: table.Table, { actions }: Pick<Paste.Plan, "actions">): string[][] =>
  table.reduceAll(t, actions).next.rows.map(({ cells }) =>
    cells.map(({ config }) => {
      if (config.variant === "text") return config.value;
      if (config.variant === "readout") return `readout ${config.channel}`;
      return config.variant;
    }),
  );

const paste = (
  t: table.Table,
  clipboard: string,
  selected: string[],
  named = NAMED,
): Paste.CellsPlan => Paste.planOf(t, Paste.parse(clipboard), { selected, named });

describe("a paste of text on a table", () => {
  describe("parse", () => {
    const rowsOf = (clipboard: string): string[][] => {
      const rows: string[][] = [];
      for (const { row, col, text } of Paste.parse(clipboard)) {
        rows[row] ??= [];
        rows[row][col] = text;
      }
      return rows;
    };

    it.each<[string, string, string[][]]>([
      [
        "a block from Windows, with a line break at its end",
        "Name\tUnits\r\npressure\tpsi\r\n",
        [
          ["Name", "Units"],
          ["pressure", "psi"],
        ],
      ],
      [
        "a block from a Mac",
        "a\tb\nc\td",
        [
          ["a", "b"],
          ["c", "d"],
        ],
      ],
      [
        "a cell of two lines that holds a quote",
        '"Tank ""A""\nupper"\tpsi\n',
        [['Tank "A"\nupper', "psi"]],
      ],
      [
        "an inch mark, which quotes nothing",
        '1/4" tube\t3\n1/2" tube\t5\n',
        [
          ['1/4" tube', "3"],
          ['1/2" tube', "5"],
        ],
      ],
      ["a cell that starts with a quote", '"A0\tb\n', [['"A0', "b"]]],
      [
        "commas in a list of one column",
        "Tank, upper\nTank, lower\n",
        [["Tank, upper"], ["Tank, lower"]],
      ],
      ["an empty row between two others", "a\n\nb\n", [["a"], [""], ["b"]]],
      ["a guard before the text of a formula", "'=A1\t'quoted", [["=A1", "'quoted"]]],
    ])("should read %s", (_, clipboard, expected) => {
      expect(rowsOf(clipboard)).toEqual(expected);
    });
  });

  describe("targetsOf", () => {
    const at = (selected: string[], clipboard: string): string[] =>
      Paste.targetsOf(EMPTY, Paste.parse(clipboard), selected).map(
        ({ x, y, cell }) => `${"abcdef"[x]}${y + 1}=${cell.text}`,
      );

    it("should start at the selected cell, and go past the end of the table", () => {
      expect(at(["b2"], "1\t2\n3\t4")).toEqual(["b2=1", "c2=2", "b3=3", "c3=4"]);
    });

    it("should fill a selected block that holds a whole number of copies", () => {
      expect(at(["a1", "b1", "a2", "b2"], "1\t2")).toEqual([
        "a1=1",
        "b1=2",
        "a2=1",
        "b2=2",
      ]);
    });

    it("should put one copy at the top left of a block that it does not fit", () => {
      expect(at(["a2", "a1"], "1\n2\n3")).toEqual(["a1=1", "a2=2", "a3=3"]);
    });

    it("should start at the cell selected last when the cells are no block", () => {
      expect(at(["a1", "b2"], "1")).toEqual(["b2=1"]);
    });

    it("should go nowhere when no selected cell is in the table", () => {
      expect(at(["gone"], "1")).toEqual([]);
    });
  });

  describe("a merged cell", () => {
    // a1 and b1 show as one cell.
    const TITLE = tableOf([
      [text("Fuel"), text(), text()],
      [text(), text(), text()],
    ]);
    for (const cell of TITLE.rows[0].cells.slice(0, 2)) cell.merge = "m";

    it.each<[string, string[]]>([
      ["when it is selected", ["a1", "b1"]],
      ["when a part of it is the last selected cell", ["a2", "b1"]],
    ])("should take one cell once %s", (_, selected) => {
      expect(paste(TITLE, "Ox", selected).cells).toEqual(["a1"]);
    });

    it("should take each cell of a block, also in the cells that it covers", () => {
      const plan = paste(TITLE, "Ox\tFuel", ["a1", "b1"]);
      expect(plan.cells).toEqual(["a1", "b1"]);
      expect(shown(TITLE, plan)[0]).toEqual(["Ox", "Fuel", ""]);
    });
  });

  describe("namesInList", () => {
    it.each<[string, string, string[]]>([
      ["two names", "pressure\nflow", ["pressure", "flow"]],
      ["names with an empty line between", "pressure\n\nflow", ["pressure", "flow"]],
      ["one name", "pressure", []],
      ["a block of two columns", "pressure\tpsi\nlevel\tmm", []],
      ["a list that holds a number", "pressure\n12.5", []],
    ])("should read %s", (_, clipboard, expected) => {
      expect(Paste.namesInList(Paste.parse(clipboard))).toEqual(expected);
    });
  });

  describe("planOf", () => {
    it("should put each text in its text cell, and add the rows and columns", () => {
      const plan = paste(EMPTY, "Tank\tpsi\nLine\tmm", ["b2"]);
      expect(shown(EMPTY, plan)).toEqual([
        ["", "", ""],
        ["", "Tank", "psi"],
        ["", "Line", "mm"],
      ]);
      expect(plan.cells).toHaveLength(4);
      expect(plan.cells[0]).toBe("b2");
      expect(plan.hasText).toBe(true);
      expect(plan.missing).toEqual([]);
    });

    it("should keep the name of a channel as text in a text cell", () => {
      const plan = paste(EMPTY, "pressure", ["a1"]);
      expect(shown(EMPTY, plan)[0][0]).toBe("pressure");
      expect(plan.names).toEqual([]);
    });

    it("should empty a text cell for an empty text", () => {
      const t = tableOf([[text("Tank"), text("psi")]]);
      expect(shown(t, paste(t, "Line\t", ["a1"]))).toEqual([["Line", ""]]);
    });

    it("should set the channel of a readout and of a control by name", () => {
      const button: Content = { variant: "button" };
      const t = tableOf([[readout(9), button]]);
      const plan = paste(t, "pressure\tvalve_cmd", ["a1"]);
      const [a, b] = table.reduceAll(t, plan.actions).next.rows[0].cells;
      expect(a.config).toMatchObject({ variant: "readout", channel: PRESSURE.key });
      expect(b.config).toMatchObject({ variant: "button", commandChannel: VALVE.key });
      expect(plan.names).toEqual(["pressure", "valve_cmd"]);
      expect(plan.hasText).toBe(false);
    });

    it.each<[string, string]>([
      ["names no channel", "nothing_here"],
      ["names two channels", "twin"],
      ["is a number", "12.5"],
    ])("should keep a filled readout when its text %s, and say so", (_, value) => {
      const t = tableOf([[readout(9)]]);
      const plan = paste(t, value, ["a1"]);
      expect(plan.actions).toEqual([]);
      expect(plan.missing).toEqual([value]);
      expect(plan.cells).toEqual(["a1"]);
    });

    it("should leave a readout alone for an empty text", () => {
      const t = tableOf([[readout(9), text("old")]]);
      const plan = paste(t, "\tnew", ["a1"]);
      expect(shown(t, plan)).toEqual([["readout 9", "new"]]);
      expect(plan.missing).toEqual([]);
    });

    it("should make a text cell of an empty readout whose text names nothing", () => {
      const t = tableOf([[readout()]]);
      const plan = paste(t, "Total: 5", ["a1"]);
      expect(shown(t, plan)).toEqual([["Total: 5"]]);
      expect(plan.missing).toEqual([]);
    });

    it("should look up no number", () => {
      const t = tableOf([[readout(), readout(9)]]);
      expect(paste(t, "12.5\t-1e3", ["a1"]).names).toEqual([]);
    });

    it("should name what a control loses to a channel that it cannot take", () => {
      const button: Content = { variant: "button", label: "Vent", commandChannel: 9 };
      const t = tableOf([[button]]);
      const { losses } = paste(t, "message", ["a1"]);
      expect(losses).toHaveLength(1);
      expect(losses[0]).toMatchObject({ x: 0, y: 0 });
      expect(losses[0].lost.length).toBeGreaterThan(0);
    });
  });

  describe("planListOf", () => {
    const list = (
      t: table.Table,
      clipboard: string,
      selected: string[],
      named = NAMED,
    ) =>
      Paste.planListOf(t, Paste.parse(clipboard), {
        selected,
        named,
        widthOf: () => NAME_WIDTH,
      });

    it("should go down from the cell, and leave the row of an empty line alone", () => {
      const t = tableOf([[text("a")], [text("b")], [text("c")]]);
      const plan = list(t, "pressure\n\nflow", ["a1"]);
      if (plan == null) throw new Error("the paste has no plan");
      expect(shown(t, plan)).toEqual([["readout 1"], ["b"], ["readout 2"]]);
      expect(plan.cells).toEqual(["a1", "a3"]);
      expect(plan.losses.map(({ y }) => y)).toEqual([0, 2]);
    });

    it("should make two readouts of a command and its state", () => {
      const state = channelOf(6, "valve_state", { dataType: DataType.UINT8 });
      const named = new Map([...NAMED, [state.name, [state]]]);
      const plan = list(EMPTY, "valve_cmd\nvalve_state", ["b1"], named);
      if (plan == null) throw new Error("the paste has no plan");
      expect(shown(EMPTY, plan).map((cells) => cells[1])).toEqual([
        "readout 3",
        "readout 6",
      ]);
    });

    it("should add the rows that it needs", () => {
      const plan = list(EMPTY, "pressure\nflow", ["b2"]);
      if (plan == null) throw new Error("the paste has no plan");
      const rows = shown(EMPTY, plan);
      expect(rows).toHaveLength(3);
      expect(rows.map((cells) => cells[1])).toEqual(["", "readout 1", "readout 2"]);
    });

    it("should have no plan when the selected cell is gone", () => {
      expect(list(EMPTY, "pressure\nflow", ["gone"])).toBeNull();
    });
  });
});
