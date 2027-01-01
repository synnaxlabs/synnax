// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color as clientColor } from "@synnaxlabs/client";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { color, uuid, xy } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { CSS } from "@/css";
import { Schematic } from "@/schematic";
import {
  body,
  boxSelect,
  center,
  client,
  glide,
  junction,
  type NewEdge,
  type NewNode,
  part,
  pinchOut,
  pipe,
  port,
  press,
  query,
  type RenderOptions,
  renderSchematic,
  selectedKeys,
  step,
  STEPS,
  tap,
  valve,
  viewOf,
  zoomOut,
} from "@/schematic/editing/testutil";

/**
 * countDraws counts how often each symbol and each line draws again.
 * @returns a function that gives the draws of each key since its last call.
 */
const countDraws = (): (() => Record<string, number>) => {
  const { Counted, counts, reset } = createRenderCounter();
  const symbol = Schematic.Node.resolveSpec("symbol");
  const line = Schematic.Edge.resolveSpec("pipe");
  const { Node } = symbol;
  const { Edge } = line;
  vi.spyOn(symbol, "Node").mockImplementation((props) => (
    <Counted id={props.nodeKey}>
      <Node {...props} />
    </Counted>
  ));
  vi.spyOn(line, "Edge").mockImplementation((props) => (
    <Counted id={props.edgeKey}>
      <Edge {...props} />
    </Counted>
  ));
  onTestFinished(() => void vi.restoreAllMocks());
  return () => {
    const drawn = Object.fromEntries(counts);
    reset();
    return drawn;
  };
};

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("what draws again", () => {
    const renderCounted = async (options?: RenderOptions, extra: NewNode[] = []) => {
      const drawn = countDraws();
      // A part has no state, so no late answer from the Core draws it again.
      const view = await renderSchematic(
        [
          part("a", { x: 100, y: 100 }),
          part("b", { x: 300, y: 100 }),
          part("c", { x: 100, y: 300 }),
          part("d", { x: 300, y: 300 }),
          ...extra,
        ],
        [pipe("ab", ["a", "2"], ["b", "1"]), pipe("cd", ["c", "2"], ["d", "1"])],
        [],
        options,
      );
      drawn();
      return { ...view, drawn };
    };

    it("should draw only the line of a symbol, once a frame, while a drag moves it", async () => {
      const { drawn } = await renderCounted();
      const from = body("a");
      const started = xy.translate(from, { x: 0, y: -20 });
      const to = xy.translate(from, { x: 0, y: -60 });
      await step("pointerdown", from, 1);
      await glide(from, started, 1);
      drawn();
      await glide(started, to, 1);
      expect(drawn()).toEqual({ ab: STEPS });
      expect(body("a").y).toBeLessThan(started.y);
      await step("pointerup", to, 0);
    });

    it("should draw nothing while the pointer crosses the symbols", async () => {
      const { drawn, hovered } = await renderCounted({ editable: false });
      for (const key of ["a", "b"]) {
        await userEvent.hover(query(`.react-flow__node[data-id="${key}"]`));
        await waitFor(() => expect(hovered()).toBe(key));
      }
      expect(drawn()).toEqual({});
    });

    it("should draw only the symbol that shows a color that changes", async () => {
      const { key } = await client.colors.create({
        name: `render_${uuid.create()}`,
        light: "#CC3333",
      });
      const { drawn } = await renderCounted(undefined, [
        {
          key: "e",
          position: { x: 500, y: 100 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "flame_arrestor" },
            orientation: "left",
            color: { type: "named", key },
          },
        },
      ]);
      const expectPainted = async (shown: string) =>
        await waitFor(() => {
          const shape = query(`.react-flow__node[data-id="e"] [style*="stroke:"]`);
          expect(getComputedStyle(shape).stroke).toBe(shown);
        });
      await expectPainted("rgb(204, 51, 51)");
      drawn();
      await act(
        async () =>
          await client.colors.dispatch(
            key,
            clientColor.set({ path: ["light"], value: color.construct("#3366CC") }),
          ),
      );
      await expectPainted("rgb(51, 102, 204)");
      expect(Object.keys(drawn())).toEqual(["e"]);
    });

    it("should draw only the symbol that a click selects", async () => {
      const { drawn } = await renderCounted();
      await tap(body("a"));
      expect(Object.keys(drawn())).toEqual(["a"]);
    });

    it("should draw only what a new group holds", async () => {
      const { drawn } = await renderCounted();
      await boxSelect("a", "b", ["a", "ab", "b"]);
      drawn();
      await press("g", { ctrlKey: true });
      await waitFor(() => expect(selectedKeys()).toHaveLength(4));
      expect(Object.keys(drawn()).sort()).toEqual(["a", "ab", "b"]);
    });
  });

  describe("work", () => {
    const PAIRS = 10;
    const SIZES = [PAIRS, 2 * PAIRS];

    /** pairs returns count pairs of parts with a pipe in each, in columns of ten. A
     * part has no state, so no late answer from the Core draws it again. */
    const pairs = (count: number): [NewNode[], NewEdge[]] => {
      const at = (i: number): xy.XY => ({
        x: 20 + 480 * Math.floor(i / PAIRS),
        y: 10 + 55 * (i % PAIRS),
      });
      const indexes = Array.from({ length: count }, (_, i) => i);
      return [
        indexes.flatMap((i) => [
          part(`a${i}`, at(i)),
          part(`b${i}`, xy.translate(at(i), { x: 250, y: 0 })),
        ]),
        indexes.map((i) => pipe(`p${i}`, [`a${i}`, "2"], [`b${i}`, "1"])),
      ];
    };

    interface Work {
      /** The symbols and pipes whose elements changed. */
      changed: string[];
      /** How many elements changed, in the drawings of the pipes too. */
      elements: number;
      /** How many times the code read the box of an element. */
      reads: number;
    }

    const workOf = async (act: () => Promise<void>): Promise<Work> => {
      const changed = new Set<string>();
      const elements = new Set<Node>();
      const note = (records: MutationRecord[]): void => {
        for (const { target } of records) {
          elements.add(target);
          const el = target instanceof Element ? target : target.parentElement;
          const part = el?.closest(".react-flow__node, .react-flow__edge");
          const key = part?.getAttribute("data-id");
          if (key != null) changed.add(key);
        }
      };
      const observer = new MutationObserver(note);
      observer.observe(query(".react-flow"), {
        subtree: true,
        childList: true,
        attributes: true,
        characterData: true,
      });
      const spy = vi.spyOn(Element.prototype, "getBoundingClientRect");
      try {
        await act();
        note(observer.takeRecords());
        return {
          changed: [...changed].sort(),
          elements: elements.size,
          reads: spy.mock.calls.length,
        };
      } finally {
        spy.mockRestore();
        observer.disconnect();
      }
    };

    it.each(SIZES)(
      "should change only the symbol that moves and its pipe among %d pairs",
      async (count) => {
        await renderSchematic(...pairs(count));
        const from = body("a4");
        await step("pointerdown", from, 1);
        const { changed, elements, reads } = await workOf(
          async () => await glide(from, xy.translate(from, { x: 32, y: 16 }), 1),
        );
        expect(changed).toEqual(["a4", "p4"]);
        expect(elements).toBeLessThanOrEqual(8);
        // Two for each move, however large the schematic is.
        expect(reads).toBeLessThanOrEqual(16);
        await step("pointerup", xy.translate(from, { x: 32, y: 16 }), 0);
      },
    );

    it.each(SIZES)("should change no symbol to zoom among %d pairs", async (count) => {
      await renderSchematic(...pairs(count));
      const before = viewOf();
      // A pause in a zoom gives each symbol the new zoom. The clock stands still, so a
      // slow machine makes no pause.
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      onTestFinished(() => void vi.useRealTimers());
      const { changed, elements, reads } = await workOf(async () => {
        await pinchOut({ x: 480, y: 580 }, 20);
        await step("pointermove", { x: 481, y: 580 }, 0);
      });
      expect(viewOf()).not.toEqual(before);
      expect(changed).toEqual([]);
      expect(elements).toBeLessThanOrEqual(4);
      expect(reads).toBeLessThanOrEqual(4);
    });
  });

  describe("size on screen", () => {
    const NODES = [
      valve("a", { x: 100, y: 100 }),
      junction("j", { x: 300, y: 118 }),
      valve("b", { x: 500, y: 100 }),
      { key: "l", position: { x: 100, y: 300 }, config: { variant: "line" as const } },
    ];
    const EDGES = [
      pipe("aj", ["a", "2"], ["j", "1"]),
      pipe("jb", ["j", "2"], ["b", "1"]),
    ];

    /** dotOf returns the scale on screen of a port of the node. */
    const dotOf = (node: string): number => {
      const handle = query(`.react-flow__handle[data-nodeid="${node}"]`);
      const { scale } = getComputedStyle(handle, "::after");
      return Number(scale) * new DOMMatrix(viewOf()).a;
    };

    it.each([
      ["tee", [], `.react-flow__node[data-id="j"] .${CSS.B("tee")}`],
      ["selected pipe's end", ["aj"], `.${CSS.BE("diagram-edge", "end")}`],
      ["selected line's end", ["l"], `.${CSS.BE("line", "end")}`],
    ])("should hold for a %s on each step of a zoom", async (_, selected, part) => {
      await renderSchematic(NODES, EDGES, selected);
      const width = (): number => query(part).getBoundingClientRect().width;
      const before = width();
      await zoomOut({ x: 700, y: 450 }, 20);
      expect(width()).toBeCloseTo(before);
      await zoomOut({ x: 700, y: 450 }, 20);
      expect(width()).toBeCloseTo(before);
    });

    it.each([
      ["pipe", 18, '.react-flow__edge[data-id="jb"] .react-flow__edge-interaction'],
      ["drawn line", 16, `.${CSS.BE("line", "hit")}`],
      ["box", 8, `.${CSS.B("box-frame")} rect`],
    ])(
      "should hold for the press band of a %s after a zoom",
      async (_, width, part) => {
        const box: NewNode = {
          key: "x",
          position: { x: 300, y: 300 },
          config: { variant: "box", dimensions: { width: 100, height: 60 } },
        };
        await renderSchematic([...NODES, box], EDGES);
        await zoomOut({ x: 700, y: 450 }, 40);
        const zoom = new DOMMatrix(viewOf()).a;
        expect(zoom).toBeLessThan(0.9);
        await waitFor(() => {
          const band = parseFloat(getComputedStyle(query(part)).strokeWidth);
          expect(band * zoom).toBeCloseTo(width, 1);
        });
      },
    );

    it("should hold for the ports of the symbol under the pointer", async () => {
      await renderSchematic(NODES, EDGES);
      const symbol = query('.react-flow__node[data-id="b"]');
      await userEvent.hover(symbol);
      await zoomOut(center(symbol), 20);
      expect(dotOf("b")).toBeCloseTo(1);
    });

    it("should hold for a snap guide during a drag", async () => {
      await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
        [],
        { snap: { disabled: false, mode: "partner" } },
      );
      const from = body("b");
      const lead = { x: 0, y: 6 };
      const to = xy.translate(from, lead, {
        x: 0,
        y: port("a", "2").y - port("b", "1").y,
      });
      await step("pointerdown", from, 1);
      await step("pointermove", xy.translate(from, lead), 1);
      await glide(xy.translate(from, lead), to, 1);
      await zoomOut({ x: 700, y: 450 }, 20);
      const guide = getComputedStyle(query(".pluto-diagram__snap-guide--x"));
      expect(Number(guide.getPropertyValue("--pluto-diagram-zoom"))).toBeCloseTo(
        new DOMMatrix(viewOf()).a,
      );
      await step("pointerup", to, 0);
    });

    it("should hold for every free port while a person draws a pipe", async () => {
      await renderSchematic(NODES, EDGES);
      const from = port("a", "1");
      const to = xy.translate(from, { x: 0, y: -60 });
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      query(`.${CSS.BM("lines", "connecting")}`);
      await zoomOut(to, 20);
      expect(dotOf("b")).toBeCloseTo(1);
      await step("pointerup", to, 0);
    });
  });
});
