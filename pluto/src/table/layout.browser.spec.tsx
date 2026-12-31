// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, table, type text } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Button } from "@synnaxlabs/lyra/button";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { box, color, id, notation, TimeSpan, type xy } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { type ReactElement, Suspense, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { cleanup } from "vitest-browser-react";

import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { Cell } from "@/table/cells";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const SOLID = table.lineZ.parse({});
const THICK = table.lineZ.parse({ width: 4 });

type Format = Partial<Pick<table.Cell, "fillColor" | "borders">>;

interface TableOptions extends Partial<Pick<table.Table, "gridlines">> {
  /** The fill and the lines of cells, by cell key. */
  format?: Record<string, Format>;
}

const createTable = async ({
  gridlines,
  format = {},
}: TableOptions): Promise<table.Key> => {
  const project = await client.projects.create({ name: id.create() });
  const { key } = await client.tables.create({
    project: project.key,
    name: "layout",
    gridlines,
    rows: ["top", "bottom"].map((row) => ({
      key: row,
      size: 40,
      cells: ["left", "right"].map((col) => ({
        key: `${row}-${col}`,
        config: { variant: "text", value: `${row} ${col}` },
        ...format[`${row}-${col}`],
      })),
    })),
    columns: [{ size: 100 }, { size: 100 }],
  });
  return key;
};

const REGION = { width: 600, height: 400 };

const setup = async (options: TableOptions = {}) =>
  await layoutOf(await createTable(options));

const layoutOf = async (key: table.Key, recorder = canvasTest.record()) => {
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...aetherTable.REGISTRY,
      ...value.REGISTRY,
      ...button.REGISTRY,
      ...stateIndicator.REGISTRY,
      ...stringValue.REGISTRY,
      ...setpoint.REGISTRY,
    },
    telemFactories: [],
    controlled: true,
    renderContext: recorder,
  });
  const Layout = (props: Partial<Table.TableProps>): ReactElement => (
    <Synnax>
      <Suspense>
        <div className="region" style={REGION}>
          <Table.Suspended tableKey={key}>
            <Table.Table visible centered {...props} />
          </Table.Suspended>
        </div>
      </Suspense>
    </Synnax>
  );
  return Layout;
};

const get = (selector: string): HTMLElement => {
  const el = document.querySelector<HTMLElement>(selector);
  assertDefined(el, `${selector} did not render`);
  return el;
};

/** @returns the box round the four cells, measured from the corner of the region. */
const cellsBox = (): box.Box => {
  const region = box.construct(get(".region"));
  const first = box.construct(get("#top-left"));
  const last = box.construct(get("#bottom-right"));
  return box.construct(
    box.left(first) - box.left(region),
    box.top(first) - box.top(region),
    box.right(last) - box.left(first),
    box.bottom(last) - box.top(first),
  );
};

const CENTER = { x: REGION.width / 2, y: REGION.height / 2 };

/**
 * Resolves with the box of the first cell in the first frame that the browser paints it
 * in. An intersection observer measures after layout and the resize observers, right
 * before the paint.
 */
const firstPaintedBox = async (): Promise<box.Box> =>
  await new Promise((resolve) => {
    const painted = new IntersectionObserver(([{ boundingClientRect }]) => {
      painted.disconnect();
      resolve(box.construct(boundingClientRect));
    });
    const mounted = new MutationObserver(() => {
      const el = document.querySelector("#top-left");
      if (el == null) return;
      mounted.disconnect();
      painted.observe(el);
    });
    mounted.observe(document.body, { childList: true, subtree: true });
  });

const styleOf = (size: number, weight = 400): text.Ref => ({
  type: "fixed",
  size,
  weight,
});

describe("Table layout", () => {
  describe("text that does not fit its row", () => {
    const LONG = "a name that is much longer than its column is wide ".repeat(3);

    interface TextOptions extends Pick<table.Cell, "align"> {
      /** The size of the text in px. */
      textSize?: number;
      /** The text of the left and the right cell of each row. */
      texts?: [string, string];
      /** The height of each row. */
      size?: number;
      editable?: boolean;
    }

    const show = async ({
      textSize = 13,
      align,
      texts = [LONG, ""],
      size = 40,
      editable = false,
    }: TextOptions): Promise<void> => {
      const project = await client.projects.create({ name: id.create() });
      const { key } = await client.tables.create({
        project: project.key,
        name: "wrap",
        rows: ["top", "bottom"].map((row) => ({
          key: row,
          size,
          cells: ["left", "right"].map((col, i) => ({
            key: `${row}-${col}`,
            align,
            config: { variant: "text", textStyle: styleOf(textSize), value: texts[i] },
          })),
        })),
        columns: [{ size: 100 }, { size: 100 }],
      });
      const Layout = await layoutOf(key);
      await renderThemed(
        <Tooltip.Config delay={TimeSpan.ZERO}>
          <Tooltip.Overflow />
          <Layout showIndicators={false} editable={editable} />
        </Tooltip.Config>,
      );
      await expect.poll(() => document.querySelector("#top-left")).not.toBeNull();
    };

    const cellBox = (cell: string): box.Box => box.construct(get(`#${cell}`));

    /** @returns the box of each line of the text in a cell. */
    const linesOf = (cell: string): box.Box[] => {
      const range = document.createRange();
      range.selectNodeContents(get(`#${cell} .lyra-text--editable`));
      return Array.from(range.getClientRects(), (line) => box.construct(line));
    };

    it.each([13, 33, 120])(
      "should keep the stored height of its row round a text of %s px",
      async (textSize) => {
        await show({ textSize });
        const heights = ["top-left", "bottom-left"].map((c) => box.height(cellBox(c)));
        expect(heights).toEqual([40, 40]);
      },
    );

    const tooltip = (): Element | null => document.querySelector(".lyra-tooltip");

    const isFirstLineIn = (): boolean => {
      const [first] = linesOf("top-left");
      const cell = cellBox("top-left");
      return box.top(first) >= box.top(cell) && box.bottom(first) <= box.bottom(cell);
    };

    it.each(["top", "center", "bottom"] as const)(
      "should show its first line when it is at the %s",
      async (y) => {
        await show({ align: { x: "left", y } });
        expect(isFirstLineIn()).toBe(true);
      },
    );

    it.each(["top", "center", "bottom"] as const)(
      "should keep a line taller than its row in the middle when it is at the %s",
      async (y) => {
        await show({ textSize: 33, align: { x: "left", y }, texts: ["Tank", ""] });
        const [line] = linesOf("top-left");
        const cell = cellBox("top-left");
        expect(box.height(cell)).toBe(40);
        expect(Math.abs(box.center(line).y - box.center(cell).y)).toBeLessThanOrEqual(
          1,
        );
      },
    );

    it("should keep the last line at the bottom level with the cell beside it", async () => {
      const texts: [string, string] = ["two lines of text", "one"];
      await show({ align: { x: "left", y: "bottom" }, texts, size: 48 });
      const lines = linesOf("top-left");
      const [beside] = linesOf("top-right");
      expect(lines).toHaveLength(2);
      expect(box.bottom(lines[1])).toBeCloseTo(box.bottom(beside));
    });

    it("should show no part of a line, and all of the text in a tooltip", async () => {
      await show({});
      const field = get("#top-left .lyra-text--editable");
      const shown = box.construct(field);
      const cut = linesOf("top-left").filter(
        (line) =>
          box.top(line) < box.bottom(shown) && box.bottom(line) > box.bottom(shown),
      );
      expect(cut).toEqual([]);
      expect(box.height(shown)).toBeLessThanOrEqual(40);
      await userEvent.hover(field);
      await expect.poll(() => tooltip()?.textContent).toBe(LONG);
    });

    it.each(["left", "center", "right"] as const)(
      "should fade the end of a line that is cut when it is at the %s",
      async (x) => {
        await show({ align: { x, y: "center" }, size: table.MIN_CELL_DIM });
        const field = get("#top-left .lyra-text--editable");
        expect(field.classList).toContain("lyra-text--overflow-fade");
        const lines = linesOf("top-left");
        expect(lines).toHaveLength(1);
        expect(box.left(lines[0])).toBeGreaterThanOrEqual(
          box.left(cellBox("top-left")),
        );
        await userEvent.hover(field);
        await expect.poll(() => tooltip()?.textContent).toBe(LONG);
      },
    );

    it.each([13, 33])(
      "should have no tooltip when a line of %s px fits",
      async (textSize) => {
        await show({ textSize, texts: ["Tank", ""], size: 36 });
        const field = get("#top-left .lyra-text--editable");
        await userEvent.hover(field);
        expect(field.scrollWidth).toBeLessThanOrEqual(field.clientWidth);
        expect(tooltip()).toBeNull();
      },
    );

    it("should show all of the text during an edit", async () => {
      await show({ editable: true });
      const field = get("#top-left .lyra-text--editable");
      await userEvent.dblClick(field);
      await expect.element(field).toHaveAttribute("contenteditable", "true");
      await userEvent.keyboard("{ControlOrMeta>}a{/ControlOrMeta}{ArrowRight}");
      const last = linesOf("top-left").at(-1);
      assertDefined(last, "no line");
      expect(box.bottom(last)).toBeLessThanOrEqual(box.bottom(cellBox("top-left")) + 1);
    });

    it.each(["Tank", ""])(
      "should start an edit of %o on a double click beside the text",
      async (value) => {
        await show({ editable: true, texts: [value, ""], size: 80 });
        const cell = get("#top-left");
        const field = get("#top-left .lyra-text--editable");
        await userEvent.dblClick(cell, { position: { x: 50, y: 6 } });
        await expect.element(field).toHaveAttribute("contenteditable", "true");
      },
    );

    it("should show its first line again after an edit of the last one", async () => {
      await show({ editable: true });
      const field = page.elementLocator(get(".lyra-text--editable"));
      await userEvent.dblClick(field);
      await expect.element(field).toHaveAttribute("contenteditable", "true");
      await userEvent.keyboard("{ControlOrMeta>}a{/ControlOrMeta}{ArrowRight} more");
      expect(isFirstLineIn()).toBe(false);
      await userEvent.keyboard("{Enter}");
      await expect.element(field).toHaveAttribute("contenteditable", "false");
      await expect.poll(isFirstLineIn).toBe(true);
    });
  });

  it.each(["readout", "button", "switch", "setpoint", "select"] as const)(
    "should keep the stored height of the smallest row round a large %s",
    async (variant) => {
      const size = table.MIN_CELL_DIM;
      const config = Cell.defaultConfig(variant);
      if ("level" in config) config.level = "h1";
      if ("textStyle" in config) config.textStyle = styleOf(120);
      const project = await client.projects.create({ name: id.create() });
      const { key } = await client.tables.create({
        project: project.key,
        name: "small",
        rows: [
          { key: "top", size, cells: [{ key: "top-left", config }] },
          { key: "bottom", size, cells: [{ key: "bottom-left", config }] },
        ],
        columns: [{ size: 100 }],
      });
      const Layout = await layoutOf(key);
      await renderThemed(<Layout showIndicators={false} />);
      await expect.poll(() => document.querySelector("#top-left")).not.toBeNull();
      const top = box.construct(get("#top-left"));
      const bottom = box.construct(get("#bottom-left"));
      expect([box.height(top), box.height(bottom)]).toEqual([size, size]);
    },
  );

  describe("center", () => {
    it("should center the cells and not the indicators beside them", async () => {
      const Layout = await setup();
      await renderThemed(<Layout showIndicators />);
      await expect.poll(() => box.center(cellsBox())).toEqual(CENTER);
    });

    it("should keep the cells in place when edit mode shows the indicators", async () => {
      const Layout = await setup();
      const { rerender } = await renderThemed(<Layout showIndicators={false} />);
      await expect.poll(() => box.center(cellsBox())).toEqual(CENTER);
      const before = cellsBox();
      await rerender(<Layout showIndicators editable />);
      await expect.element(page.getByText("A", { exact: true })).toBeVisible();
      expect(cellsBox()).toEqual(before);
    });

    it("should paint its first frame in the center", async () => {
      const Layout = await setup();
      const first = firstPaintedBox();
      await renderThemed(<Layout showIndicators={false} />);
      const painted = await first;
      await expect.poll(() => box.center(cellsBox())).toEqual(CENTER);
      expect(painted).toEqual(box.construct(get("#top-left")));
    });
  });

  describe("the free space beside the cells", () => {
    const measure = async (props: Partial<Table.TableProps>) => {
      const key = await createTable({});
      const Layout = await layoutOf(key);
      const onFreeSpaceChange = vi.fn();
      const view = (next: Partial<Table.TableProps> = {}): ReactElement => (
        <Layout
          showIndicators={false}
          {...props}
          {...next}
          onFreeSpaceChange={onFreeSpaceChange}
        />
      );
      const { rerender } = await renderThemed(view());
      await expect.element(page.getByText("top left")).toBeInTheDocument();
      return {
        key,
        onFreeSpaceChange,
        show: async (p = {}) => await rerender(view(p)),
      };
    };

    it.each<[string, Partial<Table.TableProps>, Table.FreeSpace]>([
      ["in the center", {}, { top: 160, right: 200, bottom: 160 }],
      ["at the top left", { centered: false }, { top: 0, right: 400, bottom: 320 }],
    ])("should tell the space of a table %s, once", async (_, props, space) => {
      const { onFreeSpaceChange, show } = await measure(props);
      await expect.poll(() => onFreeSpaceChange.mock.lastCall).toEqual([space]);
      onFreeSpaceChange.mockClear();
      await show({ selected: ["top-left"] });
      expect(onFreeSpaceChange).not.toHaveBeenCalled();
    });

    it("should follow the labels, the place, and the columns", async () => {
      const { key, onFreeSpaceChange, show } = await measure({ centered: false });
      const last = () => onFreeSpaceChange.mock.lastCall?.[0];
      await expect.poll(last).toEqual({ top: 0, right: 400, bottom: 320 });
      await show({ showIndicators: true });
      await expect.poll(() => last().top).toBeGreaterThan(0);
      const { top, right, bottom } = last();
      expect({ right, bottom }).toEqual({ right: 400 - top, bottom: 320 - top });
      const { columns } = await client.tables.retrieve(key);
      await client.tables.dispatch(
        key,
        table.resizeCol({ key: columns[0].key, size: 700 }),
      );
      await expect.poll(last).toEqual({ top, right: right - 600, bottom });
    });

    it("should tell nothing while the table is hidden", async () => {
      const { onFreeSpaceChange, show } = await measure({ visible: false });
      await new Promise((resolve) => setTimeout(resolve, 300));
      expect(onFreeSpaceChange).not.toHaveBeenCalled();
      await show({ visible: true });
      await expect
        .poll(() => onFreeSpaceChange.mock.lastCall)
        .toEqual([{ top: 160, right: 200, bottom: 160 }]);
    });
  });

  describe("the values that the canvas draws", () => {
    const CELLS = ["top-left", "top-right", "bottom-left", "bottom-right"];

    const renderReadouts = async (props: Partial<Table.TableProps>) => {
      const project = await client.projects.create({ name: id.create() });
      const { key } = await client.tables.create({
        project: project.key,
        name: "values",
        rows: ["top", "bottom"].map((row, y) => ({
          key: row,
          size: 40 + 10 * y,
          cells: ["left", "right"].map((col) => ({
            key: `${row}-${col}`,
            config: { variant: "readout" },
          })),
        })),
        columns: [{ size: 50 }, { size: 100 }],
      });
      const recorder = canvasTest.record();
      const Layout = await layoutOf(key, recorder);
      const { rerender } = await renderThemed(<Layout {...props} />);
      // Each readout has no channel, so it draws dashes at the place of its cell.
      const drawn = (): xy.XY[] => {
        const { calls } = recorder.upper2d.raw;
        const from = calls.length;
        const request = recorder.loopCalls.at(-1)?.args[0];
        request?.render([request.region]);
        return calls
          .slice(from)
          .filter(({ op }) => op === "setTransform")
          .map(({ args }) => ({ x: Number(args[4]), y: Number(args[5]) }));
      };
      const cells = (): xy.XY[] =>
        CELLS.map((cell) => box.topLeft(box.construct(get(`#${cell}`))));
      return {
        cells,
        // The page lays out and the worker draws at their own times, so each try reads
        // both.
        expectOverCells: async () =>
          await vi.waitFor(
            () => {
              const at = cells();
              expect(at[0].x).toBeGreaterThan(0);
              expect(drawn()).toEqual(at);
            },
            { timeout: 5000 },
          ),
        rerender: (p: typeof props) => rerender(<Layout {...p} />),
      };
    };

    it("should be over their cells when the labels show and when they hide", async () => {
      const { expectOverCells, rerender } = await renderReadouts({
        showIndicators: false,
      });
      await expectOverCells();
      await rerender({ showIndicators: true, editable: true });
      await expect.element(page.getByLabelText("Resize column A")).toBeInTheDocument();
      await expectOverCells();
    });

    it("should follow their cells when a column before them grows", async () => {
      const { cells, expectOverCells } = await renderReadouts({
        showIndicators: true,
        editable: true,
        centered: false,
      });
      const [, before] = cells();
      await userEvent.dblClick(page.getByLabelText("Resize column A"));
      await expect.poll(() => cells()[1].x).toBeGreaterThan(before.x);
      await expectOverCells();
    });
  });

  describe("blank space", () => {
    const renderSelected = async (editable = true) => {
      const Layout = await setup();
      const onSelectionChange = vi.fn();
      const Stateful = (): ReactElement => {
        const [selected, setSelected] = useState(["top-left"]);
        onSelectionChange.mockImplementation(setSelected);
        return (
          <Layout
            editable={editable}
            selected={selected}
            onSelectionChange={onSelectionChange}
          />
        );
      };
      await renderThemed(<Stateful />);
      await expect.poll(() => box.center(cellsBox())).toEqual(CENTER);
      return { onSelectionChange, blank: get(".pluto-table-surface__scroll") };
    };

    it("should clear the selection on a click", async () => {
      const { onSelectionChange, blank } = await renderSelected();
      await userEvent.click(blank, { position: { x: 10, y: 10 } });
      expect(onSelectionChange.mock.calls).toEqual([[[]]]);
    });

    it("should clear the selection on a click between the table and an add control", async () => {
      const { onSelectionChange } = await renderSelected();
      const frame = get(".pluto-table-frame");
      const { width, height } = frame.getBoundingClientRect();
      await userEvent.click(frame, { position: { x: width - 2, y: height - 2 } });
      expect(onSelectionChange.mock.calls).toEqual([[[]]]);
    });

    it("should keep the selection on a click while editing is off", async () => {
      const { onSelectionChange, blank } = await renderSelected(false);
      await userEvent.click(blank, { position: { x: 10, y: 10 } });
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it("should start a new range of cells after a click there", async () => {
      const { onSelectionChange, blank } = await renderSelected();
      await userEvent.click(page.getByText("top left"));
      await userEvent.click(blank, { position: { x: 10, y: 10 } });
      await userEvent.click(page.getByText("bottom right"), { modifiers: ["Shift"] });
      expect(onSelectionChange).toHaveBeenLastCalledWith(["bottom-right"]);
    });

    it("should keep the cells that a drag selects when the drag ends there", async () => {
      const { onSelectionChange, blank } = await renderSelected();
      const clicked = vi.fn();
      window.addEventListener("click", clicked, { once: true });
      await userEvent.dragAndDrop(page.getByText("bottom right"), blank, {
        targetPosition: { x: 10, y: 10 },
      });
      await expect.poll(() => clicked).toHaveBeenCalled();
      expect(onSelectionChange).toHaveBeenLastCalledWith([
        "top-left",
        "top-right",
        "bottom-left",
        "bottom-right",
      ]);
    });

    it("should keep the selection when a drag in text under edit ends there", async () => {
      const { onSelectionChange, blank } = await renderSelected();
      await userEvent.dblClick(page.getByText("top left"));
      await expect.poll(() => document.activeElement?.textContent).toBe("top left");
      // The browser drags selected text itself, and sends no click at the end.
      window.getSelection()?.collapseToEnd();
      onSelectionChange.mockClear();
      const clicked = vi.fn();
      window.addEventListener("click", clicked, { once: true });
      await userEvent.dragAndDrop(page.getByText("top left"), blank, {
        targetPosition: { x: 10, y: 10 },
      });
      await expect.poll(() => clicked).toHaveBeenCalled();
      expect(onSelectionChange).not.toHaveBeenCalled();
    });
  });

  describe("a drag across cells", () => {
    const renderDraggable = async (props: Partial<Table.TableProps> = {}) => {
      const Layout = await setup();
      const onSelectionChange = vi.fn();
      const c = await renderThemed(
        <Layout editable onSelectionChange={onSelectionChange} {...props} />,
      );
      await expect.element(c.getByText("bottom right")).toBeVisible();
      return onSelectionChange;
    };

    it("should select the block of cells and none of their text", async () => {
      const onSelectionChange = await renderDraggable();
      await userEvent.dragAndDrop(
        page.getByText("bottom right"),
        page.getByText("top left"),
      );
      expect(onSelectionChange).toHaveBeenLastCalledWith([
        "top-left",
        "top-right",
        "bottom-left",
        "bottom-right",
      ]);
      expect(window.getSelection()?.toString()).toBe("");
    });

    it("should take the nearest cell past the edge of the table", async () => {
      const onSelectionChange = await renderDraggable();
      await userEvent.dragAndDrop(page.getByText("top left"), get(".region"), {
        targetPosition: { x: REGION.width - 5, y: REGION.height / 2 - 20 },
      });
      expect(onSelectionChange).toHaveBeenLastCalledWith(["top-left", "top-right"]);
    });

    it("should select nothing while editing is off", async () => {
      const onSelectionChange = await renderDraggable({ editable: false });
      await userEvent.dragAndDrop(
        page.getByText("top left"),
        page.getByText("bottom right"),
      );
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it("should leave the text of a cell under edit selectable", async () => {
      const onSelectionChange = await renderDraggable();
      const text = page.getByText("top left");
      await userEvent.dblClick(text);
      await expect.element(text).toHaveAttribute("contenteditable", "true");
      // The double click selects a word, and a press on selected text drags that text.
      await userEvent.keyboard("{End}");
      onSelectionChange.mockClear();
      let dragged = "";
      const read = () => (dragged = window.getSelection()?.toString() ?? "");
      window.addEventListener("pointerup", read, { once: true, capture: true });
      await userEvent.dragAndDrop(text, page.getByText("top right"), {
        sourcePosition: { x: 1, y: 8 },
      });
      expect(dragged).not.toBe("");
      expect(onSelectionChange).not.toHaveBeenCalled();
    });
  });

  it("should open the menu for the whole block when it opens on one of its cells", async () => {
    const Layout = await setup();
    await renderThemed(
      <Layout
        editable
        selected={["top-left", "top-right"]}
        menu={<Table.Menu.DeleteItems />}
      />,
    );
    await userEvent.click(page.getByText("top right"), { button: "right" });
    await expect.element(page.getByText("Erase 2 cells")).toBeInTheDocument();
  });

  describe("fit to content", () => {
    const LONG = "Oxidizer tank pressure, upstream";
    const LABEL = "Open the main vent valve";

    /** Renders a narrow column for each config, with the text `below` under it. */
    const renderNarrow = async (
      configs: table.CellConfig[],
      {
        below = "a",
        size = 50,
        selected,
      }: { below?: string; size?: number; selected?: string[] } = {},
    ) => {
      const project = await client.projects.create({ name: id.create() });
      const { key } = await client.tables.create({
        project: project.key,
        name: "fit",
        rows: [
          { size: 40, cells: configs.map((config, x) => ({ key: `c${x}`, config })) },
          {
            size: 40,
            cells: configs.map((_, x) => ({
              key: `s${x}`,
              config: { variant: "text", value: below },
            })),
          },
        ],
        columns: configs.map(() => ({ size })),
      });
      const Layout = await layoutOf(key);
      await renderThemed(
        <Layout editable centered={false} showIndicators selected={selected} />,
      );
      await expect.element(page.getByLabelText("Resize column A")).toBeInTheDocument();
    };

    const fit = async (column: string): Promise<void> => {
      await userEvent.dblClick(page.getByLabelText(`Resize column ${column}`));
    };
    const width = (cell: string): number => box.width(box.construct(get(`#${cell}`)));

    const textOf = (size: number, weight = 400) =>
      table.cellConfigZ.parse({
        variant: "text",
        value: LONG,
        textStyle: styleOf(size, weight),
      });
    const TEXT = textOf(13);

    /** @returns the width of text in the font of the page. */
    const measure = (value: string, style: Partial<CSSStyleDeclaration>): number => {
      const el = document.createElement("span");
      el.textContent = value;
      Object.assign(el.style, { position: "absolute", whiteSpace: "nowrap", ...style });
      document.body.append(el);
      const { width } = el.getBoundingClientRect();
      el.remove();
      return width;
    };

    it.each<[string, table.CellConfig, string]>([
      ["a heading", textOf(27), LONG],
      ["bold text", textOf(13, 700), LONG],
      ["small text", textOf(12), LONG],
      ["a button", table.cellConfigZ.parse({ variant: "button", label: LABEL }), LABEL],
    ])("should show the content of %s on one line", async (_, config, content) => {
      await renderNarrow([config]);
      await fit("A");
      await expect.poll(() => width("c0")).toBeGreaterThan(50);
      const el = page.getByText(content).element();
      const range = document.createRange();
      range.selectNodeContents(el);
      expect(range.getClientRects()).toHaveLength(1);
      expect(el.scrollWidth).toBeLessThanOrEqual(el.clientWidth);
      // The rest is the padding of the cell and the parts beside the text.
      const drawn = range.getBoundingClientRect().width;
      expect(width("c0") - drawn).toBeLessThan(100);
    });

    it("should leave room for the digits, the sign, and the units", async () => {
      const readout = (units: string) =>
        table.cellConfigZ.parse({
          variant: "readout",
          units,
          textStyle: styleOf(13),
        });
      await renderNarrow([readout(""), readout("degC")]);
      await fit("A");
      await fit("B");
      const { typography, sizes } = Theming.SYNNAX_LIGHT;
      const fontOf = (size: number): Partial<CSSStyleDeclaration> => ({
        fontFamily: typography.family,
        fontSize: `${size}px`,
      });
      const digits = measure("-8888.80-", {
        ...fontOf(13),
        fontVariantNumeric: "tabular-nums",
      });
      await expect.poll(() => width("c0")).toBeGreaterThan(digits);
      expect(width("c0")).toBeLessThan(digits + 4 * sizes.base);
      const units = measure("degC", fontOf(12));
      await expect.poll(() => width("c1")).toBeGreaterThan(width("c0") + units);
    });

    it.each(["h5", "h2"] as const)(
      "should show the state of a setpoint whose text has the size %s",
      async (level) => {
        const { key: stateChannel } = await client.channels.create({
          name: id.create(),
          dataType: DataType.FLOAT64,
          virtual: true,
        });
        const config = table.cellConfigZ.parse({
          variant: "setpoint",
          level,
          stateChannel,
        });
        await renderNarrow([config]);
        expect(get("#c0").querySelector(".pluto-table__control-state")).toBeNull();
        await fit("A");
        const { state } = Table.Cell.SETPOINT_WIDTHS[level];
        await expect.poll(() => width("c0")).toBe(state);
        await expect
          .poll(() => get("#c0").querySelector(".pluto-table__control-state"))
          .not.toBeNull();
      },
    );

    it.each<notation.Notation>(["scientific", "engineering"])(
      "should leave room for a long %s exponent",
      async (form) => {
        const config = {
          variant: "readout",
          notation: form,
          textStyle: styleOf(13),
          precision: 2,
        };
        await renderNarrow([table.cellConfigZ.parse(config)]);
        await fit("A");
        const { typography } = Theming.SYNNAX_LIGHT;
        const longest = measure(notation.stringifyNumber(-8.88e-88, 2, form), {
          fontFamily: typography.family,
          fontSize: "13px",
          fontVariantNumeric: "tabular-nums",
        });
        await expect.poll(() => width("c0")).toBeGreaterThan(longest);
      },
    );

    it.each([13, 27])(
      "should show the longest name of a readout of %s px that has no sample",
      async (size) => {
        const names = await createEnumeration(client, [
          createEntry("Off", 0),
          createEntry("Waiting for the purge to end", 1),
        ]);
        await renderNarrow([
          table.cellConfigZ.parse({
            variant: "readout",
            enumeration: names.key,
            textStyle: styleOf(size, 500),
          }),
        ]);
        await fit("A");
        const name = document.createElement("p");
        name.className = "lyra-text lyra-text--p lyra-text--numeric";
        Object.assign(name.style, {
          fontSize: `${size}px`,
          fontWeight: "500",
          width: "max-content",
        });
        name.textContent = "Waiting for the purge to end";
        get(".region").append(name);
        const longest = name.getBoundingClientRect().width;
        name.remove();
        // The name fades when it is wider than the content box of its cell.
        const room = (): number => {
          const cell = get("#c0");
          const { paddingLeft, paddingRight } = getComputedStyle(cell);
          return cell.clientWidth - parseFloat(paddingLeft) - parseFloat(paddingRight);
        };
        await expect.poll(room).toBeGreaterThanOrEqual(longest);
        expect(room()).toBeLessThan(longest + 20);
      },
    );

    it("should not make a column narrower for a readout of a text channel", async () => {
      const channel = await client.channels.create({
        name: id.create(),
        dataType: DataType.STRING,
        virtual: true,
      });
      const readout = { variant: "readout", channel: channel.key };
      await renderNarrow([table.cellConfigZ.parse(readout), TEXT], { size: 300 });
      await fit("A");
      await fit("B");
      await expect.poll(() => width("c1")).not.toBe(300);
      expect(width("c0")).toBe(300);
    });

    // The Console draws cells in a worker with its own client, so the page can hold
    // none of the channels and enumerations that they show.
    describe("before the page loads what a readout shows", () => {
      const FitButton = (): ReactElement => {
        const fit = Table.useFit();
        return (
          <Button.Button onClick={() => fit(["shown", "text"])}>Fit</Button.Button>
        );
      };

      /**
       * Fits the column of a readout and one of text with no cell on the page.
       * @returns a function that reads the two sizes from the Core.
       */
      const fitUnseen = async (config: table.CellConfig, size: number) => {
        const project = await client.projects.create({ name: id.create() });
        const { key } = await client.tables.create({
          project: project.key,
          name: "fit",
          rows: [
            {
              size: 40,
              cells: [
                { key: "a", config },
                { key: "b", config: TEXT },
              ],
            },
          ],
          columns: ["shown", "text"].map((key) => ({ key, size })),
        });
        const Synnax = await createAsyncSynnaxWrapper({ client: createTestClient() });
        await renderThemed(
          <Synnax>
            <Suspense>
              <Table.Suspended tableKey={key}>
                <FitButton />
              </Table.Suspended>
            </Suspense>
          </Synnax>,
        );
        await userEvent.click(page.getByRole("button", { name: "Fit" }));
        return async () =>
          (await client.tables.retrieve({ key })).columns.map(({ size }) => size);
      };

      it("should leave room for the longest state name", async () => {
        const name = "Waiting for the purge to end and the tank to vent";
        const { key } = await createEnumeration(client, [createEntry(name, 0)]);
        const config = table.cellConfigZ.parse({
          variant: "readout",
          enumeration: key,
          textStyle: styleOf(13),
        });
        const { typography } = Theming.SYNNAX_LIGHT;
        const longest = measure(name, {
          fontFamily: typography.family,
          fontSize: "13px",
        });
        const fitted = await fitUnseen(config, 50);
        await expect.poll(async () => (await fitted())[1]).toBeGreaterThan(50);
        expect((await fitted())[0]).toBeGreaterThan(longest);
      });

      it("should not make the column of a text channel narrower", async () => {
        const channel = await client.channels.create({
          name: id.create(),
          dataType: DataType.STRING,
          virtual: true,
        });
        const readout = { variant: "readout", channel: channel.key };
        const fitted = await fitUnseen(table.cellConfigZ.parse(readout), 600);
        await expect.poll(async () => (await fitted())[1]).toBeLessThan(600);
        expect((await fitted())[0]).toBe(600);
      });
    });

    it("should keep the size of a column with no content", async () => {
      const empty = table.cellConfigZ.parse({ variant: "text", value: "" });
      await renderNarrow([empty, TEXT], { below: "" });
      await fit("A");
      await fit("B");
      await expect.poll(() => width("c1")).toBeGreaterThan(100);
      expect(width("c0")).toBe(50);
    });

    it("should not go under the smallest size of a column", async () => {
      await renderNarrow([table.cellConfigZ.parse({ variant: "text", value: "a" })]);
      await fit("A");
      await expect.poll(() => width("c0")).toBe(table.MIN_CELL_DIM);
    });

    it("should fit every selected column from the edge of one", async () => {
      await renderNarrow([TEXT, TEXT, TEXT], { selected: ["c0", "s0", "c1", "s1"] });
      await fit("B");
      await expect.poll(() => width("c0")).toBeGreaterThan(100);
      expect(width("c1")).toBe(width("c0"));
      expect(width("c2")).toBe(50);
    });
  });

  describe("the labels of a selected cell", () => {
    const labelOf = (text: string): Element => {
      const label = page.getByText(text, { exact: true }).element();
      const labels = label.closest(".pluto-table__resizer");
      assertDefined(labels, `${text} is no row or column label`);
      return labels;
    };
    const fillOf = (text: string) => computed(labelOf(text), "background-color");
    const colorOf = (text: string) =>
      computed(page.getByText(text, { exact: true }).element(), "color");

    // The colors are solid, because the cells scroll under the labels.
    it("should light its row and its column, and no other", async () => {
      const Layout = await setup();
      await renderThemed(
        <Layout editable showIndicators selected={["bottom-right"]} />,
      );
      await expect.element(page.getByText("A", { exact: true })).toBeVisible();
      const lit = resolve(
        "color-mix(in srgb, var(--pluto-primary-z) 15%, var(--pluto-gray-l0))",
        "background-color",
      );
      const plain = resolve("var(--pluto-gray-l2)", "background-color");
      expect(["1", "2", "A", "B"].map(fillOf)).toEqual([plain, lit, plain, lit]);
      expect(colorOf("2")).toBe(resolve("var(--pluto-gray-l11)"));
      expect(colorOf("1")).not.toBe(colorOf("2"));
    });
  });

  describe("add controls", () => {
    it.each(["Add 1 row", "Add 1 column"])(
      "should draw the %s button as an outlined button",
      async (name) => {
        const Layout = await setup();
        await renderThemed(
          <>
            <Button.Button size="tiny" variant="outlined">
              Reference
            </Button.Button>
            <Layout editable />
          </>,
        );
        const button = await page.getByRole("button", { name }).findElement();
        const reference = await page
          .getByRole("button", { name: "Reference" })
          .findElement();
        for (const property of ["background-color", "border-top-color", "color"])
          expect(computed(button, property)).toBe(computed(reference, property));
      },
    );
  });

  describe("lines", () => {
    const LINE = ".pluto-table-borders:not(.pluto-table-borders--selection) line";
    const lines = (): SVGLineElement[] =>
      Array.from(document.querySelectorAll<SVGLineElement>(LINE));
    const gridlines = (): SVGLineElement[] =>
      lines().filter((l) => l.matches(".pluto-table-borders__line--grid"));
    const drawn = (): SVGLineElement[] =>
      lines().filter((l) => !l.matches(".pluto-table-borders__line--grid"));
    /** @returns the box that a line paints, measured from the first cell. */
    const painted = (el: SVGLineElement): box.Box => {
      const { x: left, y: top } = box.topLeft(box.construct(get("#top-left")));
      const line = box.construct(el);
      const half = Number(getComputedStyle(el).strokeWidth.replace("px", "")) / 2;
      const across = box.width(line) > box.height(line);
      return box.construct(
        box.left(line) - left - (across ? 0 : half),
        box.top(line) - top - (across ? half : 0),
        box.width(line) + (across ? 0 : 2 * half),
        box.height(line) + (across ? 2 * half : 0),
      );
    };

    const renderLines = async (
      options: TableOptions,
      props: Omit<Table.TableProps, "visible"> = {},
    ): Promise<void> => {
      const Layout = await setup(options);
      await renderThemed(<Layout showIndicators={false} {...props} />);
      await expect.poll(() => box.center(cellsBox())).toEqual(CENTER);
    };

    it("should draw a thick line centered on an inner edge, over the cells", async () => {
      await renderLines({ format: { "top-left": { borders: { bottom: THICK } } } });
      const [line] = drawn();
      expect(painted(line)).toEqual(box.construct(0, 38, 100, 4));
      expect(getComputedStyle(line).stroke).toBe(resolve("var(--pluto-gray-l8)"));
    });

    it("should keep an outer line inside the table", async () => {
      const format = {
        "top-left": { borders: { top: THICK } },
        "bottom-right": { borders: { right: THICK } },
      };
      await renderLines({ format });
      expect(drawn().map(painted)).toEqual([
        box.construct(0, 0, 100, 4),
        box.construct(196, 40, 4, 40),
      ]);
    });

    it("should round a corner where two thick lines meet", async () => {
      const borders = { top: THICK, left: THICK };
      await renderLines({ format: { "top-left": { borders } } });
      const corner = document.querySelector(".pluto-table-borders path");
      assertDefined(corner, "the corner did not render");
      const { stroke, strokeWidth } = getComputedStyle(corner);
      expect({ stroke, strokeWidth }).toEqual({
        stroke: getComputedStyle(drawn()[0]).stroke,
        strokeWidth: "4px",
      });
    });

    it("should not move the content of a cell", async () => {
      await renderLines({});
      const text = () => box.construct(page.getByText("top left").element());
      const before = text();
      await cleanup();
      const all = { top: THICK, right: THICK, bottom: THICK, left: THICK };
      await renderLines({ format: { "top-left": { borders: all } } });
      expect(text()).toEqual(before);
    });

    it("should paint a line in its own color and dashes", async () => {
      const bottom = table.lineZ.parse({
        style: "dashed",
        width: 2,
        color: { type: "fixed", value: color.construct("#ff0000") },
      });
      await renderLines({ format: { "top-left": { borders: { bottom } } } });
      const { stroke, strokeDasharray } = getComputedStyle(drawn()[0]);
      expect(stroke).toBe("rgb(255, 0, 0)");
      expect(strokeDasharray).not.toBe("none");
    });

    it.each([
      ["always", false, true],
      ["always", true, true],
      ["editing", false, false],
      ["editing", true, true],
      ["never", false, false],
      ["never", true, false],
    ] as const)(
      "should show the gridlines set to %s with editing %s: %s",
      async (gridlinesSetting, editable, shown) => {
        const format = { "top-left": { borders: { bottom: SOLID } } };
        await renderLines({ gridlines: gridlinesSetting, format }, { editable });
        expect(gridlines().length > 0).toBe(shown);
        expect(drawn()).toHaveLength(1);
      },
    );

    it("should draw one outline round the selected cells", async () => {
      const selected = ["top-left", "top-right"];
      await renderLines({}, { editable: true, selected });
      const outline = document.querySelectorAll(".pluto-table-borders--selection line");
      expect(outline).toHaveLength(4);
      expect(getComputedStyle(outline[0]).stroke).toBe(
        resolve("var(--pluto-primary-z)"),
      );
    });

    it("should let the pointer through to the cells", async () => {
      const onSelectionChange = vi.fn();
      const format = { "top-left": { borders: { bottom: THICK } } };
      await renderLines({ format }, { editable: true, onSelectionChange });
      await userEvent.click(get("#top-left"), { position: { x: 50, y: 39 } });
      expect(onSelectionChange).toHaveBeenLastCalledWith(["top-left"]);
    });
  });
});
