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
import { Button } from "@synnaxlabs/lyra/button";
import { computed, renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, id } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { type ReactElement, Suspense } from "react";
import { describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Table } from "@/table";
import { table as aetherTable } from "@/table/aether";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const createTable = async (): Promise<table.Key> => {
  const project = await client.projects.create({ name: id.create() });
  const { key } = await client.tables.create({
    project: project.key,
    name: "layout",
    rows: ["top", "bottom"].map((row) => ({
      key: row,
      size: 40,
      cells: ["left", "right"].map((col) => ({
        key: `${row}-${col}`,
        config: { variant: "text", value: `${row} ${col}` },
      })),
    })),
    columns: [{ size: 100 }, { size: 100 }],
  });
  return key;
};

const REGION = { width: 600, height: 400 };

const setup = async () => {
  const key = await createTable();
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: aetherTable.REGISTRY,
    renderContext: canvasTest.record(),
  });
  const Layout = (props: Omit<Table.TableProps, "visible">): ReactElement => (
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

const get = (selector: string): Element => {
  const el = document.querySelector(selector);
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

describe("Table layout", () => {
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

  describe("blank space", () => {
    const renderSelected = async (editable = true) => {
      const Layout = await setup();
      const onSelectionChange = vi.fn();
      await renderThemed(
        <Layout
          editable={editable}
          selected={["top-left"]}
          onSelectionChange={onSelectionChange}
        />,
      );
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

    it("should keep the selection when a press on a cell ends there", async () => {
      const { onSelectionChange, blank } = await renderSelected();
      const clicked = vi.fn();
      blank.addEventListener("click", ({ target }) => clicked(target === blank));
      await userEvent.dragAndDrop(page.getByText("bottom right"), blank, {
        targetPosition: { x: 10, y: 10 },
      });
      // The browser clicks the nearest element that holds both ends of the drag.
      await expect.poll(() => clicked.mock.calls).toEqual([[true]]);
      expect(onSelectionChange).not.toHaveBeenCalled();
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
});
