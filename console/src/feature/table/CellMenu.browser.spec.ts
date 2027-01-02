// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type color as clientColor,
  DataType,
  panel,
  project as clientProject,
  table,
  type text,
} from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { clickInPage } from "@synnaxlabs/lyra/testutil";
import { Table as PTable } from "@synnaxlabs/pluto";
import { color } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement, Fragment, type ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Table } from "@/feature/table";
import {
  cellOf,
  client,
  createPreloadedState,
  preloadTab,
  project,
  renderTable,
  STUB_REGISTRY,
} from "@/feature/table/testutil";
import { Command } from "@/platform/command";
import { findLastButton } from "@/platform/modals/testutil";
import {
  createControlRegistry,
  inPointer,
  POINTER_REGISTRY,
} from "@/platform/vis/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import {
  CaptureStatuses,
  type CaptureStatusesProps,
  createTestClientWithGrants,
  openContextMenu,
  openSubmenu,
  readMenu,
  readMenuLabels,
  SHORTCUT_OS,
} from "@/testutil";

const { Content } = Table.TABS[table.TYPE_RESOURCE_ID.type];

const RED: clientColor.Ref = { type: "fixed", value: color.construct("#ff0000") };
const LINE: table.Line = { style: "solid", width: 3, color: RED };
const KEYS = ["a", "b", "c", "d", "e", "f"];
const SIZES = [60, 100, 140];

type Cell = Partial<Omit<table.Cell, "config">> & {
  config?: Partial<PTable.Cell.ConfigOf<"text">> | PTable.Cell.Config;
};

/** Two rows of three text cells, with nothing in them: "a" to "c" above "d" to "f". */
const createGrid = (
  cells: Record<string, Cell> = {},
): Pick<table.New, "rows" | "columns"> => ({
  rows: [KEYS.slice(0, 3), KEYS.slice(3)].map((keys, y) => ({
    key: `r${y}`,
    size: 36 + y * 20,
    cells: keys.map((key) => ({
      key,
      borders: {},
      ...cells[key],
      config: table.cellConfigZ.parse({ variant: "text", ...cells[key]?.config }),
    })),
  })),
  columns: SIZES.map((size, x) => ({ key: `c${x}`, size })),
});

const BINDINGS = Command.createBindings(Table.COMMANDS);

const Tab = (): ReactElement =>
  createElement(
    Shortcut.Provider,
    { bindings: BINDINGS, os: SHORTCUT_OS },
    createElement(Content),
  );

const EDIT_ITEMS = [
  ["Cut", "Copy", "Paste", "Copy properties", "Select all"],
  ["Add row above", "Add row below", "Add column left", "Add column right"],
  ["Align", "Arrange", "Edit text", "Change cell type", "Select same type"],
  ["Undo", "Redo"],
  ["Delete row 1", "Delete column A", "Erase cell"],
  ["Disable editing", "Align table to top left"],
  ["Reload Console"],
];

await preloadTab();

describe("Table cell menu", () => {
  const renderMenu = async (
    selectedCells: string[],
    body: Partial<table.New> = createGrid(),
    { editable = true, as = client }: { editable?: boolean; as?: typeof client } = {},
  ) => {
    const statuses = vi.fn<CaptureStatusesProps["onStatuses"]>();
    const Captured = () =>
      createElement(
        Fragment,
        null,
        createElement(Tab),
        createElement(CaptureStatuses, { onStatuses: statuses }),
      );
    const { key, store } = await renderTable(inPointer(Captured), {
      as,
      table: body,
      preloadedState: (key) =>
        createPreloadedState(key, {
          editable,
          selectedCells,
        }),
      additionalRegistry: {
        ...POINTER_REGISTRY,
        ...createControlRegistry(),
        ...STUB_REGISTRY,
      },
    });
    const elOf = (cell: string): HTMLElement => {
      const el = document.getElementById(cell);
      assertDefined(el);
      return el;
    };
    await waitFor(() => elOf(KEYS[0]));
    const open = async (cell: string): Promise<void> =>
      await openContextMenu(() => elOf(cell));
    const choose = async (item: string): Promise<void> => {
      fireEvent.click(await screen.findByRole("menuitem", { name: item }));
    };
    const select = (cells: string[]): void =>
      act(() => void store.dispatch(Session.Table.setSelectedCells({ key, cells })));
    const state = () => {
      const doc = documentIn(store.getState()[Session.Table.SLICE_NAME], key);
      assertDefined(doc);
      return doc;
    };
    const retrieve = async (): Promise<table.Table> =>
      await client.tables.retrieve(key);
    const cells = async (...keys: string[]): Promise<table.Cell[]> => {
      const t = await retrieve();
      return keys.map((key) => {
        const cell = cellOf(t, key);
        assertDefined(cell);
        return cell;
      });
    };
    return { key, store, open, choose, select, state, retrieve, cells, elOf, statuses };
  };

  it("should offer the edits of a cell in the order of a schematic", async () => {
    const { open } = await renderMenu(["a"]);
    await open("a");
    await waitFor(() =>
      expect(readMenuLabels().slice(0, 6)).toEqual(EDIT_ITEMS.slice(0, 6)),
    );
    expect(
      readMenu()
        .flat()
        .filter(({ icon }) => !icon),
    ).toEqual([]);
  });

  it("should offer no edit outside edit mode", async () => {
    const { open } = await renderMenu([], createGrid(), { editable: false });
    await open("a");
    await waitFor(() =>
      expect(readMenuLabels()[0]).toEqual([
        "Enable editing",
        "Show indicators",
        "Align table to top left",
      ]),
    );
  });

  it("should offer no edit mode to a person who cannot change the table", async () => {
    const as = await createTestClientWithGrants(client, {
      retrieve: [
        panel.TYPE_RESOURCE_ID,
        clientProject.TYPE_RESOURCE_ID,
        table.TYPE_RESOURCE_ID,
      ],
    });
    const { open } = await renderMenu(["a"], createGrid(), { as });
    await open("a");
    expect(await screen.findByText("Show indicators")).toBeDefined();
    const items = readMenuLabels().flat();
    expect(items).not.toContain("Enable editing");
    expect(items).not.toContain("Disable editing");
    expect(items).not.toContain("Cut");
  });

  it("should end edit mode from the menu", async () => {
    const { open, choose, state } = await renderMenu(["a"]);
    await open("a");
    await choose("Disable editing");
    await waitFor(() => expect(state().editable).toBe(false));
  });

  it("should edit the text of a cell in place", async () => {
    const { open, choose, elOf, cells } = await renderMenu(["a"]);
    await open("a");
    await choose("Edit text");
    await waitFor(() => expect(elOf("a").contains(document.activeElement)).toBe(true));
    await userEvent.keyboard("Tank{Enter}");
    await waitFor(async () =>
      expect((await cells("a"))[0].config).toMatchObject({ value: "Tank" }),
    );
  });

  it("should offer to edit text only for one text cell", async () => {
    const readout = { config: PTable.Cell.defaultConfig("readout") };
    const { open, select } = await renderMenu(["a"], createGrid({ a: readout }));
    await open("a");
    expect(await screen.findByText("Change cell type")).toBeDefined();
    expect(screen.queryByText("Edit text")).toBeNull();
    select(["b", "c"]);
    await open("b");
    expect(await screen.findByText("Change cell type")).toBeDefined();
    expect(screen.queryByText("Edit text")).toBeNull();
  });

  it("should open the cell types in the toolbar to change the cells", async () => {
    const { open, choose, state, store } = await renderMenu(["a", "b"]);
    await open("a");
    await choose("Change cell type");
    expect(state()).toMatchObject({
      toolbarTab: "cells",
      selectedCells: ["a", "b"],
    });
    expect(store.getState()[Session.Nav.SLICE_NAME].windows).toMatchObject({
      [MAIN_WINDOW]: { bottom: { visible: true } },
    });
  });

  describe("Open line plot", () => {
    it("should plot the numeric channels that the cells read", async () => {
      const name = uniqueName("Heaters");
      const [number, words] = await client.channels.create(
        [DataType.FLOAT32, DataType.STRING].map((dataType) => ({
          name: uniqueName("table_menu"),
          dataType,
          virtual: true,
        })),
      );
      const read = (channel: number): Cell => ({
        config: { ...PTable.Cell.defaultConfig("readout"), channel },
      });
      const { open, choose, store } = await renderMenu(["a", "b"], {
        name,
        ...createGrid({ a: read(number.key), b: read(words.key) }),
      });
      store.dispatch(Session.Project.select(await project()));
      await open("a");
      await choose("Open line plot");
      await waitFor(async () => {
        const [plot] = await client.linePlots.retrieve({ searchTerm: name });
        expect(plot?.name).toBe(name);
        expect(plot?.channels.y1).toEqual([number.key]);
      });
    });

    it("should plot a channel of another project in that project", async () => {
      const name = uniqueName("Heaters");
      const other = await createPanelProject(client);
      const { key: channel } = await client.channels.create({
        name: uniqueName("table_menu"),
        dataType: DataType.FLOAT32,
        virtual: true,
        project: other,
      });
      const { open, choose, store } = await renderMenu(["a"], {
        project: other,
        ...createGrid({
          a: { config: { ...PTable.Cell.defaultConfig("readout"), channel } },
        }),
        name,
      });
      store.dispatch(Session.Project.select(await project()));
      await open("a");
      await choose("Open line plot");
      await waitFor(async () => {
        const [plot] = await client.linePlots.retrieve({ searchTerm: name });
        expect(plot?.project).toBe(other);
        expect(plot?.channels.y1).toEqual([channel]);
      });
    });

    it("should leave out the channels of a sparkline that is hidden", async () => {
      const name = uniqueName("Heaters");
      const [read, ...drawn] = await client.channels.create(
        [0, 1, 2].map(() => ({
          name: uniqueName("table_menu"),
          dataType: DataType.FLOAT32,
          virtual: true,
        })),
      );
      const cellOf = (visible: boolean, channel: number, line: number): Cell => {
        const base = PTable.Cell.defaultConfig("readout");
        const sparkline = { ...base.sparkline, visible, channels: [line] };
        return { config: { ...base, channel, sparkline } };
      };
      const { open, choose, store } = await renderMenu(["a", "b"], {
        name,
        ...createGrid({
          a: cellOf(true, read.key, drawn[0].key),
          b: cellOf(false, read.key, drawn[1].key),
        }),
      });
      store.dispatch(Session.Project.select(await project()));
      await open("a");
      await choose("Open line plot");
      await waitFor(async () => {
        const [plot] = await client.linePlots.retrieve({ searchTerm: name });
        expect(plot?.channels.y1).toEqual([read.key, drawn[0].key]);
      });
    });
  });

  describe("Align", () => {
    it("should align every selected cell, in one step", async () => {
      const top = { x: "left", y: "top" } as const;
      const { open, cells } = await renderMenu(
        ["a", "b"],
        createGrid({ b: { align: top } }),
      );
      const alignOf = async () =>
        (await cells("a", "b", "c")).map(({ align }) => align);
      await open("a");
      await openSubmenu("Align");
      fireEvent.click(await screen.findByRole("menuitem", { name: "Right" }));
      const next = [{ x: "right", y: "center" }, { x: "right", y: "top" }, undefined];
      await waitFor(async () => expect(await alignOf()).toEqual(next));
      await open("a");
      fireEvent.click(await screen.findByRole("menuitem", { name: "Undo" }));
      await waitFor(async () =>
        expect(await alignOf()).toEqual([undefined, top, undefined]),
      );
    });

    it("should not be there for controls alone", async () => {
      const button = { config: PTable.Cell.defaultConfig("button") };
      const { open } = await renderMenu(["a"], createGrid({ a: button }));
      await open("a");
      expect(await screen.findByText("Arrange")).toBeDefined();
      expect(screen.queryByText("Align")).toBeNull();
    });
  });

  describe("Arrange", () => {
    const sizesOf = ({ rows, columns }: table.Table) => ({
      rows: rows.map(({ size }) => size),
      columns: columns.map(({ size }) => size),
    });

    it("should offer only the fit for one cell", async () => {
      const { open } = await renderMenu(["a"]);
      await open("a");
      await openSubmenu("Arrange");
      expect(readMenuLabels("Arrange")).toEqual([["Fit column to content"]]);
    });

    it("should give the selected columns one width", async () => {
      const { open, choose, retrieve } = await renderMenu(["a", "c"]);
      await open("a");
      await openSubmenu("Arrange");
      expect(readMenuLabels("Arrange")).toEqual([
        ["Make columns equal", "Fit columns to content"],
      ]);
      await choose("Make columns equal");
      await waitFor(async () =>
        expect(sizesOf(await retrieve())).toEqual({
          rows: [36, 56],
          columns: [100, 100, 100],
        }),
      );
    });

    it("should give the selected rows one height", async () => {
      const { open, choose, retrieve } = await renderMenu(["a", "d"]);
      await open("a");
      await openSubmenu("Arrange");
      await choose("Make rows equal");
      await waitFor(async () =>
        expect(sizesOf(await retrieve())).toEqual({ rows: [46, 46], columns: SIZES }),
      );
    });

    it("should fit a column to its content", async () => {
      const { open, choose, retrieve } = await renderMenu(
        ["a"],
        createGrid({ a: { config: { value: "A much longer cell than the column" } } }),
      );
      await open("a");
      await openSubmenu("Arrange");
      await choose("Fit column to content");
      await waitFor(async () => {
        const { columns } = sizesOf(await retrieve());
        expect(columns[0]).toBeGreaterThan(SIZES[0]);
        expect(columns.slice(1)).toEqual(SIZES.slice(1));
      });
    });
  });

  describe("Merge", () => {
    const TITLE = ["a", "b", "c"];

    const renderTitle = async (cells: Record<string, Cell>, selected = TITLE) => {
      const handle = await renderMenu(selected, createGrid(cells));
      const marks = async () =>
        (await handle.cells(...TITLE)).map(({ merge }) => merge);
      return { ...handle, marks };
    };

    it("should merge a title across the columns, in one step", async () => {
      const { open, choose, marks, cells } = await renderTitle({
        a: { config: { value: "Fuel" } },
      });
      await open("a");
      await choose("Merge cells");
      await waitFor(async () => {
        const [first, ...others] = await marks();
        expect(first).toBeDefined();
        expect(others).toEqual([first, first]);
      });
      expect((await cells("a"))[0].config).toMatchObject({ value: "Fuel" });
      await open("a");
      await choose("Undo");
      await waitFor(async () =>
        expect(await marks()).toEqual([undefined, undefined, undefined]),
      );
    });

    it("should ask before cells lose their content, and undo gives it back", async () => {
      const { open, choose, marks, cells } = await renderTitle({
        a: { config: { value: "Fuel" } },
        c: { config: { value: "Ox" } },
      });
      const valueOfC = async () => (await cells("c"))[0].config;
      await open("a");
      await choose("Merge cells");
      expect(await screen.findByText("Cell C1 loses its text.")).toBeDefined();
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByText("Merge cells?")).toBeNull());
      expect(await marks()).toEqual([undefined, undefined, undefined]);
      await open("a");
      await choose("Merge cells");
      await screen.findByText("Merge cells?");
      fireEvent.click(findLastButton("Merge"));
      await waitFor(async () => expect(await valueOfC()).toMatchObject({ value: "" }));
      expect((await marks())[2]).toBeDefined();
      await open("a");
      await choose("Undo");
      await waitFor(async () =>
        expect(await valueOfC()).toMatchObject({ value: "Ox" }),
      );
      expect(await marks()).toEqual([undefined, undefined, undefined]);
    });

    it("should unmerge a merged cell and keep its text in the first cell", async () => {
      const merge = "title";
      const { open, choose, marks, cells } = await renderTitle({
        a: { config: { value: "Fuel" }, merge },
        b: { merge },
        c: { merge },
      });
      await open("a");
      expect(await screen.findByText("Unmerge cells")).toBeDefined();
      expect(screen.queryByText("Merge cells")).toBeNull();
      await choose("Unmerge cells");
      await waitFor(async () =>
        expect(await marks()).toEqual([undefined, undefined, undefined]),
      );
      expect((await cells("a"))[0].config).toMatchObject({ value: "Fuel" });
    });

    it.each([
      ["one cell", ["a"]],
      ["cells that fill no block", ["a", "e"]],
    ])("should not be there for %s", async (_, selected) => {
      const { open } = await renderTitle({}, selected);
      await open("a");
      expect(await screen.findByText("Arrange")).toBeDefined();
      expect(screen.queryByText("Merge cells")).toBeNull();
      expect(screen.queryByText("Unmerge cells")).toBeNull();
    });
  });

  describe("Freeze", () => {
    it("should freeze up to a whole column, after the items that insert", async () => {
      const { open, choose, retrieve } = await renderMenu(["a", "d"]);
      await open("a");
      const name = "Freeze up to column A";
      const items = await waitFor(() => {
        const group = readMenuLabels().find((labels) => labels.includes(name));
        assertDefined(group);
        return group;
      });
      expect(items.at(-1)).toBe(name);
      expect(items.length).toBeGreaterThan(1);
      await choose(name);
      await waitFor(async () => {
        const { frozenColumn, frozenRow, columns } = await retrieve();
        expect(frozenColumn).toBe(columns[0].key);
        expect(frozenRow).toBeUndefined();
      });
      await open("a");
      await choose("Unfreeze columns");
      await waitFor(async () =>
        expect((await retrieve()).frozenColumn).toBeUndefined(),
      );
    });
  });

  describe("properties", () => {
    const LARGE: text.Ref = { type: "fixed", size: 27, weight: 400 };
    const BOLD: text.Ref = { type: "fixed", size: 14, weight: 700 };
    const STYLED = {
      a: { fillColor: RED, config: { value: "A", textColor: RED, textStyle: LARGE } },
      b: { borders: { bottom: LINE }, config: { value: "B", textStyle: BOLD } },
    } as const satisfies Record<string, Cell>;

    const copyFrom = async (
      menu: Awaited<ReturnType<typeof renderMenu>>,
      from: string,
      onto: string[],
    ): Promise<void> => {
      await menu.open(from);
      await menu.choose("Copy properties");
      menu.select(onto);
    };

    it("should paste a style and keep what the cells say", async () => {
      const menu = await renderMenu(
        ["a"],
        createGrid({ ...STYLED, d: { config: { value: "D" } } }),
      );
      await copyFrom(menu, "a", ["d"]);
      await menu.open("d");
      await openSubmenu("Paste properties");
      expect(readMenuLabels("Paste properties")).toEqual([["All"], ["Style"]]);
      await menu.choose("Style");
      await waitFor(async () => {
        const [d] = await menu.cells("d");
        expect(d).toMatchObject({
          fillColor: RED,
          config: { value: "D", textColor: RED, textStyle: LARGE },
        });
      });
    });

    it("should copy the lines round a merged cell to a cell and to another one", async () => {
      const box = { top: LINE, bottom: LINE };
      const menu = await renderMenu(
        ["a", "b"],
        createGrid({
          a: { merge: "title", borders: { ...box, left: LINE } },
          b: { merge: "title", borders: { ...box, right: LINE } },
          e: { merge: "label" },
          f: { merge: "label" },
        }),
      );
      await copyFrom(menu, "a", ["d", "e", "f"]);
      await menu.open("d");
      await openSubmenu("Paste properties");
      await menu.choose("Style");
      await waitFor(async () => {
        const { rows } = await menu.retrieve();
        const { Borders, Merge } = PTable;
        const merges = Merge.mergesOf({ rows });
        const drawn = (cells: string[]) =>
          Borders.summarize(rows, merges, cells).has("outside");
        expect([drawn(["d"]), drawn(["e", "f"])]).toEqual([true, true]);
      });
    });

    it("should paste the whole look with the style, but no alignment from a control", async () => {
      // The type asks for each field, so a field that a cell gains is in this spec.
      const look: Required<ReturnType<typeof PTable.lookOf>> = {
        fillColor: RED,
        align: { x: "right", y: "top" },
      };
      const { align } = look;
      const button = { config: PTable.Cell.defaultConfig("button") };
      const menu = await renderMenu(
        ["a"],
        createGrid({ a: look, b: button, e: { align } }),
      );
      const pasteStyle = async (from: string, onto: string[]) => {
        await copyFrom(menu, from, onto);
        await menu.open(onto[0]);
        await openSubmenu("Paste properties");
        await menu.choose("Style");
      };
      await pasteStyle("a", ["d", "f"]);
      await waitFor(async () =>
        expect(await menu.cells("d", "f")).toMatchObject([look, look]),
      );
      menu.select(["b"]);
      await pasteStyle("b", ["d", "e"]);
      await waitFor(async () => {
        const cells = await menu.cells("d", "e");
        expect(cells[0].fillColor).toBeUndefined();
        expect(cells).toMatchObject([{ align }, { align }]);
      });
    });

    it("should repeat a block over a larger selection, in one step", async () => {
      const menu = await renderMenu(["a"], createGrid(STYLED));
      await copyFrom(menu, "a", ["d", "e", "f"]);
      await menu.open("d");
      await openSubmenu("Paste properties");
      await menu.choose("All");
      await waitFor(async () => {
        const cells = await menu.cells("d", "e", "f");
        expect(cells.map(({ fillColor }) => fillColor)).toEqual([RED, RED, RED]);
      });
      await menu.open("d");
      await menu.choose("Undo");
      await waitFor(async () => {
        const cells = await menu.cells("a", "d", "e", "f");
        expect(cells.map(({ fillColor }) => fillColor)).toEqual([
          RED,
          undefined,
          undefined,
          undefined,
        ]);
      });
    });

    it("should lay a whole block out from one cell, with its lines", async () => {
      const menu = await renderMenu(["a", "b"], createGrid(STYLED));
      await copyFrom(menu, "a", ["d"]);
      await menu.open("d");
      await openSubmenu("Paste properties");
      await menu.choose("All");
      await waitFor(async () => {
        const [d, e, f] = await menu.cells("d", "e", "f");
        expect(d).toMatchObject({ fillColor: RED, config: { textStyle: LARGE } });
        expect(e).toMatchObject({
          borders: { bottom: LINE },
          config: { value: "", textStyle: BOLD },
        });
        expect(f.fillColor).toBeUndefined();
        expect(f.borders).toEqual({});
      });
    });

    it("should cut a copied block off at the edge of the table", async () => {
      const menu = await renderMenu(["a", "b"], createGrid(STYLED));
      await copyFrom(menu, "a", ["f"]);
      await menu.open("f");
      await openSubmenu("Paste properties");
      await menu.choose("All");
      await waitFor(async () => {
        const [f] = await menu.cells("f");
        expect(f).toMatchObject({ fillColor: RED, config: { textStyle: LARGE } });
      });
      const { rows, columns } = await menu.retrieve();
      expect([rows.length, columns.length]).toEqual([2, 3]);
      const [d, e] = await menu.cells("d", "e");
      expect([d.fillColor, e.fillColor]).toEqual([undefined, undefined]);
    });

    it("should clear a fill and a line that the copied cell does not have", async () => {
      const menu = await renderMenu(
        ["c"],
        createGrid({ d: { fillColor: RED, borders: { left: LINE } } }),
      );
      await copyFrom(menu, "c", ["d"]);
      await menu.open("d");
      await openSubmenu("Paste properties");
      await menu.choose("Style");
      await waitFor(async () => {
        const [d] = await menu.cells("d");
        expect(d.fillColor).toBeUndefined();
        expect(d.borders).toEqual({});
      });
    });

    it("should copy no properties of cells that do not fill a block", async () => {
      const { open } = await renderMenu(["a", "e"]);
      await open("a");
      await screen.findByText("Select all");
      expect(readMenuLabels()[0]).toEqual(["Cut", "Copy", "Paste", "Select all"]);
    });

    it("should paste the size and weight of a copied style that is deleted", async () => {
      const style = await client.textStyles.create({
        name: uniqueName("style"),
        size: 31,
        weight: 650,
      });
      const textStyle: text.Ref = { type: "named", key: style.key };
      const menu = await renderMenu(
        ["a"],
        createGrid({ a: { config: { textStyle } } }),
      );
      await copyFrom(menu, "a", ["d"]);
      const { copied } = menu.store.getState()[Session.Table.SLICE_NAME];
      expect(copied?.inlines).toMatchObject({
        [style.key]: { type: "fixed", size: 31, weight: 650 },
      });
      await client.textStyles.delete(style.key);
      await menu.open("d");
      await openSubmenu("Paste properties");
      await menu.choose("Style");
      await waitFor(async () => {
        const [d] = await menu.cells("d");
        expect(d).toMatchObject({
          config: { textStyle: { type: "fixed", size: 31, weight: 650 } },
        });
      });
    });

    // Each window has its own client, and the windows share what was copied.
    it("should keep a style that was copied in another window", async () => {
      const { key, size, weight } = await client.textStyles.create({
        name: uniqueName("style"),
        size: 31,
        weight: 650,
      });
      const textStyle: text.Ref = { type: "named", key };
      const config = table.cellConfigZ.parse({ variant: "text", textStyle });
      const other = createTestClient();
      const menu = await renderMenu(["d"], createGrid(), { as: other });
      act(() => {
        menu.store.dispatch(
          Session.Table.copyProperties({
            cells: [[{ config, borders: {} }]],
            inlines: { [key]: { type: "fixed", size, weight } },
          }),
        );
      });
      await menu.open("d");
      await openSubmenu("Paste properties");
      await menu.choose("Style");
      await waitFor(async () => {
        const [d] = await menu.cells("d");
        expect(d).toMatchObject({ config: { textStyle } });
      });
    });

    describe("a copied redline", () => {
      const createReadout = async (unit: string, threshold: number) => {
        const { key } = await client.channels.create({
          name: uniqueName("channel"),
          dataType: DataType.FLOAT32,
          virtual: true,
          unit,
        });
        return table.cellConfigZ.parse({
          variant: "readout",
          channel: key,
          redline: { bands: [{ key: "high", threshold, color: "#FF0000" }] },
        });
      };
      const pasteRedline = async (config: table.CellConfig) => {
        const d = { config: await createReadout("bar", 1) };
        const as = createTestClient();
        const menu = await renderMenu(["d"], createGrid({ d }), { as });
        act(() => {
          menu.store.dispatch(
            Session.Table.copyProperties({
              cells: [[{ config, borders: {} }]],
              inlines: {},
            }),
          );
        });
        await menu.open("d");
        await openSubmenu("Paste properties");
        await menu.choose("Redline");
        return {
          statuses: menu.statuses,
          cell: async () => (await menu.cells("d"))[0],
        };
      };

      it("should convert when it comes from another window", async () => {
        const { cell } = await pasteRedline(await createReadout("psi", 800));
        await waitFor(async () => {
          const bands = [{ threshold: expect.closeTo(55.158, 3) }];
          expect(await cell()).toMatchObject({ config: { redline: { bands } } });
        });
      });

      it("should refuse when its channel is deleted", async () => {
        const config = await createReadout("psi", 800);
        if (config.variant !== "readout") throw new Error("not a readout");
        await client.channels.delete(config.channel);
        const { statuses, cell } = await pasteRedline(config);
        await waitFor(() =>
          expect(statuses).toHaveBeenLastCalledWith([
            expect.objectContaining({
              message: "Failed to paste properties",
              description: expect.stringContaining("a copied cell is deleted"),
            }),
          ]),
        );
        const bands = [{ threshold: 1 }];
        expect(await cell()).toMatchObject({ config: { redline: { bands } } });
      });
    });

    it("should paste the value of a copied color of another project", async () => {
      const other = await client.projects.create({ name: uniqueName("project") });
      const { key, light } = await client.colors.create({
        name: uniqueName("color"),
        light: "#00FF00",
        project: other.key,
      });
      const owned: clientColor.Ref = { type: "named", key };
      const config = table.cellConfigZ.parse({ variant: "text", textColor: owned });
      const menu = await renderMenu(["d"]);
      act(() => {
        menu.store.dispatch(
          Session.Table.copyProperties({
            cells: [[{ config, fillColor: owned, borders: {} }]],
            inlines: {},
          }),
        );
      });
      await menu.open("d");
      await openSubmenu("Paste properties");
      await menu.choose("Style");
      const fixed = { type: "fixed", value: light };
      await waitFor(async () => {
        const [d] = await menu.cells("d");
        expect(d).toMatchObject({ fillColor: fixed, config: { textColor: fixed } });
      });
    });

    it("should copy and paste them with the keys", async () => {
      const menu = await renderMenu(["b"], createGrid(STYLED));
      await clickInPage(menu.elOf("a"));
      await userEvent.keyboard("{Control>}{Alt>}c{/Alt}{/Control}");
      await clickInPage(menu.elOf("f"));
      await userEvent.keyboard("{Control>}{Alt>}v{/Alt}{/Control}");
      await waitFor(async () => {
        const [f] = await menu.cells("f");
        expect(f).toMatchObject({ fillColor: RED, config: { textStyle: LARGE } });
      });
    });
  });
});
