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

import { Errors } from "@/errors";
import { Table } from "@/table";
import { ContextMenu } from "@/table/contextMenu";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

// Single-hook bootstrap so the suspending useEnsure is not followed by other
// hooks, which trips a React 19 concurrent replay warning (same pattern as
// table queries.spec.tsx).
const loadTable = async (
  wrapper: React.FC<PropsWithChildren>,
  key: table.Key,
): Promise<void> => {
  const Bootstrap = (): ReactElement => {
    Table.useEnsure({ key });
    return <div data-testid="loaded" />;
  };
  let utils!: ReturnType<typeof render>;
  await act(async () => {
    utils = render(
      <Errors.SuspenseBoundary loading={null}>
        <Bootstrap />
      </Errors.SuspenseBoundary>,
      { wrapper },
    );
  });
  await utils.findByTestId("loaded");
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

  const renderMenu = (props: Partial<ContextMenu.DefaultProps> = {}) =>
    render(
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
        {...props}
      />,
      { wrapper },
    );

  it("offers undo and redo to an editor", async () => {
    renderMenu({ editable: true });
    expect(await screen.findByText("Undo")).toBeDefined();
    expect(screen.getByText("Redo")).toBeDefined();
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
        />
      </Shortcut.Provider>,
      { wrapper },
    );
    const item = (await screen.findByText("Erase cell")).closest("button");
    const hint = item?.querySelector('[aria-label="trigger-indicator"]');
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
