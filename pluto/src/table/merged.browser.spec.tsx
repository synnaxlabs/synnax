// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color as clientColor, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, color, id, type runtime, xy } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent } from "@testing-library/react";
import { type ReactElement, Suspense, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { Indicator } from "@/table/indicator";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const BINDINGS = { [Table.ERASE_COMMAND]: ["Delete"] };

const ROW = 40;
const COLUMN = 100;
const INSET = Indicator.SIZE;
const VIEW = { width: 420, height: 320 };
const RED: clientColor.Ref = { type: "fixed", value: color.construct("#ff0000") };

const get = <E extends Element = HTMLElement>(selector: string): E => {
  const el = document.querySelector<E>(selector);
  assertDefined(el, `${selector} did not render`);
  return el;
};
const view = (): Element => get(".pluto-table-surface__scroll");
const viewCorner = (): xy.XY => box.topLeft(box.construct(view()));

const nextFrame = async (): Promise<void> =>
  await new Promise((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  });

const scrollTo = async (x: number, y: number): Promise<void> => {
  view().scrollTo(x, y);
  await nextFrame();
};

const POINTER = { pointerId: 1, button: 0, buttons: 1, isPrimary: true };

/** A point in the space that shows the table, for a pointer event. */
const at = (left: number, top: number): { clientX: number; clientY: number } => {
  const { x, y } = viewCorner();
  return { clientX: x + left, clientY: y + top };
};

/** The key of the cell that shows at a point in the space that shows the table. */
const cellAt = (left: number, top: number): string | undefined => {
  const { clientX, clientY } = at(left, top);
  return document.elementFromPoint(clientX, clientY)?.closest("td")?.id;
};

/** Where the content of a cell is in the space that shows the table. */
const contentOf = (key: string): box.Box =>
  box.translate(
    box.construct(get(`#${key} > .pluto-table__cell--content`)),
    xy.scale(viewCorner(), -1),
  );

const rectOf = (b: box.Box) => ({
  x: Math.round(box.left(b)),
  y: Math.round(box.top(b)),
  width: Math.round(box.width(b)),
  height: Math.round(box.height(b)),
});

/** The keys of a block of cells, such as x1y3 to x3y3. */
const block = (from: xy.XY, to: xy.XY): string[] => {
  const keys: string[] = [];
  for (let y = from.y; y <= to.y; y++)
    for (let x = from.x; x <= to.x; x++) keys.push(`x${x}y${y}`);
  return keys;
};

const TITLE = block({ x: 1, y: 3 }, { x: 3, y: 3 });
const TALL = block({ x: 2, y: 3 }, { x: 2, y: 5 });

interface SetupOptions extends Pick<Partial<table.New>, "frozenRow" | "frozenColumn"> {
  /** The keys of each merged cell. The other cells hold their column and row. */
  merged?: string[][];
  /** What the first cell of each merged cell holds. */
  holds?: Table.Cell.Config;
  /** The fill of the first cell of each merged cell. */
  fillColor?: clientColor.Ref;
  start?: string[];
  /** How many rows the table has. */
  count?: number;
  os?: runtime.OS;
}

const TEXT: Table.Cell.Config = table.cellConfigZ.parse({
  variant: "text",
  value: "Fuel",
});
const NUMBER: Table.Cell.Config = table.cellConfigZ.parse({ variant: "readout" });
const EMPTY: Table.Cell.Config = table.cellConfigZ.parse({ variant: "text" });

// Rows of eight cells, twelve by default. The key of a cell is its column and its row,
// as in x2y5.
const setup = async ({
  merged = [TITLE],
  holds = TEXT,
  fillColor,
  start = [],
  count = 12,
  os = "Windows",
  ...frozen
}: SetupOptions = {}) => {
  const marks = new Map(merged.flatMap((keys, i) => keys.map((k) => [k, `m${i}`])));
  const holders = new Set(merged.map(([key]) => key));
  const createCell = (key: string): table.Cell => {
    if (holders.has(key))
      return { key, config: holds, fillColor, borders: {}, merge: marks.get(key) };
    if (marks.has(key))
      return { key, config: EMPTY, borders: {}, merge: marks.get(key) };
    const config = table.cellConfigZ.parse({ variant: "text", value: key });
    return { key, config, borders: {} };
  };
  const project = await client.projects.create({ name: id.create() });
  const { key } = await client.tables.create({
    project: project.key,
    name: "merged",
    rows: Array.from({ length: count }, (_, y) => ({
      key: `r${y}`,
      size: ROW,
      cells: Array.from({ length: 8 }, (_, x) => createCell(`x${x}y${y}`)),
    })),
    columns: Array.from({ length: 8 }, (_, x) => ({ key: `c${x}`, size: COLUMN })),
    ...frozen,
  });
  const recorder = canvasTest.record();
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: {
      ...aetherTable.REGISTRY,
      ...value.REGISTRY,
      ...bandStrip.REGISTRY,
      ...setpoint.REGISTRY,
    },
    telemFactories: [],
    controlled: true,
    renderContext: recorder,
  });
  const onSelectionChange = vi.fn<(cells: string[]) => void>();
  const Editor = (): ReactElement => {
    const [selected, setSelected] = useState(start);
    return (
      <Table.Table
        visible
        editable
        selected={selected}
        onSelectionChange={(cells) => {
          onSelectionChange(cells);
          setSelected(cells);
        }}
      />
    );
  };
  await renderThemed(
    <Synnax>
      <Shortcut.Provider bindings={BINDINGS} os={os}>
        <Suspense>
          <div style={VIEW}>
            <Table.Suspended tableKey={key}>
              <Editor />
            </Table.Suspended>
          </div>
        </Suspense>
      </Shortcut.Provider>
    </Synnax>,
  );
  await expect.poll(() => document.querySelector("#x0y0")).not.toBeNull();
  await nextFrame();
  const retrieve = async (): Promise<table.Table> =>
    await client.tables.retrieve({ key });
  /** The box in which the canvas draws the one number of the table. */
  const drawn = () => {
    const { calls } = recorder.upper2d.raw;
    const from = calls.length;
    const clips = recorder.upper2d.calls.length;
    const request = recorder.loopCalls.at(-1)?.args[0];
    request?.render([request.region]);
    const corner = calls.slice(from).find(({ op }) => op === "setTransform");
    // The number clips to its own box, inside the clip of its cell.
    const own = recorder.upper2d.calls
      .slice(clips)
      .filter(({ op }) => op === "scissor")
      .at(-1);
    if (corner == null || own == null) return null;
    const place = { x: Number(corner.args[4]), y: Number(corner.args[5]) };
    const { x, y } = viewCorner();
    return rectOf(
      box.translate(own.args[0] as box.Box, xy.translate(place, { x: -x, y: -y })),
    );
  };
  return { key, onSelectionChange, retrieve, drawn };
};

const marksIn = (t: table.Table, keys: string[]): (string | undefined)[] => {
  const cells = new Map(t.rows.flatMap((r) => r.cells.map((c) => [c.key, c.merge])));
  return keys.map((key) => cells.get(key));
};

const FROZEN = { frozenRow: "r1", frozenColumn: "c0" };

/** Whether a line is on a point of the table, in px from its first cell. */
const hasLine = (x: number, y: number): boolean => {
  const corner = xy.translate(viewCorner(), { x: INSET + x, y: INSET + y });
  return [...document.querySelectorAll(".pluto-table-borders line")].some((el) => {
    const { left, right, top, bottom } = el.getBoundingClientRect();
    return (
      corner.x >= left - 1 &&
      corner.x <= right + 1 &&
      corner.y >= top - 1 &&
      corner.y <= bottom + 1
    );
  });
};

describe("Merged cells", () => {
  describe("place", () => {
    it.each([
      ["wide", TITLE, { x: INSET + 100, y: INSET + 120, width: 300, height: 40 }],
      ["tall", TALL, { x: INSET + 200, y: INSET + 120, width: 100, height: 120 }],
    ])("should show a %s one as one cell, that scrolls", async (_, keys, place) => {
      const { drawn } = await setup({ merged: [keys], holds: NUMBER });
      expect(rectOf(contentOf(keys[0]))).toEqual(place);
      await expect.poll(drawn).toEqual(place);
      await scrollTo(50, 60);
      const moved = { ...place, x: place.x - 50, y: place.y - 60 };
      expect(rectOf(contentOf(keys[0]))).toEqual(moved);
      await expect.poll(drawn).toEqual(moved);
    });

    it("should stay on the page while a part of it is in view in a large table", async () => {
      const title = block({ x: 1, y: 1 }, { x: 7, y: 1 });
      const tall = block({ x: 0, y: 3 }, { x: 0, y: 15 });
      await setup({ merged: [title, tall], count: 330 });
      await scrollTo(450, 0);
      expect(rectOf(contentOf("x1y1"))).toEqual({
        x: INSET + 100 - 450,
        y: INSET + 40,
        width: 700,
        height: 40,
      });
      expect(cellAt(200, INSET + 60)).toBe("x1y1");
      await scrollTo(0, 500);
      expect(rectOf(contentOf("x0y3"))).toEqual({
        x: INSET,
        y: INSET + 120 - 500,
        width: 100,
        height: 520,
      });
      expect(cellAt(INSET + 50, 100)).toBe("x0y3");
    });

    it("should show nothing of the cells that it covers", async () => {
      await setup();
      for (const key of TITLE.slice(1)) expect(get(`#${key}`).textContent).toBe("");
      expect(get("#x1y3").textContent).toBe("Fuel");
      expect(cellAt(INSET + 350, INSET + 140)).toBe("x1y3");
    });

    it("should show as many lines of a long text as fit in all its cells", async () => {
      const text = "Fuel tank pressure of the first stage, before the main valve";
      const holds = table.cellConfigZ.parse({ variant: "text", value: text });
      const { key } = await setup({ merged: [TALL], holds });
      const el = get("#x2y3-text");
      const lines = () =>
        Math.round(
          box.height(box.construct(el)) /
            Number.parseFloat(getComputedStyle(el).lineHeight),
        );
      expect(lines()).toBeGreaterThan(2);
      expect(box.height(box.construct(el))).toBeLessThanOrEqual(3 * ROW);
      const t = await client.tables.retrieve({ key });
      expect(t.rows.map(({ size }) => size)).toEqual(Array(12).fill(ROW));
    });
  });

  describe("across the frozen cells", () => {
    // Row r0 and r1, and column c0, stay in view.
    const WIDE = block({ x: 0, y: 5 }, { x: 2, y: 5 });
    const DOWN = block({ x: 3, y: 1 }, { x: 3, y: 3 });
    const BOTH = block({ x: 0, y: 1 }, { x: 2, y: 3 });
    const LEFT = INSET;
    const TOP = INSET + ROW;

    it.each<[string, string[], xy.XY, ReturnType<typeof rectOf>]>([
      [
        "a wide one at rest",
        WIDE,
        xy.ZERO,
        { x: LEFT, y: 227, width: 300, height: 40 },
      ],
      [
        "a wide one",
        WIDE,
        { x: 60, y: 50 },
        { x: LEFT, y: 177, width: 240, height: 40 },
      ],
      [
        "a wide one whose other cells are under them",
        WIDE,
        { x: 250, y: 100 },
        { x: LEFT, y: 127, width: 100, height: 40 },
      ],
      [
        "a tall one at rest",
        DOWN,
        xy.ZERO,
        { x: 327, y: TOP, width: 100, height: 120 },
      ],
      [
        "a tall one",
        DOWN,
        { x: 60, y: 50 },
        { x: 267, y: TOP, width: 100, height: 70 },
      ],
      [
        "a tall one whose other cells are under them",
        DOWN,
        { x: 150, y: 130 },
        { x: 177, y: TOP, width: 100, height: 40 },
      ],
      ["a block at rest", BOTH, xy.ZERO, { x: LEFT, y: TOP, width: 300, height: 120 }],
      ["a block", BOTH, { x: 60, y: 50 }, { x: LEFT, y: TOP, width: 240, height: 70 }],
      [
        "a block whose other cells are under them",
        BOTH,
        { x: 250, y: 130 },
        { x: LEFT, y: TOP, width: 100, height: 40 },
      ],
    ])("should fit %s to what shows of it", async (_, keys, scroll, place) => {
      const { drawn } = await setup({ ...FROZEN, merged: [keys], holds: NUMBER });
      await scrollTo(scroll.x, scroll.y);
      await expect.poll(() => rectOf(contentOf(keys[0]))).toEqual(place);
      await expect.poll(drawn).toEqual(place);
    });

    const REDLINE = {
      bands: [
        {
          key: "high",
          threshold: 5,
          color: color.construct("#ff0000"),
          flashing: false,
          normal: false,
        },
      ],
      smooth: false,
    };

    it.each([
      ["a redline bar", { variant: "readout", redline: REDLINE }, ".pluto-table__bar"],
      ["a setpoint", { variant: "setpoint" }, ".pluto-table__control--setpoint"],
    ])("should fit %s to what shows of the cell", async (_, config, part) => {
      await setup({
        ...FROZEN,
        merged: [WIDE],
        holds: table.cellConfigZ.parse(config),
      });
      const rightOf = (selector: string) => box.right(box.construct(get(selector)));
      const { left } = view().getBoundingClientRect();
      for (const x of [0, 100]) {
        await scrollTo(x, 0);
        const end = left + INSET + 300 - x;
        await expect
          .poll(() => Math.round(rightOf("#x0y5 > .pluto-table__cell--content")))
          .toBe(Math.round(end));
        expect(rightOf(part)).toBeLessThanOrEqual(end);
        expect(rightOf(part)).toBeGreaterThan(left + INSET + COLUMN);
      }
    });

    it("should keep its lines, its outline, and the fill handle at its end", async () => {
      await setup({ ...FROZEN, merged: [WIDE], start: WIDE });
      await scrollTo(60, 50);
      const [top, bottom, right] = [150, 190, 240];
      for (const x of [20, 150, 220])
        expect([top, bottom].map((y) => hasLine(x, y))).toEqual([true, true]);
      expect(hasLine(right, top + ROW / 2)).toBe(true);
      const handle = box.center(box.construct(get(".pluto-table-frame__fill-handle")));
      const corner = xy.translate(viewCorner(), {
        x: INSET + right,
        y: INSET + bottom,
      });
      expect(xy.distance(handle, corner)).toBeLessThan(4);
    });

    it("should keep a title behind the first column, and in front of its line", async () => {
      await setup({ ...FROZEN, merged: [block({ x: 1, y: 0 }, { x: 3, y: 0 })] });
      await scrollTo(150, 130);
      expect(cellAt(INSET + 20, INSET + 20)).toBe("x0y0");
      expect(cellAt(INSET + 120, INSET + 20)).toBe("x1y0");
      expect(cellAt(INSET + 240, INSET + 20)).toBe("x1y0");
    });

    it("should keep a tall label behind the headings", async () => {
      await setup({ ...FROZEN, merged: [block({ x: 0, y: 2 }, { x: 0, y: 5 })] });
      await scrollTo(150, 130);
      expect(cellAt(INSET + 20, INSET + 60)).toBe("x0y1");
      expect(cellAt(INSET + 20, INSET + 90)).toBe("x0y2");
    });

    it("should cut a tall one that goes down out of them at the first column", async () => {
      await setup({ ...FROZEN, merged: [block({ x: 1, y: 1 }, { x: 2, y: 3 })] });
      await scrollTo(150, 20);
      expect(cellAt(INSET + 20, INSET + ROW + 20)).toBe("x0y1");
      expect(cellAt(INSET + 20, INSET + 2 * ROW + 5)).toBe("x0y2");
      expect(cellAt(INSET + 110, INSET + ROW + 20)).toBe("x1y1");
      expect(cellAt(INSET + 110, INSET + 2 * ROW + 5)).toBe("x1y1");
    });
  });

  describe("look", () => {
    it("should take the fill of the first cell in all its cells", async () => {
      await setup({ fillColor: RED });
      const fills = TITLE.map(
        (key) => getComputedStyle(get(`#${key}`)).backgroundColor,
      );
      expect(fills).toEqual(Array(3).fill("rgb(255, 0, 0)"));
      expect(getComputedStyle(get("#x4y3")).backgroundColor).not.toBe(fills[0]);
    });

    it("should have lines round it and none inside", async () => {
      await setup();
      const middle = 3 * ROW + ROW / 2;
      expect([200, 300].map((x) => hasLine(x, middle))).toEqual([false, false]);
      expect([100, 400].map((x) => hasLine(x, middle))).toEqual([true, true]);
      expect([3, 4].map((y) => hasLine(250, y * ROW))).toEqual([true, true]);
    });

    it("should have one outline and the fill handle at its last cell", async () => {
      await setup({ start: TITLE });
      const lines = [
        ...document.querySelectorAll(".pluto-table-borders--selection line"),
      ].map((el) => box.construct(el));
      const place = box.construct(
        xy.translate(viewCorner(), { x: INSET + 100, y: INSET + 120 }),
        { width: 300, height: ROW },
      );
      expect(Math.min(...lines.map(box.left))).toBeCloseTo(box.left(place), -1);
      expect(Math.max(...lines.map(box.right))).toBeCloseTo(box.right(place), -1);
      const handle = box.center(box.construct(get(".pluto-table-frame__fill-handle")));
      expect(xy.distance(handle, box.bottomRight(place))).toBeLessThan(4);
    });
  });

  describe("selection", () => {
    it("should select all of it for a press on its far end", async () => {
      const { onSelectionChange } = await setup();
      await userEvent.click(get("#x1y3"), { position: { x: 270, y: 20 } });
      expect(onSelectionChange).toHaveBeenLastCalledWith(TITLE);
    });

    it("should add and take out all of it on a Command click on macOS", async () => {
      const { onSelectionChange } = await setup({ start: ["x0y0"], os: "macOS" });
      fireEvent.click(get("#x1y3"), { metaKey: true });
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x0y0", ...TITLE]);
      fireEvent.click(get("#x1y3"), { metaKey: true });
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x0y0"]);
    });

    it("should leave the selection alone on a Control click on macOS", async () => {
      const { onSelectionChange } = await setup({ start: TITLE, os: "macOS" });
      fireEvent.click(get("#x1y3"), { ctrlKey: true });
      fireEvent.contextMenu(get("#x1y3"), { ctrlKey: true });
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it("should pass it in one step of a key", async () => {
      const { onSelectionChange } = await setup({ start: ["x0y3"] });
      await userEvent.click(get("#x0y3"));
      await userEvent.keyboard("{ArrowRight}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(TITLE);
      await userEvent.keyboard("{ArrowRight}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x4y3"]);
    });

    it("should pass a tall label with Tab in each row that it covers", async () => {
      const { onSelectionChange } = await setup({ merged: [TALL] });
      await userEvent.click(get("#x1y4"));
      await userEvent.keyboard("{Tab}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x3y4"]);
      await userEvent.click(get("#x1y3"));
      await userEvent.keyboard("{Tab}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(TALL);
    });

    it("should hold all of it in a drag that meets a part of it", async () => {
      const { onSelectionChange } = await setup();
      const end = at(INSET + 150, INSET + 4 * ROW + 20);
      fireEvent.pointerDown(get("#x0y3"), {
        ...POINTER,
        ...at(INSET + 50, INSET + 3 * ROW + 20),
      });
      fireEvent.pointerMove(window, { ...POINTER, ...end });
      await nextFrame();
      fireEvent.pointerUp(window, { ...POINTER, buttons: 0, ...end });
      expect(onSelectionChange).toHaveBeenLastCalledWith(
        block({ x: 0, y: 3 }, { x: 3, y: 4 }),
      );
    });
  });

  describe("edits", () => {
    const fireClipboard = (type: "copy" | "paste", clipboardData: DataTransfer) =>
      document.activeElement?.dispatchEvent(
        new ClipboardEvent(type, { clipboardData, bubbles: true, cancelable: true }),
      );

    it("should stay one cell, with its number, when its first column moves in it", async () => {
      const { retrieve, drawn } = await setup({ holds: NUMBER });
      const place = rectOf(contentOf("x1y3"));
      const end = at(INSET + 290, 10);
      const label = get("#resizer-x-c1 .pluto-table__label");
      fireEvent.pointerDown(label, { ...POINTER, ...at(INSET + 150, 10) });
      fireEvent.pointerMove(window, { ...POINTER, ...end });
      await nextFrame();
      fireEvent.pointerUp(window, { ...POINTER, buttons: 0, ...end });
      await expect
        .poll(async () => (await retrieve()).columns.slice(0, 4).map(({ key }) => key))
        .toEqual(["c0", "c2", "c1", "c3"]);
      await expect.poll(() => rectOf(contentOf("x2y3"))).toEqual(place);
      await expect.poll(drawn).toEqual(place);
      const t = await retrieve();
      const holder = t.rows[3].cells[1];
      expect(holder).toMatchObject({ key: "x2y3", config: { variant: "readout" } });
      expect(new Set(marksIn(t, TITLE)).size).toBe(1);
    });

    it("should keep the text under edit while another person adds a row above", async () => {
      const { key } = await setup();
      await userEvent.dblClick(get("#x1y3"), { position: { x: 270, y: 20 } });
      const text = get("#x1y3-text");
      await expect.poll(() => document.activeElement).toBe(text);
      await userEvent.keyboard("{ArrowRight} tank");
      const { top } = text.getBoundingClientRect();
      const cellTemplate = { key: "new", config: EMPTY };
      await client.tables.dispatch(
        key,
        table.addRow({ index: 0, size: ROW, cellTemplate }),
      );
      await expect
        .poll(() => Math.round(text.getBoundingClientRect().top - top))
        .toBe(ROW);
      expect(document.activeElement).toBe(text);
      expect(text.textContent).toBe("Fuel tank");
    });

    it("should keep the text under edit while another person merges its cell", async () => {
      const { key, retrieve } = await setup({ merged: [] });
      await userEvent.dblClick(get("#x1y3"));
      const text = get("#x1y3-text");
      await expect.poll(() => document.activeElement).toBe(text);
      await userEvent.keyboard("{ArrowRight} tank");
      const other = createTestClient();
      await other.tables.retrieve(key);
      await other.tables.dispatch(key, Table.Merge.merge(await retrieve(), TITLE));
      await expect.poll(() => rectOf(contentOf("x1y3")).width).toBe(300);
      expect(document.activeElement).toBe(text);
      expect(text.textContent).toBe("x1y3 tank");
    });

    it("should keep the text that another person gives it when an undo cannot apply", async () => {
      const { key, retrieve } = await setup();
      const remove = Table.Merge.settle(await retrieve(), [
        table.removeCol({ key: "c1" }),
      ]);
      await client.tables.dispatch(key, remove);
      const config = table.cellConfigZ.parse({ variant: "text", value: "Ox" });
      const other = createTestClient();
      await other.tables.retrieve(key);
      await other.tables.dispatch(
        key,
        table.setCell({ cell: { key: "x2y3", config } }),
      );
      const valueOf = async () => (await retrieve()).rows[3].cells[1].config;
      await expect.poll(valueOf).toMatchObject({ value: "Ox" });
      await client.tables.undo(key);
      expect(await valueOf()).toMatchObject({ value: "Ox" });
      expect((await retrieve()).columns).toHaveLength(7);
    });

    it("should take the lines of one pasted cell round it, and be selected whole", async () => {
      const { key, retrieve, onSelectionChange } = await setup();
      const line: table.Line = { style: "solid", width: 3, color: RED };
      const { rows } = await retrieve();
      const { Borders, Merge } = Table;
      await client.tables.dispatch(
        key,
        Borders.set(rows, Merge.NONE, ["x0y0"], "outside", line),
      );
      await userEvent.click(get("#x0y0"));
      await userEvent.click(get("#x0y0"));
      const data = new DataTransfer();
      fireClipboard("copy", data);
      await userEvent.click(get("#x1y3"));
      fireClipboard("paste", data);
      await expect
        .poll(async () => (await retrieve()).rows[3].cells[1].config)
        .toMatchObject({ value: "x0y0" });
      const t = await retrieve();
      const merges = Merge.mergesOf(t);
      expect(merges.get(TITLE[0])?.cells).toEqual(TITLE);
      expect(Borders.summarize(t.rows, merges, TITLE).has("outside")).toBe(true);
      expect(onSelectionChange).toHaveBeenLastCalledWith(TITLE);
    });

    it("should go with a column that it covers but for one cell", async () => {
      const titles = Array.from({ length: 11 }, (_, y) =>
        block({ x: 1, y }, { x: 3, y }),
      );
      const { retrieve } = await setup({ merged: titles });
      await userEvent.click(get("#resizer-x-c2 .pluto-table__label"));
      await userEvent.keyboard("{Delete}");
      await expect
        .poll(async () => (await retrieve()).columns.slice(0, 3).map(({ key }) => key))
        .toEqual(["c0", "c1", "c3"]);
      await expect.poll(() => rectOf(contentOf("x1y3")).width).toBe(200);
    });

    it("should come with its color and its size in a copy", async () => {
      const { retrieve } = await setup({ fillColor: RED, start: TITLE });
      await userEvent.click(get("#x1y3"));
      const data = new DataTransfer();
      fireClipboard("copy", data);
      await userEvent.click(get("#x1y5"));
      fireClipboard("paste", data);
      const pasted = block({ x: 1, y: 5 }, { x: 3, y: 5 });
      await expect.poll(async () => marksIn(await retrieve(), pasted)[0]).toBeDefined();
      const t = await retrieve();
      const marks = new Set(marksIn(t, pasted));
      expect(marks.size).toBe(1);
      expect(marks).not.toContain(marksIn(t, TITLE)[0]);
      expect(t.rows[5].cells[1]).toMatchObject({ config: { value: "Fuel" } });
      await expect.poll(() => rectOf(contentOf("x1y5")).width).toBe(300);
      const fills = pasted.map(
        (key) => getComputedStyle(get(`#${key}`)).backgroundColor,
      );
      expect(fills).toEqual(Array(3).fill("rgb(255, 0, 0)"));
      await client.tables.undo(t.key);
      await expect
        .poll(async () => marksIn(await retrieve(), pasted))
        .toEqual([undefined, undefined, undefined]);
    });
  });
});
