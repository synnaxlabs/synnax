// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { xy } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";
import { page, userEvent, type UserEventClickOptions } from "vitest/browser";

import { Schematic } from "@/schematic";
import {
  frame,
  type NewNode,
  pipe,
  pointsOf,
  query,
  type Rendered,
  renderSchematic,
  selectedKeys,
  toFlow,
  toScreen,
  valve,
} from "@/schematic/editing/testutil";
import type { Diagram } from "@/vis/diagram";

const PART = Schematic.Edge.Segmented.PART_ATTRIBUTE;
const CORNER = Schematic.Edge.Segmented.CORNER_ATTRIBUTE;

const SNAP: Diagram.snap.State = { disabled: false, mode: "handles" };

describe("Schematic editing", () => {
  beforeAll(async () => {
    await page.viewport(1200, 1000);
  });

  describe("arrow keys on a line", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })];

    // The line draws its first and last corners level with the ports.
    const BENDS = [
      { x: 300, y: 118 },
      { x: 300, y: 318 },
    ];
    // Points on each part of the line, clear of its handle.
    const FIRST = { x: 200, y: 118 };
    const MIDDLE = { x: 300, y: 160 };

    /** inCanvas returns where a point of the diagram sits in the canvas element. */
    const inCanvas = (at: xy.XY): xy.XY => {
      const { left, top } = query(".react-flow").getBoundingClientRect();
      return xy.sub(toScreen(at), { x: left, y: top });
    };

    /** clickAt clicks a point of the diagram with the real pointer, so the browser
     * moves the focus. */
    const clickAt = async (
      at: xy.XY,
      options: UserEventClickOptions = {},
    ): Promise<void> => {
      const position = inCanvas(at);
      await userEvent.click(query(".react-flow"), {
        position,
        force: true,
        ...options,
      });
      await act(frame);
    };

    /** dragTo drags with the real pointer from one point of the diagram to another. */
    const dragTo = async (from: xy.XY, to: xy.XY): Promise<void> => {
      const el = query(".react-flow");
      await userEvent.dragAndDrop(el, el, {
        sourcePosition: inCanvas(from),
        targetPosition: inCanvas(to),
        force: true,
      });
      await act(frame);
    };

    /** press types keys with the real keyboard, into whatever holds the focus. */
    const press = async (keys: string): Promise<void> => {
      await userEvent.keyboard(keys);
      await act(frame);
    };

    const render = async (
      bends: xy.XY[] = BENDS,
      snap: Diagram.snap.State = SNAP,
      nodes: NewNode[] = NODES,
    ): Promise<Rendered> => {
      const edge = pipe("e", ["a", "2"], ["b", "1"], { bends });
      const s = await renderSchematic(nodes, [edge], [], { snap });
      await waitFor(() => query('.react-flow__edge[data-id="e"] path'));
      return s;
    };

    const expectBends = async (s: Rendered, bends: xy.XY[]): Promise<void> =>
      await waitFor(async () => {
        const stored = (await s.stored()).edges[0].config.bends;
        expect(stored).toHaveLength(bends.length);
        for (const [i, b] of stored.entries()) {
          expect(b.x).toBeCloseTo(bends[i].x, 1);
          expect(b.y).toBeCloseTo(bends[i].y, 1);
        }
      });

    /** ends returns where the line leaves a and reaches b, in the diagram. */
    const ends = (): [xy.XY, xy.XY] => {
      const points = pointsOf("e");
      return [toFlow(points[0]), toFlow(points[points.length - 1])];
    };

    /** middleAt returns the corners with the middle part at x. */
    const middleAt = (x: number): xy.XY[] => ends().map(({ y }) => ({ x, y }));

    /** steppedAt returns the corners with the first part at y, past a step out of the
     * port of a. */
    const steppedAt = (y: number, x: number = 300): xy.XY[] => {
      const [from, to] = ends();
      const out = from.x + Schematic.Edge.Route.DEFAULT_OPTIONS.stub;
      return [
        { x: out, y: from.y },
        { x: out, y },
        { x, y },
        { x, y: to.y },
      ];
    };

    /** filled returns the handles that draw filled. */
    const filled = (): string[] =>
      [PART, CORNER].flatMap((attribute) =>
        [...document.querySelectorAll(`[${attribute}]`)].flatMap((el) => {
          const shape = el.closest("foreignObject")?.previousElementSibling;
          return shape?.getAttribute("fill") === "var(--pluto-primary-z)"
            ? [`${attribute} ${el.getAttribute(attribute)}`]
            : [];
        }),
      );

    it("should move the part that a click picks to the next grid line", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await waitFor(() => expect(selectedKeys()).toEqual(["e"]));
      expect(filled()).toEqual([`${PART} 1`]);
      await press("{ArrowRight}");
      await expectBends(s, middleAt(306));
      await press("{ArrowLeft}{ArrowLeft}");
      await expectBends(s, middleAt(294));
      expect(filled()).toEqual([`${PART} 1`]);
    });

    it("should move 1 px with Shift", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await press("{Shift>}{ArrowRight}{ArrowRight}{/Shift}");
      await expectBends(s, middleAt(302));
    });

    it("should move 1 px with snapping off, and a grid step with Shift", async () => {
      const s = await render(BENDS, { ...SNAP, disabled: true });
      await clickAt(MIDDLE);
      await press("{ArrowRight}");
      await expectBends(s, middleAt(301));
      await press("{Shift>}{ArrowRight}{/Shift}");
      await expectBends(s, middleAt(307));
    });

    it("should leave a part still on the arrows that run along it", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await press("{ArrowUp}{ArrowDown}{ArrowRight}");
      await expectBends(s, middleAt(306));
    });

    it("should move the part at a handle on a step a stub out", async () => {
      const s = await render();
      await clickAt(FIRST);
      await press("{ArrowDown}");
      await expectBends(s, steppedAt(120));
      expect(filled()).toEqual([`${PART} 2`]);
      await press("{ArrowDown}");
      await expectBends(s, steppedAt(126));
    });

    it("should move a corner on each arrow", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await clickAt(BENDS[0]);
      expect(filled()).toEqual([`${CORNER} 1`]);
      await press("{ArrowRight}");
      await expectBends(s, middleAt(306));
      await press("{ArrowUp}");
      await expectBends(s, steppedAt(114, 306));
    });

    it("should join the part beside it and come apart again", async () => {
      const bends = [
        { x: 240, y: 118 },
        { x: 240, y: 200 },
        { x: 300, y: 200 },
        { x: 300, y: 210 },
        { x: 360, y: 210 },
        { x: 360, y: 318 },
      ];
      const low = (y: number): xy.XY[] => {
        const [from, to] = ends();
        const level = new Map([
          [118, from.y],
          [200, y],
          [318, to.y],
        ]);
        return bends.map((b) => ({ ...b, y: level.get(b.y) ?? b.y }));
      };
      const joined = (): xy.XY[] => low(210).filter(({ x }) => x !== 300);
      const s = await render(bends);
      await clickAt({ x: 255, y: 200 });
      await press("{ArrowDown}");
      await expectBends(s, low(204));
      await press("{ArrowDown}");
      await expectBends(s, joined());
      expect(filled()).toEqual([`${PART} 2`]);
      await press("{ArrowDown}");
      await expectBends(s, low(216));
      await press("{ArrowUp}");
      await expectBends(s, joined());
      await press("{ArrowUp}");
      await expectBends(s, low(204));
    });

    it("should stop a part a stub away from a handle", async () => {
      const s = await render(BENDS.map((b) => ({ ...b, x: 180 })));
      await clickAt({ x: 180, y: 160 });
      await press("{ArrowLeft}");
      await expectBends(s, middleAt(174));
      await press("{ArrowLeft}{ArrowLeft}{ArrowLeft}{ArrowRight}");
      await expectBends(s, middleAt(174));
    });

    it("should go on from a drag of the part", async () => {
      const s = await render();
      await dragTo(MIDDLE, xy.translate(MIDDLE, { x: 33, y: 0 }));
      await waitFor(() => expect(selectedKeys()).toEqual(["e"]));
      expect(filled()).toEqual([`${PART} 1`]);
      let dropped = 0;
      await waitFor(async () => {
        dropped = (await s.stored()).edges[0].config.bends[0].x;
        expect(dropped).toBeGreaterThan(320);
      });
      await press("{Shift>}{ArrowRight}{/Shift}");
      await expectBends(s, middleAt(dropped + 1));
    });

    it("should go on from the stored corners after an undo", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await press("{ArrowRight}");
      await expectBends(s, middleAt(306));
      await act(async () => s.undo());
      await expectBends(s, BENDS);
      await press("{ArrowRight}");
      await expectBends(s, middleAt(306));
    });

    it("should keep a short first part picked past its step out of the port", async () => {
      // The first part is shorter than two stubs, so the step takes its middle.
      const s = await render([
        { x: 180, y: 118 },
        { x: 180, y: 318 },
      ]);
      const from = { x: 173, y: 118 };
      await dragTo(from, xy.translate(from, { x: 0, y: 30 }));
      await waitFor(() => expect(selectedKeys()).toEqual(["e"]));
      expect(filled()).toEqual([`${PART} 2`]);
      const levels = async (): Promise<number[]> =>
        (await s.stored()).edges[0].config.bends.map(({ y }) => Math.round(y));
      await waitFor(async () => expect(await levels()).toHaveLength(4));
      const [port, dropped, , end] = await levels();
      expect(dropped).toBeGreaterThan(port);
      await press("{Shift>}{ArrowDown}{/Shift}");
      await waitFor(async () =>
        expect(await levels()).toEqual([port, dropped + 1, dropped + 1, end]),
      );
      expect(filled()).toEqual([`${PART} 2`]);
    });

    it("should follow a symbol that another person moves between two presses", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await press("{ArrowRight}");
      await expectBends(s, middleAt(306));
      const [, to] = ends();
      const remote = createTestClient();
      await remote.schematics.retrieve(s.key);
      await act(async () => {
        await remote.schematics.dispatch(
          s.key,
          schematic.setNodePosition({ key: "b", position: { x: 400, y: 360 } }),
        );
      });
      await waitFor(() => expect(ends()[1].y).toBeCloseTo(to.y + 60, 1));
      await press("{ArrowRight}");
      await expectBends(s, middleAt(312));
    });

    it("should keep the picked part on a right-click of another part", async () => {
      await render();
      await clickAt(MIDDLE);
      await clickAt(FIRST, { button: "right" });
      expect(filled()).toEqual([`${PART} 1`]);
    });

    it("should move only the symbol once a symbol joins the selection", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await clickAt({ x: 435, y: 318 }, { modifiers: ["Shift"] });
      await waitFor(() => expect(selectedKeys()).toEqual(["b", "e"]));
      await press("{ArrowRight}");
      await waitFor(async () =>
        expect((await s.stored()).nodes[1].position.x).toBeGreaterThan(400),
      );
      await expectBends(s, BENDS);
    });

    it("should move nothing once the line is not selected", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await press("{ArrowRight}");
      await clickAt({ x: 220, y: 260 });
      await waitFor(() => expect(selectedKeys()).toEqual([]));
      await press("{ArrowRight}");
      await expectBends(s, middleAt(306));
    });

    it("should move a selected symbol and not the line picked before it", async () => {
      const s = await render();
      await clickAt(MIDDLE);
      await clickAt({ x: 435, y: 318 });
      await waitFor(() => expect(selectedKeys()).toEqual(["b"]));
      await press("{ArrowRight}");
      await waitFor(async () =>
        expect((await s.stored()).nodes[1].position.x).toBeGreaterThan(400),
      );
      await expectBends(s, BENDS);
    });
  });
});
