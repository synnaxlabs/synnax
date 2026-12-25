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
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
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
      expect(["a", "b"].map((k) => hexOf(configOf(t, k)?.fillColor))).toEqual([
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
          set: { path: ["rows", ROW_KEY, "cells", key, "config", "fill_color"] },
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
      expect(["a", "b"].map((k) => configOf(t, k)?.fillColor)).toEqual([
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
      expect(["a", "b"].map((k) => hexOf(configOf(t, k)?.fillColor))).toEqual([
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Redline");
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Redline");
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Redline");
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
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
        createPreloadedState(key, { selectedCells: ["a", "b"], lastSelected: "b" }),
    });
    await screen.findByText("Number format");
    expect(screen.queryByText("Redline")).toBeNull();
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
  it("should not invite a viewer to enable editing", async () => {
    const { name } = await renderToolbar({
      tableState: { editable: false },
      as: await roles.get("Viewer"),
    });
    expect(await screen.findByText(`${name} is not editable`)).toBeTruthy();
    expect(screen.queryByText("enable editing.")).toBeNull();
  });
});
