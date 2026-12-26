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
  DataType,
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
import { color, TimeSpan, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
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
import { getHexInput, getSwatches } from "@/platform/multiedit/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { dragHandle, getInputByItemLabel } from "@/testutil";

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

const createBand = (key: string, threshold: number) => ({
  key,
  threshold,
  color: color.construct("#ff0000"),
  flashing: false,
});

const bandInputs = (container: HTMLElement): HTMLInputElement[] =>
  Array.from(
    container.querySelectorAll<HTMLInputElement>(
      ".pluto-redline-form__bands .lyra-list__item input",
    ),
  );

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
      tableState: {
        selectedCells: ["a", "b"],
        lastSelected: "b",
        propertiesTab: "style",
      },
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
          propertiesTab: "style",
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
      tableState: {
        selectedCells: ["a", "b"],
        lastSelected: "b",
        propertiesTab: "style",
      },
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
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "style",
        }),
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
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "style",
        }),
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
      tableState: {
        selectedCells: ["a", "b"],
        lastSelected: "b",
        propertiesTab: "style",
      },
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
      tableState: {
        selectedCells: ["a", "b"],
        lastSelected: "b",
        propertiesTab: "style",
      },
    });
    await screen.findByText("Colors");
    expect(getHexInput("Fill").placeholder).toBe("Mixed");
    expect(getHexInput("Text").placeholder).toBe("Auto");
  });

  it("recolors only the cells that hold a selection color", async () => {
    const { key } = await renderToolbar({
      tableState: {
        selectedCells: ["a", "b"],
        lastSelected: "b",
        propertiesTab: "style",
      },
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
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "style",
        }),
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
        tableState: {
          selectedCells,
          lastSelected: selectedCells.at(-1),
          propertiesTab: "style",
        },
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

  describe("size", () => {
    const CELLS = ["r0-c0", "r0-c1", "r1-c0", "r1-c1"];

    const renderSizes = async (selectedCells: string[]) => {
      const handle = await renderTable(TabToolbar, {
        table: {
          rows: [40, 60].map((size, y) => ({
            key: `r${y}`,
            size,
            cells: ["c0", "c1"].map((col) => ({
              key: `r${y}-${col}`,
              config: { variant: "text", value: `r${y} ${col}`, level: "p" },
            })),
          })),
          columns: [
            { key: "c0", size: 100 },
            { key: "c1", size: 200 },
          ],
        },
        preloadedState: (key) =>
          createPreloadedState(key, {
            selectedCells,
            lastSelected: selectedCells[0],
            propertiesTab: "arrange",
          }),
      });
      const width = await screen.findByLabelText<HTMLInputElement>("Column width");
      const height = screen.getByLabelText<HTMLInputElement>("Row height");
      const expectSizes = async (columns: number[], rows: number[]): Promise<void> =>
        await waitFor(async () => {
          const t = await client.tables.retrieve(handle.key);
          expect({
            columns: t.columns.map(({ size }) => size),
            rows: t.rows.map(({ size }) => size),
          }).toEqual({ columns, rows });
        });
      return { key: handle.key, width, height, expectSizes };
    };

    const type = (input: HTMLInputElement, value: string): void => {
      fireEvent.change(input, { target: { value } });
      fireEvent.blur(input);
    };

    it("sets the column and the row of one cell", async () => {
      const { width, height, expectSizes } = await renderSizes(["r0-c0"]);
      expect([width.value, height.value]).toEqual(["100", "40"]);
      type(width, "150");
      await expectSizes([150, 200], [40, 60]);
      type(height, "50");
      await expectSizes([150, 200], [50, 60]);
    });

    it("gives a typed size to every selected column and row", async () => {
      const { width, height, expectSizes } = await renderSizes(CELLS);
      expect([width.value, height.value]).toEqual(["", ""]);
      expect([width.placeholder, height.placeholder]).toEqual(["Mixed", "Mixed"]);
      type(width, "120");
      await expectSizes([120, 120], [40, 60]);
      type(height, "48");
      await expectSizes([120, 120], [48, 48]);
    });

    it("makes the columns and the rows equal and keeps the table's size", async () => {
      const { expectSizes } = await renderSizes(CELLS);
      fireEvent.click(screen.getByLabelText("Make columns equal"));
      await expectSizes([150, 150], [40, 60]);
      fireEvent.click(screen.getByLabelText("Make rows equal"));
      await expectSizes([150, 150], [50, 50]);
    });

    it("offers equal sizes only for two or more columns or rows", async () => {
      await renderSizes(["r0-c0", "r0-c1"]);
      const equal = (noun: string) =>
        screen.getByRole("button", { name: `Make ${noun} equal` });
      expect(equal("columns").ariaDisabled).toBeNull();
      expect(equal("rows").ariaDisabled).toBe("true");
    });

    it("fits each selected column to its own content", async () => {
      const { key } = await renderSizes(["r0-c0", "r0-c1"]);
      await client.tables.dispatch(
        key,
        table.setCell({
          cell: {
            key: "r1-c1",
            config: { variant: "text", value: "Oxidizer tank pressure, upstream" },
          },
        }),
      );
      fireEvent.click(screen.getByLabelText("Fit columns to content"));
      await waitFor(async () => {
        const [short, long] = (await client.tables.retrieve(key)).columns;
        expect(short.size).toBeLessThan(100);
        expect(long.size).toBeGreaterThan(200);
      });
    });

    it("moves mixed sizes by the same amount in a drag", async () => {
      const { height, expectSizes } = await renderSizes(CELLS);
      const { release } = dragHandle(height, 15 + 40);
      release();
      await expectSizes([100, 200], [60, 80]);
    });

    it("stops mixed sizes at the smallest in a drag", async () => {
      const { height, expectSizes } = await renderSizes(CELLS);
      const { move, release } = dragHandle(height, -15 - 40);
      await expectSizes([100, 200], [32, 40]);
      move(-15 - 200);
      await expectSizes([100, 200], [32, 32]);
      move(-15 - 210);
      release();
      await expectSizes([100, 200], [32, 32]);
    });

    it("takes no size under the smallest that a drag allows", async () => {
      const { width, expectSizes } = await renderSizes(["r0-c0"]);
      type(width, "5");
      await expectSizes([table.MIN_CELL_DIM, 200], [40, 60]);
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
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "telemetry",
        }),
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

  it("counts the cells that a section reaches among the cells that exist", async () => {
    await renderTable(TabToolbar, {
      table: {
        ...createCellRow({
          a: { variant: "text", value: "Cell A" },
          b: { variant: "readout" },
          c: { variant: "readout" },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b", "c", "deleted"],
          lastSelected: "b",
          propertiesTab: "telemetry",
        }),
    });
    await screen.findByText("3 cells");
    expect(screen.getAllByText("2 of 3")).toHaveLength(2);
  });

  it("stores a multi-cell staleness timeout in nanoseconds", async () => {
    const { key } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({ a: { variant: "readout" }, b: { variant: "readout" } }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "telemetry",
        }),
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
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "telemetry",
        }),
    });
    await screen.findByText("Staleness");
    fireEvent.change(getHexInput("Color"), { target: { value: "0000ff" } });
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

  it("shows the redline that every selected cell holds", async () => {
    const { result } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout", redline: { bands: [createBand("x", 10)] } },
          b: { variant: "readout", redline: { bands: [createBand("y", 10)] } },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    await screen.findByText("Bands");
    expect(bandInputs(result.container).map((i) => i.value)).toEqual(["10"]);
    expect(screen.queryByText("Mixed")).toBeNull();
  });

  it("shows Mixed when the selected redlines differ", async () => {
    const { result } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout", redline: { bands: [createBand("x", 10)] } },
          b: { variant: "readout", redline: { bands: [createBand("y", 20)] } },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    await screen.findByText("Bands");
    expect(screen.getByText("Mixed")).toBeDefined();
    expect(bandInputs(result.container)).toHaveLength(0);
  });

  it("sets the redline of every selected cell in one dispatch", async () => {
    const { key, result } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout", redline: { bands: [createBand("x", 10)] } },
          b: { variant: "readout", redline: { bands: [createBand("y", 20)] } },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    await screen.findByText("Mixed");
    const send = spyOnSend(client);
    fireEvent.click(screen.getByText("Add band"));
    await waitFor(() => expect(bandInputs(result.container)).toHaveLength(1));
    expect(screen.queryByText("Mixed")).toBeNull();
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      const thresholds = ["a", "b"].map((k) => {
        const c = configOf(t, k);
        return c?.variant === "readout" ? c.redline.bands.map((b) => b.threshold) : [];
      });
      expect(thresholds).toEqual([[0], [0]]);
    });
    expect(dispatchesTo(send, "/table/dispatch", key)).toHaveLength(1);
  });

  it("shows equal bands that the cells store in a different order", async () => {
    const { result } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: {
            variant: "readout",
            redline: { bands: [createBand("x1", 10), createBand("x2", 20)] },
          },
          b: {
            variant: "readout",
            redline: { bands: [createBand("y2", 20), createBand("y1", 10)] },
          },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    await screen.findByText("Bands");
    expect(bandInputs(result.container).map((i) => i.value)).toEqual(["10", "20"]);
    expect(screen.queryByText("Mixed")).toBeNull();
  });

  it("sets Steps on every cell when the transitions differ", async () => {
    const { key } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout", redline: { smooth: true } },
          b: { variant: "readout", redline: { smooth: false } },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    fireEvent.click(await screen.findByText("Steps"));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      const smooth = ["a", "b"].map((k) => {
        const c = configOf(t, k);
        return c?.variant === "readout" ? c.redline.smooth : undefined;
      });
      expect(smooth).toEqual([false, false]);
    });
  });

  it("keeps the bands of each cell when an option changes", async () => {
    const { key } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout", redline: { bands: [createBand("x", 10)] } },
          b: { variant: "readout", redline: { bands: [createBand("y", 20)] } },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    await screen.findByText("Mixed");
    fireEvent.click(screen.getByText("Smooth"));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      const redlines = ["a", "b"].map((k) => {
        const c = configOf(t, k);
        return c?.variant === "readout"
          ? {
              smooth: c.redline.smooth,
              thresholds: c.redline.bands.map((b) => b.threshold),
            }
          : undefined;
      });
      expect(redlines).toEqual([
        { smooth: true, thresholds: [10] },
        { smooth: true, thresholds: [20] },
      ]);
    });
  });

  it("keeps the transition of each cell when a band changes", async () => {
    const { key, result } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout", redline: { smooth: true } },
          b: { variant: "readout", redline: { smooth: false } },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    fireEvent.click(await screen.findByText("Add band"));
    await waitFor(() => expect(bandInputs(result.container)).toHaveLength(1));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      const redlines = ["a", "b"].map((k) => {
        const c = configOf(t, k);
        return c?.variant === "readout"
          ? { smooth: c.redline.smooth, bands: c.redline.bands.length }
          : undefined;
      });
      expect(redlines).toEqual([
        { smooth: true, bands: 1 },
        { smooth: false, bands: 1 },
      ]);
    });
  });

  it("shows Mixed when only the normal marks of the bands differ", async () => {
    await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: {
            variant: "readout",
            redline: { bands: [{ ...createBand("x", 10), normal: true }] },
          },
          b: { variant: "readout", redline: { bands: [createBand("y", 10)] } },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    expect(await screen.findByText("Mixed")).toBeDefined();
  });

  it("hides the redline when a selected cell is not a readout cell", async () => {
    await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "text", value: "Cell A" },
          b: { variant: "readout" },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "redline",
        }),
    });
    await screen.findByText("Arrange");
    expect(screen.queryByText("Redline")).toBeNull();
  });

  it("hides the redline when a selected readout shows text", async () => {
    const channel = await client.channels.create({
      name: uniqueName("text"),
      dataType: DataType.STRING,
      virtual: true,
    });
    await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout" },
          b: { variant: "readout", channel: channel.key },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "telemetry",
        }),
    });
    await screen.findByText("Number format");
    await waitFor(() => expect(screen.queryByText("Redline")).toBeNull());
  });

  it("hides the redline when a selected readout shows names", async () => {
    const enumeration = await client.enumerations.create({
      name: uniqueName("states"),
      entries: [{ key: uuid.create(), value: 0, name: "Off" }],
    });
    await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout" },
          b: { variant: "readout", enumeration: enumeration.key },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "telemetry",
        }),
    });
    await screen.findByText("Number format");
    expect(screen.queryByText("Redline")).toBeNull();
  });

  it("tells how many cells a section edits, and that their values differ", async () => {
    await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "readout", precision: 1 },
          b: { variant: "readout", precision: 3 },
          c: { variant: "text", value: "Cell C" },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b", "c"],
          lastSelected: "c",
          propertiesTab: "telemetry",
        }),
    });
    const section = (await screen.findByText("Number format")).closest<HTMLElement>(
      ".lyra-form-section",
    );
    assertDefined(section);
    expect(section.textContent).toContain("2 of 3");
    const precision = getInputByItemLabel(section, "Precision");
    expect([precision.value, precision.placeholder]).toEqual(["", "Mixed"]);
  });

  it("shows two decimals for readouts that set no precision", async () => {
    await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({ a: { variant: "readout" }, b: { variant: "readout" } }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "telemetry",
        }),
    });
    const section = (await screen.findByText("Number format")).closest<HTMLElement>(
      ".lyra-form-section",
    );
    assertDefined(section);
    expect(getInputByItemLabel(section, "Precision").value).toBe("2");
  });

  it("shows Auto for texts that each suit a different fill", async () => {
    const [black, white] = ["#000000", "#ffffff"].map(
      (hex) => ({ type: "fixed", value: color.construct(hex) }) as const,
    );
    await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        columns: [{ size: 72 }, { size: 72 }],
        rows: [
          {
            key: ROW_KEY,
            size: 36,
            cells: [
              { key: "a", config: { variant: "text", value: "A" }, fillColor: black },
              { key: "b", config: { variant: "text", value: "B" }, fillColor: white },
            ],
          },
        ],
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b"],
          lastSelected: "b",
          propertiesTab: "style",
        }),
    });
    await screen.findByText("Fill");
    expect(getHexInput("Fill").placeholder).toBe("Mixed");
    expect(getHexInput("Text").placeholder).toBe("Auto");
  });

  it("sets the weight and the alignment of every text cell", async () => {
    const { key, result } = await renderToolbar({
      tableState: {
        selectedCells: ["a", "b"],
        lastSelected: "b",
        propertiesTab: "style",
      },
    });
    fireEvent.click(await screen.findByText("Bold"));
    const right = result.container.querySelector(".lyra-icon--text-align-right");
    assertDefined(right);
    fireEvent.click(right);
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      expect(["a", "b"].map((cell) => configOf(t, cell))).toMatchObject([
        { weight: 600, align: "end" },
        { weight: 600, align: "end" },
      ]);
    });
  });

  it("hides the value groups when only text cells are selected", async () => {
    await renderToolbar({
      tableState: {
        selectedCells: ["a", "b"],
        lastSelected: "b",
        propertiesTab: "style",
      },
    });
    await screen.findByText("Colors");
    expect(screen.queryByText("Number format")).toBeNull();
    expect(screen.queryByText("Staleness")).toBeNull();
  });

  it("applies a size change to every selected cell", async () => {
    const { key } = await renderToolbar({
      tableState: {
        selectedCells: ["a", "b"],
        lastSelected: "b",
        propertiesTab: "style",
      },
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
  it("should not invite a viewer to enable editing", async () => {
    const { name } = await renderToolbar({
      tableState: { editable: false },
      as: await roles.get("Viewer"),
    });
    expect(await screen.findByText(`${name} is not editable`)).toBeTruthy();
    expect(screen.queryByText("enable editing.")).toBeNull();
  });
});
