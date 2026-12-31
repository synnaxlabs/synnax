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

import { Table } from "@/table";
import { Fill } from "@/table/fill";
import { LOOK } from "@/table/testutil";

const RED = { type: "fixed", value: [255, 0, 0, 1] };
const THICK = table.lineZ.parse({ width: 3 });
const THIN = table.lineZ.parse({ width: 1 });
const WIDTH = 100;

let nextKey = 1;
const channelOf = (handle: string, dataType = DataType.FLOAT32): channel.Payload =>
  channel.payloadZ.parse({ key: nextKey++, handle, dataType, virtual: true });

const HEATERS = [1, 2, 3, 4, 5, 6].map((i) => channelOf(`ht_${i}`));
const COMMANDS = [1, 2, 3].map((i) => channelOf(`ht_${i}_cmd`));
const [HT_1, HT_2, HT_3] = HEATERS;
const CHANNELS = [...HEATERS, ...COMMANDS];

type Content = Partial<Omit<table.Cell, "config">> & {
  config: Partial<Table.Cell.Config> & Pick<Table.Cell.Config, "variant">;
};

const text = (value = "", rest: Partial<table.Cell> = {}): Content => ({
  config: { variant: "text", value },
  ...rest,
});
const readout = (
  { key }: channel.Payload,
  rest: Partial<table.Cell> = {},
): Content => ({
  config: { variant: "readout", channel: key, units: "degC" },
  ...rest,
});

// Cells are named by their column letter and row number, such as b2.
const tableOf = (rows: Content[][]): table.Table =>
  table.tableZ.parse({
    key: "00000000-0000-4000-8000-000000000001",
    name: "t",
    columns: rows[0].map((_, x) => ({ key: `c${x}`, size: WIDTH })),
    rows: rows.map((cells, y) => ({
      key: `r${y}`,
      size: 40,
      cells: cells.map((cell, x) => ({ key: `${"abcdef"[x]}${y + 1}`, ...cell })),
    })),
  });

const byHandle = (channels: channel.Payload[]) =>
  new Map(Map.groupBy(channels, ({ handle }) => handle));

interface Filled extends Fill.Plan {
  /** The table after the fill. */
  next: table.Table;
}

// Encodes each action as a dispatch does.
const apply = (t: table.Table, actions: table.Action[]): table.Table =>
  actions.reduce(
    (state, action) => table.reduceAll(state, [table.encode(state, action)]).next,
    t,
  );

interface FillOptions extends Partial<Fill.Extent> {
  channels?: channel.Payload[];
}

const fill = (
  t: table.Table,
  selected: string[],
  count: number,
  { direction = "y", channels = CHANNELS }: FillOptions = {},
): Filled => {
  const named = byHandle(channels);
  const options = {
    selected,
    direction,
    count,
    sources: new Map(channels.map((ch) => [ch.key, ch])),
  };
  const names = Fill.planOf(t, { ...options, named: new Map() })?.names ?? [];
  const plan = Fill.planOf(t, {
    ...options,
    named: new Map(names.map((name) => [name, named.get(name) ?? []])),
  });
  if (plan == null) throw new Error("the selection is no block");
  return { ...plan, next: apply(t, plan.actions) };
};

// What each cell shows: its text, or the handles of its channels.
const shown = ({ next }: Filled, channels = CHANNELS): string[][] => {
  const handles = new Map(channels.map(({ key, handle }) => [key, handle]));
  return next.rows.map(({ cells }) =>
    cells.map(({ config }) => {
      const parts: string[] = [];
      Table.Cell.mapChannels(config, (key) => {
        parts.push(handles.get(key) ?? "none");
        return key;
      });
      return parts.length === 0 ? (Table.Cell.textOf(config) ?? "") : parts.join(" ");
    }),
  );
};

const labels = ({ cells }: Fill.Plan): string[] =>
  cells.map(({ labels }) => labels.map(({ text }) => text).join(" "));

const EMPTY = Array.from({ length: 4 }, () => [text(), text()]);

describe("a fill of a table", () => {
  it("should continue text and channels down", () => {
    const t = tableOf([[text("Heater 1"), readout(HT_1)], ...EMPTY]);
    const plan = fill(t, ["a1", "b1"], 2);
    expect(shown(plan)).toEqual([
      ["Heater 1", "ht_1"],
      ["Heater 2", "ht_2"],
      ["Heater 3", "ht_3"],
      ["", ""],
      ["", ""],
    ]);
    expect(plan.cells.map(({ key }) => key)).toEqual(["a2", "a3", "b2", "b3"]);
    expect(labels(plan)).toEqual(["Heater 2", "Heater 3", "ht_2", "ht_3"]);
    expect(plan.missing).toEqual([]);
  });

  it("should keep the step of several cells", () => {
    const t = tableOf([[readout(HT_1)], [readout(HT_3)], [text()]]);
    expect(shown(fill(t, ["a1", "a2"], 1))).toEqual([["ht_1"], ["ht_3"], ["ht_5"]]);
  });

  it("should go up, and stop at the first row", () => {
    const t = tableOf([[text()], [text()], [readout(HT_3)]]);
    expect(shown(fill(t, ["a3"], -5))).toEqual([["ht_1"], ["ht_2"], ["ht_3"]]);
  });

  it("should go to the right and to the left", () => {
    const t = tableOf([[text(), readout(HT_2), text()]]);
    const direction = "x";
    expect(shown(fill(t, ["b1"], 1, { direction }))).toEqual([["", "ht_2", "ht_3"]]);
    expect(shown(fill(t, ["b1"], -1, { direction }))).toEqual([["ht_1", "ht_2", ""]]);
  });

  it("should continue the command and the state of a control", () => {
    const config = {
      variant: "setpoint",
      stateChannel: HT_1.key,
      commandChannel: COMMANDS[0].key,
    } as const;
    const plan = fill(tableOf([[{ config }], [text()]]), ["a1"], 1);
    expect(shown(plan)[1]).toEqual(["ht_2 ht_2_cmd"]);
    expect(labels(plan)).toEqual(["ht_2 ht_2_cmd"]);
  });

  it("should continue the other channels of a sparkline, and drop one it cannot", () => {
    const [, , , , HT_5, HT_6] = HEATERS;
    const config = {
      variant: "readout",
      channel: HT_1.key,
      sparkline: { channels: [HT_5.key, HT_6.key] },
    } as unknown as Content["config"];
    const plan = fill(tableOf([[{ config }], [text()]]), ["a1"], 1);
    expect(shown(plan)[1]).toEqual(["ht_2 ht_6"]);
    expect(plan.missing).toEqual([["ht_7"]]);
  });

  it("should repeat a channel whose handle has no number", () => {
    const chamber = channelOf("chamber");
    const channels = [chamber];
    const plan = fill(tableOf([[readout(chamber)], [text()]]), ["a1"], 1, { channels });
    expect(shown(plan, channels)).toEqual([["chamber"], ["chamber"]]);
    expect(plan.names).toEqual([]);
  });

  describe("a channel that it cannot tell", () => {
    it("should stay empty when no channel has the path", () => {
      const last = HEATERS[5];
      const plan = fill(tableOf([[readout(last)], [text()]]), ["a1"], 1);
      expect(shown(plan)[1]).toEqual(["none"]);
      expect(plan.cells[0].labels).toEqual([{ text: "No channel", empty: true }]);
      expect(plan.missing).toEqual([["ht_7"]]);
    });

    it("should tell once that a control has neither of its channels", () => {
      const config = {
        variant: "setpoint",
        stateChannel: HEATERS[5].key,
        commandChannel: COMMANDS[2].key,
      } as const;
      const plan = fill(tableOf([[{ config }], [text()]]), ["a1"], 1);
      expect(shown(plan)[1]).toEqual(["none none"]);
      expect(labels(plan)).toEqual(["No channel"]);
      expect(plan.missing).toEqual([["ht_7"], ["ht_4_cmd"]]);
    });

    it("should stay empty when two handles fit", () => {
      const channels = ["r1_c1", "r1_c2", "r2_c1"].map((handle) => channelOf(handle));
      const t = tableOf([[readout(channels[0])], [text()]]);
      const plan = fill(t, ["a1"], 1, { channels });
      expect(shown(plan, channels)[1]).toEqual(["none"]);
      expect(labels(plan)).toEqual(["2 channels fit"]);
      expect(plan.missing).toEqual([["r2_c1", "r1_c2"]]);
    });

    it("should stay empty when two channels share the handle", () => {
      const channels = ["ht_1", "ht_2", "ht_2"].map((handle) => channelOf(handle));
      const t = tableOf([[readout(channels[0])], [text()]]);
      expect(shown(fill(t, ["a1"], 1, { channels }), channels)[1]).toEqual(["none"]);
    });

    it("should pass over a channel with another kind of values", () => {
      const channels = [channelOf("ht_1"), channelOf("ht_2", DataType.STRING)];
      const t = tableOf([[readout(channels[0])], [text()]]);
      const plan = fill(t, ["a1"], 1, { channels });
      expect(shown(plan, channels)[1]).toEqual(["none"]);
    });

    it("should stay empty after a deleted channel", () => {
      const t = tableOf([[readout(channelOf("ht_1"))], [text()]]);
      const plan = fill(t, ["a1"], 1);
      expect(plan.next.rows[1].cells[0].config).toMatchObject({ channel: 0 });
      expect(plan.cells[0].labels).toEqual([{ text: "No channel", empty: true }]);
    });

    it("should have no label until its handle is looked up", () => {
      const t = tableOf([[readout(HT_1)], [text()]]);
      const plan = Fill.planOf(t, {
        selected: ["a1"],
        direction: "y",
        count: 1,
        sources: new Map([[HT_1.key, HT_1]]),
        named: new Map(),
      });
      expect(plan?.names).toEqual(["ht_2"]);
      expect(plan?.missing).toEqual([]);
      expect(plan?.cells).toMatchObject([{ key: "a2", labels: [] }]);
    });
  });

  describe("the format", () => {
    it("should copy the look, the lines, and the settings", () => {
      const format = { ...LOOK, borders: { left: THICK, bottom: THIN } };
      const t = tableOf([[readout(HT_1, format)], [text()], [text()]]);
      const { next } = fill(t, ["a1"], 1);
      const [{ config, ...source }] = t.rows[0].cells;
      expect(next.rows[1].cells[0]).toEqual({
        ...source,
        key: "a2",
        config: { ...config, channel: HT_2.key },
      });
    });

    it("should not repeat the line under a header", () => {
      const t = tableOf([
        [text("Header", { borders: { bottom: THICK } })],
        [readout(HT_1)],
        [text()],
      ]);
      const { next } = fill(t, ["a2"], 1);
      expect(next.rows.map(({ cells }) => cells[0].borders)).toEqual([
        { bottom: THICK },
        {},
        {},
      ]);
    });

    it("should clear the format of a cell that it covers", () => {
      const format = { ...LOOK, borders: { left: THICK } };
      const t = tableOf([[text("1")], [text("9", format)]]);
      const [, { cells }] = fill(t, ["a1"], 1).next.rows;
      expect(cells[0]).toMatchObject({ config: { value: "1" }, borders: {} });
      expect(Table.lookOf(cells[0])).toEqual({});
    });
  });

  describe("a merged cell", () => {
    it("should repeat with its color", () => {
      const look = { fillColor: table.cellZ.shape.fillColor.parse(RED), merge: "m" };
      const t = tableOf([
        [text("Tank 1", look), text("", { merge: "m" })],
        [text(), text()],
      ]);
      const { next, merges } = fill(t, ["a1", "b1"], 1);
      const [first, second] = next.rows[1].cells;
      expect(first).toMatchObject({
        config: { value: "Tank 2" },
        fillColor: look.fillColor,
      });
      expect(first.merge).toBeDefined();
      expect(second.merge).toBe(first.merge);
      expect(first.merge).not.toBe("m");
      expect(merges.get("a2")).toMatchObject({ end: { x: 1, y: 1 } });
    });

    it("should not repeat in part", () => {
      const merge = "m";
      const t = tableOf([
        [text("Tank", { merge }), text("", { merge })],
        [text("", { merge }), text("", { merge })],
        [text(), text()],
      ]);
      const { next, merges } = fill(t, ["a1", "b1", "a2", "b2"], 1);
      expect(next.rows[2].cells.map((cell) => cell.merge)).toEqual([
        undefined,
        undefined,
      ]);
      expect([...merges.keys()]).toEqual(["a1", "b1", "a2", "b2"]);
    });

    it("should come apart under a fill, and show its lines", () => {
      const merge = "m";
      const t = tableOf([
        [text("Tank", { borders: { right: THICK } }), text()],
        [text("", { merge }), text("", { merge })],
      ]);
      const { next, merges } = fill(t, ["a1", "b1"], 1);
      expect(merges.size).toBe(0);
      expect(next.rows[1].cells[0].borders).toEqual({ right: THICK });
    });
  });

  describe("past the end of the table", () => {
    it("should add rows, and keep the outer line at the edge", () => {
      const t = tableOf([
        [text("Name"), text("Value")],
        [text("Heater 1"), readout(HT_1, { borders: { bottom: THICK } })],
      ]);
      const plan = fill(t, ["a2", "b2"], 2);
      expect(shown(plan)).toEqual([
        ["Name", "Value"],
        ["Heater 1", "ht_1"],
        ["Heater 2", "ht_2"],
        ["Heater 3", "ht_3"],
      ]);
      expect(plan.next.rows.map(({ cells }) => cells[1].borders)).toEqual([
        {},
        {},
        {},
        { bottom: THICK },
      ]);
    });

    it("should keep the outer line of a last row that it fills", () => {
      const t = tableOf([
        [text("1")],
        [text()],
        [text("", { borders: { bottom: THICK } })],
      ]);
      const { next } = fill(t, ["a1"], 2);
      expect(next.rows.map(({ cells }) => cells[0].borders)).toEqual([
        {},
        {},
        { bottom: THICK },
      ]);
    });

    it("should leave the other cells of a new row without content or units", () => {
      const t = tableOf([[text("Heater 1"), readout(HT_1), readout(HT_3)]]);
      const plan = fill(t, ["b1"], 1);
      expect(shown(plan)).toEqual([
        ["Heater 1", "ht_1", "ht_3"],
        ["", "ht_2", "none"],
      ]);
      const [, second, third] = plan.next.rows[1].cells.map(({ config }) => config);
      expect([second, third]).toMatchObject([{ units: "degC" }, { units: "" }]);
    });

    it("should add columns", () => {
      const t = tableOf([[readout(HT_1)], [text("Heater 1")]]);
      const plan = fill(t, ["a1", "a2"], 2, { direction: "x" });
      expect(shown(plan)).toEqual([
        ["ht_1", "ht_2", "ht_3"],
        ["Heater 1", "Heater 2", "Heater 3"],
      ]);
      expect(plan.next.columns.map(({ size }) => size)).toEqual([WIDTH, WIDTH, WIDTH]);
    });
  });

  describe("the width of a column", () => {
    const button = (): Content => ({ config: { variant: "button", label: "Vent" } });
    const minWidth = Table.Cell.minWidthOf(Table.Cell.defaultConfig("button"));
    const widths = (t: table.Table, direction: "x" | "y"): number[] =>
      fill(t, ["a1"], 1, { direction }).next.columns.map(({ size }) => size);

    it("should grow for a control that needs the room", () => {
      const t = tableOf([[button(), text()]]);
      t.columns[0].size = minWidth + 50;
      t.columns[1].size = minWidth - 20;
      expect(widths(t, "x")).toEqual([minWidth + 50, minWidth]);
    });

    it("should grow with the text size of a setpoint", () => {
      const config = table.cellConfigZ.parse({ variant: "setpoint", level: "h2" });
      const t = tableOf([[{ config }, text()]]);
      const { state: width } = Table.Cell.SETPOINT_WIDTHS.h2;
      t.columns[0].size = width + 50;
      expect(widths(t, "x")).toEqual([width + 50, width]);
    });

    it("should be enough for a cell that takes a part of a merged one", () => {
      const merge = "m";
      const t = tableOf([[button(), text("", { merge }), text("", { merge })]]);
      t.columns[0].size = minWidth + 50;
      t.columns[1].size = minWidth - 20;
      expect(widths(t, "x")).toEqual([minWidth + 50, minWidth, WIDTH]);
    });

    it("should stay as a person set it for the same control", () => {
      const t = tableOf([[button()], [text()]]);
      t.columns[0].size = minWidth - 20;
      expect(widths(t, "y")).toEqual([minWidth - 20]);
    });
  });

  it("should come back whole on undo", () => {
    const format = { fillColor: RED, borders: { bottom: THICK } };
    const t = tableOf([
      [text("Heater 1"), readout(HT_1)],
      [text("lost", format as Partial<table.Cell>), text()],
    ]);
    const { actions } = fill(t, ["a1", "b1"], 3);
    const encoded = actions.map((action) => table.encode(t, action));
    const { next, inverse } = table.reduceAll(t, encoded);
    expect(next.rows).toHaveLength(4);
    expect(table.reduceAll(next, inverse).next).toEqual(t);
  });

  it("should do nothing to a selection that is no block, or with no distance", () => {
    const t = tableOf(EMPTY);
    const options = { direction: "y", sources: new Map(), named: new Map() } as const;
    expect(Fill.planOf(t, { ...options, selected: ["a1", "b2"], count: 1 })).toBeNull();
    expect(Fill.planOf(t, { ...options, selected: ["a1"], count: 0 })).toBeNull();
  });

  it("should list the channels of the selected cells once", () => {
    const t = tableOf([
      [readout(HT_1), readout(HT_1)],
      [readout(HT_2), text()],
    ]);
    expect(Fill.sourcesOf(t, ["a1", "b1", "b2"])).toEqual([HT_1.key]);
  });
});
