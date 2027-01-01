// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { color, DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { Table } from "@/table";
import { Drop } from "@/table/drop";

const channelOf = (
  key: number,
  name: string,
  dataType: DataType = DataType.FLOAT32,
): Channel.Dropped => ({ key, handle: name, name, dataType });

const PRESSURE = channelOf(1, "pressure");
const TEMPERATURE = channelOf(2, "temperature");
const FLOW = channelOf(3, "flow");
const VALVE_CMD = channelOf(4, "valve_cmd", DataType.UINT8);
const VALVE_STATE = channelOf(5, "valve_state", DataType.UINT8);
const HEATER_CMD = channelOf(6, "heater_cmd");
const HEATER = channelOf(7, "heater");
const MESSAGE = channelOf(8, "message", DataType.STRING);

const WIDTH = 100;
const NAME_WIDTH = 150;

type Content = Partial<Table.Cell.Config> & Pick<Table.Cell.Config, "variant">;

const TEXT: Content = { variant: "text" };
const NOTE: Content = { variant: "text", value: "Note" };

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

// A plan, with the table after its actions.
interface Planned extends Drop.Plan {
  next: table.Table;
}

const drop = (
  t: table.Table,
  channels: Channel.Dropped[],
  target: string | null,
  selected: string[] = [],
): Planned => {
  const plan = Drop.planOf(t, Channel.dropEntriesOf(channels), {
    target,
    selected,
    widthOf: () => NAME_WIDTH,
  });
  return { ...plan, next: table.reduceAll(t, plan.actions).next };
};

// What each cell shows: its text, or its type and the channels it holds.
const shown = ({ next }: Pick<Planned, "next">): string[][] =>
  next.rows.map(({ cells }) =>
    cells.map(({ config }) => {
      switch (config.variant) {
        case "text":
          return config.value;
        case "readout":
          return `readout ${config.channel}`;
        case "button":
          return `button ${config.commandChannel}`;
        default:
          return `${config.variant} ${config.stateChannel} ${config.commandChannel}`;
      }
    }),
  );

const lost = ({ cells }: Drop.Plan): string[][] =>
  cells.flatMap(({ lost }) => (lost.length === 0 ? [] : [lost]));

describe("a drop of channels on a table", () => {
  describe("planOf", () => {
    it("should fill down from the cell under the pointer", () => {
      const plan = drop(
        tableOf([
          [NOTE, TEXT],
          [NOTE, TEXT],
          [NOTE, TEXT],
        ]),
        [PRESSURE, FLOW],
        "b2",
      );
      expect(shown(plan)).toEqual([
        ["Note", ""],
        ["Note", "readout 1"],
        ["Note", "readout 3"],
      ]);
      expect(plan.cells.map(({ label }) => label)).toEqual(["pressure", "flow"]);
      expect(lost(plan)).toEqual([]);
    });

    it("should add the rows that it needs, with the look of the last one", () => {
      const redline = color.scaleZ.parse({
        bands: [{ key: "a", threshold: 80, color: "#ff0000" }],
      });
      const enumeration = "00000000-0000-4000-8000-000000000002";
      const facts = { units: "psi", redline, enumeration };
      const last: Content[] = [
        NOTE,
        { variant: "readout", channel: 9, notation: "scientific", ...facts },
      ];
      const plan = drop(tableOf([last]), [PRESSURE, FLOW], "b1");
      expect(shown(plan)).toEqual([
        ["Note", "readout 1"],
        ["flow", "readout 3"],
      ]);
      const [kept, added] = plan.next.rows.map(({ cells }) => cells[1].config);
      expect(kept).toMatchObject(facts);
      expect(added).toEqual({
        ...Table.Cell.defaultConfig("readout"),
        channel: 3,
        notation: "scientific",
      });
      expect(lost(plan)).toEqual([]);
    });

    it.each<[string, Content, Channel.Dropped[], string]>([
      ["one channel under a switch", { variant: "switch" }, [PRESSURE], "readout 1"],
      [
        "a command and state under a select",
        { variant: "select" },
        [HEATER_CMD, HEATER],
        "setpoint 7 6",
      ],
      [
        "a uint8 pair under a setpoint",
        { variant: "setpoint" },
        [VALVE_CMD, VALVE_STATE],
        "switch 5 4",
      ],
    ])("should make the type of %s in a new row", (_, above, channels, expected) => {
      const config = { ...above, stateChannel: 9, commandChannel: 10 };
      const plan = drop(tableOf([[NOTE, config]]), channels, null);
      expect(shown(plan)[1][1]).toBe(expected);
      expect(lost(plan)).toEqual([]);
    });

    it("should keep the outer line of the table under the rows that it adds", () => {
      const line = table.lineZ.parse({ width: 2 });
      const t = tableOf([
        [NOTE, TEXT],
        [NOTE, TEXT],
      ]);
      for (const cell of t.rows[1].cells) cell.borders.bottom = line;
      const { next } = drop(t, [PRESSURE, FLOW], null);
      const drawn = next.rows.map(({ cells }) =>
        cells.map(({ borders }) => borders.bottom != null),
      );
      const none = [false, false];
      expect(drawn).toEqual([none, none, none, [true, true]]);
    });

    it("should keep the fill of a cell, and repeat it in the rows that it adds", () => {
      const fillColor = { type: "fixed", value: color.construct("#ff0000") } as const;
      const t = tableOf([[NOTE, { variant: "readout" }]]);
      t.rows[0].cells[1].fillColor = fillColor;
      const { next } = drop(t, [PRESSURE, FLOW], "b1");
      expect(next.rows.map(({ cells }) => cells[1].fillColor)).toEqual([
        fillColor,
        fillColor,
      ]);
    });

    it("should plan the sizes that the table has after it", () => {
      const t = tableOf([[NOTE, TEXT]]);
      const plans = [
        drop(t, [VALVE_CMD, VALVE_STATE, PRESSURE], null),
        drop(t, [PRESSURE, HEATER_CMD, HEATER], "b1", ["a1", "b1"]),
      ];
      for (const { grown, next } of plans) {
        const sizesOf = ({ rows, columns }: table.Table) =>
          [rows, columns].map((items) => items.map(({ key, size }) => [key, size]));
        expect(sizesOf(grown)).toEqual(sizesOf(next));
      }
    });

    it("should clear the units of the cells that it adds and does not fill", () => {
      const readout: Content = { variant: "readout", channel: 9, units: "psi" };
      const unitsOf = ({ next }: Planned): string[][] =>
        next.rows.map(({ cells }) =>
          cells.map(({ config }) => (config.variant === "readout" ? config.units : "")),
        );
      const t = tableOf([[NOTE, readout, readout]]);
      expect(unitsOf(drop(t, [PRESSURE], null))).toEqual([
        ["", "psi", "psi"],
        ["", "", ""],
      ]);
      const tall = tableOf([
        [readout, readout],
        [readout, readout],
      ]);
      const wide = drop(tall, [PRESSURE, FLOW, TEMPERATURE], "a1", ["a1", "b1"]);
      expect(unitsOf(wide)).toEqual([
        ["psi", "psi", ""],
        ["psi", "psi", ""],
      ]);
    });

    it("should add rows at the end with no cell under the pointer", () => {
      const plan = drop(tableOf([[NOTE, TEXT]]), [PRESSURE, FLOW], null);
      expect(shown(plan)).toEqual([
        ["Note", ""],
        ["pressure", "readout 1"],
        ["flow", "readout 3"],
      ]);
    });

    it("should fill a table with no content before it adds a row", () => {
      const empty = tableOf([
        [TEXT, TEXT],
        [TEXT, TEXT],
      ]);
      expect(shown(drop(empty, [PRESSURE, FLOW, TEMPERATURE], null))).toEqual([
        ["pressure", "readout 1"],
        ["flow", "readout 3"],
        ["temperature", "readout 2"],
      ]);
    });

    it("should add a column to a table that has only rows", () => {
      const bare = { ...tableOf([[TEXT], [TEXT]]), columns: [] };
      const t = { ...bare, rows: bare.rows.map((row) => ({ ...row, cells: [] })) };
      expect(shown(drop(t, [PRESSURE], null))).toEqual([["readout 1"], [""]]);
    });

    it("should fill a table with no cells", () => {
      const none = { ...tableOf([[TEXT]]), rows: [], columns: [] };
      expect(shown(drop(none, [PRESSURE, FLOW], null))).toEqual([
        ["readout 1"],
        ["readout 3"],
      ]);
    });

    describe("the name of a channel", () => {
      it("should go in the first column of an empty row", () => {
        const plan = drop(tableOf([[TEXT, TEXT, TEXT]]), [PRESSURE], "c1");
        expect(shown(plan)).toEqual([["pressure", "", "readout 1"]]);
        expect(plan.cells).toMatchObject([
          { x: 2, y: 0, label: "Readout" },
          { x: 0, y: 0, label: "pressure" },
        ]);
      });

      it("should move the channel out of the first column", () => {
        const plan = drop(tableOf([[TEXT, TEXT]]), [PRESSURE], "a1");
        expect(shown(plan)).toEqual([["pressure", "readout 1"]]);
      });

      it.each<[string, Content[]]>([
        ["when the row has content", [NOTE, TEXT, TEXT]],
        ["when the first cell is not text", [{ variant: "readout" }, TEXT, TEXT]],
      ])("should not show %s", (_, row) => {
        const t = tableOf([row]);
        const [[before]] = shown({ next: t });
        expect(shown(drop(t, [PRESSURE], "b1"))).toEqual([[before, "readout 1", ""]]);
      });

      it("should not show in a table of one column", () => {
        expect(shown(drop(tableOf([[TEXT]]), [PRESSURE], "a1"))).toEqual([
          ["readout 1"],
        ]);
      });

      it("should widen the first column, and never make it narrower", () => {
        const t = tableOf([[TEXT, TEXT]]);
        const sizes = ({ next }: Planned) => next.columns.map(({ size }) => size);
        expect(sizes(drop(t, [PRESSURE], "b1"))).toEqual([NAME_WIDTH, WIDTH]);
        const wide = {
          ...t,
          columns: t.columns.map((c) => ({ ...c, size: NAME_WIDTH * 2 })),
        };
        expect(sizes(drop(wide, [PRESSURE], "b1"))).toEqual([
          NAME_WIDTH * 2,
          NAME_WIDTH * 2,
        ]);
      });
    });

    describe("a selected block", () => {
      const t = tableOf([
        [NOTE, TEXT, TEXT],
        [NOTE, TEXT, TEXT],
      ]);

      it("should fill to the right when the block is one row", () => {
        const plan = drop(t, [PRESSURE, FLOW], "c1", ["b1", "c1"]);
        expect(shown(plan)[0]).toEqual(["Note", "readout 1", "readout 3"]);
      });

      it("should add the columns that a row needs", () => {
        const plan = drop(t, [PRESSURE, FLOW, TEMPERATURE], "b1", ["b1", "c1"]);
        expect(shown(plan)).toEqual([
          ["Note", "readout 1", "readout 3", "readout 2"],
          ["Note", "", "", ""],
        ]);
      });

      it("should start at the first cell of a taller block", () => {
        const plan = drop(t, [PRESSURE, FLOW], "b2", ["b1", "b2"]);
        expect(shown(plan)).toEqual([
          ["Note", "readout 1", ""],
          ["Note", "readout 3", ""],
        ]);
      });

      it.each<[string, Channel.Dropped[], string[]]>([
        ["one channel", [PRESSURE], ["b1", "b2"]],
        ["a selection with gaps", [PRESSURE, FLOW], ["a1", "b2"]],
        ["a selection elsewhere", [PRESSURE, FLOW], ["b1", "c1"]],
      ])("should start under the pointer for %s", (_, channels, selected) => {
        expect(shown(drop(t, channels, "b2", selected))[1][1]).toBe("readout 1");
      });
    });

    describe("a cell with content", () => {
      it("should keep the type and the look of a cell that the channel fits", () => {
        const readout: Content = { variant: "readout", channel: 9, units: "psi" };
        const plan = drop(tableOf([[readout, NOTE]]), [PRESSURE], "a1");
        expect(plan.next.rows[0].cells[0].config).toMatchObject({
          ...readout,
          channel: 1,
        });
        expect(lost(plan)).toEqual([]);
      });

      it.each<[string, Channel.Dropped[], Content, string]>([
        ["the state", [VALVE_STATE], { variant: "switch" }, "switch 5 0"],
        ["the command", [VALVE_CMD], { variant: "switch" }, "switch 0 4"],
        ["the command", [VALVE_CMD], { variant: "button", label: "Go" }, "button 4"],
        ["both", [VALVE_CMD, VALVE_STATE], { variant: "select" }, "select 5 4"],
        ["the command", [VALVE_CMD], { variant: "readout" }, "readout 4"],
      ])("should set %s of a control", (_, channels, content, expected) => {
        const plan = drop(tableOf([[content, NOTE]]), channels, "a1");
        expect(shown(plan)[0][0]).toBe(expected);
        expect(lost(plan)).toEqual([]);
      });

      it.each<[string, Channel.Dropped[], Content, string, string[]]>([
        ["text", [PRESSURE], NOTE, "readout 1", ["text"]],
        [
          "a button that a state does not fit",
          [VALVE_STATE],
          { variant: "button", label: "Go", commandChannel: 3 },
          "readout 5",
          ["label", "command channel"],
        ],
        [
          "a button that a pair does not fit",
          [VALVE_CMD, VALVE_STATE],
          { variant: "button", label: "Go", commandChannel: 3 },
          "switch 5 4",
          ["label"],
        ],
        [
          "a readout that a pair does not fit",
          [HEATER_CMD, HEATER],
          { variant: "readout", channel: 3, sparkline: { visible: true } } as Content,
          "setpoint 7 6",
          ["sparkline"],
        ],
        [
          "a control that a text channel does not fit",
          [MESSAGE],
          { variant: "setpoint", stateChannel: 3, commandChannel: 4 },
          "readout 8",
          ["command channel"],
        ],
      ])("should change %s, and tell what it loses", (_, channels, content, to, l) => {
        const plan = drop(tableOf([[content, NOTE]]), channels, "a1");
        expect(shown(plan)[0][0]).toBe(to);
        expect(lost(plan)).toEqual([l]);
      });
    });

    describe("a merged cell", () => {
      const merged = (rows: Content[][], ...keys: string[]): table.Table => {
        const t = tableOf(rows);
        for (const cell of t.rows.flatMap(({ cells }) => cells))
          if (keys.includes(cell.key)) cell.merge = "m";
        return t;
      };
      const EMPTY = [TEXT, TEXT, TEXT];

      it("should take one channel, also with the pointer on its far end", () => {
        const t = merged([EMPTY, EMPTY], "b1", "c1");
        expect(shown(drop(t, [PRESSURE, FLOW], "c1"))).toEqual([
          ["pressure", "readout 1", ""],
          ["flow", "readout 3", ""],
        ]);
      });

      it("should fill down from a wide one that is the whole selection", () => {
        const t = merged([EMPTY, EMPTY], "b1", "c1");
        expect(shown(drop(t, [PRESSURE, FLOW], "b1", ["b1", "c1"]))).toEqual([
          ["pressure", "readout 1", ""],
          ["flow", "readout 3", ""],
        ]);
      });

      it("should fill to the right from tall ones side by side", () => {
        const t = merged([EMPTY, EMPTY, EMPTY], "b1", "b2");
        for (const cell of t.rows.flatMap(({ cells }) => cells))
          if (cell.key === "c1" || cell.key === "c2") cell.merge = "n";
        expect(
          shown(drop(t, [PRESSURE, FLOW], "b1", ["b1", "b2", "c1", "c2"])),
        ).toEqual([
          ["", "readout 1", "readout 3"],
          ["", "", ""],
          ["", "", ""],
        ]);
      });

      it("should be passed by the next channel when it is tall", () => {
        const t = merged([EMPTY, EMPTY, EMPTY], "b1", "b2");
        expect(shown(drop(t, [PRESSURE, FLOW], "b2"))).toEqual([
          ["pressure", "readout 1", ""],
          ["", "", ""],
          ["flow", "readout 3", ""],
        ]);
      });

      it("should not take a name in a cell that it covers", () => {
        const t = merged([EMPTY, EMPTY], "a1", "a2");
        expect(shown(drop(t, [PRESSURE, FLOW], "b1"))).toEqual([
          ["pressure", "readout 1", ""],
          ["", "readout 3", ""],
        ]);
      });

      it("should take the channel when it fills the first two columns", () => {
        const t = merged([EMPTY, [NOTE, NOTE, TEXT]], "a1", "b1");
        expect(shown(drop(t, [PRESSURE], "a1"))).toEqual([
          ["readout 1", "", ""],
          ["Note", "Note", ""],
        ]);
      });

      it("should leave the channel in the first column when it is beside it", () => {
        const t = merged([[NOTE, NOTE, TEXT], EMPTY, EMPTY], "b1", "b2");
        expect(shown(drop(t, [PRESSURE], "a2"))).toEqual([
          ["Note", "Note", ""],
          ["readout 1", "", ""],
          ["", "", ""],
        ]);
      });

      it("should take the name of a channel beside it", () => {
        const t = merged([EMPTY], "a1", "b1");
        expect(shown(drop(t, [PRESSURE], "c1"))).toEqual([
          ["pressure", "", "readout 1"],
        ]);
      });

      it("should widen only by what all of it lacks", () => {
        const t = merged([[NOTE, TEXT, TEXT]], "b1", "c1");
        for (const column of t.columns) column.size = 40;
        const { columns } = drop(t, [VALVE_CMD, VALVE_STATE], "b1").next;
        const minWidth = Table.Cell.minWidthOf(Table.Cell.defaultConfig("switch"));
        expect(columns.map(({ size }) => size)).toEqual([40, 40, minWidth - 40]);
      });
    });

    it("should widen a column that is too narrow for a control", () => {
      const t = tableOf([[NOTE, TEXT]]);
      const narrow = { ...t, columns: t.columns.map((c) => ({ ...c, size: 40 })) };
      const plan = drop(narrow, [VALVE_CMD, VALVE_STATE], "b1");
      expect(plan.next.columns.map(({ size }) => size)).toEqual([
        40,
        Table.Cell.minWidthOf(Table.Cell.defaultConfig("switch")),
      ]);
    });

    it("should keep the width of a column whose cell keeps its type", () => {
      const t = tableOf([[NOTE, { variant: "switch" }]]);
      const narrow = { ...t, columns: t.columns.map((c) => ({ ...c, size: 40 })) };
      const plan = drop(narrow, [VALVE_CMD, VALVE_STATE], "b1");
      expect(shown(plan)).toEqual([["Note", "switch 5 4"]]);
      expect(plan.next.columns.map(({ size }) => size)).toEqual([40, 40]);
    });

    it("should undo as one step", () => {
      const t = tableOf([[NOTE, TEXT]]);
      const { actions, next } = drop(t, [PRESSURE, FLOW], null);
      expect(table.reduceAll(next, table.reduceAll(t, actions).inverse).next).toEqual(
        t,
      );
    });
  });
});
