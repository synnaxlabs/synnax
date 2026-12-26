// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Table } from "@/feature/table";
import {
  client,
  createPreloadedState,
  getScrollRegion,
  getTopRow,
  preloadTab,
  renderTable,
  STUB_REGISTRY,
} from "@/feature/table/testutil";
import {
  createControlRegistry,
  inPointer,
  POINTER_REGISTRY,
} from "@/platform/vis/testutil";
import { resizePage } from "@/testutil";

const Content = inPointer(Table.TABS[table.TYPE_RESOURCE_ID.type].Content);

const REGISTRY = { ...POINTER_REGISTRY, ...createControlRegistry(), ...STUB_REGISTRY };

const createTextGrid = (
  rows: number,
  columns: number,
): Pick<table.New, "rows" | "columns"> => ({
  rows: Array.from({ length: rows }, (_, y) => ({
    key: `r${y}`,
    size: 36,
    cells: Array.from({ length: columns }, (_, x) => ({
      key: `${y}-${x}`,
      config: { variant: "text", value: "" },
    })),
  })),
  columns: Array.from({ length: columns }, () => ({ size: 72 })),
});

const Pane = (): ReactElement => (
  <div style={{ position: "fixed", inset: 0 }}>
    <Content />
  </div>
);

/** @returns the topmost element at the center of el, which is what a click hits. */
const hitAt = (el: Element): Element => {
  const { left, top, width, height } = el.getBoundingClientRect();
  const hit = document.elementFromPoint(left + width / 2, top + height / 2);
  assertDefined(hit, "the element is outside the page");
  return hit;
};

await preloadTab();

describe("Table tab view toolbar", () => {
  const LETTERS = { editable: false, indicatorsVisible: true };
  const NO_LETTERS = { editable: false, indicatorsVisible: false };
  // A centered table reaches the toolbar only when its rows overflow the page.
  it.each([
    { name: "the letters while editing", state: { editable: true }, left: 0 },
    {
      name: "the letters while editing, after a scroll",
      state: { editable: true },
      left: 1000,
    },
    { name: "the letters in read-only mode", state: LETTERS, left: 0 },
    {
      name: "the letters in read-only mode, after a scroll",
      state: LETTERS,
      left: 1000,
    },
    { name: "the cells with the letters hidden", state: NO_LETTERS, left: 0 },
    {
      name: "the cells with the letters hidden, after a scroll",
      state: NO_LETTERS,
      left: 1000,
    },
  ])("does not cover $name", async ({ state, left }) => {
    await resizePage(1440, 900);
    await renderTable(Pane, {
      table: createTextGrid(60, 101),
      preloadedState: (key) => createPreloadedState(key, state),
      additionalRegistry: REGISTRY,
    });
    await screen.findByRole("button", {
      name: state.editable ? "Disable editing" : "Enable editing",
    });
    // "A" is the letter of the first column.
    expect(screen.queryAllByText("A")).toHaveLength(state === NO_LETTERS ? 0 : 1);
    const region = getScrollRegion();
    region.scrollTo(left, 0);
    expect(region.scrollLeft).toBe(left);
    const row = getTopRow();
    const { top, height } = row.getBoundingClientRect();
    const buttons = within(screen.getByRole("toolbar")).getAllByRole("button");
    buttons.forEach((button) => {
      const { left, width } = button.getBoundingClientRect();
      const hit = document.elementFromPoint(left + width / 2, top + height / 2);
      expect(row.contains(hit)).toBe(true);
    });
  });
});

describe("Table tab add controls", () => {
  const renderGrid = async (rows: number, columns: number): Promise<string> => {
    const { key } = await renderTable(Pane, {
      table: createTextGrid(rows, columns),
      // Puts a table with few rows beside the toolbar, which the center is far from.
      preloadedState: (key) => createPreloadedState(key, { position: "top_left" }),
      additionalRegistry: REGISTRY,
    });
    // Both resolve a permission query, so the view controls hold every button.
    await screen.findByRole("button", { name: "Add 1 column" });
    await screen.findByRole("button", { name: "Disable editing" });
    return key;
  };

  it.each([
    { name: "a wide table", page: [1440, 900], rows: 3, columns: 101, down: 0 },
    {
      name: "a table scrolled down",
      page: [1440, 900],
      rows: 60,
      columns: 20,
      down: 30,
    },
    { name: "a narrow pane", page: [320, 900], rows: 3, columns: 8, down: 0 },
    { name: "a table with one row", page: [320, 900], rows: 1, columns: 8, down: 0 },
  ])(
    "adds a column on a click at the button in $name",
    async ({ page: [width, height], rows, columns, down }) => {
      await resizePage(width, height);
      const key = await renderGrid(rows, columns);
      const region = getScrollRegion();
      region.scrollTo(region.scrollWidth, down);
      expect(region.scrollLeft).toBeGreaterThan(0);
      expect(region.scrollTop).toBe(down);
      const count = screen.getAllByRole("textbox")[0];
      expect(hitAt(count)).toBe(count);
      fireEvent.click(hitAt(screen.getByRole("button", { name: "Add 1 column" })));
      await waitFor(async () =>
        expect((await client.tables.retrieve(key)).columns).toHaveLength(columns + 1),
      );
    },
  );

  it("adds a row on a click at the button in a narrow pane", async () => {
    await resizePage(320, 900);
    const key = await renderGrid(1, 1);
    fireEvent.click(hitAt(screen.getByRole("button", { name: "Add 1 row" })));
    await waitFor(async () =>
      expect((await client.tables.retrieve(key)).rows).toHaveLength(2),
    );
  });
});
