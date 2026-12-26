// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type color as clientColor,
  type Synnax as Client,
  table,
} from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  RoleClients,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { Table } from "@synnaxlabs/pluto";
import { color, TimeSpan } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
  cellOf,
  client,
  configOf,
  createCellGrid,
  createCellRow,
  createPreloadedState,
  preloadTab,
  renderTable,
  ROW_KEY,
  TabToolbar,
} from "@/feature/table/testutil";
import { getHexInput, getHexInputs, getSwatches } from "@/platform/multiedit/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { getInputByItemLabel } from "@/testutil";

interface RenderToolbarOptions {
  tableState?: Partial<Session.Table.State>;
  withCells?: boolean;
  as?: Client;
}

const roles = new RoleClients(client);

const createUncoloredGrid = (): ReturnType<typeof createCellGrid> =>
  createCellRow({
    a: { variant: "text", value: "Cell A", level: "h5" },
    b: { variant: "text", value: "Cell B", level: "h5" },
  });

const hexOf = (ref?: clientColor.Ref | null): string | undefined =>
  ref?.type === "fixed" ? color.hex(ref.value) : undefined;

const renderToolbar = async ({
  tableState,
  withCells = true,
  as,
}: RenderToolbarOptions = {}) => {
  const name = uniqueName("table");
  const handle = await renderTable(TabToolbar, {
    table: { name, ...(withCells ? createCellGrid() : {}) },
    preloadedState: (key) => createPreloadedState(key, tableState),
    as,
  });
  return { name, ...handle };
};

await preloadTab();

describe("table/Toolbar", () => {
  it("displays the table name in the header", async () => {
    const { name } = await renderToolbar();
    expect(await screen.findByText(name)).toBeDefined();
  });

  it("prompts to enable editing when the table is not editable", async () => {
    const { name, key, store } = await renderToolbar({
      tableState: { editable: false },
    });
    expect(
      await screen.findByText(new RegExp(`${name} is not editable`)),
    ).toBeDefined();
    fireEvent.click(await screen.findByText("Enable editing"));
    await waitFor(() =>
      expect(
        documentIn(store.getState()[Session.Table.SLICE_NAME], key)?.editable,
      ).toBe(true),
    );
  });

  it("shows the empty state when no cell is selected", async () => {
    await renderToolbar();
    expect(
      await screen.findByText(
        "No cell selected. Select a cell to view its properties.",
      ),
    ).toBeDefined();
  });

  it("shows the cell position and form for a single selected cell", async () => {
    const { result } = await renderToolbar({
      tableState: { selectedCells: ["a"], lastSelected: "a" },
    });
    expect(await screen.findByDisplayValue("Cell A")).toBeDefined();
    await waitFor(() => expect(result.container.textContent).toContain("A1"));
  });

  it("persists a text cell edit to the server", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a"], lastSelected: "a" },
    });
    const input = await screen.findByDisplayValue("Cell A");
    fireEvent.change(input, { target: { value: "Updated" } });
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(configOf(t, "a")).toMatchObject({ variant: "text", value: "Updated" });
    });
  });

  it("shows an edit that another client makes to the selected cell", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a"], lastSelected: "a" },
    });
    await screen.findByDisplayValue("Cell A");
    const remote = createTestClient();
    await remote.tables.retrieve(key);
    await act(async () => {
      await remote.tables.dispatch(
        key,
        table.set({
          path: ["rows", ROW_KEY, "cells", "a", "config", "value"],
          value: "Remote",
        }),
      );
    });
    expect(await screen.findByDisplayValue("Remote")).toBeDefined();
  });

  it("shows the empty state when another client removes the selected cell", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a"], lastSelected: "a" },
    });
    await screen.findByDisplayValue("Cell A");
    await waitForStreamLive(client.connection);
    const remote = createTestClient();
    const { rows } = await remote.tables.retrieve(key);
    await act(async () => {
      await remote.tables.dispatch(key, table.removeRow({ key: rows[0].key }));
    });
    expect(
      await screen.findByText(
        "No cell selected. Select a cell to view its properties.",
      ),
    ).toBeDefined();
  });

  it("swaps the cell variant while preserving compatible fields", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a"], lastSelected: "a" },
    });
    await screen.findByDisplayValue("Cell A");
    fireEvent.click(screen.getByLabelText("Change cell type"));
    fireEvent.click(await screen.findByText("Readout"));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(configOf(t, "a")?.variant).toBe("readout");
    });
  });

  it("swaps the variant of every selected cell from the header", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a", "b"], lastSelected: "b" },
    });
    await screen.findByText("Selection");
    fireEvent.click(screen.getByLabelText("Change cell type"));
    fireEvent.click(await screen.findByText("Readout"));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect([configOf(t, "a")?.variant, configOf(t, "b")?.variant]).toEqual([
        "readout",
        "readout",
      ]);
    });
  });

  it("widens a column that is too narrow for the new type, once", async () => {
    const wide = 400;
    const { key } = await renderTable(TabToolbar, {
      table: {
        rows: ["r0", "r1"].map((row) => ({
          key: row,
          size: 36,
          cells: ["narrow", "wide"].map((col) => ({
            key: `${row}-${col}`,
            config: { variant: "text", value: `${row} ${col}`, level: "p" },
          })),
        })),
        columns: [
          { key: "narrow", size: 72 },
          { key: "wide", size: wide },
        ],
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["r0-narrow", "r1-narrow", "r0-wide"],
          lastSelected: "r0-wide",
        }),
    });
    await screen.findByText("Colors");
    fireEvent.click(screen.getByLabelText("Change cell type"));
    fireEvent.click(await screen.findByText("Setpoint"));
    const { minWidth } = Table.Cell.REGISTRY.setpoint;
    assertDefined(minWidth);
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(t.columns.map(({ size }) => size)).toEqual([minWidth, wide]);
      expect(
        ["r0-narrow", "r1-narrow", "r0-wide", "r1-wide"].map(
          (cell) => configOf(t, cell)?.variant,
        ),
      ).toEqual(["setpoint", "setpoint", "setpoint", "text"]);
    });
  });

  it("shows the multi-cell form with the shared cell count", async () => {
    const { result } = await renderToolbar({
      tableState: { selectedCells: ["a", "b"], lastSelected: "b" },
    });
    expect(await screen.findByText("Selection")).toBeDefined();
    expect(screen.getByText("Size")).toBeDefined();
    await waitFor(() => expect(result.container.textContent).toContain("2 cells"));
  });

  it("keeps the selected form tab when another readout cell is selected", async () => {
    const { key, store } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({ a: { variant: "readout" }, b: { variant: "readout" } }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, { selectedCells: ["a"], lastSelected: "a" }),
    });
    const telemetry = await screen.findByRole("tab", { name: "Telemetry" });
    expect(telemetry.ariaSelected).toBe("true");
    fireEvent.click(screen.getByRole("tab", { name: "Style" }));
    act(() => {
      store.dispatch(
        Session.Table.setSelectedCells({ key, cells: ["b"], anchor: "b" }),
      );
    });
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "Style" }).ariaSelected).toBe("true"),
    );
  });

  it("sets a fill on every selected cell whose fill is auto", async () => {
    const { key } = await renderTable(TabToolbar, {
      table: { name: uniqueName("table"), ...createUncoloredGrid() },
      preloadedState: (key) =>
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Colors");
    expect(getHexInput("Fill").placeholder).toBe("Auto");
    expect(screen.queryByText("Selection")).toBeNull();
    fireEvent.change(getHexInput("Fill"), { target: { value: "0000ff" } });
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(["a", "b"].map((k) => hexOf(cellOf(t, k)?.fillColor))).toEqual([
        "#0000ff",
        "#0000ff",
      ]);
    });
  });

  it("sends only the field that the edit changes", async () => {
    const { key } = await renderTable(TabToolbar, {
      table: { name: uniqueName("table"), ...createUncoloredGrid() },
      preloadedState: (key) =>
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Colors");
    const send = spyOnSend(client);
    fireEvent.change(getHexInput("Fill"), { target: { value: "0000ff" } });
    await waitFor(() =>
      expect(dispatchesTo(send, "/table/dispatch", key)[0]).toMatchObject({
        actions: ["a", "b"].map((key) => ({
          type: "set",
          set: { path: ["rows", ROW_KEY, "cells", key, "fill_color"] },
        })),
      }),
    );
  });

  it("sets a named fill on every selected cell and shows its name", async () => {
    const palette = await client.groups.create({
      scope: "color",
      name: uniqueName("palette"),
    });
    const named = await client.colors.create({
      name: uniqueName("color"),
      light: "#00ff00",
      group: palette.key,
    });
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a", "b"], lastSelected: "b" },
    });
    await screen.findByText("Colors");
    fireEvent.click(getSwatches("Fill")[0]);
    fireEvent.click(await screen.findByRole("button", { name: named.name }));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(["a", "b"].map((k) => cellOf(t, k)?.fillColor)).toEqual([
        { type: "named", key: named.key },
        { type: "named", key: named.key },
      ]);
    });
    await waitFor(() => expect(getHexInput("Fill").value).toBe(named.name));
  });

  it("shows Mixed when the selected fills differ", async () => {
    await renderToolbar({
      tableState: { selectedCells: ["a", "b"], lastSelected: "b" },
    });
    await screen.findByText("Colors");
    expect(getHexInput("Fill").placeholder).toBe("Mixed");
    expect(getHexInput("Text").placeholder).toBe("Auto");
  });

  it("recolors only the cells that hold a selection color", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a", "b"], lastSelected: "b" },
    });
    await screen.findByText("Selection");
    const swatches = getSwatches("Selection");
    expect(swatches).toHaveLength(2);
    fireEvent.click(swatches[0]);
    fireEvent.change(screen.getByLabelText("Hex"), { target: { value: "0000ff" } });
    fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(["a", "b"].map((k) => hexOf(cellOf(t, k)?.fillColor))).toEqual([
        "#0000ff",
        "#00ff00",
      ]);
    });
  });

  it("recolors a text, a fill, and a line of one color in one step", async () => {
    const red = { type: "fixed", value: color.construct("#ff0000") } as const;
    const line = table.lineZ.parse({ color: red });
    const { key } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        columns: [{ size: 72 }, { size: 72 }],
        rows: [
          {
            key: ROW_KEY,
            size: 36,
            cells: [
              {
                key: "a",
                config: { variant: "text", value: "A", textColor: red },
                borders: { top: line },
              },
              { key: "b", config: { variant: "text", value: "B" }, fillColor: red },
            ],
          },
        ],
      },
      preloadedState: (key) =>
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Selection");
    const send = spyOnSend(client);
    const swatches = getSwatches("Selection");
    expect(swatches).toHaveLength(1);
    fireEvent.click(swatches[0]);
    fireEvent.change(screen.getByLabelText("Hex"), { target: { value: "0000ff" } });
    fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      const a = cellOf(t, "a");
      const text = a?.config.variant === "text" ? a.config.textColor : undefined;
      expect(
        [text, a?.borders.top?.color, cellOf(t, "b")?.fillColor].map(hexOf),
      ).toEqual(["#0000ff", "#0000ff", "#0000ff"]);
    });
    expect(dispatchesTo(send, "/table/dispatch", key)).toHaveLength(1);
  });

  describe("borders", () => {
    const SOLID = table.lineZ.parse({});
    const button = (name: string): HTMLButtonElement =>
      screen.getByRole("button", { name });
    const renderBorders = async (selectedCells: string[]) => {
      const { key } = await renderToolbar({
        tableState: { selectedCells, lastSelected: selectedCells.at(-1) },
      });
      await screen.findByText("Borders");
      const bordersOf = async (cell: string) =>
        cellOf(await client.tables.retrieve(key), cell)?.borders;
      return { key, bordersOf };
    };

    it("draws round the selected cells, and clears on the next press", async () => {
      const { bordersOf } = await renderBorders(["a", "b"]);
      fireEvent.click(button("Border outside"));
      await waitFor(async () => {
        expect(await bordersOf("a")).toEqual({
          top: SOLID,
          bottom: SOLID,
          left: SOLID,
        });
        expect(await bordersOf("b")).toEqual({
          top: SOLID,
          bottom: SOLID,
          right: SOLID,
        });
      });
      await waitFor(() => expect(button("Border outside").ariaPressed).toBe("true"));
      expect(button("Border top").ariaPressed).toBe("true");
      expect(button("Border between columns").ariaPressed).toBe("false");
      fireEvent.click(button("Border outside"));
      await waitFor(async () => {
        expect(await bordersOf("a")).toEqual({});
        expect(await bordersOf("b")).toEqual({});
      });
    });

    it("hides every line with None, and gives the gridlines back", async () => {
      const { bordersOf } = await renderBorders(["a"]);
      fireEvent.click(button("Border top"));
      await waitFor(() => expect(button("Border top").ariaPressed).toBe("true"));
      fireEvent.click(button("Border none"));
      const none = { ...SOLID, style: "none" };
      await waitFor(async () =>
        expect(await bordersOf("a")).toEqual({
          top: none,
          right: none,
          bottom: none,
          left: none,
        }),
      );
      await waitFor(() => expect(button("Border none").ariaPressed).toBe("true"));
      expect(button("Border top").ariaPressed).toBe("false");
      fireEvent.click(button("Border none"));
      await waitFor(async () => expect(await bordersOf("a")).toEqual({}));
    });

    it("offers the inner lines only for cells that have them", async () => {
      await renderBorders(["a", "b"]);
      expect(button("Border between columns").ariaDisabled).toBeNull();
      expect(button("Border between rows").ariaDisabled).toBe("true");
    });

    it("changes the lines that are there, and draws the next like them", async () => {
      const { bordersOf } = await renderBorders(["a"]);
      fireEvent.click(button("Border top"));
      await waitFor(() => expect(button("Border top").ariaPressed).toBe("true"));
      const width = screen.getByLabelText<HTMLInputElement>("Border width");
      fireEvent.change(width, { target: { value: "20" } });
      fireEvent.blur(width);
      await waitFor(async () =>
        expect(await bordersOf("a")).toEqual({ top: { ...SOLID, width: 8 } }),
      );
      fireEvent.click(screen.getByRole("button", { name: "Dotted" }));
      const dotted = { ...SOLID, width: 8, style: "dotted" };
      await waitFor(async () => expect(await bordersOf("a")).toEqual({ top: dotted }));
      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Dotted" }).ariaPressed).toBe("true"),
      );
      fireEvent.click(button("Border left"));
      await waitFor(async () =>
        expect(await bordersOf("a")).toEqual({ top: dotted, left: dotted }),
      );
    });

    it("draws the first line in the style picked before it", async () => {
      const { bordersOf } = await renderBorders(["a"]);
      fireEvent.click(screen.getByRole("button", { name: "Dashed" }));
      fireEvent.click(button("Border bottom"));
      await waitFor(async () =>
        expect(await bordersOf("a")).toEqual({ bottom: { ...SOLID, style: "dashed" } }),
      );
    });
  });

  it("sets when the gridlines show while no cell is selected", async () => {
    const { key } = await renderToolbar();
    fireEvent.click(await screen.findByRole("button", { name: "While editing" }));
    await waitFor(async () =>
      expect((await client.tables.retrieve(key)).gridlines).toBe("editing"),
    );
  });

  it("fills one cell from its form", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a"], lastSelected: "a" },
    });
    await screen.findByText("Appearance");
    fireEvent.change(getHexInput("Fill"), { target: { value: "0000ff" } });
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(["a", "b"].map((k) => hexOf(cellOf(t, k)?.fillColor))).toEqual([
        "#0000ff",
        "#00ff00",
      ]);
    });
  });

  it("writes a number format only to the readout cells", async () => {
    const { key, result } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "text", value: "Cell A" },
          b: { variant: "readout" },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Number format");
    expect(screen.getByText("Staleness")).toBeDefined();
    const input = getInputByItemLabel(result.container, "Precision");
    fireEvent.change(input, { target: { value: "4" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(configOf(t, "b")).toMatchObject({ precision: 4 });
    });
    const t = await client.tables.retrieve(key);
    expect(configOf(t, "a")).not.toHaveProperty("precision");
  });

  it("stores a multi-cell staleness timeout in nanoseconds", async () => {
    const { key } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({ a: { variant: "readout" }, b: { variant: "readout" } }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    const input = (await screen.findByText("Timeout"))
      .closest(".lyra-input__item")
      ?.querySelector("input");
    assertDefined(input);
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "7s" } });
    fireEvent.blur(input);
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect([configOf(t, "a"), configOf(t, "b")]).toMatchObject([
        { stalenessTimeout: TimeSpan.seconds(7).nanoseconds },
        { stalenessTimeout: TimeSpan.seconds(7).nanoseconds },
      ]);
    });
  });

  it("stores a multi-cell staleness color", async () => {
    const { key } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({ a: { variant: "readout" }, b: { variant: "readout" } }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Staleness");
    // The borders have a color too, before this one.
    fireEvent.change(getHexInputs("Color")[1], { target: { value: "0000ff" } });
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(
        ["a", "b"].map((k) => {
          const c = configOf(t, k);
          return c?.variant === "readout" ? hexOf(c.stalenessColor) : undefined;
        }),
      ).toEqual(["#0000ff", "#0000ff"]);
    });
  });

  it("hides the value groups when only text cells are selected", async () => {
    await renderToolbar({
      tableState: { selectedCells: ["a", "b"], lastSelected: "b" },
    });
    await screen.findByText("Colors");
    expect(screen.queryByText("Number format")).toBeNull();
    expect(screen.queryByText("Staleness")).toBeNull();
  });

  it("applies a size change to every selected cell", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a", "b"], lastSelected: "b" },
    });
    await screen.findByText("Size");
    fireEvent.click(screen.getByText("M"));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(configOf(t, "a")).toMatchObject({ level: "h4" });
      expect(configOf(t, "b")).toMatchObject({ level: "h4" });
    });
  });
});

describe("table/Toolbar permissions", () => {
  it("should show a viewer only the header, with no invitation to edit", async () => {
    const { name } = await renderToolbar({
      tableState: { editable: false },
      as: await roles.get("Viewer"),
    });
    const header = await screen.findByRole("banner");
    const message = await within(header).findByText(`${name} is not editable`);
    expect(screen.queryByText("Enable editing")).toBeNull();
    // The message sits beside the actions, at the end of the header.
    const end = message.parentElement;
    assertDefined(end);
    expect(end).not.toBe(header);
    expect(within(end).getAllByRole("button").length).toBeGreaterThan(0);
  });
});
