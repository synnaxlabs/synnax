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
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Table } from "@/table";
import { ContextMenu } from "@/table/contextMenu";
import { Control } from "@/telem/control";
import {
  click,
  createControl,
  SELF,
  TestProvider,
} from "@/telem/control/parts/testutil";
import { createAsyncSynnaxWrapper, renderResolved } from "@/testutil";

const client = createTestClient();

const loadTable = async (
  wrapper: React.FC<PropsWithChildren>,
  key: table.Key,
): Promise<void> => {
  await renderResolved(() => Table.useEnsure({ key }), wrapper);
};

const textCell = (key: string) => ({
  key,
  config: { variant: "text" as const, value: key },
});

describe("table ContextMenu.Default", () => {
  let wrapper: React.FC<PropsWithChildren>;
  let key: table.Key;

  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    const project = await client.projects.create({ name: "menu_project" });
    // Migrated rows and columns carry keys with dashes, which indicator ids embed.
    const created = await client.tables.create({
      project: project.key,
      name: "menu_table",
      rows: [
        { key: "row-0", size: 36, cells: [textCell("a"), textCell("b")] },
        { key: "row-1", size: 36, cells: [textCell("c"), textCell("d")] },
      ],
      columns: [
        { key: "col-0", size: 72 },
        { key: "col-1", size: 72 },
      ],
    });
    key = created.key;
    await loadTable(wrapper, key);
  });

  const menu = (props: Partial<ContextMenu.DefaultProps> = {}): ReactElement => (
    <ContextMenu.Default
      resourceKey={key}
      targetID={null}
      selected={[]}
      editable={false}
      onAddRow={vi.fn()}
      onAddCol={vi.fn()}
      onRemoveRow={vi.fn()}
      onRemoveCol={vi.fn()}
      onEraseCells={vi.fn()}
      onSelectAll={vi.fn()}
      {...props}
    />
  );

  const renderMenu = (props?: Partial<ContextMenu.DefaultProps>) =>
    render(menu(props), { wrapper });

  describe("control", () => {
    // The part that a control cell registers, beside the menu of its table.
    const Valve = (): null => {
      Control.Parts.usePart("a", "Button", [1]);
      return null;
    };

    const items = (): string[] =>
      screen.queryAllByRole("menuitem").map((el) => el.textContent ?? "");

    const renderControl = async (props: Partial<ContextMenu.DefaultProps>) => {
      const control = createControl();
      const controlled = await createAsyncSynnaxWrapper({
        client,
        additionalRegistry: control.registry,
      });
      await loadTable(controlled, key);
      render(
        <TestProvider>
          <Valve />
          <Menu.Menu>{menu(props)}</Menu.Menu>
        </TestProvider>,
        { wrapper: controlled },
      );
      await act(async () => {});
      await control.need(1);
      return control;
    };

    it("takes only the channels of the cell under the pointer", async () => {
      const control = await renderControl({ targetID: "a" });
      expect(items()).toEqual(["Take control", "Take absolute control"]);
      await click(screen.getByText("Take control"));
      expect(control.takes).toEqual([{ channels: [1], absolute: false }]);
      await control.hold({ channel: 1, key: SELF });
      expect(items()).toEqual(["Take absolute control", "Return control"]);
    });

    it("offers control of the whole table away from a control cell", async () => {
      const control = await renderControl({ targetID: "b" });
      expect(items()).toEqual(["Take control"]);
      await control.need();
      expect(items()).toEqual([]);
    });

    it.each(["a", "b"])(
      "offers no control over cell %s to a user who cannot command",
      async (targetID) => {
        await renderControl({ targetID, canCommand: false });
        expect(items()).toEqual([]);
      },
    );

    it("offers no control of one cell in edit mode", async () => {
      await renderControl({ targetID: "a", editable: true });
      expect(items()).not.toContain("Take absolute control");
    });
  });

  it("offers undo and redo to an editor", async () => {
    renderMenu({ editable: true });
    expect(await screen.findByText("Undo")).toBeDefined();
    expect(screen.getByText("Redo")).toBeDefined();
  });

  it.each([
    ["Add row above", { index: 0, like: 0 }],
    ["Add row below", { index: 1, like: 0 }],
  ])("should add a row like the one of the cell: %s", async (name, options) => {
    const onAddRow = vi.fn();
    renderMenu({ editable: true, targetID: "a", onAddRow });
    fireEvent.click(await screen.findByText(name));
    expect(onAddRow).toHaveBeenCalledWith(options);
  });

  it.each([
    ["Add column left", { index: 0, like: 0 }],
    ["Add column right", { index: 1, like: 0 }],
  ])("should add a column like the one of the cell: %s", async (name, options) => {
    const onAddCol = vi.fn();
    renderMenu({ editable: true, targetID: "a", onAddCol });
    fireEvent.click(await screen.findByText(name));
    expect(onAddCol).toHaveBeenCalledWith(options);
  });

  it("should select every cell from the menu of an editable table", async () => {
    const onSelectAll = vi.fn();
    const { rerender } = renderMenu({ editable: true, onSelectAll });
    fireEvent.click(await screen.findByText("Select all"));
    expect(onSelectAll).toHaveBeenCalledOnce();
    rerender(menu({ onEditableChange: vi.fn(), onSelectAll }));
    expect(await screen.findByText("Enable editing")).toBeDefined();
    expect(screen.queryByText("Select all")).toBeNull();
  });

  it("appends the consumer's extra items", async () => {
    renderMenu({ extra: <Menu.Item itemKey="extra">Extra</Menu.Item> });
    expect(await screen.findByText("Extra")).toBeDefined();
  });

  it("withholds undo and redo from a read-only table", async () => {
    renderMenu({ editable: false, onCenteredChange: vi.fn() });
    // Positive control first: the menu really rendered, so the absence below is the
    // read-only gate rather than an empty menu.
    expect(await screen.findByText("Center table")).toBeDefined();
    expect(screen.queryByText("Undo")).toBeNull();
    expect(screen.queryByText("Redo")).toBeNull();
  });

  it("advertises the keys of the command the table runs", async () => {
    const bindings = { [Table.ERASE_COMMAND]: ["Delete"] };
    render(
      <Shortcut.Provider bindings={bindings} os="Windows">
        <ContextMenu.Default
          resourceKey={key}
          targetID={null}
          selected={["a"]}
          editable
          onAddRow={vi.fn()}
          onAddCol={vi.fn()}
          onRemoveRow={vi.fn()}
          onRemoveCol={vi.fn()}
          onEraseCells={vi.fn()}
          onSelectAll={vi.fn()}
        />
      </Shortcut.Provider>,
      { wrapper },
    );
    const item = (await screen.findByText("Erase cell")).closest("button");
    const hint = item?.querySelector('[aria-label="shortcut"]');
    expect(hint?.textContent).toContain("Delete");
  });

  it("omits the centering item when onCenteredChange is not provided", () => {
    renderMenu();
    expect(screen.queryByText("Center table")).toBeNull();
    expect(screen.queryByText("Align table to top left")).toBeNull();
  });

  it("centers an uncentered table", async () => {
    const onCenteredChange = vi.fn();
    renderMenu({ centered: false, onCenteredChange });
    fireEvent.click(await screen.findByText("Center table"));
    expect(onCenteredChange).toHaveBeenCalledWith(true);
  });

  it("returns a centered table to the top left", async () => {
    const onCenteredChange = vi.fn();
    renderMenu({ centered: true, onCenteredChange });
    fireEvent.click(await screen.findByText("Align table to top left"));
    expect(onCenteredChange).toHaveBeenCalledWith(false);
  });

  // Centering applies in both modes, unlike the indicators item, which hides
  // while editing because indicators are forced visible.
  it("offers centering while editing", async () => {
    renderMenu({
      editable: true,
      onCenteredChange: vi.fn(),
      onShowIndicatorsChange: vi.fn(),
    });
    expect(await screen.findByText("Center table")).toBeDefined();
    expect(screen.queryByText("Hide indicators")).toBeNull();
  });

  describe("add", () => {
    it.each([
      ["Add row above", { index: 1, like: 1 }],
      ["Add row below", { index: 2, like: 1 }],
    ])(
      "should give the row of %s the format of the cell's row",
      async (name, options) => {
        const onAddRow = vi.fn();
        renderMenu({ targetID: "c", editable: true, onAddRow });
        fireEvent.click(await screen.findByText(name));
        expect(onAddRow).toHaveBeenCalledWith(options);
      },
    );

    it.each([
      ["Add column left", { index: 0, like: 0 }],
      ["Add column right", { index: 1, like: 0 }],
    ])(
      "should give the column of %s the format of the cell's",
      async (name, options) => {
        const onAddCol = vi.fn();
        renderMenu({ targetID: "c", editable: true, onAddCol });
        fireEvent.click(await screen.findByText(name));
        expect(onAddCol).toHaveBeenCalledWith(options);
      },
    );
  });

  describe("delete", () => {
    it("deletes the row of a right-clicked indicator by its key", async () => {
      const onRemoveRow = vi.fn();
      renderMenu({
        targetID: "resizer-y-row-1",
        editable: true,
        onRemoveRow,
      });
      fireEvent.click(await screen.findByText("Delete row 2"));
      expect(onRemoveRow).toHaveBeenCalledWith(["row-1"]);
    });

    it("deletes the column of a right-clicked indicator by its key", async () => {
      const onRemoveCol = vi.fn();
      renderMenu({
        targetID: "resizer-x-col-1",
        editable: true,
        onRemoveCol,
      });
      fireEvent.click(await screen.findByText("Delete column B"));
      expect(onRemoveCol).toHaveBeenCalledWith(["col-1"]);
    });

    it("deletes every fully selected row by its key", async () => {
      const onRemoveRow = vi.fn();
      renderMenu({
        targetID: "a",
        editable: true,
        selected: ["a", "b", "c", "d"],
        onRemoveRow,
      });
      fireEvent.click(await screen.findByText("Delete 2 rows"));
      expect(onRemoveRow).toHaveBeenCalledWith(["row-0", "row-1"]);
    });
  });
});
