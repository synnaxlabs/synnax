// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, id, location, xy } from "@synnaxlabs/x";
import { act, fireEvent } from "@testing-library/react";
import { type ReactElement, Suspense, useState } from "react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { button } from "@/vis/button/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const client = createTestClient();

const WIDTH = 80;
const HEIGHT = 40;
// The size of the strips with the letters and the numbers.
const INSET = 27;
const REGION = { width: 600, height: 400 };

const cellKey = (x: number, y: number): string => `c${x}-${y}`;
const cellAt = (x: number, y: number): HTMLElement | null =>
  document.getElementById(cellKey(x, y));
const cells = (): Element[] => [...document.querySelectorAll("td.pluto-table__cell")];
const isEmpty = (cell: Element): boolean => cell.childElementCount === 0;
/** Waits until each cell on the page has its content, except the covered ones. */
const seeAll = async (covered: string[] = []): Promise<void> =>
  await expect
    .poll(() => cells().some((cell) => isEmpty(cell) && !covered.includes(cell.id)))
    .toBe(false);

// The rows and columns that take a table of 10 of each past the limit.
const ADDED = Array.from({ length: 50 }, (_, i) => `added${i}`);
const ADD = ADDED.flatMap((key) => {
  const config = table.cellConfigZ.parse({ variant: "text", value: "" });
  const added = () => ({ index: 10, key, cellTemplate: { key: id.create(), config } });
  return [
    table.addRow({ ...added(), size: HEIGHT }),
    table.addCol({ ...added(), size: WIDTH }),
  ];
});
const REMOVE = ADDED.flatMap((key) => [
  table.removeRow({ key }),
  table.removeCol({ key }),
]);

const BINDINGS = {
  [Shortcut.UNDO_COMMAND]: ["Mod+Z"],
  [Table.EDIT_TEXT_COMMAND]: ["Enter"],
  merge: ["Mod+M"],
  unmerge: ["Mod+Shift+M"],
};

interface SetupOptions
  extends
    Partial<Table.TableProps>,
    Pick<Partial<table.New>, "frozenRow" | "frozenColumn"> {
  size?: number;
  configs?: Record<string, table.CellConfig>;
  align?: table.Cell["align"];
  /** The keys of the cells of each merged cell. */
  merged?: string[][];
  /** What each channel reads, by its key. */
  values?: Record<number, number>;
  texts?: Record<number, string>;
}

const setup = async ({
  size = 60,
  configs = {},
  align,
  merged = [],
  values = {},
  texts,
  frozenRow,
  frozenColumn,
  ...props
}: SetupOptions = {}) => {
  const project = await client.projects.create({ name: id.create() });
  const indices = Array.from({ length: size }, (_, i) => i);
  const marks = new Map(merged.flatMap((keys, i) => keys.map((k) => [k, `m${i}`])));
  const covered = new Set(merged.flatMap(([, ...rest]) => rest));
  const configOf = (x: number, y: number): table.CellConfig => {
    const key = cellKey(x, y);
    const value = covered.has(key) ? "" : `${x} ${y}`;
    return configs[key] ?? table.cellConfigZ.parse({ variant: "text", value });
  };
  const { key } = await client.tables.create({
    project: project.key,
    name: "window",
    rows: indices.map((y) => ({
      key: `r${y}`,
      size: HEIGHT,
      cells: indices.map((x) => ({
        key: cellKey(x, y),
        config: configOf(x, y),
        align,
        merge: marks.get(cellKey(x, y)),
      })),
    })),
    columns: indices.map((x) => ({ key: `k${x}`, size: WIDTH })),
    frozenRow,
    frozenColumn,
  });
  const { factory } = TelemTest.createChannels(values, texts);
  const createTelem = vi.spyOn(factory, "create");
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...aetherTable.REGISTRY,
      ...button.REGISTRY,
      ...setpoint.REGISTRY,
      ...readout.REGISTRY,
      ...bandStrip.REGISTRY,
      ...stateIndicator.REGISTRY,
    },
    telemFactories: [factory],
    controlled: true,
    renderContext: canvasTest.record(),
  });
  const Selectable = (): ReactElement => {
    const [selected, setSelected] = useState<string[]>([]);
    const { merge, unmerge } = Table.useMergeCells({
      cellKeys: selected,
      confirm: async () => true,
    });
    return (
      <>
        <Table.Table
          visible
          editable
          selected={selected}
          onSelectionChange={setSelected}
          {...props}
        />
        <Shortcut.Handler command="merge" onRun={() => void merge()} />
        <Shortcut.Handler command="unmerge" onRun={unmerge} />
      </>
    );
  };
  await renderThemed(
    <Synnax>
      <Shortcut.Provider bindings={BINDINGS} os="Windows">
        <Suspense>
          <div style={REGION}>
            <Table.Suspended tableKey={key}>
              <Selectable />
            </Table.Suspended>
          </div>
        </Suspense>
      </Shortcut.Provider>
    </Synnax>,
  );
  await expect.poll(() => cellAt(0, 0)).not.toBeNull();
  await expect.poll(() => cellAt(5, 5)).not.toBeNull();
  const view = document.querySelector(".pluto-table-surface__scroll")!;
  // Without an id, a click finds the view by the texts in it, which change in a scroll.
  view.setAttribute("data-testid", "view");
  return { key, view, createTelem };
};

interface Line {
  x1: number;
  x2: number;
  y1: number;
  y2: number;
}

const linesOf = (selector: string): Line[] =>
  [...document.querySelectorAll(`${selector} line`)].map((line) => {
    const at = (name: keyof Line): number => Number(line.getAttribute(name));
    return { x1: at("x1"), x2: at("x2"), y1: at("y1"), y2: at("y2") };
  });
const gridlines = (): Line[] =>
  linesOf(".pluto-table-borders:not(.pluto-table-borders--selection)");
const outline = (): Line[] => linesOf(".pluto-table-borders--selection");

// A line of an odd width is half a pixel off its edge.
const isOn = (center: number, edge: number): boolean => Math.abs(center - edge) < 1;

// Whether the lines have one below a row that crosses a column, and one on the right of
// a column that crosses a row.
const holdsBelow = (lines: Line[], x: number, y: number): boolean =>
  lines.some(
    ({ x1, x2, y1, y2 }) =>
      y1 === y2 &&
      isOn(y1, (y + 1) * HEIGHT) &&
      x1 <= x * WIDTH &&
      x2 >= (x + 1) * WIDTH,
  );
const holdsRight = (lines: Line[], x: number, y: number): boolean =>
  lines.some(
    ({ x1, x2, y1, y2 }) =>
      x1 === x2 &&
      isOn(x1, (x + 1) * WIDTH) &&
      y1 <= y * HEIGHT &&
      y2 >= (y + 1) * HEIGHT,
  );

const TEXT = "text/plain";
const LAST = 59;

const tableEl = (): Element => document.querySelector("table.pluto-table")!;
const createChannel = async (dataType = DataType.FLOAT32): Promise<number> => {
  const name = `window_${id.create()}`;
  const { key } = await client.channels.create({
    name,
    dataType,
    virtual: true,
  });
  return key;
};
const send = (event: string, clipboardData: DataTransfer): void => {
  const init = { clipboardData, bubbles: true, cancelable: true };
  act(() => void tableEl().dispatchEvent(new ClipboardEvent(event, init)));
};
/** @returns what a copy or a cut puts on the clipboard, by its type. */
const take = (event: "copy" | "cut"): Record<string, string> => {
  const clipboardData = new DataTransfer();
  send(event, clipboardData);
  const { types } = clipboardData;
  return Object.fromEntries(types.map((t) => [t, clipboardData.getData(t)]));
};
const paste = (data: Record<string, string>): void => {
  const clipboardData = new DataTransfer();
  for (const [type, value] of Object.entries(data)) clipboardData.setData(type, value);
  send("paste", clipboardData);
};
const gridOf = (data: Record<string, string>): string[][] =>
  data[TEXT].split("\n").map((line) => line.split("\t"));
const payloadOf = (data: Record<string, string>): table.Cell[] =>
  JSON.parse(data[Object.keys(data).find((type) => type !== TEXT)!]).cells;
const selectAll = async (): Promise<void> => {
  await userEvent.click(document.querySelector(".pluto-table__select-all")!);
  await expect
    .poll(() => cellAt(0, 0)!.classList.contains("lyra--selected"))
    .toBe(true);
};
// Selects from a cell to the last one below it and on its right.
const selectToEnd = async (x: number, y: number): Promise<void> => {
  await userEvent.click(cellAt(x, y)!);
  const keys = "{Control>}{Shift>}{ArrowRight}{ArrowDown}{/Shift}{/Control}";
  await userEvent.keyboard(keys);
  await expect.poll(() => cellAt(LAST, LAST)).not.toBeNull();
};
const configsOf = async (key: string): Promise<table.CellConfig[][]> =>
  (await client.tables.retrieve({ key })).rows.map(({ cells }) =>
    cells.map(({ config }) => config),
  );
const textsOf = async (key: string): Promise<string[][]> =>
  (await configsOf(key)).map((row) =>
    row.map((config) => (config.variant === "text" ? config.value : "")),
  );

describe("Table window", () => {
  // The height of the strip with the letters is in rem of the Console's root size.
  beforeEach(() => {
    document.documentElement.style.fontSize = "6px";
    return () => document.documentElement.style.removeProperty("font-size");
  });

  it("should have every cell of a small table on the page", async () => {
    await setup({ size: 50 });
    expect(cells()).toHaveLength(2500);
    expect(document.querySelector("table")?.hasAttribute("aria-rowcount")).toBe(false);
  });

  it("should have only the cells round the view on the page", async () => {
    const { view } = await setup();
    expect(cells().length).toBeLessThan(400);
    view.scrollTo(30 * WIDTH, 30 * HEIGHT);
    await expect.poll(() => cellAt(33, 33)).not.toBeNull();
    expect(cellAt(0, 0)).toBeNull();
    expect(cells().length).toBeLessThan(400);
  });

  it.each([true, false])(
    "should keep each cell in its place with indicators %s",
    async (showIndicators) => {
      const { view } = await setup({ showIndicators });
      const { scrollWidth, scrollHeight } = view;
      const place = (x: number, y: number) => {
        const { left, top, width, height } = cellAt(x, y)!.getBoundingClientRect();
        const from = document.querySelector("table")!.getBoundingClientRect();
        return [left - from.left, top - from.top, width, height];
      };
      const inset = showIndicators ? INSET : 0;
      expect(place(2, 3)).toEqual([
        inset + 2 * WIDTH,
        inset + 3 * HEIGHT,
        WIDTH,
        HEIGHT,
      ]);
      view.scrollTo(30 * WIDTH, 30 * HEIGHT);
      await expect.poll(() => cellAt(33, 33)).not.toBeNull();
      expect(place(33, 33)).toEqual([
        inset + 33 * WIDTH,
        inset + 33 * HEIGHT,
        WIDTH,
        HEIGHT,
      ]);
      expect([view.scrollWidth, view.scrollHeight]).toEqual([
        scrollWidth,
        scrollHeight,
      ]);
    },
  );

  it.each(location.XY_LOCATIONS.map((align) => [align.y, align.x, align] as const))(
    "should keep the content at the %s %s, and the size of each gap",
    async (_y, _x, align) => {
      const { view } = await setup({ align });
      // A cell can be on the page some frames before its text.
      const textEl = (x: number, y: number) =>
        document.getElementById(`${cellKey(x, y)}-text`);
      const seeText = async (x: number, y: number): Promise<void> =>
        await expect.poll(() => textEl(x, y)).not.toBeNull();
      // Where the text of a cell is, from the corner of the cell.
      const textOf = (x: number, y: number) => {
        const range = document.createRange();
        range.selectNodeContents(textEl(x, y)!);
        const { left, right, top, bottom } = range.getBoundingClientRect();
        const cell = cellAt(x, y)!.getBoundingClientRect();
        return {
          left: Math.round(left - cell.left),
          right: Math.round(cell.right - right),
          top: Math.round(top - cell.top),
          bottom: Math.round(cell.bottom - bottom),
        };
      };
      const place = (x: number, y: number) => {
        const { left, top, width, height } = cellAt(x, y)!.getBoundingClientRect();
        const from = document.querySelector("table")!.getBoundingClientRect();
        return [left - from.left, top - from.top, width, height];
      };
      const placed = (x: number, y: number) => [
        INSET + x * WIDTH,
        INSET + y * HEIGHT,
        WIDTH,
        HEIGHT,
      ];
      const first = textOf(2, 3);
      if (align.x === "center") expect(first.left).toBeCloseTo(first.right, -1);
      else expect(first[align.x]).toBeLessThan(first[location.swap(align.x)]);
      if (align.y === "center") expect(first.top).toBeCloseTo(first.bottom, -1);
      else expect(first[align.y]).toBeLessThan(first[location.swap(align.y)]);

      view.scrollTo(30 * WIDTH, 30 * HEIGHT);
      await seeText(33, 33);
      expect(cellAt(2, 3)).toBeNull();
      expect(place(33, 33)).toEqual(placed(33, 33));
      // The last cell comes after a gap for all of the others on each axis.
      view.scrollTo(60 * WIDTH, 60 * HEIGHT);
      await seeText(59, 59);
      expect(place(59, 59)).toEqual(placed(59, 59));
      view.scrollTo(0, 0);
      await seeText(2, 3);
      expect(textOf(2, 3)).toEqual(first);
      expect(place(2, 3)).toEqual(placed(2, 3));
    },
  );

  it("should draw only the gridlines round the view", async () => {
    const { view } = await setup();
    const hasBoth = (x: number, y: number): boolean[] => [
      holdsBelow(gridlines(), x, y),
      holdsRight(gridlines(), x, y),
    ];
    expect(hasBoth(2, 2)).toEqual([true, true]);
    expect(hasBoth(33, 33)).toEqual([false, false]);
    view.scrollTo(30 * WIDTH, 30 * HEIGHT);
    await expect.poll(() => hasBoth(33, 33)).toEqual([true, true]);
    expect(hasBoth(2, 2)).toEqual([false, false]);
  });

  it("should draw the line round a selected cell only near the view", async () => {
    const { view } = await setup();
    await userEvent.click(cellAt(2, 2)!);
    await expect.poll(() => outline().length).toBe(4);
    expect(holdsBelow(outline(), 2, 2)).toBe(true);
    expect(holdsRight(outline(), 2, 2)).toBe(true);
    view.scrollTo(30 * WIDTH, 30 * HEIGHT);
    await expect.poll(() => outline().length).toBe(0);
    view.scrollTo(0, 0);
    await expect.poll(() => outline().length).toBe(4);
  });

  it("should tell a screen reader the size of the table and the place of a cell", async () => {
    const { view } = await setup();
    view.scrollTo(30 * WIDTH, 30 * HEIGHT);
    await expect.poll(() => cellAt(33, 34)).not.toBeNull();
    const el = document.querySelector("table")!;
    expect(el.getAttribute("aria-rowcount")).toBe("61");
    expect(el.getAttribute("aria-colcount")).toBe("61");
    expect(cellAt(33, 34)!.getAttribute("aria-colindex")).toBe("35");
    expect(cellAt(33, 34)!.closest("tr")!.getAttribute("aria-rowindex")).toBe("36");
  });

  it("should keep an edit open while its cell is out of view", async () => {
    const { view } = await setup();
    const text = document.getElementById(`${cellKey(1, 1)}-text`)!;
    await userEvent.dblClick(text);
    await userEvent.keyboard("abc");
    view.scrollTo(40 * WIDTH, 40 * HEIGHT);
    await expect.poll(() => cellAt(43, 43)).not.toBeNull();
    expect(document.activeElement).toBe(text);
    expect(text.textContent).toContain("abc");
  });

  it("should keep an open edit when the table grows past the limit and back", async () => {
    const { key, view } = await setup({ size: 10 });
    const rowCount = () => tableEl().getAttribute("aria-rowcount");
    expect(rowCount()).toBeNull();
    const text = document.getElementById(`${cellKey(1, 1)}-text`)!;
    await userEvent.dblClick(text);
    await userEvent.keyboard("abc");
    await client.tables.dispatch(key, ADD);
    await expect.poll(rowCount).toBe("61");
    view.scrollTo(30 * WIDTH, 30 * HEIGHT);
    await expect.poll(() => cellAt(0, 0)).toBeNull();
    expect(document.activeElement).toBe(text);
    await client.tables.dispatch(key, REMOVE);
    await expect.poll(rowCount).toBeNull();
    expect(cells()).toHaveLength(100);
    expect(document.activeElement).toBe(text);
    expect(text.textContent).toContain("abc");
  });

  it("should show the cell that a key selects at the far edge", async () => {
    const { view } = await setup();
    await userEvent.click(cellAt(1, 1)!);
    await userEvent.keyboard("{Control>}{ArrowRight}{ArrowDown}{/Control}");
    await expect.poll(() => cellAt(59, 59)).not.toBeNull();
    await expect
      .poll(() => {
        const cell = cellAt(59, 59)!.getBoundingClientRect();
        const { right, bottom } = view.getBoundingClientRect();
        return cell.right <= right && cell.bottom <= bottom;
      })
      .toBe(true);
    expect(cellAt(59, 59)!.classList).toContain("lyra--selected");
  });

  describe("many new cells at once", () => {
    // Calls onDraw after each change of the page, before the browser paints it.
    const watch = (onDraw: () => void): void => {
      const observer = new MutationObserver(onDraw);
      observer.observe(tableEl(), { childList: true, subtree: true });
      onTestFinished(() => observer.disconnect());
    };
    const isInView = (view: Element, cell: Element): boolean => {
      const { left, right, top, bottom } = cell.getBoundingClientRect();
      const box = view.getBoundingClientRect();
      return (
        left > box.left && right < box.right && top > box.top && bottom < box.bottom
      );
    };
    const placeOf = (cell: Element): string => {
      const { left, top, width, height } = cell.getBoundingClientRect();
      const from = tableEl().getBoundingClientRect();
      return [left - from.left, top - from.top, width, height].join(" ");
    };

    it("should put each cell in its place at once, and fill them over some draws", async () => {
      const { view } = await setup();
      const draws: { total: number; empty: number }[] = [];
      const places = new Map<string, Set<string>>();
      watch(() => {
        if (cellAt(33, 33) == null) return;
        draws.push({ total: cells().length, empty: cells().filter(isEmpty).length });
        for (const cell of cells()) {
          const seen = places.get(cell.id) ?? new Set();
          places.set(cell.id, seen.add(placeOf(cell)));
        }
      });
      view.scrollTo(30 * WIDTH, 30 * HEIGHT);
      await expect.poll(() => draws.at(-1)?.empty).toBe(0);
      expect(draws[0].empty).toBeGreaterThan(0);
      expect(new Set(draws.map(({ total }) => total)).size).toBe(1);
      expect([...places.values()].every(({ size }) => size === 1)).toBe(true);
      const empties = draws.map(({ empty }) => empty);
      expect(empties).toEqual(empties.toSorted((a, b) => b - a));
    });

    it("should never empty a cell that has its content", async () => {
      const { key, view } = await setup();
      const keysOf = (all: Element[]) => new Set(all.map(({ id }) => id));
      let filled = keysOf(cells());
      let sawEmpty = false;
      const lost: string[] = [];
      watch(() => {
        const empty = keysOf(cells().filter(isEmpty));
        lost.push(...[...empty].filter((key) => filled.has(key)));
        sawEmpty ||= empty.size > 0;
        filled = keysOf(cells().filter((cell) => !isEmpty(cell)));
      });
      const config = table.cellConfigZ.parse({ variant: "text", value: "new" });
      const adds = Array.from({ length: 6 }, (_, i) => {
        const name = `new${i}`;
        const cellTemplate = { key: name, config };
        return table.addCol({ index: 0, key: name, size: WIDTH, cellTemplate });
      });
      await client.tables.dispatch(key, adds);
      await expect.poll(() => sawEmpty).toBe(true);
      view.scrollTo(0, 4 * HEIGHT);
      await seeAll();
      expect(lost).toEqual([]);
    });

    it("should never show the cell that a key selects empty", async () => {
      await setup();
      await userEvent.click(cellAt(0, 0)!);
      const empty = new Set<string>();
      watch(() =>
        cells()
          .filter(isEmpty)
          .forEach(({ id }) => empty.add(id)),
      );
      await userEvent.keyboard("{Control>}{ArrowRight}{ArrowDown}{/Control}");
      await expect.poll(() => empty.size).toBeGreaterThan(0);
      await seeAll();
      expect(cellAt(LAST, LAST)).not.toBeNull();
      expect(empty).not.toContain(cellKey(LAST, LAST));
    });

    it("should keep the element of an empty cell that a person drags from", async () => {
      const { view } = await setup();
      const at = { pointerId: 1, isPrimary: true, button: 0, buttons: 1 };
      const pointIn = (cell: Element) => {
        const { left, top } = cell.getBoundingClientRect();
        return { ...at, clientX: left + 5, clientY: top + 5 };
      };
      let pressed: Element | undefined;
      watch(() => {
        if (pressed != null) return;
        pressed = cells().find((cell) => isEmpty(cell) && isInView(view, cell));
        if (pressed != null) fireEvent.pointerDown(pressed, pointIn(pressed));
      });
      view.scrollTo(30 * WIDTH, 30 * HEIGHT);
      await expect.poll(() => pressed).toBeDefined();
      await seeAll();
      const cell = document.getElementById(pressed!.id)!;
      expect(cell).toBe(pressed);
      const next = cell.nextElementSibling!;
      fireEvent.pointerMove(window, pointIn(next));
      fireEvent.pointerUp(window, { ...pointIn(next), buttons: 0 });
      await expect.poll(() => next.classList).toContain("lyra--selected");
      expect(cell.classList).toContain("lyra--selected");
    });

    it("should give a screen reader the place of a cell with no content yet", async () => {
      const { view } = await setup();
      const missing: string[] = [];
      let count = 0;
      watch(() => {
        for (const cell of cells().filter(isEmpty)) {
          count++;
          if (!cell.hasAttribute("aria-colindex")) missing.push(cell.id);
        }
      });
      view.scrollTo(30 * WIDTH, 30 * HEIGHT);
      await expect.poll(() => count).toBeGreaterThan(0);
      expect(missing).toEqual([]);
    });
  });

  it("should go on with a resize after the edge scrolls out of view", async () => {
    const { key, view } = await setup();
    const edge = document.querySelector('[aria-label="Resize column A"]')!;
    const at = { pointerId: 1, isPrimary: true, button: 0, clientY: 10 };
    fireEvent.pointerDown(edge, { ...at, clientX: 100 });
    fireEvent.pointerMove(window, { ...at, clientX: 120 });
    view.scrollTo(30 * WIDTH, 0);
    await expect.poll(() => cellAt(33, 1)).not.toBeNull();
    fireEvent.pointerMove(window, { ...at, clientX: 140 });
    fireEvent.pointerUp(window, { ...at, clientX: 140 });
    await expect
      .poll(async () => (await client.tables.retrieve(key)).columns[0].size)
      .toBe(WIDTH + 40);
  });

  it("should keep a control on the page while it is out of view", async () => {
    const config = table.cellConfigZ.parse({ variant: "button" });
    await setup({ configs: { [cellKey(50, 50)]: config } });
    expect(cellAt(50, 50)).not.toBeNull();
    expect(cellAt(49, 50)).toBeNull();
    expect(cellAt(50, 1)).toBeNull();
    const { left, top } = cellAt(50, 50)!.getBoundingClientRect();
    const first = cellAt(0, 0)!.getBoundingClientRect();
    expect([left - first.left, top - first.top]).toEqual([50 * WIDTH, 50 * HEIGHT]);
  });

  it("should keep the height of a row with a large setpoint out of view", async () => {
    const config = table.cellConfigZ.parse({ variant: "setpoint", level: "h1" });
    await setup({ configs: { [cellKey(50, 50)]: config } });
    const cell = cellAt(50, 50)!;
    expect(cellAt(49, 50)).toBeNull();
    const { top, bottom, height } = cell.getBoundingClientRect();
    expect(height).toBe(HEIGHT);
    expect(cell.closest("tr")!.getBoundingClientRect().height).toBe(HEIGHT);
    const field = cell.querySelector(".pluto-command-field__control")!;
    expect(field.getBoundingClientRect().top).toBeGreaterThan(top);
    expect(field.getBoundingClientRect().bottom).toBeLessThan(bottom);
  });

  it.each<[string, boolean, object, boolean]>([
    ["drop a plain readout", true, {}, false],
    ["keep a readout with a sparkline", true, { sparkline: { visible: true } }, true],
    ["keep a readout with an average", true, { rollingAverage: 5 }, true],
    ["drop a plain readout", false, {}, false],
    ["keep a readout with an average", false, { rollingAverage: 5 }, true],
  ])("should %s out of view while editable is %s", async (_, editable, rest, stays) => {
    const config = table.cellConfigZ.parse({ variant: "readout", ...rest });
    await setup({ editable, configs: { [cellKey(50, 50)]: config } });
    expect(cellAt(50, 50) != null).toBe(stays);
    expect(cellAt(49, 50)).toBeNull();
  });

  it("should show a selected row that a move brings from out of view", async () => {
    const { view } = await setup();
    const labelOf = (y: number): Element =>
      document.querySelector(`#resizer-y-r${y} .pluto-table__label`)!;
    await userEvent.click(labelOf(3));
    view.scrollTo(0, 25 * HEIGHT);
    await expect.poll(() => cellAt(2, 30)).not.toBeNull();
    await seeAll();
    await userEvent.click(labelOf(30), { modifiers: ["ControlOrMeta"] });
    expect(cellAt(2, 3)).toBeNull();
    const { left: clientX, top } = labelOf(30).getBoundingClientRect();
    const pointer = { pointerId: 1, button: 0, buttons: 1, isPrimary: true, clientX };
    const end = { ...pointer, clientY: top - 2 * HEIGHT };
    fireEvent.pointerDown(labelOf(30), { ...pointer, clientY: top + 5 });
    fireEvent.pointerMove(window, end);
    const isInView = (): boolean => {
      const cell = cellAt(2, 3)?.getBoundingClientRect();
      const { top, bottom } = view.getBoundingClientRect();
      return cell != null && cell.top > top && cell.bottom < bottom;
    };
    await expect.poll(isInView).toBe(true);
    fireEvent.pointerUp(window, { ...end, buttons: 0 });
    await expect.poll(isInView).toBe(true);
  });

  describe("copy and paste", () => {
    it("should copy every selected cell with its format", async () => {
      await setup({ align: location.TOP_LEFT });
      await selectAll();
      expect(cells().length).toBeLessThan(400);
      const data = take("copy");
      const grid = gridOf(data);
      expect(grid).toHaveLength(60);
      expect(grid[45]).toEqual(Array.from({ length: 60 }, (_, x) => `${x} 45`));
      const payload = payloadOf(data);
      expect(payload).toHaveLength(3600);
      expect(payload.every(({ align }) => align?.x === "left")).toBe(true);
    });

    it("should copy a block that goes past the view", async () => {
      await setup();
      await selectToEnd(1, 2);
      const grid = gridOf(take("copy"));
      expect(grid).toHaveLength(58);
      expect(grid[0]).toHaveLength(59);
      expect([grid[0][0], grid[57][58]]).toEqual(["1 2", "59 59"]);
    });

    it("should copy the live values of selected cells out of view", async () => {
      const channel = await createChannel();
      const readout = table.cellConfigZ.parse({ variant: "readout", channel });
      const { view } = await setup({
        configs: { [cellKey(1, 1)]: readout, [cellKey(50, 45)]: readout },
        values: { [channel]: 12.5 },
      });
      expect(cellAt(50, 45)).toBeNull();
      await selectAll();
      await expect.poll(() => gridOf(take("copy"))[45][50]).toBe("12.50");
      expect(gridOf(take("copy"))[1][1]).toBe("12.50");
      expect(cellAt(50, 45)).toBeNull();
      expect(view.scrollTop).toBe(0);
    });

    describe("with 600 live values out of view", () => {
      const places = Array.from({ length: 600 }, (_, i) => i);
      const at = (i: number): string => cellKey(i % 60, 45 + Math.floor(i / 60));
      const readoutOf = (config: Record<string, unknown>): table.CellConfig =>
        table.cellConfigZ.parse({ variant: "readout", ...config });

      it("should copy every value and add no cell to the page", async () => {
        const channel = await createChannel();
        const readout = readoutOf({ channel });
        await setup({
          configs: Object.fromEntries(places.map((i) => [at(i), readout])),
          values: { [channel]: 12.5 },
        });
        const before = cells().length;
        await selectAll();
        await expect.poll(() => gridOf(take("copy"))[50][5]).toBe("12.50");
        const data = take("copy");
        expect(cells()).toHaveLength(before);
        expect(payloadOf(data)).toHaveLength(3600);
        const expected = Array.from({ length: 60 }, (_, y) =>
          Array.from({ length: 60 }, (_, x) =>
            y >= 45 && y < 55 ? "12.50" : `${x} ${y}`,
          ),
        );
        expect(gridOf(data)).toEqual(expected);
      });

      it("should copy each value as its cell shows it", async () => {
        const [number, text, state, empty] = await Promise.all([
          createChannel(),
          createChannel(DataType.STRING),
          createChannel(DataType.UINT8),
          createChannel(),
        ]);
        const { key: enumeration } = await client.enumerations.create({
          name: id.create(),
          entries: [{ key: id.create(), name: "Open", value: 1 }],
        });
        await setup({
          configs: {
            [cellKey(10, 50)]: readoutOf({ channel: number, precision: 1 }),
            [cellKey(11, 50)]: readoutOf({ channel: number, notation: "scientific" }),
            [cellKey(12, 50)]: readoutOf({ channel: text }),
            [cellKey(13, 50)]: readoutOf({ channel: state, enumeration }),
            [cellKey(14, 50)]: readoutOf({ channel: number, enumeration }),
            [cellKey(15, 50)]: readoutOf({ channel: empty }),
            [cellKey(16, 50)]: readoutOf({ channel: number, rollingAverage: 2 }),
          },
          values: { [number]: 12.5, [state]: 1 },
          texts: { [text]: "Armed" },
        });
        await selectAll();
        await expect
          .poll(() => gridOf(take("copy"))[50].slice(10, 17))
          .toEqual(["12.5", "1.25E1", "Armed", "Open", "12.50", "", "12.50"]);
      });

      it("should read a value in the unit of its cell, and a name in none", async () => {
        const [number, state] = await Promise.all([
          createChannel(),
          createChannel(DataType.UINT8),
        ]);
        const { key: enumeration } = await client.enumerations.create({
          name: id.create(),
          entries: [{ key: id.create(), name: "Open", value: 1 }],
        });
        const { createTelem } = await setup({
          configs: {
            [cellKey(10, 50)]: readoutOf({ channel: number, units: "kPa" }),
            [cellKey(11, 50)]: readoutOf({ channel: state, enumeration, units: "kPa" }),
          },
        });
        await selectAll();
        const props = () => createTelem.mock.calls.map(([spec]) => spec.props);
        await expect.poll(props).toContainEqual({ channel: number, units: "kPa" });
        await expect.poll(props).toContainEqual({ channel: state, units: "" });
      });

      it("should copy every value of a selection that outlives the edit", async () => {
        const channel = await createChannel();
        const readout = readoutOf({ channel });
        await setup({
          configs: Object.fromEntries(places.map((i) => [at(i), readout])),
          values: { [channel]: 12.5 },
          editable: false,
          selected: Array.from({ length: 3600 }, (_, i) =>
            cellKey(i % 60, Math.floor(i / 60)),
          ),
        });
        await expect.poll(() => gridOf(take("copy"))[50][5]).toBe("12.50");
        const grid = gridOf(take("copy"));
        expect(grid.slice(45, 55).flat()).toEqual(new Array(600).fill("12.50"));
      });
    });

    it("should paste a block that ends out of view", async () => {
      const { key } = await setup();
      const block = Array.from({ length: 50 }, (_, y) => `a${y}\tb${y}`).join("\n");
      await userEvent.click(cellAt(1, 5)!);
      paste({ [TEXT]: block });
      await expect.poll(async () => (await textsOf(key))[54][2]).toBe("b49");
      const texts = await textsOf(key);
      expect(texts.map((row) => row[1]).slice(4, 56)).toEqual([
        "1 4",
        ...Array.from({ length: 50 }, (_, y) => `a${y}`),
        "1 55",
      ]);
      await expect.poll(() => cellAt(1, 5)!.textContent).toBe("a0");
    });

    it("should paste copied cells out of view with their formats", async () => {
      const title = table.cellConfigZ.parse({
        variant: "text",
        value: "Title",
        level: "h2",
      });
      const { key, view } = await setup({ configs: { [cellKey(0, 40)]: title } });
      await userEvent.click(document.querySelector("#resizer-x-k0")!);
      await expect
        .poll(() => cellAt(0, 0)!.classList.contains("lyra--selected"))
        .toBe(true);
      const data = take("copy");
      await userEvent.click(cellAt(3, 0)!);
      paste(data);
      await expect.poll(async () => (await textsOf(key))[59][3]).toBe("0 59");
      const configs = await configsOf(key);
      expect(configs[40][3]).toEqual(title);
      expect(configs[41][3]).toEqual(configs[41][0]);
      expect(view.scrollTop).toBe(0);
    });

    it("should cut every selected cell, and bring them back in one undo", async () => {
      const { key } = await setup();
      const before = await configsOf(key);
      await selectAll();
      expect(gridOf(take("cut"))[59][59]).toBe("59 59");
      await expect
        .poll(async () => (await textsOf(key)).flat().every((text) => text === ""))
        .toBe(true);
      await userEvent.keyboard("{Control>}z{/Control}");
      await expect.poll(async () => await configsOf(key)).toEqual(before);
    });
  });

  describe("with merged cells", () => {
    const blockOf = (from: xy.XY, to: xy.XY): string[] => {
      const keys: string[] = [];
      for (let y = from.y; y <= to.y; y++)
        for (let x = from.x; x <= to.x; x++) keys.push(cellKey(x, y));
      return keys;
    };
    const FROM = { x: 10, y: 10 };
    const TO = { x: 30, y: 30 };
    const LARGE = blockOf(FROM, TO);
    const WIDE = blockOf({ x: 2, y: 3 }, { x: 40, y: 3 });
    const TALL = blockOf({ x: 3, y: 2 }, { x: 3, y: 40 });
    const EDGE = { frozenRow: "r1", frozenColumn: "k0" };

    const contentAt = (view: Element, key: string) => {
      const from = view.getBoundingClientRect();
      const content = document.querySelector(
        `td[id="${key}"] > .pluto-table__cell--content`,
      );
      if (content == null) return null;
      const { left, top, width, height } = content.getBoundingClientRect();
      return { x: left - from.left, y: top - from.top, width, height };
    };
    // The cell that shows at a place in the view.
    const shownAt = (view: Element, x: number, y: number): string | undefined => {
      const { left, top } = view.getBoundingClientRect();
      return document.elementFromPoint(left + x, top + y)?.closest("td")?.id;
    };
    const scrollTo = async (view: Element, x: number, y: number): Promise<void> => {
      view.scrollTo(x * WIDTH, y * HEIGHT);
      await expect.poll(() => cellAt(x + 3, y + 3)).not.toBeNull();
    };
    const isSelected = (x: number, y: number): boolean =>
      cellAt(x, y)?.classList.contains("lyra--selected") === true;
    const pressAt = async (view: Element, x: number, y: number): Promise<void> => {
      await userEvent.click(view, { position: { x, y } });
    };
    const press = async (key: string): Promise<void> =>
      await userEvent.keyboard(`{Control>}${key}{/Control}`);
    const mergeOf = async (key: string, x: number, y: number) =>
      (await client.tables.retrieve({ key })).rows[y].cells[x].merge;

    it.each<[string, string[], xy.XY, xy.XY, xy.XY]>([
      ["first column", WIDE, { x: 20, y: 0 }, { x: 2, y: 3 }, { x: 40, y: 3 }],
      ["first row", TALL, { x: 0, y: 20 }, { x: 3, y: 2 }, { x: 3, y: 40 }],
      ["first row and column", LARGE, { x: 18, y: 18 }, FROM, TO],
      ["last part only", LARGE, { x: 29, y: 29 }, FROM, TO],
    ])(
      "should show one with its %s out of view",
      async (_, keys, scroll, start, end) => {
        const { view } = await setup({ merged: [keys] });
        await scrollTo(view, scroll.x, scroll.y);
        await expect
          .poll(() => contentAt(view, keys[0]))
          .toEqual({
            x: INSET + (start.x - scroll.x) * WIDTH,
            y: INSET + (start.y - scroll.y) * HEIGHT,
            width: (end.x - start.x + 1) * WIDTH,
            height: (end.y - start.y + 1) * HEIGHT,
          });
        const inside = {
          x: INSET + Math.max(0, start.x - scroll.x) * WIDTH + 5,
          y: INSET + Math.max(0, start.y - scroll.y) * HEIGHT + 5,
        };
        expect(shownAt(view, inside.x, inside.y)).toBe(keys[0]);
        expect(cells().length).toBeLessThan(400);
      },
    );

    it("should leave the page when no part of it is near the view", async () => {
      const { view } = await setup({ merged: [LARGE] });
      await scrollTo(view, 18, 18);
      await expect.poll(() => cellAt(10, 10)).not.toBeNull();
      await scrollTo(view, 50, 50);
      await expect.poll(() => cellAt(10, 10)).toBeNull();
    });

    it("should give each row the same columns beside the gaps", async () => {
      const { view } = await setup({ merged: [LARGE, WIDE] });
      await scrollTo(view, 18, 18);
      const spans = [...document.querySelectorAll("table.pluto-table tbody tr")].map(
        (row) =>
          [...row.children].reduce(
            (sum, td) => sum + (td as HTMLTableCellElement).colSpan,
            0,
          ),
      );
      const count = document.querySelectorAll("table.pluto-table col").length;
      // A gap of rows has one cell, which has no need of the others.
      expect(spans.filter((span) => span !== 1).every((span) => span === count)).toBe(
        true,
      );
    });

    it.each<[string, string[], xy.XY, box.Box]>([
      [
        "a wide one",
        blockOf({ x: 0, y: 5 }, { x: 30, y: 5 }),
        { x: 10, y: 0 },
        box.construct(INSET, INSET + 5 * HEIGHT, 21 * WIDTH, HEIGHT),
      ],
      [
        "a wide one in the frozen rows with its first cell out of view",
        blockOf({ x: 5, y: 1 }, { x: 30, y: 1 }),
        { x: 15, y: 20 },
        box.construct(INSET - 10 * WIDTH, INSET + HEIGHT, 26 * WIDTH, HEIGHT),
      ],
      [
        "a tall one",
        blockOf({ x: 3, y: 1 }, { x: 3, y: 30 }),
        { x: 0, y: 10 },
        box.construct(INSET + 3 * WIDTH, INSET + HEIGHT, WIDTH, 20 * HEIGHT),
      ],
      [
        "a tall one with its first cell out of view",
        blockOf({ x: 5, y: 1 }, { x: 25, y: 30 }),
        { x: 15, y: 10 },
        box.construct(INSET - 10 * WIDTH, INSET + HEIGHT, 21 * WIDTH, 20 * HEIGHT),
      ],
      [
        "a block",
        blockOf({ x: 0, y: 0 }, { x: 30, y: 30 }),
        { x: 10, y: 10 },
        box.construct(INSET, INSET, 21 * WIDTH, 21 * HEIGHT),
      ],
    ])("should fit %s across the frozen edge", async (_, keys, scroll, place) => {
      const { view } = await setup({ ...EDGE, merged: [keys] });
      await scrollTo(view, scroll.x, scroll.y);
      await expect
        .poll(() => contentAt(view, keys[0]))
        .toEqual({
          x: box.left(place),
          y: box.top(place),
          width: box.width(place),
          height: box.height(place),
        });
      expect(cells().length).toBeLessThan(400);
    });

    it("should be one cell for a press and a key while its first cell is out of view", async () => {
      const { view } = await setup({ merged: [LARGE] });
      await scrollTo(view, 26, 26);
      await pressAt(view, INSET + 100, INSET + 100);
      await expect.poll(() => isSelected(30, 30)).toBe(true);
      expect(isSelected(31, 30)).toBe(false);
      expect(outline()).toHaveLength(2);
      await userEvent.keyboard("{ArrowRight}");
      await expect.poll(() => isSelected(31, 10)).toBe(true);
      await userEvent.keyboard("{ArrowLeft}");
      await expect.poll(() => isSelected(10, 10)).toBe(true);
      expect(view.scrollLeft).toBe(10 * WIDTH);
      await expect.poll(() => isSelected(12, 12)).toBe(true);
    });

    it("should take a text while its first cell is out of view", async () => {
      const { key, view } = await setup({ merged: [LARGE] });
      await scrollTo(view, 18, 18);
      await pressAt(view, INSET + 100, INSET + 100);
      await expect.poll(() => isSelected(20, 20)).toBe(true);
      await userEvent.keyboard("{Enter}");
      await expect.poll(() => document.activeElement?.closest("td")?.id).toBe("c10-10");
      await userEvent.keyboard("Title{Enter}");
      await expect.poll(async () => (await textsOf(key))[10][10]).toBe("Title");
    });

    it("should follow a resize of a column in view", async () => {
      const { key, view } = await setup({ merged: [LARGE] });
      await scrollTo(view, 18, 18);
      const size = WIDTH + 50;
      await client.tables.dispatch(key, [table.resizeCol({ key: "k20", size })]);
      await expect.poll(() => contentAt(view, "c10-10")?.width).toBe(21 * WIDTH + 50);
    });

    it("should show one that a move brings, with its first cell out of view", async () => {
      const { view } = await setup({ merged: [WIDE] });
      const labelOf = (y: number): Element =>
        document.querySelector(`#resizer-y-r${y} .pluto-table__label`)!;
      await userEvent.click(labelOf(3));
      await scrollTo(view, 20, 25);
      await seeAll(WIDE);
      await userEvent.click(labelOf(30), { modifiers: ["ControlOrMeta"] });
      const { left: clientX, top } = labelOf(30).getBoundingClientRect();
      const pointer = { pointerId: 1, button: 0, buttons: 1, isPrimary: true, clientX };
      const end = { ...pointer, clientY: top - 2 * HEIGHT };
      fireEvent.pointerDown(labelOf(30), { ...pointer, clientY: top + 5 });
      fireEvent.pointerMove(window, end);
      const isInView = (): boolean => {
        const y = contentAt(view, "c2-3")?.y;
        return y != null && y > 0 && y < REGION.height;
      };
      await expect.poll(isInView).toBe(true);
      fireEvent.pointerUp(window, { ...end, buttons: 0 });
      await expect.poll(isInView).toBe(true);
    });

    it("should go with a copy, a paste, and an undo from a part in view", async () => {
      const { key, view } = await setup({ merged: [WIDE] });
      const before = await client.tables.retrieve({ key });
      await scrollTo(view, 20, 0);
      await seeAll(WIDE);
      await pressAt(view, INSET + 100, INSET + 3 * HEIGHT + 10);
      await expect.poll(() => isSelected(21, 3)).toBe(true);
      const data = take("copy");
      expect(payloadOf(data)).toHaveLength(39);
      expect(gridOf(data)).toEqual([["2 3", ...new Array<string>(38).fill("")]]);
      await userEvent.click(cellAt(21, 6)!);
      paste(data);
      await expect.poll(async () => (await textsOf(key))[6][21]).toBe("2 3");
      const mark = await mergeOf(key, 21, 6);
      expect(mark).toBeDefined();
      expect(await mergeOf(key, 59, 6)).toBe(mark);
      expect(mark).not.toBe(await mergeOf(key, 2, 3));
      await press("z");
      await expect
        .poll(async () => (await client.tables.retrieve({ key })).rows)
        .toEqual(before.rows);
    });

    it("should stay one cell in a cut, and come back in one undo", async () => {
      const { key, view } = await setup({ merged: [LARGE] });
      const before = await client.tables.retrieve({ key });
      await scrollTo(view, 18, 18);
      await pressAt(view, INSET + 100, INSET + 100);
      await expect.poll(() => isSelected(20, 20)).toBe(true);
      expect(gridOf(take("cut"))[0][0]).toBe("10 10");
      await expect.poll(async () => (await textsOf(key))[10][10]).toBe("");
      expect(await mergeOf(key, 10, 10)).toBeDefined();
      await press("z");
      await expect
        .poll(async () => (await client.tables.retrieve({ key })).rows)
        .toEqual(before.rows);
    });

    it("should merge and split cells that go past the view", async () => {
      const { key, view } = await setup();
      await userEvent.click(cellAt(1, 1)!);
      view.scrollTo(16 * WIDTH, 16 * HEIGHT);
      await expect.poll(() => cellAt(19, 19)).not.toBeNull();
      await seeAll();
      await userEvent.click(cellAt(19, 19)!, { modifiers: ["Shift"] });
      await press("m");
      await expect
        .poll(() => contentAt(view, "c1-1"))
        .toMatchObject({ width: 19 * WIDTH, height: 19 * HEIGHT });
      expect(cells().length).toBeLessThan(400);
      expect(shownAt(view, 100, 100)).toBe("c1-1");
      expect((await textsOf(key))[19][19]).toBe("");
      await press("{Shift>}m{/Shift}");
      await expect.poll(() => shownAt(view, 100, 100)).not.toBe("c1-1");
      await expect.poll(async () => await mergeOf(key, 1, 1)).toBeUndefined();
      expect(cells().length).toBeLessThan(400);
    });
  });

  describe("with frozen headings", () => {
    const FROZEN = { frozenRow: "r1", frozenColumn: "k0" };
    const POINTER = { pointerId: 1, button: 0, buttons: 1, isPrimary: true };

    // Where a cell starts from the corner of the view.
    const placeOf = (view: Element, x: number, y: number): xy.XY =>
      xy.sub(
        box.topLeft(box.construct(cellAt(x, y)!)),
        box.topLeft(box.construct(view)),
      );
    const pointIn = (view: Element, x: number, y: number) => {
      const { left, top } = view.getBoundingClientRect();
      return { ...POINTER, clientX: left + x, clientY: top + y };
    };
    const isSelected = (x: number, y: number): boolean =>
      cellAt(x, y)?.classList.contains("lyra--selected") === true;

    it("should keep only the headings on the page past the cells round the view", async () => {
      const { view } = await setup(FROZEN);
      view.scrollTo(30 * WIDTH, 30 * HEIGHT);
      await expect.poll(() => cellAt(33, 33)).not.toBeNull();
      expect(placeOf(view, 0, 0)).toEqual({ x: INSET, y: INSET });
      expect(placeOf(view, 33, 1)).toEqual({ x: INSET + 3 * WIDTH, y: INSET + HEIGHT });
      expect(placeOf(view, 0, 33)).toEqual({ x: INSET, y: INSET + 3 * HEIGHT });
      expect(placeOf(view, 33, 33)).toEqual({
        x: INSET + 3 * WIDTH,
        y: INSET + 3 * HEIGHT,
      });
      expect(cellAt(10, 0)).toBeNull();
      expect(cellAt(0, 10)).toBeNull();
      expect(cells().length).toBeLessThan(400);
    });

    it("should draw the lines of the headings wherever the view is", async () => {
      const { view } = await setup({ ...FROZEN, showIndicators: false });
      await userEvent.click(cellAt(0, 0)!);
      await expect.poll(() => isSelected(0, 0)).toBe(true);
      view.scrollTo(30 * WIDTH, 30 * HEIGHT);
      await expect.poll(() => cellAt(33, 33)).not.toBeNull();
      const corner = ".pluto-table-part--corner .pluto-table-borders";
      expect(linesOf(`${corner}:not(.pluto-table-borders--selection)`)).not.toEqual([]);
      expect(linesOf(`${corner}--selection`)).toHaveLength(4);
      // The line that tells that cells are out of view, and the outer one of the table.
      const holds = (edge: number): boolean =>
        linesOf(".pluto-table-part--frozen .pluto-table-borders").some(
          ({ x1, x2, y1, y2 }) =>
            y1 === y2 && y1 === edge && x1 <= 30 * WIDTH && x2 >= 36 * WIDTH,
        );
      expect(holds(2 * HEIGHT - 1)).toBe(true);
      expect(holds(0.5)).toBe(true);
    });

    it("should show a cell off the page that a key selects beside the headings", async () => {
      const { view } = await setup(FROZEN);
      await userEvent.click(cellAt(5, 5)!);
      view.scrollTo(40 * WIDTH, 40 * HEIGHT);
      await expect.poll(() => cellAt(43, 43)).not.toBeNull();
      expect(cellAt(5, 4)).toBeNull();
      await userEvent.keyboard("{ArrowUp}");
      await expect.poll(() => isSelected(5, 4)).toBe(true);
      await expect
        .poll(() => placeOf(view, 5, 4))
        .toEqual({ x: INSET + WIDTH, y: INSET + 2 * HEIGHT });
    });

    it("should scroll back in a drag from a cell onto the headings", async () => {
      const { view } = await setup(FROZEN);
      view.scrollTo(0, 20 * HEIGHT);
      await expect.poll(() => cellAt(2, 25)).not.toBeNull();
      const x = INSET + 2 * WIDTH + 10;
      fireEvent.pointerDown(cellAt(2, 25)!, pointIn(view, x, INSET + 5 * HEIGHT + 10));
      const end = pointIn(view, x, INSET + 10);
      // Again on each try, as WebKit sends moves of the real pointer in between.
      await expect
        .poll(
          () => {
            fireEvent.pointerMove(window, end);
            return view.scrollTop;
          },
          { timeout: 5000 },
        )
        .toBe(0);
      fireEvent.pointerMove(window, end);
      fireEvent.pointerUp(window, { ...end, buttons: 0 });
      await expect.poll(() => isSelected(2, 0)).toBe(true);
      expect(isSelected(2, 5)).toBe(true);
      expect(isSelected(3, 5)).toBe(false);
      view.scrollTo(0, 20 * HEIGHT);
      await expect.poll(() => isSelected(2, 25)).toBe(true);
      expect(isSelected(2, 26)).toBe(false);
    });

    it("should show a row that a move takes among the headings", async () => {
      const { key, view } = await setup(FROZEN);
      view.scrollTo(0, 20 * HEIGHT);
      await expect.poll(() => cellAt(2, 25)).not.toBeNull();
      const label = document.querySelector("#resizer-y-r25 .pluto-table__label")!;
      const end = pointIn(view, 5, INSET + 5);
      fireEvent.pointerDown(label, pointIn(view, 5, INSET + 5 * HEIGHT + 10));
      fireEvent.pointerMove(window, end);
      await expect
        .poll(() => cellAt(2, 25) != null && placeOf(view, 2, 25).y)
        .toBeLessThan(INSET + HEIGHT);
      fireEvent.pointerUp(window, { ...end, buttons: 0 });
      await expect
        .poll(async () => {
          const { rows } = await client.tables.retrieve({ key });
          return rows
            .slice(0, 3)
            .map(({ key }) => key)
            .toSorted();
        })
        .toEqual(["r0", "r1", "r25"]);
      await expect.poll(() => cellAt(2, 25)).not.toBeNull();
    });

    it("should fill into new rows at the end", async () => {
      const { key, view } = await setup(FROZEN);
      view.scrollTo(0, view.scrollHeight);
      await expect.poll(() => cellAt(2, 59)).not.toBeNull();
      await seeAll();
      await userEvent.click(cellAt(2, 59)!);
      const selector = ".pluto-table-frame__fill-handle";
      await expect.poll(() => document.querySelector(selector)).not.toBeNull();
      const handle = document.querySelector(selector)!;
      const { x: clientX, y: clientY } = box.center(box.construct(handle));
      const end = { ...POINTER, clientX, clientY: clientY + HEIGHT };
      fireEvent.pointerDown(handle, { ...POINTER, clientX, clientY });
      fireEvent.pointerMove(window, end);
      await expect
        .poll(() => document.querySelectorAll(".pluto-table-preview__cell").length)
        .toBeGreaterThan(0);
      fireEvent.pointerUp(window, { ...end, buttons: 0 });
      await expect
        .poll(async () => (await client.tables.retrieve({ key })).rows.length)
        .toBe(61);
      const { rows } = await client.tables.retrieve({ key });
      const added = rows[60].cells[2].key;
      await expect.poll(() => document.getElementById(added)?.textContent).toBe("2 60");
      expect(placeOf(view, 2, 0).y).toBe(INSET);
      expect(holdsBelow(gridlines(), 2, 60)).toBe(true);
    });
  });
});
