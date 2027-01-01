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
  type Synnax,
  table,
  type text,
} from "@synnaxlabs/client";
import {
  createTestClient,
  dispatchesTo,
  RoleClients,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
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
import { findLastButton } from "@/platform/modals/testutil";
import {
  getHexInput,
  getSwatches,
  openTextStyle,
  pickTextStyle,
} from "@/platform/multiedit/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { dragHandle, getInputByItemLabel } from "@/testutil";

interface RenderToolbarOptions {
  tableState?: Partial<Session.Table.State>;
  withCells?: boolean;
  as?: Synnax;
}

const roles = new RoleClients(client);

const createUncoloredGrid = (): ReturnType<typeof createCellGrid> =>
  createCellRow({
    a: { variant: "text", value: "Cell A" },
    b: { variant: "text", value: "Cell B" },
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
    await renderToolbar({ tableState: { toolbarTab: "properties" } });
    expect(
      await screen.findByText(
        "No cell selected. Select a cell to view its properties.",
      ),
    ).toBeDefined();
  });

  it("shows the cell position and form for a single selected cell", async () => {
    const { result } = await renderToolbar({
      tableState: { selectedCells: ["a"] },
    });
    expect(await screen.findByDisplayValue("Cell A")).toBeDefined();
    await waitFor(() => expect(result.container.textContent).toContain("A1"));
  });

  it("persists a text cell edit to the server", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a"] },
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
      tableState: { selectedCells: ["a"] },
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
      tableState: { selectedCells: ["a"] },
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

  it("shows the multi-cell form with the shared cell count", async () => {
    const { result } = await renderToolbar({
      tableState: {
        selectedCells: ["a", "b"],
        propertiesTab: "style",
      },
    });
    expect(await screen.findByText("Selection")).toBeDefined();
    expect(screen.getByRole("button", { name: "Style Label" })).toBeDefined();
    await waitFor(() => expect(result.container.textContent).toContain("2 cells"));
  });

  it("keeps the selected form tab when another readout cell is selected", async () => {
    const { key, store } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({ a: { variant: "readout" }, b: { variant: "readout" } }),
      },
      preloadedState: (key) => createPreloadedState(key, { selectedCells: ["a"] }),
    });
    const telemetry = await screen.findByRole("tab", { name: "Telemetry" });
    expect(telemetry.ariaSelected).toBe("true");
    fireEvent.click(screen.getByRole("tab", { name: "Style" }));
    act(() => {
      store.dispatch(Session.Table.setSelectedCells({ key, cells: ["b"] }));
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

  it("lists no color of another project", async () => {
    const other = await client.projects.create({ name: uniqueName("project") });
    const [shared, foreign] = await client.colors.create([
      { name: uniqueName("color"), light: "#00FF00" },
      { name: uniqueName("color"), light: "#0000FF", project: other.key },
    ]);
    await renderToolbar({
      tableState: { selectedCells: ["a", "b"], propertiesTab: "style" },
    });
    await screen.findByText("Colors");
    fireEvent.click(getSwatches("Fill")[0]);
    expect(await screen.findByRole("button", { name: shared.name })).toBeDefined();
    expect(screen.queryByRole("button", { name: foreign.name })).toBeNull();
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
        propertiesTab: "style",
      },
    });
    await screen.findByText("Colors");
    expect(getHexInput("Fill").placeholder).toBe("Mixed");
    expect(getHexInput("Color").placeholder).toBe("Auto");
  });

  it("recolors only the cells that hold a selection color", async () => {
    const { key } = await renderToolbar({
      tableState: {
        selectedCells: ["a", "b"],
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
              config: { variant: "text", value: `r${y} ${col}` },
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

    it("merges the selected cells into one, and takes them apart", async () => {
      const { key } = await renderSizes(["r1-c0", "r1-c1"]);
      const button = (name: string) => screen.getByRole("button", { name });
      const marks = async () =>
        (await client.tables.retrieve(key)).rows[1].cells.map(({ merge }) => merge);
      expect(button("Unmerge cells").ariaDisabled).toBe("true");
      fireEvent.click(button("Merge cells"));
      // Both cells have a text, and only the first one keeps it.
      await screen.findByText("Merge cells?");
      fireEvent.click(findLastButton("Merge"));
      await waitFor(async () => {
        const [first, second] = await marks();
        expect(first).toBeDefined();
        expect(second).toBe(first);
      });
      await waitFor(() => expect(button("Unmerge cells").ariaDisabled).toBeNull());
      fireEvent.click(button("Unmerge cells"));
      await waitFor(async () => expect(await marks()).toEqual([undefined, undefined]));
    });

    it("offers a merge only for a block of cells", async () => {
      await renderSizes(["r0-c0", "r1-c1"]);
      expect(screen.getByRole("button", { name: "Merge cells" }).ariaDisabled).toBe(
        "true",
      );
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
    const { key } = await renderToolbar({
      tableState: { toolbarTab: "properties" },
    });
    fireEvent.click(await screen.findByRole("button", { name: "While editing" }));
    await waitFor(async () =>
      expect((await client.tables.retrieve(key)).gridlines).toBe("editing"),
    );
  });

  it("freezes the first rows and columns while no cell is selected", async () => {
    const { key } = await renderToolbar({
      tableState: { toolbarTab: "properties" },
    });
    const expectFrozen = async (rows: number, columns: number): Promise<void> =>
      await waitFor(async () => {
        const t = await client.tables.retrieve(key);
        const countOf = (items: { key: string }[], last?: string): number =>
          items.findIndex((item) => item.key === last) + 1;
        expect([
          countOf(t.rows, t.frozenRow),
          countOf(t.columns, t.frozenColumn),
        ]).toEqual([rows, columns]);
      });
    const type = async (name: string, value: string): Promise<void> => {
      const input = await screen.findByLabelText(name);
      fireEvent.change(input, { target: { value } });
      fireEvent.blur(input);
    };
    await type("Frozen columns", "1");
    await expectFrozen(0, 1);
    // One column always scrolls.
    await type("Frozen columns", "9");
    await expectFrozen(0, 1);
    await type("Frozen columns", "0");
    await expectFrozen(0, 0);
  });

  it("shows every table setting at the height that the panel opens with", async () => {
    const { result } = await renderToolbar({
      tableState: { toolbarTab: "properties" },
    });
    const panel = result.container.querySelector<HTMLElement>(":scope > div");
    assertDefined(panel);
    Object.assign(panel.style, { position: "fixed", top: "0", height: "200px" });
    const isInView = (el: Element): boolean => {
      const { left, top, bottom } = el.getBoundingClientRect();
      return [top + 1, bottom - 1].every((y) =>
        el.contains(document.elementFromPoint(left + 8, y)),
      );
    };
    for (const name of ["Frozen rows", "Frozen columns"])
      expect(isInView(await screen.findByLabelText(name)), name).toBe(true);
    expect(isInView(screen.getByText(/^No cell selected/))).toBe(true);
  });

  it("fills one cell from its form", async () => {
    const { key } = await renderToolbar({
      tableState: { selectedCells: ["a"] },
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
          propertiesTab: "style",
        }),
    });
    await screen.findByText("Fill");
    expect(getHexInput("Fill").placeholder).toBe("Mixed");
    expect(getHexInput("Color").placeholder).toBe("Auto");
  });

  it("sets the weight and the alignment of every text cell", async () => {
    const { key } = await renderToolbar({
      tableState: {
        selectedCells: ["a", "b"],
        propertiesTab: "style",
      },
    });
    const dialog = await openTextStyle("Label");
    fireEvent.click(within(dialog).getByText("Custom"));
    fireEvent.click(within(dialog).getByText("Bold"));
    fireEvent.click(screen.getByLabelText("Right"));
    fireEvent.click(screen.getByLabelText("Top"));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      const textStyle = { type: "fixed", size: 14, weight: 600 };
      const cell = { config: { textStyle }, align: { x: "right", y: "top" } };
      expect(["a", "b"].map((key) => cellOf(t, key))).toMatchObject([cell, cell]);
    });
  });

  it("aligns a text and a readout together, and leaves a button out", async () => {
    const { key } = await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({
          a: { variant: "text" },
          b: { variant: "readout" },
          c: { variant: "button" },
        }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells: ["a", "b", "c"],
          propertiesTab: "style",
        }),
    });
    fireEvent.click(await screen.findByLabelText("Right"));
    await waitFor(async () => {
      const t = await client.tables.retrieve(key);
      const align = { x: "right", y: "center" };
      expect(["a", "b", "c"].map((key) => cellOf(t, key)?.align)).toEqual([
        align,
        align,
        undefined,
      ]);
    });
  });

  it("offers no alignment for a control", async () => {
    await renderTable(TabToolbar, {
      table: {
        name: uniqueName("table"),
        ...createCellRow({ a: { variant: "button" } }),
      },
      preloadedState: (key) =>
        createPreloadedState(key, { selectedCells: ["a"], propertiesTab: "style" }),
    });
    await screen.findByText("Borders");
    expect(screen.queryByText("Alignment")).toBeNull();
  });

  it("hides the value groups when only text cells are selected", async () => {
    await renderToolbar({
      tableState: {
        selectedCells: ["a", "b"],
        propertiesTab: "style",
      },
    });
    await screen.findByText("Colors");
    expect(screen.queryByText("Number format")).toBeNull();
    expect(screen.queryByText("Staleness")).toBeNull();
  });

  describe("text styles of several cells", () => {
    const GREEN: clientColor.Ref = { type: "fixed", value: color.construct("#00ff00") };
    const SMALL: text.Ref = { type: "fixed", size: 12, weight: 400 };
    const LARGE: text.Ref = { type: "fixed", size: 20, weight: 700 };

    const createStyle = async (style: Partial<text.New> = {}): Promise<text.Style> =>
      await client.textStyles.create({
        name: uniqueName("style"),
        size: 24,
        weight: 600,
        ...style,
      });

    const renderCells = async (configs: Parameters<typeof createCellRow>[0]) => {
      const { key } = await renderTable(TabToolbar, {
        table: { name: uniqueName("table"), ...createCellRow(configs) },
        preloadedState: (key) =>
          createPreloadedState(key, {
            selectedCells: Object.keys(configs),
            propertiesTab: "style",
          }),
      });
      const configsOf = async () => {
        const t = await client.tables.retrieve(key);
        return Object.keys(configs).map((cell) => configOf(t, cell));
      };
      return { key, configsOf };
    };

    it("sets one style on a text and a readout, in one undo step", async () => {
      const style = await createStyle();
      const { key, configsOf } = await renderCells({
        a: { variant: "text" },
        b: { variant: "readout" },
        c: { variant: "button" },
      });
      const before = await configsOf();
      await pickTextStyle("Mixed", style.name);
      const textStyle = { type: "named", key: style.key };
      await expect
        .poll(configsOf)
        .toMatchObject([{ textStyle }, { textStyle }, before[2]]);
      await act(async () => {
        await client.tables.undo(key);
      });
      await expect.poll(configsOf).toEqual(before);
    });

    it("changes only the size, and each cell keeps its weight", async () => {
      const { configsOf } = await renderCells({
        a: { variant: "text", textStyle: SMALL },
        b: { variant: "text", textStyle: LARGE },
      });
      const dialog = await openTextStyle("Mixed");
      const size = within(dialog).getByRole<HTMLInputElement>("textbox", {
        name: "Size",
      });
      expect([size.value, size.placeholder]).toEqual(["", "Mixed"]);
      fireEvent.focus(size);
      fireEvent.change(size, { target: { value: "30" } });
      fireEvent.blur(size);
      await expect
        .poll(configsOf)
        .toMatchObject([
          { textStyle: { ...SMALL, size: 30 } },
          { textStyle: { ...LARGE, size: 30 } },
        ]);
    });

    it("keeps the color of a style on a cell that takes its own weight", async () => {
      const { key } = await createStyle({ color: GREEN });
      const textStyle: text.Ref = { type: "named", key };
      const { configsOf } = await renderCells({
        a: { variant: "text", textStyle },
        b: { variant: "readout", textStyle },
      });
      const { name } = await client.textStyles.retrieve(key);
      const dialog = await openTextStyle(name);
      fireEvent.click(within(dialog).getByText("Custom"));
      fireEvent.click(within(dialog).getByText("Normal"));
      const own = { type: "fixed", size: 24, weight: 400 };
      await expect.poll(configsOf).toMatchObject([
        { textStyle: own, textColor: GREEN },
        { textStyle: own, textColor: GREEN },
      ]);
    });

    it("sets the size of setpoints apart from the text", async () => {
      const { configsOf } = await renderCells({
        a: { variant: "text" },
        b: { variant: "setpoint" },
      });
      const [before] = await configsOf();
      await screen.findByText("Size");
      fireEvent.click(screen.getByText("M"));
      await expect.poll(configsOf).toMatchObject([before, { level: "h4" }]);
    });

    it("offers no text style for buttons alone", async () => {
      await renderCells({ a: { variant: "button" }, b: { variant: "button" } });
      await screen.findByText("Borders");
      expect(screen.queryByRole("button", { name: /^Style / })).toBeNull();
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
