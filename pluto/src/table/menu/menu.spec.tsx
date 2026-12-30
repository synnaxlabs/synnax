// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Menu as Base } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { id } from "@synnaxlabs/x";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Table } from "@/table";
import { Menu } from "@/table/menu";
import { Control } from "@/telem/control";
import {
  click,
  createControl,
  SELF,
  TestProvider,
} from "@/telem/control/parts/testutil";
import { createAsyncSynnaxWrapper, renderResolved } from "@/testutil";

const client = createTestClient();

const textCell = (key: string) => ({
  key,
  config: { variant: "text" as const, value: key },
});

const ITEMS = (
  <>
    <Menu.ClipboardItems />
    <Menu.SelectAllItem />
    <Menu.SelectSameTypeItem />
    <Menu.InsertItems />
    <Menu.HistoryItems />
    <Menu.DeleteItems />
  </>
);

const ALL = ["a", "b", "c", "d", "e", "f"];

const itemNames = (): string[] =>
  screen.queryAllByRole("menuitem").map((el) => el.textContent ?? "");

describe("Table.Menu", () => {
  let wrapper: React.FC<PropsWithChildren>;
  let key: table.Key;

  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    const project = await client.projects.create({
      name: `menu_project ${id.create()}`,
    });
    const created = await client.tables.create({
      project: project.key,
      name: `menu_table ${id.create()}`,
      rows: [
        { key: "row-0", size: 36, cells: ["a", "b", "c"].map(textCell) },
        { key: "row-1", size: 36, cells: ["d", "e", "f"].map(textCell) },
      ],
      columns: ["col-0", "col-1", "col-2"].map((key) => ({ key, size: 72 })),
    });
    key = created.key;
    await renderResolved(() => Table.useEnsure({ key }), wrapper);
  });

  const contextOf = (props: Partial<Menu.ContextValue>): Menu.ContextValue => ({
    editable: true,
    cells: [],
    selectAll: vi.fn(),
    selectVariant: vi.fn(),
    editText: vi.fn(),
    cut: vi.fn(),
    copy: vi.fn(),
    paste: vi.fn(),
    erase: vi.fn(),
    insert: vi.fn(),
    remove: vi.fn(),
    ...props,
  });

  const menu = (value: Menu.ContextValue, items: ReactElement = ITEMS) => (
    <Table.Scope.Provider value={key}>
      <Base.Menu>
        <Menu.Context value={value}>{items}</Menu.Context>
      </Base.Menu>
    </Table.Scope.Provider>
  );

  const renderMenu = (props: Partial<Menu.ContextValue> = {}) => {
    const value = contextOf(props);
    render(menu(value), { wrapper });
    return value;
  };

  it("should act on one cell of an editable table", () => {
    renderMenu({ cells: ["e"] });
    expect(itemNames()).toEqual([
      "Cut",
      "Copy",
      "Paste",
      "Select all",
      "Select same type",
      "Add row above",
      "Add row below",
      "Add column left",
      "Add column right",
      "Undo",
      "Redo",
      "Delete row 2",
      "Delete column B",
      "Erase cell",
    ]);
  });

  it("should offer only what needs no cell beside the cells", () => {
    renderMenu();
    expect(itemNames()).toEqual(["Select all", "Undo", "Redo"]);
  });

  it("should offer nothing in view mode", () => {
    renderMenu({ editable: false, cells: ["a"] });
    expect(itemNames()).toEqual([]);
  });

  it("should name how much it acts on", () => {
    renderMenu({ cells: ["a", "e"] });
    expect(itemNames()).toEqual(
      expect.arrayContaining([
        "Add 2 rows above",
        "Add 2 rows below",
        "Add 2 columns left",
        "Add 2 columns right",
        "Delete 2 rows",
        "Delete 2 columns",
        "Erase 2 cells",
      ]),
    );
  });

  it.each([
    ["whole rows", ["a", "b", "c"], ["Delete row 1", "Erase 3 cells"]],
    ["whole columns", ["b", "e"], ["Delete column B", "Erase 2 cells"]],
    ["the whole table", ALL, ["Delete 2 rows", "Delete 3 columns", "Erase 6 cells"]],
    ["cells apart", ["a", "f"], ["Delete 2 rows", "Delete 2 columns", "Erase 2 cells"]],
  ])("should offer to delete what %s hold", (_, cells, expected) => {
    renderMenu({ cells });
    expect(itemNames().filter((n) => /^(Delete|Erase)/.test(n))).toEqual(expected);
  });

  it.each([
    ["column", [["a"], ["b"]], ["Delete 2 rows", "Delete column A"]],
    ["row", [["a", "b"]], ["Delete row 1", "Delete 2 columns"]],
  ])("should offer rows and columns for all of a table of one %s", async (...args) => {
    const [, rows, expected] = args;
    const { project } = await client.tables.retrieve({ key });
    const created = await client.tables.create({
      project,
      name: `menu_table ${id.create()}`,
      rows: rows.map((cells) => ({ size: 36, cells: cells.map(textCell) })),
      columns: rows[0].map(() => ({ size: 72 })),
    });
    key = created.key;
    await renderResolved(() => Table.useEnsure({ key }), wrapper);
    renderMenu({ cells: rows.flat() });
    expect(itemNames()).toEqual(
      expect.arrayContaining([
        ...expected,
        rows.length === 1 ? "Add row above" : "Add 2 rows above",
        rows[0].length === 1 ? "Add column left" : "Add 2 columns left",
      ]),
    );
  });

  it.each([
    ["Cut", "cut"],
    ["Copy", "copy"],
    ["Paste", "paste"],
    ["Select all", "selectAll"],
    ["Select same type", "selectVariant"],
    ["Erase cell", "erase"],
  ] as const)("should act on a click on %s", (name, handler) => {
    const value = renderMenu({ cells: ["a"] });
    fireEvent.click(screen.getByText(name));
    expect(value[handler]).toHaveBeenCalledOnce();
  });

  it.each([
    ["Add 2 rows above", { index: 0, count: 2, like: 0 }],
    ["Add 2 rows below", { index: 2, count: 2, like: 1 }],
  ])("should add rows like the nearest one: %s", (name, options) => {
    const { insert } = renderMenu({ cells: ["a", "e"] });
    fireEvent.click(screen.getByText(name));
    expect(insert).toHaveBeenCalledExactlyOnceWith("y", options);
  });

  it.each([
    ["Add 2 columns left", { index: 1, count: 2, like: 1 }],
    ["Add 2 columns right", { index: 3, count: 2, like: 2 }],
  ])("should add columns like the nearest one: %s", (name, options) => {
    const { insert } = renderMenu({ cells: ["b", "f"] });
    fireEvent.click(screen.getByText(name));
    expect(insert).toHaveBeenCalledExactlyOnceWith("x", options);
  });

  it("should delete rows and columns by their keys", () => {
    const { remove } = renderMenu({ cells: ["a", "f"] });
    fireEvent.click(screen.getByText("Delete 2 rows"));
    expect(remove).toHaveBeenLastCalledWith("y", ["row-0", "row-1"]);
    fireEvent.click(screen.getByText("Delete 2 columns"));
    expect(remove).toHaveBeenLastCalledWith("x", ["col-0", "col-2"]);
  });

  it("should show the keys of the commands", () => {
    const bindings = {
      [Table.ERASE_COMMAND]: ["Delete"],
      [Table.SELECT_VARIANT_COMMAND]: ["Mod+Alt+A"],
    };
    render(
      <Shortcut.Provider bindings={bindings} os="Windows">
        {menu(contextOf({ cells: ["a"] }))}
      </Shortcut.Provider>,
      { wrapper },
    );
    const hintOf = (name: string) =>
      screen.getByText(name).closest("button")?.querySelector('[aria-label="shortcut"]')
        ?.textContent;
    expect(hintOf("Erase cell")).toContain("Delete");
    expect(hintOf("Select same type")).toContain("A");
  });

  describe("FreezeItems", () => {
    const freezeNames = (cells: string[], props: Partial<Menu.ContextValue> = {}) => {
      render(menu(contextOf({ cells, ...props }), <Menu.FreezeItems />), { wrapper });
      return itemNames();
    };

    const freeze = async (
      change: Partial<Record<"frozenRow" | "frozenColumn", string>>,
    ) => {
      const { project, rows, columns } = await client.tables.retrieve({ key });
      const name = `menu_table ${id.create()}`;
      const created = await client.tables.create({
        project,
        name,
        rows,
        columns,
        ...change,
      });
      key = created.key;
      await renderResolved(() => Table.useEnsure({ key }), wrapper);
    };

    it.each([
      ["row", ["a", "b", "c"], ["Freeze up to row 1"]],
      ["column", ["a", "d"], ["Freeze up to column A"]],
      ["two columns", ["a", "b", "d", "e"], ["Freeze up to column B"]],
    ])("should freeze up to the end of a whole %s", (_, cells, expected) => {
      expect(freezeNames(cells)).toEqual(expected);
    });

    it.each([
      ["the last row", ["d", "e", "f"]],
      ["the last column", ["c", "f"]],
      ["one cell", ["a"]],
      ["the whole table", ALL],
      ["no cell", []],
    ])("should offer no freeze for %s", (_, cells) => {
      expect(freezeNames(cells)).toEqual([]);
    });

    it.each([
      ["row of a table with one column", 3, 1, ["Freeze up to row 2"]],
      ["column of a table with one row", 1, 3, ["Freeze up to column B"]],
    ])("should freeze up to a %s", async (_, height, width, expected) => {
      const { project } = await client.tables.retrieve({ key });
      const created = await client.tables.create({
        project,
        name: `menu_table ${id.create()}`,
        rows: Array.from({ length: height }, (_, y) => ({
          key: `row-${y}`,
          size: 36,
          cells: Array.from({ length: width }, (_, x) => textCell(`x${x}y${y}`)),
        })),
        columns: Array.from({ length: width }, (_, x) => ({
          key: `col-${x}`,
          size: 72,
        })),
      });
      key = created.key;
      await renderResolved(() => Table.useEnsure({ key }), wrapper);
      expect(freezeNames([width === 1 ? "x0y1" : "x1y0"])).toEqual(expected);
    });

    it("should offer nothing in view mode", () => {
      expect(freezeNames(["a", "b", "c"], { editable: false })).toEqual([]);
    });

    it("should unfreeze from any row, and not freeze again up to the same one", async () => {
      await freeze({ frozenRow: "row-0" });
      expect(freezeNames(["a", "b", "c"])).toEqual(["Unfreeze rows"]);
      cleanup();
      expect(freezeNames(["d", "e", "f"])).toEqual(["Unfreeze rows"]);
    });

    it("should move the edge of the frozen columns", async () => {
      await freeze({ frozenColumn: "col-0" });
      expect(freezeNames(["b", "e"])).toEqual([
        "Freeze up to column B",
        "Unfreeze columns",
      ]);
      fireEvent.click(screen.getByText("Freeze up to column B"));
      await waitFor(async () =>
        expect((await client.tables.retrieve({ key })).frozenColumn).toBe("col-1"),
      );
    });

    it("should clear the frozen rows and keep the columns", async () => {
      await freeze({ frozenRow: "row-0", frozenColumn: "col-0" });
      freezeNames(["a", "b", "c"]);
      fireEvent.click(screen.getByText("Unfreeze rows"));
      await waitFor(async () => {
        const { frozenRow, frozenColumn } = await client.tables.retrieve({ key });
        expect([frozenRow, frozenColumn]).toEqual([undefined, "col-0"]);
      });
    });
  });

  describe("ControlItems", () => {
    // The part that a control cell registers, beside the menu of its table.
    const Valve = (): null => {
      Control.Parts.usePart("a", "Button", [1]);
      return null;
    };

    const renderControl = async (props: Partial<Menu.ContextValue>) => {
      const control = createControl();
      const controlled = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: control.registry,
      });
      await renderResolved(() => Table.useEnsure({ key }), controlled);
      render(
        <TestProvider>
          <Valve />
          {menu(contextOf(props), <Menu.ControlItems />)}
        </TestProvider>,
        { wrapper: controlled },
      );
      await act(async () => {});
      await control.need(1);
      return control;
    };

    it("should take only the channels of the cell under the pointer", async () => {
      const control = await renderControl({ editable: false, cells: ["a"] });
      expect(itemNames()).toEqual(["Take control", "Take absolute control"]);
      await click(screen.getByText("Take control"));
      expect(control.takes).toEqual([{ channels: [1], absolute: false }]);
      await control.hold({ channel: 1, key: SELF });
      expect(itemNames()).toEqual(["Take absolute control", "Return control"]);
    });

    it("should act on the whole table away from a control cell", async () => {
      const control = await renderControl({ editable: false, cells: ["b"] });
      expect(itemNames()).toEqual(["Take control"]);
      await control.need();
      expect(itemNames()).toEqual([]);
    });

    it("should offer no control of one cell in edit mode", async () => {
      await renderControl({ cells: ["a"] });
      expect(itemNames()).not.toContain("Take absolute control");
    });
  });
});
