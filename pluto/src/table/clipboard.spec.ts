// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type project, table, text } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { Status } from "@synnaxlabs/lyra/status";
import { color, DataType, uuid } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { type ClipboardEvent, createElement, type PropsWithChildren } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Table } from "@/table";
import { LOOK } from "@/table/testutil";
import {
  createAsyncSynnaxWrapper,
  renderHookSuspended,
  stubPasteRefused,
} from "@/testutil";

const client = createTestClient();

// makeClipboardEvent fakes the minimum DataTransfer surface useClipboard reads/writes.
// preventDefault is captured so tests can assert handlers actually claimed the event.
const makeClipboardEvent = (
  initialData: Record<string, string> = {},
): ClipboardEvent<HTMLElement> & { _data: Record<string, string> } => {
  const data: Record<string, string> = { ...initialData };
  let prevented = false;
  return {
    preventDefault: () => {
      prevented = true;
    },
    get defaultPrevented() {
      return prevented;
    },
    clipboardData: {
      setData: (type: string, value: string) => {
        data[type] = value;
      },
      getData: (type: string) => data[type] ?? "",
      get types() {
        return Object.keys(data);
      },
    },
    _data: data,
  } as unknown as ClipboardEvent<HTMLElement> & {
    _data: Record<string, string>;
  };
};

const MIME = "web application/synnax-table+json";

const valueCfg = (units: string): table.CellConfig =>
  table.cellConfigZ.parse({ variant: "readout", units });
const textCfg = (value: string): table.CellConfig =>
  table.cellConfigZ.parse({ variant: "text", value });

const cell = (key: string, config: table.CellConfig): table.Cell => ({
  key,
  config,
  borders: {},
});

// configOf returns the config of the cell with the given key, if a row holds it.
const configOf = (t: table.Table | undefined, key: string) =>
  t?.rows.flatMap((r) => r.cells).find((c) => c.key === key)?.config;

describe("table clipboard", () => {
  let wrapper: React.FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const createTable = async (
    options: Partial<Pick<table.New, "project" | "rows" | "columns">> = {},
  ) => {
    const project =
      options.project ??
      (await client.projects.create({ name: `clipboard_ws_${uuid.create()}` })).key;
    return await client.tables.create({
      name: `clipboard_test_${uuid.create()}`,
      rows: [
        {
          size: 30,
          cells: [
            cell("a", valueCfg("A")),
            cell("b", valueCfg("B")),
            cell("c", valueCfg("C")),
          ],
        },
        {
          size: 30,
          cells: [
            cell("d", textCfg("D")),
            cell("e", textCfg("E")),
            cell("f", textCfg("F")),
          ],
        },
        {
          size: 30,
          cells: [
            cell("g", valueCfg("G")),
            cell("h", valueCfg("H")),
            cell("i", valueCfg("I")),
          ],
        },
      ],
      columns: [{ size: 80 }, { size: 80 }, { size: 80 }],
      ...options,
      project,
    });
  };

  const loadTable = async (key: table.Key) => {
    const retrieve = await renderHookSuspended(() => Table.use({ key }), { wrapper });
    await waitFor(() => expect(retrieve.result.current).toBeDefined());
    return retrieve;
  };

  // Loads a table and renders its clipboard with the given selection.
  const renderClipboardOf = async (
    key: table.Key,
    selected: string[],
    props: Partial<Table.UseClipboardParams> = {},
  ) => {
    await loadTable(key);
    const hook = renderHook(
      () => ({
        retrieve: Table.use({ key }),
        clipboard: Table.useClipboard({ key, selected, ...props }),
        notifications: Status.useNotifications(),
      }),
      { wrapper },
    );
    await waitFor(() => expect(hook.result.current.retrieve).toBeDefined());
    return hook.result;
  };

  const renderClipboard = async (
    selected: string[],
    props?: Partial<Table.UseClipboardParams>,
  ) => await renderClipboardOf((await createTable()).key, selected, props);

  const pasteEvent = (cells: unknown[], version = 3) =>
    makeClipboardEvent({ [MIME]: JSON.stringify({ version, cells, inlines: {} }) });

  describe("copy", () => {
    it("writes a payload to clipboardData normalized to the top-left of the selection", async () => {
      const result = await renderClipboard(["e", "f", "h", "i"]);
      const ev = makeClipboardEvent();
      act(() => result.current.clipboard.onCopy(ev));
      expect(ev.defaultPrevented).toBe(true);
      const payload = JSON.parse(ev._data[MIME]) as {
        version: number;
        cells: Array<{ row: number; col: number; config: table.CellConfig }>;
      };
      expect(payload.version).toEqual(3);
      const positions = new Map(
        payload.cells.map((c) => [`${c.row},${c.col}`, c.config.variant]),
      );
      expect(positions.get("0,0")).toEqual("text");
      expect(positions.get("0,1")).toEqual("text");
      expect(positions.get("1,0")).toEqual("readout");
      expect(positions.get("1,1")).toEqual("readout");
    });

    it("leaves the copy of a control's own field to the browser", async () => {
      const result = await renderClipboard(["a"]);
      const target = document.createElement("input");
      const ev = { ...makeClipboardEvent(), target };
      act(() => result.current.clipboard.onCopy(ev));
      expect(ev._data).toEqual({});
    });

    it("writes what the cells show, as a block that a spreadsheet reads", async () => {
      const result = await renderClipboard(["b", "c", "e", "f"], {
        textOf: (key) => (key === "b" ? "12.50" : ""),
      });
      const ev = makeClipboardEvent();
      act(() => result.current.clipboard.onCopy(ev));
      expect(ev._data["text/plain"]).toEqual("12.50\t\nE\tF");
    });

    it("warns when it writes a cell before the table has read its value", async () => {
      const result = await renderClipboard(["a", "b"], {
        textOf: (key) => (key === "b" ? "12.50" : null),
      });
      const e = makeClipboardEvent();
      act(() => result.current.clipboard.onCopy(e));
      expect(e._data["text/plain"]).toBe("\t12.50");
      expect(result.current.notifications.statuses).toMatchObject([
        { variant: "warning", message: "Some values were not copied" },
      ]);
    });

    it("leaves a cell between them empty when it was not copied", async () => {
      const result = await renderClipboard(["d", "f"]);
      const ev = makeClipboardEvent();
      act(() => result.current.clipboard.onCopy(ev));
      expect(ev._data["text/plain"]).toEqual("D\t\tF");
    });

    it("is a no-op when selection is empty", async () => {
      const result = await renderClipboard([]);
      const ev = makeClipboardEvent();
      act(() => result.current.clipboard.onCopy(ev));
      expect(ev.defaultPrevented).toBe(false);
      expect(ev._data[MIME]).toBeUndefined();
    });
  });

  describe("a menu paste in another table", () => {
    // Copies cells of one table, puts text on the clipboard, and pastes in another.
    const pasteInAnother = async (
      copied: string[],
      { text, into }: { text?: string; into: string },
    ) => {
      const Base = wrapper;
      const { Provider } = clipboard;
      wrapper = ({ children }) =>
        createElement(Base, null, createElement(Provider, null, children));
      const [from, to] = [await createTable(), await createTable()];
      await loadTable(from.key);
      await loadTable(to.key);
      const container = { current: document.createElement("div") };
      const { result } = renderHook(
        () => ({
          from: Table.useClipboard({ key: from.key, selected: copied }),
          to: Table.useClipboard({ key: to.key, selected: [into], container }),
          pasted: Table.use({ key: to.key }),
        }),
        { wrapper },
      );
      container.current.addEventListener("paste", (e) =>
        result.current.to.onPaste(e as unknown as ClipboardEvent<HTMLElement>),
      );
      act(() => result.current.from.onCopy(makeClipboardEvent()));
      stubPasteRefused(text);
      await act(async () => result.current.to.paste());
      return () => configOf(result.current.pasted, into);
    };

    it("brings the live cell while the clipboard holds its text", async () => {
      const pasted = await pasteInAnother(["a"], { text: "", into: "e" });
      await waitFor(() => expect(pasted()).toMatchObject(valueCfg("A")));
    });

    it("brings the text that something else copied after it", async () => {
      const pasted = await pasteInAnother(["d"], { text: "PT-101", into: "e" });
      await waitFor(() => expect(pasted()).toMatchObject(textCfg("PT-101")));
    });

    it("brings the last copy when the page cannot read the clipboard", async () => {
      const pasted = await pasteInAnother(["d"], { into: "e" });
      await waitFor(() => expect(pasted()).toMatchObject(textCfg("D")));
    });
  });

  describe("cut", () => {
    it("writes the cells and hands them over to erase", async () => {
      const onCut = vi.fn();
      const result = await renderClipboard(["d", "e"], { onCut });
      const e = makeClipboardEvent();
      act(() => result.current.clipboard.onCut(e));
      expect(JSON.parse(e._data[MIME]).cells).toHaveLength(2);
      expect(onCut).toHaveBeenCalledExactlyOnceWith(["d", "e"]);
    });

    it("erases nothing on a copy, or when it wrote nothing", async () => {
      const onCut = vi.fn();
      const result = await renderClipboard(["d"], { onCut });
      act(() => result.current.clipboard.onCopy(makeClipboardEvent()));
      expect(onCut).not.toHaveBeenCalled();
      const empty = await renderClipboard([], { onCut });
      act(() => empty.current.clipboard.onCut(makeClipboardEvent()));
      expect(onCut).not.toHaveBeenCalled();
    });
  });

  describe("paste over a block", () => {
    const text = (value: string, row: number, col: number) => ({
      row,
      col,
      config: textCfg(value),
      borders: {},
    });

    const valuesAfter = async (selected: string[], cells: unknown[]) => {
      const onPaste = vi.fn();
      const result = await renderClipboard(selected, { onPaste });
      act(() => result.current.clipboard.onPaste(pasteEvent(cells)));
      await waitFor(() => expect(onPaste).toHaveBeenCalledOnce());
      const t = result.current.retrieve;
      const values = t?.rows.map((r) =>
        r.cells.map(({ config }) => (config.variant === "text" ? config.value : "")),
      );
      return { values, written: onPaste.mock.calls[0][0] };
    };

    it("repeats one cell over the whole block", async () => {
      const { values, written } = await valuesAfter(
        ["a", "b", "d", "e"],
        [text("1", 0, 0)],
      );
      expect(values).toEqual([
        ["1", "1", ""],
        ["1", "1", "F"],
        ["", "", ""],
      ]);
      expect(written).toEqual(["a", "b", "d", "e"]);
    });

    it("repeats a copy that fits a whole number of times", async () => {
      const { values } = await valuesAfter(
        ["a", "b", "d", "e"],
        [text("1", 0, 0), text("2", 0, 1)],
      );
      expect(values).toEqual([
        ["1", "2", ""],
        ["1", "2", "F"],
        ["", "", ""],
      ]);
    });

    it("pastes one copy at the top left when it does not fit evenly", async () => {
      const { values } = await valuesAfter(
        ["e", "d", "b", "a", "h", "g"],
        [text("1", 0, 0), text("2", 1, 0)],
      );
      expect(values).toEqual([
        ["1", "", ""],
        ["2", "E", "F"],
        ["", "", ""],
      ]);
    });
  });

  describe("paste", () => {
    it("overwrites in-bounds cells at the anchor position", async () => {
      const result = await renderClipboard(["a"]);
      const ev = pasteEvent([
        { row: 0, col: 0, config: valueCfg("X") },
        { row: 0, col: 1, config: valueCfg("Y") },
      ]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() => {
        expect(configOf(result.current.retrieve, "a")).toMatchObject(valueCfg("X"));
        expect(configOf(result.current.retrieve, "b")).toMatchObject(valueCfg("Y"));
      });
      expect(result.current.retrieve?.rows).toHaveLength(3);
      expect(result.current.retrieve?.columns).toHaveLength(3);
    });

    it("grows the table when the paste extends past the right edge", async () => {
      const result = await renderClipboard(["c"]);
      const ev = pasteEvent([
        { row: 0, col: 0, config: textCfg("P") },
        { row: 0, col: 1, config: textCfg("Q") },
      ]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() => {
        expect(result.current.retrieve?.columns).toHaveLength(4);
        expect(result.current.retrieve?.rows[0].cells).toHaveLength(4);
        expect(configOf(result.current.retrieve, "c")).toMatchObject(textCfg("P"));
      });
    });

    it("grows the table when the paste extends past the bottom edge", async () => {
      const result = await renderClipboard(["g"]);
      const ev = pasteEvent([
        { row: 0, col: 0, config: textCfg("P") },
        { row: 1, col: 0, config: textCfg("Q") },
      ]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() => {
        expect(result.current.retrieve?.rows).toHaveLength(4);
        expect(configOf(result.current.retrieve, "g")).toMatchObject(textCfg("P"));
      });
    });

    it("grows both axes when the paste extends past the bottom-right corner", async () => {
      const result = await renderClipboard(["i"]);
      const ev = pasteEvent([
        { row: 0, col: 0, config: valueCfg("X") },
        { row: 1, col: 1, config: valueCfg("Y") },
      ]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() => {
        expect(result.current.retrieve?.rows).toHaveLength(4);
        expect(result.current.retrieve?.columns).toHaveLength(4);
      });
    });

    it("is a no-op when selection is empty", async () => {
      const result = await renderClipboard([]);
      const ev = pasteEvent([{ row: 0, col: 0, config: valueCfg("X") }]);
      await act(async () => result.current.clipboard.onPaste(ev));
      expect(ev.defaultPrevented).toBe(false);
      expect(configOf(result.current.retrieve, "a")).toMatchObject(valueCfg("A"));
    });

    it("leaves a paste into the text of a cell under edit to the text", async () => {
      const result = await renderClipboard(["d"]);
      const editor = document.createElement("div");
      editor.setAttribute("contenteditable", "true");
      const ev = Object.assign(pasteEvent([{ row: 0, col: 0, config: textCfg("X") }]), {
        target: editor,
      });
      await act(async () => result.current.clipboard.onPaste(ev));
      expect(ev.defaultPrevented).toBe(false);
      expect(configOf(result.current.retrieve, "d")).toMatchObject(textCfg("D"));
    });

    it("leaves a paste into markup inside the text of a cell under edit to the text", async () => {
      const result = await renderClipboard(["d"]);
      const editor = document.createElement("div");
      editor.setAttribute("contenteditable", "true");
      const bold = document.createElement("b");
      editor.appendChild(bold);
      const ev = Object.assign(pasteEvent([{ row: 0, col: 0, config: textCfg("X") }]), {
        target: bold,
      });
      await act(async () => result.current.clipboard.onPaste(ev));
      expect(ev.defaultPrevented).toBe(false);
      expect(configOf(result.current.retrieve, "d")).toMatchObject(textCfg("D"));
    });

    it("is a no-op when the payload version is unknown", async () => {
      const result = await renderClipboard(["a"]);
      const ev = pasteEvent([{ row: 0, col: 0, config: valueCfg("X") }], 99);
      await act(async () => result.current.clipboard.onPaste(ev));
      expect(ev.defaultPrevented).toBe(false);
      expect(configOf(result.current.retrieve, "a")).toMatchObject(valueCfg("A"));
    });

    it("reports a cell whose config it cannot read", async () => {
      const onPaste = vi.fn<(keys: string[]) => void>();
      const result = await renderClipboard(["a"], { onPaste });
      const config = { variant: "from_a_newer_console" };
      const ev = pasteEvent([{ row: 0, col: 0, config, borders: {} }]);
      await act(async () => result.current.clipboard.onPaste(ev));
      expect(result.current.notifications.statuses).toMatchObject([
        { variant: "error", message: "Failed to paste cells" },
      ]);
      expect(onPaste).not.toHaveBeenCalled();
      expect(configOf(result.current.retrieve, "a")).toMatchObject(valueCfg("A"));
    });

    it("fires onPaste with the keys that were overwritten", async () => {
      const created = await createTable();
      await loadTable(created.key);
      const seen: string[][] = [];
      const { result } = renderHook(
        () =>
          Table.useClipboard({
            key: created.key,
            selected: ["a"],
            onPaste: (keys) => seen.push(keys),
          }),
        { wrapper },
      );
      const ev = pasteEvent([
        { row: 0, col: 0, config: valueCfg("X") },
        { row: 0, col: 1, config: valueCfg("Y") },
      ]);
      await act(async () => result.current.onPaste(ev));
      await waitFor(() => expect(seen.length).toBeGreaterThan(0));
      expect(seen[0]).toEqual(["a", "b"]);
    });
  });

  describe("format", () => {
    const SOLID = table.lineZ.parse({});
    const THICK = table.lineZ.parse({ width: 3 });
    const RED = { type: "fixed", value: color.construct("#ff0000") } as const;

    const cellOf = (t: table.Table | undefined, key: string) =>
      t?.rows.flatMap((r) => r.cells).find((c) => c.key === key);

    it("copies the lines that a cell shows, also those of the cells beside it", async () => {
      const result = await renderClipboard(["e"]);
      const { retrieve } = result.current;
      await client.tables.dispatch(retrieve?.key ?? "", [
        ...Table.setFillColor(retrieve?.rows ?? [], ["e"], RED),
        ...Table.Borders.set(
          retrieve?.rows ?? [],
          Table.Merge.NONE,
          ["b"],
          "bottom",
          THICK,
        ),
      ]);
      await waitFor(() =>
        expect(cellOf(result.current.retrieve, "b")?.borders.bottom).toEqual(THICK),
      );
      const ev = makeClipboardEvent();
      act(() => result.current.clipboard.onCopy(ev));
      const { cells } = JSON.parse(ev._data[MIME]);
      expect(cells).toHaveLength(1);
      expect(cells[0]).toMatchObject({ fillColor: RED, borders: { top: THICK } });
    });

    it("pastes the fill and the lines, and clears a fill that it does not bring", async () => {
      const result = await renderClipboard(["d"]);
      const { retrieve } = result.current;
      await client.tables.dispatch(
        retrieve?.key ?? "",
        Table.setFillColor(retrieve?.rows ?? [], ["e"], RED),
      );
      await waitFor(() =>
        expect(cellOf(result.current.retrieve, "e")?.fillColor).toEqual(RED),
      );
      const borders = { bottom: THICK };
      const ev = pasteEvent([
        { row: 0, col: 0, config: textCfg("X"), fillColor: RED, borders },
        { row: 0, col: 1, config: textCfg("Y"), borders: {} },
      ]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() =>
        expect(cellOf(result.current.retrieve, "d")?.fillColor).toEqual(RED),
      );
      expect(cellOf(result.current.retrieve, "d")?.borders.bottom).toEqual(THICK);
      expect(cellOf(result.current.retrieve, "e")?.fillColor).toBeUndefined();
    });

    it("pastes the value of a named color of another project", async () => {
      const from = await client.projects.create({ name: `from_${uuid.create()}` });
      const { key, light } = await client.colors.create({
        name: `owned_${uuid.create()}`,
        light: "#00ff00",
        project: from.key,
      });
      const owned = { type: "named", key } as const;
      const source = await createTable({
        project: from.key,
        rows: [
          {
            size: 30,
            cells: [
              {
                key: "s",
                config: table.cellConfigZ.parse({ variant: "text", textColor: owned }),
                fillColor: owned,
                borders: { bottom: table.lineZ.parse({ color: owned }) },
              },
            ],
          },
        ],
        columns: [{ size: 80 }],
      });
      const copied = await renderClipboardOf(source.key, ["s"]);
      const ev = makeClipboardEvent();
      act(() => copied.current.clipboard.onCopy(ev));
      const into = await createTable();
      const result = await renderClipboardOf(into.key, ["d"]);
      const pasted = makeClipboardEvent({ [MIME]: ev._data[MIME] });
      await act(async () => result.current.clipboard.onPaste(pasted));
      const fixed = { type: "fixed", value: light };
      await waitFor(async () => {
        const saved = await createTestClient().tables.retrieve(into.key);
        expect(cellOf(saved, "d")).toMatchObject({
          config: { textColor: fixed },
          fillColor: fixed,
          borders: { bottom: { color: fixed } },
        });
      });
    });

    it("copies and pastes the whole look, and clears one that it does not bring", async () => {
      const result = await renderClipboard(["d"]);
      const { key = "", rows = [] } = result.current.retrieve ?? {};
      await client.tables.dispatch(
        key,
        Table.setCellLook(rows[1].key, rows[1].cells[0], LOOK),
      );
      const lookOf = (key: string) =>
        Table.lookOf(cellOf(result.current.retrieve, key) ?? {});
      await waitFor(() => expect(lookOf("d")).toEqual(LOOK));
      const copied = makeClipboardEvent();
      act(() => result.current.clipboard.onCopy(copied));
      const [cell] = JSON.parse(copied._data[MIME]).cells;
      expect(cell).toMatchObject(LOOK);
      const plain = { row: 0, col: 0, config: textCfg("X"), borders: {} };
      const ev = pasteEvent([plain, { ...cell, col: 1 }]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() => expect(lookOf("d")).toEqual({}));
      expect(lookOf("e")).toEqual(LOOK);
    });

    it("keeps the outer line of the table on a cell that it covers", async () => {
      const result = await renderClipboard(["i"]);
      const { key = "", rows = [] } = result.current.retrieve ?? {};
      const all = rows.flatMap(({ cells }) => cells.map(({ key }) => key));
      await client.tables.dispatch(key, [
        ...Table.Borders.set(rows, Table.Merge.NONE, all, "outside", SOLID),
        ...Table.Borders.set(rows, Table.Merge.NONE, ["i"], "left", SOLID),
      ]);
      const lines = () => cellOf(result.current.retrieve, "i")?.borders;
      await waitFor(() => expect(lines()?.left).toEqual(SOLID));
      const ev = pasteEvent([{ row: 0, col: 0, config: textCfg("X"), borders: {} }]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() => expect(lines()?.left).toBeUndefined());
      expect(lines()).toMatchObject({ bottom: SOLID, right: SOLID });
    });

    it("pastes the format into the rows and columns that it adds", async () => {
      const result = await renderClipboard(["i"]);
      const ev = pasteEvent([
        { row: 0, col: 0, config: textCfg("X"), borders: { bottom: SOLID } },
        {
          row: 1,
          col: 1,
          config: textCfg("Y"),
          fillColor: RED,
          borders: { top: THICK },
        },
      ]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() => expect(result.current.retrieve?.rows).toHaveLength(4));
      const added = result.current.retrieve?.rows[3].cells[3];
      expect(added).toMatchObject({ config: textCfg("Y"), fillColor: RED });
      expect(added?.borders.top).toEqual(THICK);
      expect(cellOf(result.current.retrieve, "i")?.borders.bottom).toEqual(SOLID);
    });
  });

  it.each([
    { name: "project", otherCore: false },
    // The key names a channel that the target can use, but not the same one.
    { name: "Core", otherCore: true },
  ])("pastes a cell without the channel of another $name", async ({ otherCore }) => {
    const from = await client.projects.create({ name: `from_${uuid.create()}` });
    const { key, name } = await client.channels.create({
      name: `channel_${uuid.create().replaceAll("-", "_")}`,
      dataType: DataType.UINT8,
      virtual: true,
      project: from.key,
    });
    const button = table.cellConfigZ.parse({ variant: "button", commandChannel: key });
    const columns = [{ size: 80 }];
    const rowsOf = (config: table.CellConfig) => [
      { size: 30, cells: [cell("s", config)] },
    ];
    const rows = rowsOf(button);
    const source = await createTable({ project: from.key, rows, columns });
    const copied = await renderClipboardOf(source.key, ["s"]);
    const ev = makeClipboardEvent();
    act(() => copied.current.clipboard.onCopy(ev));
    const payload = JSON.parse(ev._data[MIME]);
    const { clusterKey } = (await client.connect()).details;
    expect(payload).toMatchObject({ version: 3, clusterKey, names: { [key]: name } });
    if (otherCore) payload.clusterKey = uuid.create();

    const project = otherCore ? from.key : undefined;
    const into = await createTable({ project, rows: rowsOf(textCfg("T")), columns });
    const result = await renderClipboardOf(into.key, ["s"]);
    const pasted = makeClipboardEvent({ [MIME]: JSON.stringify(payload) });
    await act(async () => result.current.clipboard.onPaste(pasted));
    await waitFor(async () => {
      const saved = await createTestClient().tables.retrieve(into.key);
      expect(configOf(saved, "s")).toEqual({ ...button, commandChannel: 0 });
    });
    expect(result.current.notifications.statuses).toMatchObject([
      { variant: "warning", message: "Pasted without 1 channel" },
    ]);
  });

  it("pastes nothing before the table loads", async () => {
    const { key } = await createTable();
    // This client did not read the table.
    const other = await createAsyncSynnaxWrapper({ client: createTestClient() });
    const { result } = renderHook(
      () => ({
        clipboard: Table.useClipboard({ key, selected: ["a"] }),
        notifications: Status.useNotifications(),
      }),
      { wrapper: other },
    );
    const config = table.cellConfigZ.parse({ variant: "readout", channel: 1 });
    const event = pasteEvent([{ row: 0, col: 0, config }]);
    await act(async () => result.current.clipboard.onPaste(event));
    expect(event.defaultPrevented).toBe(false);
    expect(result.current.notifications.statuses).toEqual([]);
  });

  describe("text styles", () => {
    const createStyle = async (project?: project.Key): Promise<text.Style> =>
      await client.textStyles.create({
        name: `style_${uuid.create()}`,
        size: 31,
        weight: 650,
        project,
      });

    const createStyled = async (
      { key }: Pick<text.Style, "key">,
      project?: project.Key,
    ): Promise<table.Table> => {
      const textStyle: text.Ref = { type: "named", key };
      const configs = ["text", "readout"].map((variant) =>
        table.cellConfigZ.parse({ variant, textStyle }),
      );
      return await createTable({
        project,
        rows: [{ size: 30, cells: configs.map((c, i) => cell(`s${i}`, c)) }],
        columns: [{ size: 80 }, { size: 80 }],
      });
    };

    const copyOf = async ({ key }: table.Table): Promise<string> => {
      const result = await renderClipboardOf(key, ["s0", "s1"]);
      const ev = makeClipboardEvent();
      act(() => result.current.clipboard.onCopy(ev));
      return ev._data[MIME];
    };

    // Pastes over a table, and returns the text styles of the two pasted cells.
    const pasted = async (
      raw: string,
      { key }: Pick<table.Table, "key">,
      at: string,
    ): Promise<unknown[]> => {
      const onPaste = vi.fn<(keys: string[]) => void>();
      const result = await renderClipboardOf(key, [at], { onPaste });
      await act(async () =>
        result.current.clipboard.onPaste(makeClipboardEvent({ [MIME]: raw })),
      );
      const keys = await waitFor(() => {
        const { lastCall } = onPaste.mock;
        assertDefined(lastCall);
        return lastCall[0];
      });
      const saved = await waitFor(async () => {
        const saved = await createTestClient().tables.retrieve(key);
        expect(configOf(saved, keys[1])?.variant).toBe("readout");
        return saved;
      });
      return keys.map((k) => {
        const config = configOf(saved, k);
        return config != null && "textStyle" in config ? config.textStyle : undefined;
      });
    };

    const FIXED: text.Ref = { type: "fixed", size: 31, weight: 650 };

    it("keeps a style that the table can use", async () => {
      const style = await createStyle();
      const raw = await copyOf(await createStyled(style));
      const named = { type: "named", key: style.key };
      expect(await pasted(raw, await createTable(), "d")).toEqual([named, named]);
    });

    it("pastes the last size and weight of a deleted style", async () => {
      const style = await createStyle();
      const raw = await copyOf(await createStyled(style));
      await client.textStyles.dispatch(
        style.key,
        text.set({ path: ["size"], value: 40 }),
      );
      await client.textStyles.delete(style.key);
      const last = { ...FIXED, size: 40 };
      expect(await pasted(raw, await createTable(), "d")).toEqual([last, last]);
    });

    it("pastes the size and the weight of a style of another project", async () => {
      const { key } = await client.projects.create({ name: `from_${uuid.create()}` });
      const raw = await copyOf(await createStyled(await createStyle(key), key));
      expect(await pasted(raw, await createTable(), "d")).toEqual([FIXED, FIXED]);
    });

    it("pastes the size and the weight of a style that the Core lacks", async () => {
      const style = await createStyle();
      const raw = await copyOf(await createStyled(style));
      // Another Core holds the same document and another set of styles.
      const elsewhere = raw.replaceAll(style.key, uuid.create());
      expect(await pasted(elsewhere, await createTable(), "d")).toEqual([FIXED, FIXED]);
    });

    it("pastes the default for a style that nothing knows", async () => {
      const style = await createStyle();
      const payload = JSON.parse(await copyOf(await createStyled(style)));
      payload.inlines = {};
      const raw = JSON.stringify(payload).replaceAll(style.key, uuid.create());
      const text = table.textCellConfigZ.parse({ variant: "text" }).textStyle;
      const readout = table.readoutCellConfigZ.parse({ variant: "readout" }).textStyle;
      expect(await pasted(raw, await createTable(), "d")).toEqual([text, readout]);
    });
  });

  describe("a paste past the end", () => {
    const LINE = table.lineZ.parse({ width: 2 });
    const RED = { type: "fixed", value: color.construct("#ff0000") } as const;

    // Pastes two by two cells at the last cell of a table with a frame round it, and
    // returns the rows and columns after it.
    const pasteAtEnd = async (borders: table.Borders = {}) => {
      const result = await renderClipboard(["i"]);
      const { key = "", rows = [], columns = [] } = result.current.retrieve ?? {};
      const all = rows.flatMap(({ cells }) => cells.map(({ key }) => key));
      await client.tables.dispatch(key, [
        table.resizeRow({ key: rows[2].key, size: 50 }),
        table.resizeCol({ key: columns[2].key, size: 120 }),
        ...Table.setFillColor(rows, ["h", "i"], RED),
        ...Table.Borders.set(rows, Table.Merge.NONE, all, "outside", LINE),
      ]);
      await waitFor(() =>
        expect(
          result.current.retrieve?.rows[2].cells.map((c) => c.borders.bottom),
        ).toEqual([LINE, LINE, LINE]),
      );
      const config = textCfg("X");
      const ev = pasteEvent(
        [0, 1].flatMap((row) => [0, 1].map((col) => ({ row, col, config, borders }))),
      );
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() => expect(result.current.retrieve?.rows).toHaveLength(4));
      const grown = result.current.retrieve;
      if (grown == null) throw new Error("the table is gone");
      return grown;
    };

    it("copies the sizes and the look of the last row and column", async () => {
      const { rows, columns } = await pasteAtEnd();
      expect(rows.map(({ size }) => size)).toEqual([30, 30, 50, 50]);
      expect(columns.map(({ size }) => size)).toEqual([80, 80, 120, 120]);
      // The last two cells are pasted ones, which bring no fill.
      const fills = rows[3].cells.map(({ fillColor }) => fillColor);
      expect(fills).toEqual([undefined, RED, undefined, undefined]);
      expect(rows[3].cells[0].config).toEqual(valueCfg(""));
      expect(rows[1].cells[3].config).toEqual(textCfg(""));
    });

    it("keeps the outer line of the table at its edge", async () => {
      const { rows } = await pasteAtEnd();
      const drawn = (side: "bottom" | "right") =>
        rows.map(({ cells }) => cells.map(({ borders }) => borders[side] != null));
      const none = [false, false, false, false];
      expect(drawn("bottom")).toEqual([none, none, none, none.map(() => true)]);
      expect(drawn("right")).toEqual(rows.map(() => [false, false, false, true]));
    });

    it("draws a line that it brings in place of the outer line", async () => {
      const thick = table.lineZ.parse({ width: 5 });
      const { rows } = await pasteAtEnd({ bottom: thick });
      expect(rows[3].cells.map(({ borders }) => borders.bottom)).toEqual([
        LINE,
        LINE,
        thick,
        thick,
      ]);
    });
  });

  it.each(["h5", "h2"] as const)(
    "widens a column that is too narrow for a new type of cell of size %s",
    async (level) => {
      const result = await renderClipboard(["b"]);
      const config = table.cellConfigZ.parse({ variant: "setpoint", level });
      const { state: minWidth } = Table.Cell.SETPOINT_WIDTHS[level];
      expect(minWidth).toBeGreaterThan(80);
      const ev = pasteEvent([{ row: 0, col: 0, config, borders: {} }]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() =>
        expect(result.current.retrieve?.columns.map(({ size }) => size)).toEqual([
          80,
          minWidth,
          80,
        ]),
      );
    },
  );

  it("keeps the width of a column whose cell keeps its type", async () => {
    const result = await renderClipboard(["b"]);
    const minWidth = Table.Cell.minWidthOf(Table.Cell.defaultConfig("setpoint"));
    const paste = async (units: string) => {
      const config = table.cellConfigZ.parse({ variant: "setpoint", units });
      const ev = pasteEvent([{ row: 0, col: 0, config, borders: {} }]);
      await act(async () => result.current.clipboard.onPaste(ev));
      await waitFor(() =>
        expect(configOf(result.current.retrieve, "b")).toMatchObject({ units }),
      );
    };
    const width = () => result.current.retrieve?.columns[1].size;
    await paste("psi");
    expect(width()).toBe(minWidth);
    const { key = "", columns = [] } = result.current.retrieve ?? {};
    await client.tables.dispatch(
      key,
      table.resizeCol({ key: columns[1].key, size: 60 }),
    );
    await waitFor(() => expect(width()).toBe(60));
    await paste("bar");
    expect(width()).toBe(60);
  });

  it("widens a column too narrow for the step that a setpoint gets", async () => {
    const result = await renderClipboard(["b"]);
    const setpoint = (step?: number) =>
      table.cellConfigZ.parse({ variant: "setpoint", step });
    const paste = async (step?: number) => {
      const config = setpoint(step);
      const ev = pasteEvent([{ row: 0, col: 0, config, borders: {} }]);
      await act(async () => result.current.clipboard.onPaste(ev));
    };
    const width = () => result.current.retrieve?.columns[1].size;
    await paste();
    await waitFor(() => expect(width()).toBe(Table.Cell.minWidthOf(setpoint())));
    await paste(10);
    await waitFor(() => expect(width()).toBe(Table.Cell.minWidthOf(setpoint(10))));
  });

  describe("a paste of text", () => {
    const TEXT = "text/plain";

    // Pastes on the selected cells, and returns the table once the paste is over.
    const pasteText = async (
      data: Record<string, string>,
      selected: string[],
      props: Partial<Table.UseClipboardParams> = {},
    ) => {
      const onPaste = vi.fn();
      const result = await renderClipboard(selected, { onPaste, ...props });
      const ev = makeClipboardEvent(data);
      await act(async () => result.current.clipboard.onPaste(ev));
      return { result, ev, onPaste };
    };

    const createChannels = async (count: number) => {
      const id = uuid.create().replaceAll("-", "_");
      return await client.channels.create(
        Array.from({ length: count }, (_, i) => ({
          name: `paste_${id}_${i}`,
          dataType: "float32",
          virtual: true,
        })),
      );
    };

    it("fills text cells and selects them, and reads no HTML", async () => {
      const { result, ev, onPaste } = await pasteText(
        { [TEXT]: "1\t2\r\n", "text/html": "<table><td>wrong</td></table>" },
        ["d"],
      );
      expect(ev.defaultPrevented).toBe(true);
      await waitFor(() => expect(onPaste).toHaveBeenCalledExactlyOnceWith(["d", "e"]));
      expect(configOf(result.current.retrieve, "d")).toMatchObject(textCfg("1"));
      expect(configOf(result.current.retrieve, "e")).toMatchObject(textCfg("2"));
    });

    it("keeps to our own format when the clipboard holds both", async () => {
      const cells = [{ row: 0, col: 0, config: textCfg("own"), borders: {} }];
      const { result } = await pasteText(
        { [MIME]: JSON.stringify({ version: 3, cells }), [TEXT]: "other" },
        ["d"],
      );
      await waitFor(() =>
        expect(configOf(result.current.retrieve, "d")).toMatchObject(textCfg("own")),
      );
    });

    it("ignores the text that describes a copied schematic", async () => {
      const schematic = { "web application/synnax-schematic+json": "{}" };
      const { result, ev } = await pasteText({ ...schematic, [TEXT]: "2 nodes" }, [
        "d",
      ]);
      expect(ev.defaultPrevented).toBe(false);
      expect(configOf(result.current.retrieve, "d")).toMatchObject(textCfg("D"));
    });

    it("sets the channel of a readout by its name", async () => {
      const [ch] = await createChannels(1);
      const { result } = await pasteText({ [TEXT]: ch.name }, ["a"]);
      await waitFor(() =>
        expect(configOf(result.current.retrieve, "a")).toMatchObject({
          variant: "readout",
          channel: ch.key,
        }),
      );
    });

    describe("of a list of channel names", () => {
      const answer = async (choice: "channels" | "text" | null) => {
        const channels = await createChannels(2);
        const chooseList = vi.fn(async () => choice);
        const { result, onPaste } = await pasteText(
          { [TEXT]: channels.map(({ name }) => name).join("\n") },
          ["d"],
          { chooseList },
        );
        await waitFor(() => expect(chooseList).toHaveBeenCalledOnce());
        expect(chooseList).toHaveBeenCalledWith(expect.objectContaining({ count: 2 }));
        return { result, onPaste, channels };
      };

      it("puts them in as channels, down from the cell", async () => {
        const { result, onPaste, channels } = await answer("channels");
        await waitFor(() => expect(onPaste).toHaveBeenCalledOnce());
        const t = result.current.retrieve;
        expect(configOf(t, "d")).toMatchObject({ channel: channels[0].key });
        expect(configOf(t, "g")).toMatchObject({ channel: channels[1].key });
      });

      it("keeps them as text", async () => {
        const { result, onPaste, channels } = await answer("text");
        await waitFor(() => expect(onPaste).toHaveBeenCalledOnce());
        const t = result.current.retrieve;
        expect(configOf(t, "d")).toMatchObject(textCfg(channels[0].name));
      });

      it("changes nothing when the person cancels", async () => {
        const { result, onPaste } = await answer(null);
        expect(onPaste).not.toHaveBeenCalled();
        expect(configOf(result.current.retrieve, "d")).toMatchObject(textCfg("D"));
      });

      it("asks nothing for one name, or for a name that no channel has", async () => {
        const [ch] = await createChannels(1);
        for (const clipboard of [ch.name, `${ch.name}\nno_channel_has_this`]) {
          const chooseList = vi.fn(async () => null);
          const { onPaste } = await pasteText({ [TEXT]: clipboard }, ["d"], {
            chooseList,
          });
          await waitFor(() => expect(onPaste).toHaveBeenCalledOnce());
          expect(chooseList).not.toHaveBeenCalled();
        }
      });
    });

    it("asks before a channel removes content, and stops at a no", async () => {
      const [ch] = await createChannels(1);
      const confirmLosses = vi.fn(async () => false);
      const { result, onPaste } = await pasteText({ [TEXT]: ch.name }, ["a"], {
        confirmLosses,
      });
      await waitFor(() => expect(confirmLosses).toHaveBeenCalledOnce());
      expect(onPaste).not.toHaveBeenCalled();
      expect(configOf(result.current.retrieve, "a")).toMatchObject(valueCfg("A"));
    });

    it("plans again when the table changes during the question", async () => {
      const [ch] = await createChannels(1);
      let answer = (_: boolean): void => {};
      const confirmLosses = vi.fn(
        async () => await new Promise<boolean>((resolve) => (answer = resolve)),
      );
      const { result, onPaste } = await pasteText({ [TEXT]: ch.name }, ["a"], {
        confirmLosses,
      });
      await waitFor(() => expect(confirmLosses).toHaveBeenCalledOnce());
      const { key } = result.current.retrieve;
      const other = table.setCell({ cell: { key: "a", config: textCfg("new") } });
      await act(async () => await client.tables.dispatch(key, other));
      await act(async () => answer(true));
      await waitFor(() => expect(onPaste).toHaveBeenCalledOnce());
      expect(configOf(result.current.retrieve, "a")).toMatchObject(textCfg(ch.name));
    });

    it("takes back the whole paste in one undo", async () => {
      const { result, onPaste } = await pasteText({ [TEXT]: "1\t2\n3\t4" }, ["i"]);
      await waitFor(() => expect(onPaste).toHaveBeenCalledOnce());
      const { key } = result.current.retrieve;
      expect(result.current.retrieve.rows).toHaveLength(4);
      expect(result.current.retrieve.columns).toHaveLength(4);
      await act(async () => await client.tables.undo(key));
      expect(result.current.retrieve.rows).toHaveLength(3);
      expect(result.current.retrieve.columns).toHaveLength(3);
      expect(configOf(result.current.retrieve, "i")).toMatchObject(valueCfg("I"));
    });

    // A whole column of a spreadsheet has more lines than a call takes arguments.
    it.each([5_001, 1_000_000])("takes no block of %d lines", async (lines) => {
      const data = { [TEXT]: "x\n".repeat(lines) };
      const { result, ev, onPaste } = await pasteText(data, ["d"]);
      expect(ev.defaultPrevented).toBe(true);
      await waitFor(() =>
        expect(result.current.notifications.statuses).toMatchObject([
          { variant: "warning", message: "Too many cells to paste" },
        ]),
      );
      expect(onPaste).not.toHaveBeenCalled();
      expect(result.current.retrieve?.rows).toHaveLength(3);
    });
  });

  describe("round-trip", () => {
    it("copy then paste at a new anchor reproduces the source region", async () => {
      const created = await createTable();
      const retrieve = await loadTable(created.key);

      const copyHook = renderHook(
        () => Table.useClipboard({ key: created.key, selected: ["a", "b", "d", "e"] }),
        { wrapper },
      );
      const copyEv = makeClipboardEvent();
      act(() => copyHook.result.current.onCopy(copyEv));
      const wire = copyEv._data[MIME];
      expect(wire.length).toBeGreaterThan(0);

      const pasteHook = renderHook(
        () => Table.useClipboard({ key: created.key, selected: ["e"] }),
        { wrapper },
      );
      const pasteEv = makeClipboardEvent({ [MIME]: wire });
      await act(async () => pasteHook.result.current.onPaste(pasteEv));
      await waitFor(() => {
        expect(configOf(retrieve.result.current, "e")).toMatchObject(valueCfg("A"));
        expect(configOf(retrieve.result.current, "f")).toMatchObject(valueCfg("B"));
        expect(configOf(retrieve.result.current, "h")).toMatchObject(textCfg("D"));
        expect(configOf(retrieve.result.current, "i")).toMatchObject(textCfg("E"));
      });
    });
  });
});
