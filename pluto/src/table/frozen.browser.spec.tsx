// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { box, type dimensions, id, xy } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { fireEvent } from "@testing-library/react";
import { type ReactElement, Suspense, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { Indicator } from "@/table/indicator";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { value } from "@/vis/value/aether";

const client = createTestClient();

const ROW = 40;
const COLUMN = 100;
const INSET = Indicator.SIZE;
const VIEW = { width: 420, height: 320 };

const get = <E extends Element = HTMLElement>(selector: string): E => {
  const el = document.querySelector<E>(selector);
  assertDefined(el, `${selector} did not render`);
  return el;
};
const view = (): Element => get(".pluto-table-surface__scroll");
const parts = (): Element[] => [...document.querySelectorAll(".pluto-table-part")];

// Where an element is in the space that shows the table.
const placeOf = (selector: string): xy.XY =>
  xy.sub(box.topLeft(box.construct(get(selector))), box.topLeft(box.construct(view())));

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
  const { x, y } = box.topLeft(box.construct(view()));
  return { clientX: x + left, clientY: y + top };
};

interface SetupOptions extends Pick<Partial<table.New>, "frozenRow" | "frozenColumn"> {
  start?: string[];
  size?: dimensions.Dimensions;
  showIndicators?: boolean;
  centered?: boolean;
}

// Twelve rows of eight cells. The key of a cell is its column and its row, as in x2y5.
const setup = async ({
  start = [],
  size = VIEW,
  showIndicators,
  centered,
  ...frozen
}: SetupOptions = {}) => {
  const project = await client.projects.create({ name: id.create() });
  const { key } = await client.tables.create({
    project: project.key,
    name: "frozen",
    rows: Array.from({ length: 12 }, (_, y) => ({
      key: `r${y}`,
      size: ROW,
      cells: Array.from({ length: 8 }, (_, x) => ({
        key: `x${x}y${y}`,
        config: { variant: "text", value: `${x} ${y}` },
      })),
    })),
    columns: Array.from({ length: 8 }, (_, x) => ({ key: `c${x}`, size: COLUMN })),
    ...frozen,
  });
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: { ...aetherTable.REGISTRY, ...value.REGISTRY },
    renderContext: canvasTest.record(),
  });
  const onSelectionChange = vi.fn<(cells: string[]) => void>();
  const Editor = (): ReactElement => {
    const [selected, setSelected] = useState(start);
    return (
      <Table.Table
        visible
        editable
        showIndicators={showIndicators}
        centered={centered}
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
      <Shortcut.Provider bindings={{}} os="Windows">
        <Suspense>
          <div style={size}>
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
  return { onSelectionChange, retrieve };
};

const FROZEN = { frozenRow: "r1", frozenColumn: "c0" };

describe("Frozen rows and columns", () => {
  describe("in view", () => {
    it("should keep the letters and the numbers in view with nothing frozen", async () => {
      await setup();
      await scrollTo(150, 130);
      expect(placeOf("#resizer-x-c2").y).toBe(0);
      expect(placeOf("#resizer-y-r5").x).toBe(0);
      expect(placeOf("#x2y5")).toEqual({ x: INSET + 50, y: INSET + 70 });
      expect(parts()).toHaveLength(1);
    });

    it("should keep the first rows and columns beside the strips", async () => {
      await setup(FROZEN);
      const before = ["#x0y0", "#x0y1"].map(placeOf);
      await scrollTo(150, 130);
      expect(["#x0y0", "#x0y1"].map(placeOf)).toEqual(before);
      expect(before[1]).toEqual({ x: INSET, y: INSET + ROW });
      expect(placeOf("#x3y1")).toEqual({ x: INSET + 150, y: INSET + ROW });
      expect(placeOf("#x0y5")).toEqual({ x: INSET, y: INSET + 70 });
      expect(placeOf("#x3y5")).toEqual({ x: INSET + 150, y: INSET + 70 });
    });

    it("should keep them at the edge with the letters and the numbers hidden", async () => {
      await setup({ ...FROZEN, showIndicators: false });
      await scrollTo(150, 130);
      expect(placeOf("#x0y1")).toEqual({ x: 0, y: ROW });
      expect(placeOf("#x3y5")).toEqual({ x: 150, y: 70 });
    });

    it("should show what is frozen over what scrolls", async () => {
      await setup(FROZEN);
      await scrollTo(150, 130);
      const { x, y } = box.topLeft(box.construct(view()));
      const idAt = (left: number, top: number): string | undefined =>
        document
          .elementFromPoint(x + left, y + top)
          ?.closest("td, .pluto-table__resizer")?.id;
      expect(idAt(INSET + 20, INSET + 20)).toBe("x0y0");
      expect(idAt(INSET + 160, INSET + 20)).toBe("x3y0");
      expect(idAt(INSET + 20, INSET + 100)).toBe("x0y5");
      expect(idAt(INSET + 160, INSET + 100)).toBe("x3y5");
      expect(idAt(INSET + 20, 5)).toBe("resizer-x-c0");
      expect(idAt(5, INSET + 20)).toBe("resizer-y-r0");
    });

    it("should hide what scrolls under a cell with a clear fill", async () => {
      await setup(FROZEN);
      await scrollTo(150, 130);
      const backs = [...document.querySelectorAll(".pluto-table-part--back")];
      expect(backs).toHaveLength(3);
      for (const back of backs) {
        expect(getComputedStyle(back).backgroundColor).toBe(
          resolve("var(--pluto-gray-l0)", "background-color"),
        );
        // A part takes no pointer, so no point would find it.
        (back as HTMLElement).style.pointerEvents = "auto";
      }
      const isHidden = (left: number, top: number): boolean => {
        const { clientX, clientY } = at(left, top);
        const stack = document.elementsFromPoint(clientX, clientY);
        const cells = stack.filter((el) => el.matches("td.pluto-table__cell"));
        expect(cells).toHaveLength(2);
        const [above, below] = cells.map((el) => stack.indexOf(el));
        return stack.slice(above, below).some((el) => backs.includes(el));
      };
      expect(isHidden(INSET + 20, INSET + 100)).toBe(true);
      expect(isHidden(INSET + 160, INSET + 20)).toBe(true);
    });

    it("should let a centered table reach the edge before they stay", async () => {
      // The table starts 10 px below the edge, and can scroll by 23 px.
      const size = { width: 420, height: 12 * ROW + 2 * (INSET + 10) };
      await setup({ ...FROZEN, size, centered: true });
      const top = placeOf("#x1y0").y;
      expect(top).toBe(INSET + 10);
      await scrollTo(0, 5);
      expect(placeOf("#x1y0").y).toBe(top - 5);
      await scrollTo(0, 20);
      expect(placeOf("#x1y0").y).toBe(INSET);
      expect(placeOf("#x1y5").y).toBe(top + 5 * ROW - 20);
    });

    it("should keep them only while enough can scroll beside them", async () => {
      const height = INSET + 2 * ROW + 60;
      await setup({ ...FROZEN, size: { ...VIEW, height } });
      await scrollTo(150, 130);
      expect(placeOf("#x0y1").y).toBe(INSET + ROW - 130);
      expect(placeOf("#x0y1").x).toBe(INSET);
    });
  });

  describe("edge", () => {
    // The lines of the corner part tell of both axes.
    const edges = () => {
      const lines = [
        ...document.querySelectorAll(
          ".pluto-table-part--corner .pluto-table-borders__line--edge",
        ),
      ].map((line) => box.construct(line));
      return {
        right: lines.some((b) => box.height(b) > box.width(b)),
        bottom: lines.some((b) => box.width(b) > box.height(b)),
      };
    };

    it("should show a line only where cells are out of view", async () => {
      await setup(FROZEN);
      expect(edges()).toEqual({ right: false, bottom: false });
      await scrollTo(0, 50);
      await expect.poll(edges).toEqual({ right: false, bottom: true });
      await scrollTo(50, 0);
      await expect.poll(edges).toEqual({ right: true, bottom: false });
    });

    it("should draw the line stronger than the grid", async () => {
      await setup(FROZEN);
      await scrollTo(50, 50);
      const styleOf = (selector: string): [string, number] => {
        const { stroke, strokeWidth } = getComputedStyle(get(selector));
        return [stroke, Number.parseFloat(strokeWidth)];
      };
      const line = ".pluto-table-borders__line";
      await expect.poll(() => document.querySelector(`${line}--edge`)).not.toBeNull();
      const [color, width] = styleOf(`${line}--edge`);
      const [gridColor, gridWidth] = styleOf(`${line}:not(${line}--edge)`);
      expect(color).toBe(resolve("var(--pluto-gray-l8)"));
      expect(color).not.toBe(gridColor);
      expect(width).toBeGreaterThan(gridWidth);
    });

    // Cells that go under a round corner show beside its curve.
    it("should square the corners of the strips only while cells go under them", async () => {
      await setup();
      const radius = (selector: string, corner: string): boolean =>
        Number.parseFloat(
          getComputedStyle(get(selector)).getPropertyValue(`border-${corner}-radius`),
        ) > 0;
      const round = () => ({
        topLeft: radius(".pluto-table__select-all", "top-left"),
        topRight: radius(
          ".pluto-table__row:first-child > :last-child:not(.pluto-table__cell)",
          "top-right",
        ),
        bottomLeft: radius(
          ".pluto-table__row:last-child > :first-child",
          "bottom-left",
        ),
      });
      expect(round()).toEqual({ topLeft: true, topRight: true, bottomLeft: true });
      await scrollTo(0, 50);
      await expect
        .poll(round)
        .toEqual({ topLeft: false, topRight: false, bottomLeft: true });
      await scrollTo(50, 0);
      await expect
        .poll(round)
        .toEqual({ topLeft: false, topRight: true, bottomLeft: false });
    });
  });

  describe("moves", () => {
    const keysOf = ({ rows }: table.Table, count: number): string[] =>
      rows.slice(0, count).map(({ key }) => key);

    it("should freeze a row that moves in among the frozen ones", async () => {
      const { retrieve } = await setup(FROZEN);
      await scrollTo(0, 130);
      const start = at(5, INSET + 80);
      const end = at(5, INSET + 5);
      const label = get("#resizer-y-r5 .pluto-table__label");
      fireEvent.pointerDown(label, { ...POINTER, ...start });
      fireEvent.pointerMove(window, { ...POINTER, ...end });
      // It shows among them before the release.
      await expect.poll(() => placeOf("#x3y5").y).toBeLessThan(INSET + ROW);
      fireEvent.pointerUp(window, { ...POINTER, buttons: 0, ...end });
      await expect.poll(async () => keysOf(await retrieve(), 3)).toContain("r5");
      const moved = await retrieve();
      expect(keysOf(moved, 3).toSorted()).toEqual(["r0", "r1", "r5"]);
      expect(moved.frozenRow).toBe(moved.rows[2].key);
    });

    it("should let a frozen row that moves out scroll", async () => {
      const { retrieve } = await setup(FROZEN);
      const start = at(5, INSET + 20);
      const end = at(5, INSET + 4 * ROW - 5);
      const label = get("#resizer-y-r0 .pluto-table__label");
      fireEvent.pointerDown(label, { ...POINTER, ...start });
      fireEvent.pointerMove(window, { ...POINTER, ...end });
      await expect.poll(() => placeOf("#x3y0").y).toBeGreaterThan(INSET + ROW);
      fireEvent.pointerUp(window, { ...POINTER, buttons: 0, ...end });
      await expect.poll(async () => keysOf(await retrieve(), 1)).toEqual(["r1"]);
      expect((await retrieve()).frozenRow).toBe("r1");
      await scrollTo(0, 130);
      expect(placeOf("#x3y1").y).toBe(INSET);
      expect(placeOf("#x3y0").y).toBeLessThan(INSET + ROW);
    });
  });

  describe("selection", () => {
    it("should reach the cells out of view in a drag from a heading", async () => {
      const { onSelectionChange } = await setup(FROZEN);
      await scrollTo(0, 130);
      const start = at(INSET + 150, INSET + 20);
      const end = at(INSET + 150, INSET + 100);
      fireEvent.pointerDown(get("#x1y0"), { ...POINTER, ...start });
      fireEvent.pointerMove(window, { ...POINTER, ...end });
      await nextFrame();
      fireEvent.pointerUp(window, { ...POINTER, buttons: 0, ...end });
      expect(onSelectionChange).toHaveBeenLastCalledWith(
        ["0", "1", "2", "3", "4", "5"].map((row) => `x1y${row}`),
      );
    });

    it("should reach the headings in a drag from a cell below them", async () => {
      const { onSelectionChange } = await setup(FROZEN);
      await scrollTo(0, 130);
      const end = at(INSET + 150, INSET + 20);
      fireEvent.pointerDown(get("#x1y5"), {
        ...POINTER,
        ...at(INSET + 150, INSET + 100),
      });
      fireEvent.pointerMove(window, { ...POINTER, ...end });
      // The table scrolls back first, so the drag passes the cells out of view.
      await expect.poll(() => view().scrollTop).toBe(0);
      fireEvent.pointerMove(window, { ...POINTER, ...end });
      await nextFrame();
      fireEvent.pointerUp(window, { ...POINTER, buttons: 0, ...end });
      expect(onSelectionChange).toHaveBeenLastCalledWith(
        ["0", "1", "2", "3", "4", "5"].map((row) => `x1y${row}`),
      );
    });

    it("should stay on the headings in a drag along them, and not scroll", async () => {
      const { onSelectionChange } = await setup(FROZEN);
      await scrollTo(0, 130);
      fireEvent.pointerDown(get("#x1y1"), {
        ...POINTER,
        ...at(INSET + 150, INSET + ROW + 20),
      });
      // A little past their edge is still on them.
      const past = at(INSET + 150, INSET + 2 * ROW + 5);
      fireEvent.pointerMove(window, { ...POINTER, ...past });
      await nextFrame();
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x1y1"]);
      const top = at(INSET + 150, INSET + 2);
      fireEvent.pointerMove(window, { ...POINTER, ...top });
      await nextFrame();
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x1y0", "x1y1"]);
      expect(view().scrollTop).toBe(130);
      fireEvent.pointerUp(window, { ...POINTER, buttons: 0, ...top });
    });

    it("should show the cell that a key moves to beside the first columns", async () => {
      const { onSelectionChange } = await setup({ ...FROZEN, start: ["x3y3"] });
      await scrollTo(150, 0);
      await userEvent.click(get("#x3y3"));
      await userEvent.keyboard("{ArrowLeft}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x2y3"]);
      await nextFrame();
      expect(placeOf("#x2y3").x).toBe(INSET + COLUMN);
    });

    it("should show the cell that a key moves to beside the headings", async () => {
      const { onSelectionChange } = await setup({ ...FROZEN, start: ["x2y5"] });
      await userEvent.click(get("#x2y5"));
      await scrollTo(0, 130);
      await userEvent.keyboard("{ArrowUp}{ArrowUp}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x2y3"]);
      await nextFrame();
      expect(placeOf("#x2y3").y).toBe(INSET + 2 * ROW);
    });

    it("should not scroll for a key that moves to a frozen cell", async () => {
      const { onSelectionChange } = await setup({ ...FROZEN, start: ["x1y1"] });
      await userEvent.click(get("#x1y1"));
      await scrollTo(0, 130);
      await userEvent.keyboard("{ArrowUp}");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["x1y0"]);
      await nextFrame();
      expect(view().scrollTop).toBe(130);
    });

    it("should show the whole line round a selection of frozen cells", async () => {
      await setup({ ...FROZEN, start: ["x0y0"] });
      await scrollTo(50, 50);
      const cell = box.construct(get("#x0y0"));
      const lines = [
        ...document.querySelectorAll(
          ".pluto-table-part--corner .pluto-table-borders--selection line",
        ),
      ].map((line) => box.construct(line));
      expect(lines).toHaveLength(4);
      // The right line is on the edge of the frozen column, which cuts what is past it.
      expect(Math.max(...lines.map(box.right))).toBeLessThanOrEqual(box.right(cell));
    });

    it("should draw the fill handle with the cell that it is on", async () => {
      await setup({ ...FROZEN, start: ["x1y1"] });
      const corner = () =>
        box.center(box.construct(get(".pluto-table-frame__fill-handle")));
      const before = corner();
      await scrollTo(0, 130);
      expect(corner()).toEqual(before);
    });

    it("should cut the preview of a fill at the edge", async () => {
      await setup({ ...FROZEN, start: ["x1y1"] });
      await scrollTo(0, 130);
      const handle = get(".pluto-table-frame__fill-handle");
      const { x: clientX, y: clientY } = box.center(box.construct(handle));
      const end = at(INSET + 150, INSET + 140);
      fireEvent.pointerDown(handle, { ...POINTER, clientX, clientY });
      fireEvent.pointerMove(window, { ...POINTER, ...end });
      const previews = (): HTMLElement[] => [
        ...document.querySelectorAll<HTMLElement>(".pluto-table-preview__cell"),
      ];
      // Rows 2 to 6, of which the headings cover the first three.
      await expect.poll(() => previews().length).toBe(5);
      for (const el of previews()) el.style.pointerEvents = "auto";
      const isPreview = (top: number): boolean => {
        const { clientX, clientY } = at(INSET + 150, top);
        const el = document.elementFromPoint(clientX, clientY);
        return el?.closest(".pluto-table-preview__cell") != null;
      };
      expect(isPreview(INSET + 100)).toBe(true);
      expect(isPreview(INSET + 60)).toBe(false);
      fireEvent.pointerCancel(window, POINTER);
    });
  });
});
