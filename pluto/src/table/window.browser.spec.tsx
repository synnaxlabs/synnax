// Copyright 2026 Synnax Labs, Inc.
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
import { beforeEach, describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { button } from "@/vis/button/aether";
import { canvasTest } from "@/vis/render/testutil";
import { value } from "@/vis/value/aether";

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

// One more column takes a table of 50 rows and columns past the limit.
const ADD = [
  table.addCol({
    index: 50,
    key: "added",
    size: WIDTH,
    cellTemplate: {
      key: "added",
      config: table.cellConfigZ.parse({ variant: "text", value: "" }),
    },
  }),
];
const REMOVE = [table.removeCol({ key: "added" })];

interface SetupOptions
  extends
    Partial<Table.TableProps>,
    Pick<Partial<table.New>, "frozenRow" | "frozenColumn"> {
  size?: number;
  configs?: Record<string, table.CellConfig>;
  align?: table.Cell["align"];
  /** What each channel reads, by its key. */
  values?: Record<number, number>;
  texts?: Record<number, string>;
}

const setup = async ({
  size = 60,
  configs = {},
  align,
  values = {},
  texts,
  frozenRow,
  frozenColumn,
  ...props
}: SetupOptions = {}) => {
  const project = await client.projects.create({ name: id.create() });
  const indices = Array.from({ length: size }, (_, i) => i);
  const { key } = await client.tables.create({
    project: project.key,
    name: "window",
    rows: indices.map((y) => ({
      key: `r${y}`,
      size: HEIGHT,
      cells: indices.map((x) => ({
        key: cellKey(x, y),
        config: configs[cellKey(x, y)] ?? { variant: "text", value: `${x} ${y}` },
        align,
      })),
    })),
    columns: indices.map((x) => ({ key: `k${x}`, size: WIDTH })),
    frozenRow,
    frozenColumn,
  });
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...aetherTable.REGISTRY,
      ...button.REGISTRY,
      ...value.REGISTRY,
      ...bandStrip.REGISTRY,
    },
    telemFactories: [TelemTest.createChannels(values, texts).factory],
    controlled: true,
    renderContext: canvasTest.record(),
  });
  const Selectable = (): ReactElement => {
    const [selected, setSelected] = useState<string[]>([]);
    return (
      <Table.Table
        visible
        editable
        selected={selected}
        onSelectionChange={setSelected}
        {...props}
      />
    );
  };
  await renderThemed(
    <Synnax>
      <Shortcut.Provider bindings={{ [Shortcut.UNDO_COMMAND]: ["Mod+Z"] }} os="Windows">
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
  return { key, view };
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
      // Where the text of a cell is, from the corner of the cell.
      const textOf = (x: number, y: number) => {
        const range = document.createRange();
        range.selectNodeContents(document.getElementById(`${cellKey(x, y)}-text`)!);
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
      await expect.poll(() => cellAt(33, 33)).not.toBeNull();
      expect(cellAt(2, 3)).toBeNull();
      expect(place(33, 33)).toEqual(placed(33, 33));
      // The last cell comes after a gap for all of the others on each axis.
      view.scrollTo(60 * WIDTH, 60 * HEIGHT);
      await expect.poll(() => cellAt(59, 59)).not.toBeNull();
      expect(place(59, 59)).toEqual(placed(59, 59));
      view.scrollTo(0, 0);
      await expect.poll(() => cellAt(2, 3)).not.toBeNull();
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
    const { key, view } = await setup({ size: 50 });
    const text = document.getElementById(`${cellKey(1, 1)}-text`)!;
    await userEvent.dblClick(text);
    await userEvent.keyboard("abc");
    await client.tables.dispatch(key, ADD);
    await expect.poll(() => cells().length).toBeLessThan(400);
    view.scrollTo(30 * WIDTH, 30 * HEIGHT);
    await expect.poll(() => cellAt(33, 33)).not.toBeNull();
    expect(document.activeElement).toBe(text);
    await client.tables.dispatch(key, REMOVE);
    await expect.poll(() => cells().length).toBe(2500);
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
      for (const [type, value] of Object.entries(data))
        clipboardData.setData(type, value);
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
