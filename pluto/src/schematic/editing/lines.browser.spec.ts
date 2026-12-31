// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Schematic } from "@/schematic";
import {
  center,
  frame,
  midpoint,
  pipe,
  pointsOf,
  query,
  renderSchematic,
  rightClick,
  valve,
} from "@/schematic/editing/testutil";

const CORNER = Schematic.Edge.Segmented.CORNER_ATTRIBUTE;

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("line menu", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })];

    // The ports of a and b sit at (169.5, 118) and (402.6, 318).
    const BENT = pipe("e", ["a", "2"], ["b", "1"], {
      bends: [
        { x: 300, y: 118 },
        { x: 300, y: 318 },
      ],
    });

    const pick = async (name: RegExp): Promise<void> => {
      const item = await screen.findByRole("menuitem", { name, hidden: true });
      await act(async () => {
        fireEvent.click(item);
        await frame();
      });
    };

    it("should make a corner 45° and square again", async () => {
      const s = await renderSchematic(NODES, [BENT], ["e"]);
      const corner = await waitFor(() => query(`[${CORNER}="1"]`));
      await rightClick(center(corner));
      await pick(/Make corner 45°/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toHaveLength(3),
      );
      await rightClick(center(await waitFor(() => query(`[${CORNER}="1"]`))));
      await pick(/Make corner square/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toHaveLength(2),
      );
    });

    it("should make every corner of the selected lines 45°", async () => {
      const s = await renderSchematic(
        [...NODES, valve("c", { x: 500, y: 100 }), valve("d", { x: 800, y: 300 })],
        [
          BENT,
          pipe("f", ["c", "2"], ["d", "1"], {
            bends: [
              { x: 700, y: 118 },
              { x: 700, y: 318 },
            ],
          }),
        ],
        ["e", "f"],
      );
      await rightClick(midpoint("e"));
      await pick(/Make corners 45°/);
      await waitFor(async () =>
        expect(
          (await s.stored()).edges.map((e) => e.config.bends.length).sort(),
        ).toEqual([4, 4]),
      );
      await rightClick(midpoint("e"));
      await pick(/Make corners square/);
      await waitFor(async () =>
        expect(
          (await s.stored()).edges.map((e) => e.config.bends.length).sort(),
        ).toEqual([2, 2]),
      );
    });

    it("should select the symbols and lines joined to a line", async () => {
      await renderSchematic(
        [...NODES, valve("x", { x: 700, y: 100 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      await rightClick(midpoint("e"));
      await pick(/Select connected/);
      const selected = (key: string): boolean =>
        query(`.react-flow__node[data-id="${key}"]`).classList.contains("selected");
      await waitFor(() => expect(selected("a") && selected("b")).toBe(true));
      expect(selected("x")).toBe(false);
    });

    it("should select each symbol of the same kind from a symbol's menu", async () => {
      await renderSchematic(
        [
          ...NODES,
          {
            key: "x",
            position: { x: 700, y: 100 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "ball_valve" },
              orientation: "left",
            },
          },
        ],
        [],
        ["a"],
      );
      await rightClick(center(query('.react-flow__node[data-id="a"]')));
      await pick(/Select same kind/);
      const selected = (key: string): boolean =>
        query(`.react-flow__node[data-id="${key}"]`).classList.contains("selected");
      await waitFor(() => expect(selected("b")).toBe(true));
      expect(selected("x")).toBe(false);
    });

    const pressMenuKey = async (): Promise<void> => {
      const canvas = query(".pluto-diagram__container");
      if (!(canvas instanceof HTMLElement)) throw new Error("no canvas to focus");
      canvas.focus();
      await act(async () => {
        fireEvent.keyDown(canvas, { key: "Shift", code: "ShiftLeft", shiftKey: true });
        fireEvent.keyDown(canvas, { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(canvas, { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(canvas, { key: "Shift", code: "ShiftLeft" });
        await frame();
      });
    };

    it("should open the menu over the selection on Shift+F10", async () => {
      // A symbol far below puts a at the top of the view, so the menu fits under it.
      await renderSchematic([...NODES, valve("c", { x: 400, y: 700 })], [], ["a"]);
      await pressMenuKey();
      const menu = await screen.findByRole("menu", { hidden: true });
      const symbol = query('.react-flow__node[data-id="a"]').getBoundingClientRect();
      const { left, top } = menu.getBoundingClientRect();
      expect(left).toBeGreaterThan(symbol.left);
      expect(left).toBeLessThan(symbol.right);
      expect(top).toBeGreaterThan(symbol.top);
      expect(top).toBeLessThan(symbol.bottom);
    });

    it("should open the menu over a selected straight line on Shift+F10", async () => {
      await renderSchematic(
        [...NODES, valve("c", { x: 400, y: 100 })],
        [pipe("h", ["a", "2"], ["c", "1"])],
        ["h"],
      );
      const [from, to] = pointsOf("h");
      expect(to.y).toBeCloseTo(from.y);
      await pressMenuKey();
      const menu = await screen.findByRole("menu", { hidden: true });
      const { left, top } = menu.getBoundingClientRect();
      expect(left).toBeGreaterThan(from.x);
      expect(left).toBeLessThan(to.x);
      expect(top).toBeCloseTo(from.y, 0);
    });

    it("should route a drawn pipe automatically", async () => {
      const s = await renderSchematic(NODES, [BENT], ["e"]);
      await rightClick(midpoint("e"));
      await pick(/Route automatically/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toEqual([]),
      );
    });

    it("should draw the name of a line and rename it in place", async () => {
      const s = await renderSchematic(NODES, [
        { ...pipe("e", ["a", "2"], ["b", "1"]), name: "LOX feed" },
      ]);
      const label = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.LABEL_ATTRIBUTE}="0"]`),
      );
      fireEvent.doubleClick(label);
      const field = await waitFor(() => query("[contenteditable='true']"));
      if (!(field instanceof HTMLElement)) throw new Error("no label field");
      expect(field.textContent).toBe("LOX feed");
      field.innerText = "LOX main";
      fireEvent.keyDown(field, { key: "Enter" });
      await waitFor(async () => {
        const [edge] = (await s.stored()).edges;
        expect(edge).toMatchObject({
          name: "LOX main",
          config: { label: { text: "" } },
        });
      });
    });

    it("should add a copy of a label where the menu opens, and remove it", async () => {
      const s = await renderSchematic(NODES, [
        pipe("e", ["a", "2"], ["b", "1"], {
          label: {
            text: "Feed",
            hidden: false,
            textStyle: { type: "fixed", size: 12, weight: 400 },
            positions: [],
          },
        }),
      ]);
      await rightClick(midpoint("e"));
      await pick(/Add label here/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.label.positions).toHaveLength(2),
      );
      const copy = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.LABEL_ATTRIBUTE}="1"]`),
      );
      await rightClick(center(copy));
      await pick(/Remove label/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.label.positions).toHaveLength(1),
      );
    });
  });
});
