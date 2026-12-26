// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Table as PTable } from "@synnaxlabs/pluto";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement, type ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Table } from "@/feature/table";
import {
  client,
  configOf,
  createCellRow,
  createPreloadedState,
  preloadTab,
  renderTable,
  ROW_KEY,
  STUB_REGISTRY,
  TabToolbar,
} from "@/feature/table/testutil";
import { findLastButton } from "@/platform/modals/testutil";
import {
  createControlRegistry,
  inPointer,
  POINTER_REGISTRY,
} from "@/platform/vis/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import { HaulProvider, openContextMenu } from "@/testutil";

type Cells = Parameters<typeof createCellRow>[0];

const NAMES = ["Text", "Readout", "Button", "Switch", "Setpoint", "Select"];

const TEXTS: Cells = {
  a: { variant: "text", value: "" },
  b: { variant: "text", value: "" },
};

const { Content } = Table.TABS[table.TYPE_RESOURCE_ID.type];

/** The tab above its toolbar, as the Console shows them. */
const TabOnToolbar = (): ReactElement =>
  createElement(
    HaulProvider,
    null,
    createElement("div", { style: { height: 300 } }, createElement(Content)),
    createElement("div", { style: { height: 300 } }, createElement(TabToolbar)),
  );

await preloadTab();

describe("Table cell types", () => {
  const renderCells = async (
    cells: Cells,
    selectedCells: string[] = [],
    body: Partial<table.New> = createCellRow(cells),
  ) => {
    const { key, store } = await renderTable(inPointer(TabOnToolbar), {
      table: body,
      preloadedState: (key) =>
        createPreloadedState(key, {
          selectedCells,
          lastSelected: selectedCells.at(-1) ?? null,
        }),
      additionalRegistry: {
        ...POINTER_REGISTRY,
        ...createControlRegistry(),
        ...STUB_REGISTRY,
      },
    });
    await screen.findByRole("tab", { name: "Cells" });
    const state = () => {
      const doc = documentIn(store.getState()[Session.Table.SLICE_NAME], key);
      assertDefined(doc);
      return doc;
    };
    const variants = async (): Promise<(string | undefined)[]> => {
      const t = await client.tables.retrieve(key);
      return Object.keys(cells).map((cell) => configOf(t, cell)?.variant);
    };
    return { key, state, variants };
  };

  const palette = async (): Promise<HTMLElement> =>
    await waitFor(() => {
      const el = document.querySelector<HTMLElement>(".console-table__cells");
      assertDefined(el);
      return el;
    });

  // The picture of a button holds text too, so only the names count.
  const NAME = "[draggable] > small";

  const itemOf = async (name: string): Promise<HTMLElement> => {
    const label = await within(await palette()).findByText(name, { selector: NAME });
    const item = label.closest<HTMLElement>('[draggable="true"]');
    assertDefined(item);
    return item;
  };

  const startChange = async (): Promise<void> => {
    fireEvent.click(await screen.findByLabelText("Change cell type"));
  };

  const cellOf = (key: string): HTMLElement => {
    const el = document.getElementById(key);
    assertDefined(el);
    return el;
  };

  it("should open on the cell types while no cell is selected", async () => {
    await renderCells(TEXTS);
    const names = within(await palette()).getAllByText(/./, { selector: NAME });
    expect(names.map((el) => el.textContent)).toEqual(NAMES);
    expect(screen.queryByLabelText("Change cell type")).toBeNull();
  });

  it("should open the cell types to change a selection, and mark its type", async () => {
    const { state } = await renderCells(TEXTS, ["a"]);
    await startChange();
    expect(state().toolbarTab).toBe("cells");
    expect(await screen.findByText("Changing Text")).toBeDefined();
    expect((await itemOf("Text")).classList).toContain("lyra--selected");
    expect((await itemOf("Readout")).classList).not.toContain("lyra--selected");
  });

  it("should mark no type for cells of different types", async () => {
    await renderCells({ a: TEXTS.a, b: { variant: "readout" } }, ["a", "b"]);
    expect(await screen.findByText("Mixed")).toBeDefined();
    await startChange();
    expect((await itemOf("Text")).classList).not.toContain("lyra--selected");
  });

  it("should end a change once the selected cells are gone", async () => {
    const { state, variants } = await renderCells(TEXTS, ["gone"]);
    fireEvent.click(await screen.findByRole("tab", { name: "Cells" }));
    const text = await itemOf("Text");
    expect(text.classList).not.toContain("lyra--selected");
    expect((await palette()).classList).not.toContain("console--changing");
    fireEvent.click(text);
    expect(await variants()).toEqual(["text", "text"]);
    expect(state().toolbarTab).toBe("cells");
  });

  it("should change every selected cell in one step and show its properties", async () => {
    const { state, variants } = await renderCells(TEXTS, ["a", "b"]);
    await startChange();
    fireEvent.click(await itemOf("Readout"));
    await waitFor(async () => expect(await variants()).toEqual(["readout", "readout"]));
    expect(state()).toMatchObject({
      toolbarTab: "properties",
      selectedCells: ["a", "b"],
    });
    await openContextMenu(() => cellOf("a"));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Undo/ }));
    await waitFor(async () => expect(await variants()).toEqual(["text", "text"]));
  });

  it("should start a change when a selection opens the Cells tab", async () => {
    const { variants } = await renderCells(TEXTS, ["a"]);
    fireEvent.click(await screen.findByRole("tab", { name: "Cells" }));
    expect(await screen.findByText("Changing Text")).toBeDefined();
    fireEvent.click(await itemOf("Switch"));
    await waitFor(async () => expect(await variants()).toEqual(["switch", "text"]));
  });

  it("should leave the cells unchanged on cancel", async () => {
    const { state, variants } = await renderCells(TEXTS, ["a"]);
    await startChange();
    fireEvent.click(await screen.findByLabelText("Cancel cell type change"));
    await waitFor(() => expect(state().toolbarTab).toBe("properties"));
    expect(await variants()).toEqual(["text", "text"]);
  });

  it("should widen a column that is too narrow for the new type, once", async () => {
    const wide = 400;
    const cells: Cells = { n0: TEXTS.a, w0: TEXTS.a, n1: TEXTS.a, w1: TEXTS.a };
    const row = (key: string, ...keys: string[]) => ({
      key,
      size: 36,
      cells: keys.map((key) => ({ key, config: cells[key] })),
    });
    const { key, variants } = await renderCells(cells, ["n0", "n1", "w0"], {
      rows: [row("r0", "n0", "w0"), row("r1", "n1", "w1")],
      columns: [
        { key: "narrow", size: 72 },
        { key: "wide", size: wide },
      ],
    });
    await startChange();
    fireEvent.click(await itemOf("Setpoint"));
    const { minWidth } = PTable.Cell.REGISTRY.setpoint;
    assertDefined(minWidth);
    await waitFor(async () => {
      const { columns } = await client.tables.retrieve(key);
      expect(columns.map(({ size }) => size)).toEqual([minWidth, wide]);
    });
    expect(await variants()).toEqual(["setpoint", "setpoint", "setpoint", "text"]);
  });

  describe("a change that loses content", () => {
    const WORDS: Cells = {
      a: { variant: "text", value: "Tank" },
      b: { variant: "text", value: "" },
    };

    it("should ask first, and name what goes away", async () => {
      const { variants } = await renderCells(WORDS, ["a", "b"]);
      await startChange();
      fireEvent.click(await itemOf("Readout"));
      expect(await screen.findByText("Cell A1 loses its text.")).toBeDefined();
      expect(await variants()).toEqual(["text", "text"]);
      fireEvent.click(findLastButton("Change"));
      await waitFor(async () =>
        expect(await variants()).toEqual(["readout", "readout"]),
      );
    });

    it("should keep the cells and the change open when the user cancels", async () => {
      const { state, variants } = await renderCells(WORDS, ["a", "b"]);
      await startChange();
      fireEvent.click(await itemOf("Readout"));
      await screen.findByText("Cell A1 loses its text.");
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() =>
        expect(screen.queryByText("Cell A1 loses its text.")).toBeNull(),
      );
      expect(await variants()).toEqual(["text", "text"]);
      expect(state().toolbarTab).toBe("cells");
    });

    it("should ask again when another person changes what goes away", async () => {
      const { key, variants } = await renderCells(WORDS, ["a", "b"]);
      await startChange();
      fireEvent.click(await itemOf("Readout"));
      await screen.findByText("Cell A1 loses its text.");
      const remote = createTestClient();
      await remote.tables.retrieve(key);
      await act(async () => {
        await remote.tables.dispatch(
          key,
          table.set({
            path: ["rows", ROW_KEY, "cells", "b", "config", "value"],
            value: "Valve",
          }),
        );
      });
      await waitFor(() => {
        const cached = client.tables.watch({ key }).getCached();
        if (!query.isLive(cached)) throw new Error("the table is not live");
        expect(configOf(cached, "b")).toMatchObject({ value: "Valve" });
      });
      fireEvent.click(findLastButton("Change"));
      expect(await screen.findByText("2 cells lose their text.")).toBeDefined();
      expect(await variants()).toEqual(["text", "text"]);
      fireEvent.click(findLastButton("Change"));
      await waitFor(async () =>
        expect(await variants()).toEqual(["readout", "readout"]),
      );
    });
  });

  describe("a drag", () => {
    const drop = async (name: string, onto: string): Promise<void> => {
      const item = await itemOf(name);
      const dataTransfer = new DataTransfer();
      fireEvent.dragStart(item, { dataTransfer });
      const cell = cellOf(onto);
      const { x, y, width, height } = cell.getBoundingClientRect();
      const at = {
        dataTransfer,
        clientX: x + width / 2,
        clientY: y + height / 2,
      };
      await waitFor(() => {
        fireEvent.dragEnter(cell, at);
        fireEvent.dragOver(cell, at);
        assertDefined(document.querySelector(".pluto-table-drop__target"));
      });
      fireEvent.drop(cell, at);
      fireEvent.dragEnd(item, at);
    };

    it("should picture the cell that it places", async () => {
      await renderCells(TEXTS);
      fireEvent.dragStart(await itemOf("Setpoint"), {
        dataTransfer: new DataTransfer(),
      });
      const layer = document.querySelector(".lyra-haul__layer");
      assertDefined(layer);
      expect(layer.querySelector(".pluto-table-cell-preview")).toBeInstanceOf(Element);
      expect(layer.querySelector(".lyra-haul-preview")).toBeNull();
    });

    it("should change the cell it lands on, and keep the cell types open", async () => {
      const { state, variants } = await renderCells(TEXTS);
      await drop("Button", "b");
      await waitFor(async () => expect(await variants()).toEqual(["text", "button"]));
      expect(state()).toMatchObject({ selectedCells: ["b"], toolbarTab: "cells" });
    });

    it("should show that a click after a drop changes the cell again", async () => {
      const { variants } = await renderCells(TEXTS);
      await drop("Button", "b");
      expect(await screen.findByText("Changing Button")).toBeDefined();
      fireEvent.click(await itemOf("Switch"));
      await waitFor(async () => expect(await variants()).toEqual(["text", "switch"]));
    });

    it("should change the whole selection when it lands on one of its cells", async () => {
      const { variants } = await renderCells(TEXTS, ["a", "b"]);
      fireEvent.click(await screen.findByRole("tab", { name: "Cells" }));
      await drop("Readout", "a");
      await waitFor(async () =>
        expect(await variants()).toEqual(["readout", "readout"]),
      );
    });

    it("should ask before it replaces text", async () => {
      const { variants } = await renderCells({
        a: { variant: "text", value: "Tank" },
        b: TEXTS.b,
      });
      await drop("Readout", "a");
      expect(await screen.findByText("Cell A1 loses its text.")).toBeDefined();
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() =>
        expect(screen.queryByText("Cell A1 loses its text.")).toBeNull(),
      );
      expect(await variants()).toEqual(["text", "text"]);
    });
  });
});
