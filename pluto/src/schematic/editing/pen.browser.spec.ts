// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Theming } from "@synnaxlabs/lyra/theming";
import { sleep, TimeSpan, uuid, xy } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, beforeAll, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { CSS } from "@/css";
import { Schematic } from "@/schematic";
import {
  body,
  boxSelect,
  center,
  click,
  client,
  drag,
  ends,
  fire,
  FRAME,
  frame,
  glide,
  GROUPED,
  junction,
  midpoint,
  near,
  type NewEdge,
  type NewNode,
  nodesOf,
  part,
  pausedDrag,
  pipe,
  pointsOf,
  port,
  press,
  query,
  type Rendered,
  type RenderOptions,
  renderSchematic,
  selectedKeys,
  step,
  tap,
  toFlow,
  valve,
  zoomOut,
} from "@/schematic/editing/testutil";
import { Tube } from "@/schematic/tube";

/** junctionOf returns the one new junction of a schematic. */
const junctionOf = (nodes: schematic.Node[]): schematic.Node => {
  const junctions = nodes.filter((n) => !["a", "b", "c"].includes(n.key));
  expect(junctions).toHaveLength(1);
  return junctions[0];
};

/**
 * tee returns the ports the pipes of a schematic join to its one new junction, or
 * throws when the pipes do not all meet there.
 */
const tee = (nodes: schematic.Node[], edges: schematic.Edge[]): string[] => {
  const { key } = junctionOf(nodes);
  return edges
    .map((e) => {
      if (e.source.node === key) return `${e.target.node}:${e.target.param}`;
      if (e.target.node === key) return `${e.source.node}:${e.source.param}`;
      throw new Error(`pipe ${e.key} does not meet the junction`);
    })
    .sort();
};

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("pen", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 500, y: 300 })];

    it("should draw a pipe through the bends a person places and finish on a port", async () => {
      const s = await renderSchematic(NODES);
      const from = port("a", "2");
      const bend = xy.translate(from, { x: 150, y: 0 });
      await drag(from, bend);
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () => {
        const { edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        expect(edges[0].config.bends.some((b) => near(b, toFlow(bend)))).toBe(true);
      });
    });

    it("should take back the last bend on Backspace", async () => {
      const s = await renderSchematic(NODES);
      const from = port("a", "2");
      const first = xy.translate(from, { x: 150, y: 0 });
      const second = xy.translate(first, { x: 0, y: 100 });
      await drag(from, first);
      await glide(first, second, 0);
      await click(second);
      await press("Backspace");
      await glide(second, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () => {
        const { edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        expect(edges[0].config.bends.some((b) => near(b, toFlow(first)))).toBe(true);
        expect(edges[0].config.bends.some((b) => near(b, toFlow(second)))).toBe(false);
      });
    });

    it("should cancel the pipe on Escape", async () => {
      const s = await renderSchematic(NODES);
      const from = port("a", "2");
      const bend = xy.translate(from, { x: 150, y: 0 });
      await drag(from, bend);
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).not.toBeNull();
      await press("Escape");
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).toBeNull();
      await click(port("b", "1"));
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect((await s.stored()).edges).toEqual([]);
    });

    it("should leave keys typed into a text field to the field", async () => {
      await renderSchematic(NODES);
      const from = port("a", "2");
      await drag(from, xy.translate(from, { x: 150, y: 0 }));
      const field = document.createElement("input");
      document.body.appendChild(field);
      field.focus();
      const prevented = [" ", "Backspace", "Escape"].map((key) => {
        const e = new KeyboardEvent("keydown", {
          key,
          bubbles: true,
          cancelable: true,
        });
        field.dispatchEvent(e);
        return e.defaultPrevented;
      });
      field.remove();
      expect(prevented).toEqual([false, false, false]);
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).not.toBeNull();
    });

    it("should end the pipe on a press outside the diagram", async () => {
      await renderSchematic(NODES);
      const from = port("a", "2");
      await drag(from, xy.translate(from, { x: 150, y: 0 }));
      const outside = document.createElement("div");
      document.body.appendChild(outside);
      await act(async () => {
        outside.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
        await frame();
      });
      outside.remove();
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).toBeNull();
    });

    it("should end the pipe when the window loses focus", async () => {
      await renderSchematic(NODES);
      const from = port("a", "2");
      await drag(from, xy.translate(from, { x: 150, y: 0 }));
      await act(async () => {
        window.dispatchEvent(new FocusEvent("blur"));
        await frame();
      });
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).toBeNull();
    });

    it("should flip which part of a bend comes first on Space", async () => {
      const draw = async (flip: boolean): Promise<xy.XY[]> => {
        const s = await renderSchematic(NODES);
        const from = port("a", "2");
        const first = xy.translate(from, { x: 100, y: 0 });
        const second = xy.translate(first, { x: 100, y: 120 });
        await drag(from, first);
        await glide(first, second, 0);
        if (flip) await press(" ");
        await click(second);
        await glide(second, port("b", "1"), 0);
        await click(port("b", "1"));
        let bends: xy.XY[] = [];
        await waitFor(async () => {
          const { edges } = await s.stored();
          expect(edges).toHaveLength(1);
          bends = edges[0].config.bends;
        });
        return bends;
      };
      const corner = (flip: boolean): ((b: xy.XY) => boolean) => {
        const first = toFlow(xy.translate(port("a", "2"), { x: 100, y: 0 }));
        const second = xy.translate(first, { x: 100, y: 120 });
        const at = flip ? { x: second.x, y: first.y } : { x: first.x, y: second.y };
        return (b) => near(b, at);
      };
      const down = await draw(false);
      expect(down.some(corner(false))).toBe(true);
      const across = await draw(true);
      expect(across.some(corner(true))).toBe(true);
    });

    describe("drawing a tee between two valves and a flowmeter", () => {
      const nodes: NewNode[] = [
        {
          key: "a",
          position: { x: 120, y: 98 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "ball_valve_pneumatic" },
            orientation: "top",
            mirrored: true,
          },
        },
        {
          key: "b",
          position: { x: 204, y: 156 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "ball_valve_pneumatic" },
            orientation: "left",
          },
        },
        {
          key: "c",
          position: { x: 144.1, y: 226 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "flowmeter_thermal_mass" },
            orientation: "top",
          },
        },
      ];
      const bend = (): xy.XY => ({ x: port("c", "2").x, y: port("b", "1").y });
      const forming = () => document.querySelector(`.${CSS.BM("tee", "forming")}`);

      it.each([
        { elbow: true, reverse: false },
        { elbow: true, reverse: true },
        { elbow: false, reverse: false },
        { elbow: false, reverse: true },
      ])(
        "should connect three distinct sides in one edit (elbow $elbow, reversed $reverse)",
        async ({ elbow, reverse }) => {
          const meter: [string, string] = ["c", "2"];
          const valve: [string, string] = elbow ? ["b", "1"] : ["a", "2"];
          const edge = reverse ? pipe("e", valve, meter) : pipe("e", meter, valve);
          const s = await renderSchematic(nodes, [edge]);
          const from = elbow ? port("a", "2") : port("b", "1");
          const to = bend();
          await step("pointerdown", from, 1);
          if (reverse)
            // The last movement and release can arrive before the next paint.
            await act(async () => {
              fire("pointermove", to, 1);
              fire("pointerup", to, 0);
              await frame();
            });
          else {
            await glide(from, to, 1);
            expect(forming()).not.toBeNull();
            await step("pointerup", to, 0);
          }
          await waitFor(async () => {
            const d = await s.stored();
            expect(tee(d.nodes, d.edges)).toEqual(["a:2", "b:1", "c:2"]);
            const j = junctionOf(d.nodes);
            expect(
              d.edges
                .map((e) => (e.source.node === j.key ? e.source.param : e.target.param))
                .sort(),
            ).toEqual(["2", "3", "4"]);
            for (const e of d.edges) {
              expect(e.config.bends).toEqual([]);
              expect(pointsOf(e.key)).toHaveLength(2);
            }
          });
          await act(async () => {
            s.undo();
            await frame();
          });
          await waitFor(async () =>
            expect((await s.stored()).edges.map((e) => e.key)).toEqual(["e"]),
          );
        },
      );

      it.each([4, 6])(
        "should keep the elbow preview without saving bends for a meter shift of %i",
        async (dx) => {
          const s = await renderSchematic(
            nodes.map((n) =>
              n.key === "c" ? { ...n, position: { x: 144.1 + dx, y: 226 } } : n,
            ),
            [pipe("e", ["c", "2"], ["b", "1"], { strokeWidth: 2 })],
          );
          const from = port("a", "2");
          const to = bend();
          const branch = (): xy.XY[] => {
            const paths = document.querySelectorAll<SVGPathElement>(
              `.${CSS.B("lines")} path[stroke-width="10"]`,
            );
            for (const path of paths) {
              const m = path.getScreenCTM();
              assert(m != null);
              const at = (d: number) => path.getPointAtLength(d).matrixTransform(m);
              if (xy.distance(at(0), from) < 4)
                // The last pixel overlaps the other arm in one of the two draw orders.
                return [0, 0.25, 0.5, 0.75, 0.9].map((t) => at(t * (to.y - from.y)));
            }
            throw new Error("Missing pipe from the upper valve");
          };
          await step("pointerdown", from, 1);
          await glide(from, to, 1);
          expect(forming()).not.toBeNull();
          const preview = branch();
          await step("pointerup", to, 0);
          await waitFor(async () => {
            const { edges } = await s.stored();
            expect(edges).toHaveLength(3);
            const added = edges.find((e) => e.source.node === "a");
            assert(added != null);
            expect(added.config.bends).toEqual([]);
            if (dx === 4) expect(pointsOf(added.key)).toHaveLength(2);
            else expect(pointsOf(added.key).length).toBeGreaterThan(2);
            branch().forEach((p, i) =>
              expect(xy.distance(p, preview[i])).toBeLessThan(0.05),
            );
          });
        },
      );

      it("should keep both walls centered and square after moving the meter", async () => {
        const s = await renderSchematic(nodes, [
          pipe("e", ["c", "2"], ["b", "1"], { strokeWidth: 2 }),
        ]);
        const from = port("a", "2");
        const to = bend();
        await step("pointerdown", from, 1);
        await glide(from, to, 1);
        await step("pointerup", to, 0);
        await waitFor(async () => expect((await s.stored()).edges).toHaveLength(3));
        const start = toFlow(port("c", "2")).x;
        for (const dx of [1, -1, 5, -5, 10, 0]) {
          await act(async () => {
            await client.schematics.dispatch(
              s.key,
              schematic.setNodePosition({
                key: "c",
                position: { x: 144.1 + dx, y: 226 },
              }),
            );
          });
          await waitFor(() => {
            const meter = port("c", "2");
            expect(toFlow(meter).x).toBeCloseTo(start + dx, 1);
            for (const width of [10, 7]) {
              const paths = document.querySelectorAll<SVGPathElement>(
                `.${CSS.B("lines")} path[stroke-width="${width}"]`,
              );
              const aligned = Array.from(paths).some((path) => {
                const m = path.getScreenCTM();
                assert(m != null);
                return [0, path.getTotalLength()].some((d) => {
                  const at = path.getPointAtLength(d).matrixTransform(m);
                  const inside = path
                    .getPointAtLength(d === 0 ? 0.5 : d - 0.5)
                    .matrixTransform(m);
                  return (
                    xy.distance(at, meter) < 9 &&
                    Math.abs(at.x - meter.x) < 0.05 &&
                    Math.abs(at.x - inside.x) < 0.05
                  );
                });
              });
              expect(aligned).toBe(true);
            }
          });
        }
      });

      it("should dismiss a forming tee on Escape before release and allow a new drag", async () => {
        const s = await renderSchematic(nodes, [pipe("e", ["c", "2"], ["b", "1"])]);
        const from = port("a", "2");
        const to = bend();
        await step("pointerdown", from, 1);
        await glide(from, to, 1);
        expect(forming()).not.toBeNull();
        await press("Escape");
        expect(forming()).toBeNull();
        await step("pointermove", xy.translateX(to, 2), 1);
        await step("pointerup", to, 0);
        expect((await s.stored()).edges).toHaveLength(1);
        await drag(from, to);
        await waitFor(async () => expect((await s.stored()).edges).toHaveLength(3));
      });
    });

    it("should join a pipe in a tee where a drawing ends on it", async () => {
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 600, y: 100 }),
          valve("c", { x: 330, y: 300 }, "top"),
        ],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      const from = port("c", "1");
      await drag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
      });
    });

    it("should branch a new pipe out of a pipe on an ⌥-drag", async () => {
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 600, y: 100 }),
          valve("c", { x: 330, y: 300 }, "top"),
        ],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      const from = midpoint("e");
      const bend = xy.translate(from, { x: 0, y: 80 });
      await drag(from, bend, { altKey: true });
      await glide(bend, port("c", "1"), 0);
      await click(port("c", "1"));
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
      });
    });

    it("should keep drawing a pipe when the view zooms", async () => {
      const s = await renderSchematic([
        valve("a", { x: 100, y: 100 }),
        valve("b", { x: 500, y: 300 }),
      ]);
      const from = port("a", "2");
      const bend = xy.translate(from, { x: 150, y: 0 });
      await drag(from, bend);
      await zoomOut(bend);
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>b:1"]),
      );
    });

    describe("in the box around a selection", () => {
      const NODES = [
        valve("a", { x: 100, y: 100 }),
        valve("b", { x: 600, y: 100 }),
        valve("c", { x: 330, y: 300 }, "top"),
      ];
      const E = pipe("e", ["a", "2"], ["b", "1"]);

      it("should branch a new pipe out of a pipe on an ⌥-drag", async () => {
        const s = await renderSchematic(NODES, [E]);
        await boxSelect("a", "b", ["a", "b", "e"]);
        const from = midpoint("e");
        const bend = xy.translate(from, { x: 0, y: 80 });
        await drag(from, bend, { altKey: true });
        await glide(bend, port("c", "1"), 0);
        await click(port("c", "1"));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
      });

      it("should select a pipe on an ⌥-press that stays still", async () => {
        await renderSchematic(NODES, [E]);
        await boxSelect("a", "b", ["a", "b", "e"]);
        await tap(midpoint("e"), { altKey: true });
        expect(selectedKeys()).toEqual(["e"]);
      });

      it("should branch a pipe that lies over a group box on an ⌥-drag", async () => {
        const s = await renderSchematic(
          [...GROUPED, valve("c", { x: 600, y: 300 }, "top")],
          [E],
        );
        await boxSelect("a", "d", ["a", "b", "d", "e", "g"]);
        const from = midpoint("e");
        const bend = xy.translate(from, { x: 0, y: 80 });
        await drag(from, bend, { altKey: true });
        await glide(bend, port("c", "1"), 0);
        await click(port("c", "1"));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          const rest = nodes.filter((n) => n.key !== "g" && n.key !== "d");
          expect(tee(rest, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
      });

      it("should branch a pipe that lies inside a frame on an ⌥-drag", async () => {
        const s = await renderSchematic([FRAME, ...NODES], [E]);
        await boxSelect("a", "b", ["a", "b", "e", "f"]);
        const from = midpoint("e");
        const bend = xy.translate(from, { x: 0, y: 80 });
        await drag(from, bend, { altKey: true });
        await glide(bend, port("c", "1"), 0);
        await click(port("c", "1"));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          const rest = nodes.filter((n) => n.key !== "f");
          expect(tee(rest, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
      });
    });

    it("should never join a branch to the pipe it leaves", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 600, y: 100 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      const from = midpoint("e");
      const bend = xy.translate(from, { x: 0, y: 80 });
      await drag(from, bend, { altKey: true });
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await press("Escape");
      await sleep.sleep(TimeSpan.milliseconds(300));
      const { nodes, edges } = await s.stored();
      expect(nodes.map((n) => n.key).sort()).toEqual(["a", "b"]);
      expect(ends(edges)).toEqual(["a:2>b:1"]);
    });

    it("should mark a line invalid only where it crosses a symbol lines route around", async () => {
      await renderSchematic([
        valve("a", { x: 100, y: 100 }),
        junction("j", { x: 260, y: 118 }),
        valve("m", { x: 400, y: 100 }),
      ]);
      const LINE = `.${CSS.B("lines")} path[stroke]`;
      const ERROR = `.${CSS.B("lines")} path[stroke="var(--pluto-error-z)"]`;
      const from = port("a", "2");
      const past = xy.translate(from, { x: 160, y: 0 });
      await step("pointerdown", from, 1);
      await glide(from, past, 1);
      expect(document.querySelector(LINE)).not.toBeNull();
      expect(document.querySelector(ERROR)).toBeNull();
      await glide(past, xy.translate(from, { x: 360, y: 0 }), 1);
      await waitFor(() => expect(document.querySelector(ERROR)).not.toBeNull());
    });

    it("should mark a line invalid where it runs through a line part", async () => {
      await renderSchematic([
        valve("a", { x: 100, y: 100 }),
        part("f", { x: 300, y: 90 }),
      ]);
      const ERROR = `.${CSS.B("lines")} path[stroke="var(--pluto-error-z)"]`;
      const from = port("a", "2");
      const short = xy.translate(from, { x: 60, y: 0 });
      await step("pointerdown", from, 1);
      await glide(from, short, 1);
      expect(document.querySelector(ERROR)).toBeNull();
      await glide(short, xy.translate(from, { x: 360, y: 0 }), 1);
      await waitFor(() => expect(document.querySelector(ERROR)).not.toBeNull());
    });

    it("should set the end grip of a pipe back out of a line part it runs under", async () => {
      await renderSchematic(
        [valve("a", { x: 100, y: 100 }), part("f", { x: 300, y: 90 })],
        [pipe("e", ["a", "2"], ["f", "1"], { strokeWidth: 4 })],
        ["e"],
      );
      const grip = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.END_ATTRIBUTE}="target"]`),
      );
      // The pipe ends at the part's handle, and its grip sits on the pipe outside the
      // part, even where the part draws past its node for a wide pipe.
      const end = pointsOf("e").at(-1)!;
      expect(xy.distance(end, port("f", "1"))).toBeLessThan(3);
      const drawn = query(`.react-flow__node[data-id="f"] svg`).getBoundingClientRect();
      const at = center(grip);
      expect(at.x).toBeLessThan(drawn.left);
      expect(Math.abs(at.y - end.y)).toBeLessThan(1);
    });

    const MOVED = [
      valve("a", { x: 100, y: 100 }),
      valve("b", { x: 500, y: 100 }),
      valve("c", { x: 500, y: 300 }),
    ];

    it("should move the end of a pipe from the port that holds it", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      await drag(port("b", "1"), port("c", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1"]),
      );
    });

    it("should start no box selection on an ⌥-drag from a port in use", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const from = port("b", "1");
      const to = port("c", "1");
      const keys = { altKey: true };
      fireEvent.keyDown(document, { key: "Alt", code: "AltLeft" });
      await step("pointerdown", from, 1, keys);
      // The first move is too short for the pen to take.
      await step("pointermove", xy.translate(from, { x: 2, y: 2 }), 1, keys);
      await glide(from, to, 1, keys);
      await step("pointerup", to, 0, keys);
      fireEvent.keyUp(document, { key: "Alt", code: "AltLeft" });
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1"]),
      );
      expect(document.querySelector(".react-flow__selection")).toBeNull();
    });

    it("should move the end of a selected pipe from its grip", async () => {
      const s = await renderSchematic(
        MOVED,
        [pipe("e", ["a", "2"], ["b", "1"])],
        ["e"],
      );
      const grip = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.END_ATTRIBUTE}="target"]`),
      );
      await drag(center(grip), port("c", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1"]),
      );
    });

    it("should slide the part of a pipe a plain drag starts on, and select it", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const from = midpoint("e");
      const to = xy.translate(from, { x: 0, y: 60 });
      await drag(from, to);
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes).toHaveLength(3);
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        const y = toFlow(to).y;
        expect(edges[0].config.bends.some((b) => Math.abs(b.y - y) < 1)).toBe(true);
      });
      expect(query(`.react-flow__edge[data-id="e"]`).classList).toContain("selected");
    });

    it("should take back a part slide with a pause in one undo step", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const before = (await s.stored()).edges[0].config.bends;
      const from = midpoint("e");
      const to = xy.translate(from, { x: 0, y: 60 });
      await pausedDrag(from, to);
      await waitFor(async () => {
        const y = toFlow(to).y;
        const { edges } = await s.stored();
        expect(edges[0].config.bends.some((b) => Math.abs(b.y - y) < 1)).toBe(true);
      });
      s.undo();
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toEqual(before),
      );
    });

    it("should join a pipe dropped on a port in use through a new tee 24 out", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const from = port("c", "1");
      const to = port("b", "1");
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      expect(document.querySelector(`.${CSS.BM("tee", "forming")}`)).not.toBeNull();
      await step("pointerup", to, 0);
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
        const center = xy.translate(junctionOf(nodes).position, { x: 16, y: 16 });
        expect(Math.abs(xy.distance(center, toFlow(to)) - 24)).toBeLessThan(2);
      });
    });

    describe("where two handles of a symbol meet", () => {
      // b draws a valve with a third handle at the point of handle 1, and by default
      // the pipe e leaves b from handle 1. Handle 3 draws over handle 1, so a pointer
      // there hits handle 3.
      const renderTwin = async (
        edges: NewEdge[] = [pipe("e", ["b", "1"], ["a", "2"])],
        options: RenderOptions = {},
      ): Promise<Rendered> => {
        const data = Schematic.Node.BUILTINS.get("valve");
        const inlet = data?.handles.find((h) => h.key === "1");
        if (data == null || inlet == null) throw new Error("no built-in valve");
        const symbol = await client.schematics.symbols.create({
          name: `twin_${uuid.create()}`,
          data: { ...data, handles: [...data.handles, { ...inlet, key: "3" }] },
        });
        const twin: NewNode = {
          key: "b",
          position: { x: 500, y: 100 },
          config: {
            variant: "symbol",
            spec: { type: "custom", key: symbol.key },
            orientation: "left",
          },
        };
        return await renderSchematic(
          [valve("a", { x: 100, y: 100 }), twin, valve("c", { x: 500, y: 300 })],
          edges,
          [],
          options,
        );
      };

      /** renderStacked renders a stored pipe on each handle at the point for a viewer,
       * then turns on edit mode and waits for the tee. */
      const renderStacked = async (): Promise<Rendered> => {
        const s = await renderTwin(
          [pipe("e", ["b", "1"], ["a", "2"]), pipe("f", ["b", "3"], ["c", "1"])],
          { editable: false },
        );
        s.edit();
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
        return s;
      };

      /** lit returns whether a port lights as a free target while a line is drawn. */
      const lit = (node: string, param: string): boolean =>
        query(".react-flow").classList.contains(CSS.BM("lines", "connecting")) &&
        !query(
          `.react-flow__handle[data-nodeid="${node}"][data-handleid="${param}"]`,
        ).classList.contains(CSS.BM("handle", "occupied"));

      it("should join a pipe dropped there through a new tee 24 out, and not light the point", async () => {
        const s = await renderTwin();
        const from = port("c", "1");
        const to = port("b", "3");
        await step("pointerdown", from, 1);
        await glide(from, to, 1);
        expect(lit("a", "1")).toBe(true);
        expect(lit("b", "1")).toBe(false);
        expect(lit("b", "3")).toBe(false);
        expect(document.querySelector(`.${CSS.BM("tee", "forming")}`)).not.toBeNull();
        await step("pointerup", to, 0);
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
          const center = xy.translate(junctionOf(nodes).position, { x: 16, y: 16 });
          expect(Math.abs(xy.distance(center, toFlow(to)) - 24)).toBeLessThan(2);
        });
      });

      it("should finish a drawn pipe there in a tee", async () => {
        const s = await renderTwin();
        const from = port("c", "1");
        const bend = xy.translate(from, { x: -150, y: 0 });
        await drag(from, bend);
        await glide(bend, port("b", "3"), 0);
        await click(port("b", "3"));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
      });

      it("should move the end of the pipe that holds the point", async () => {
        const s = await renderTwin();
        await drag(port("b", "3"), port("c", "1"));
        await waitFor(async () =>
          expect(ends((await s.stored()).edges)).toEqual(["c:1>a:2"]),
        );
      });

      it("should put a tee where stored pipes end on both handles once a person edits", async () => {
        await renderStacked();
      });

      it("should move the end of the pipe a converted point keeps", async () => {
        const s = await renderStacked();
        await drag(port("b", "3"), port("a", "1"));
        await waitFor(async () => {
          const { edges } = await s.stored();
          const handles = edges.flatMap((e) => [e.source, e.target]);
          expect(handles).toContainEqual({ node: "a", param: "1" });
          expect(handles.filter((h) => h.node === "b")).toEqual([]);
        });
      });
    });

    it("should pull an end through the corners its line shows, not the stored ones", async () => {
      // b moved alone 30 down from where the corners were drawn, so its line slides the
      // 45° part: it shows one 130 long and 130 down, where the stored one is 100.
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 500, y: 230 }),
          valve("c", { x: 100, y: 0 }),
        ],
        [
          pipe("e", ["a", "2"], ["b", "1"], {
            bends: [
              { x: 300, y: 118 },
              { x: 400, y: 218 },
            ],
          }),
        ],
      );
      await drag(port("a", "2"), port("c", "2"));
      await waitFor(async () => {
        const { edges } = await s.stored();
        expect(ends(edges)).toEqual(["c:2>b:1"]);
        const { bends } = edges[0].config;
        const slid = bends.findIndex(
          (b, i) =>
            i + 1 < bends.length && near(xy.sub(bends[i + 1], b), { x: 130, y: 130 }),
        );
        expect(slid).toBeGreaterThanOrEqual(0);
        expect(bends.some((b) => near(b, { x: 300, y: bends[slid].y }))).toBe(false);
      });
    });

    it("should put a pulled end back when let go on empty canvas", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const before = pointsOf("e");
      await drag(port("b", "1"), { x: 300, y: 450 });
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).toBeNull();
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(ends((await s.stored()).edges)).toEqual(["a:2>b:1"]);
      expect(pointsOf("e")).toEqual(before);
    });

    it("should hide a tee that a pulled end leaves, and heal it on release", async () => {
      const s = await renderSchematic(
        [
          ...MOVED,
          valve("d", { x: 330, y: 400 }, "top"),
          junction("j", { x: 350, y: 300 }),
        ],
        [
          pipe("aj", ["a", "2"], ["j", "1"]),
          pipe("jb", ["j", "2"], ["b", "1"]),
          pipe("jc", ["j", "3"], ["c", "1"]),
        ],
        ["jc"],
      );
      const grip = center(
        await waitFor(() =>
          query(`[${Schematic.Edge.Segmented.END_ATTRIBUTE}="source"]`),
        ),
      );
      const to = port("d", "1");
      await step("pointerdown", grip, 1);
      await glide(grip, to, 1);
      expect(query(`.react-flow__node[data-id="j"] .pluto-tee`).classList).toContain(
        CSS.BM("tee", "heals"),
      );
      await step("pointerup", to, 0);
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.map((n) => n.key).sort()).toEqual(["a", "b", "c", "d"]);
        expect(ends(edges)).toEqual(["a:2>b:1", "d:1>c:1"]);
      });
    });

    it("should never turn another line at a tee while an end is pulled", async () => {
      // Both pipes hook back over the tee at (350, 300). p1 turns to the top first, so
      // p2 turns to the left.
      await renderSchematic(
        [
          valve("c", { x: 500, y: 182 }),
          valve("d", { x: 100, y: 100 }),
          junction("j", { x: 350, y: 300 }),
        ],
        [
          pipe("p1", ["j", "3"], ["c", "1"], { bends: [{ x: 350, y: 200 }] }),
          pipe("p2", ["j", "2"], ["d", "2"], {
            bends: [
              { x: 330, y: 180 },
              { x: 250, y: 180 },
              { x: 250, y: 118 },
            ],
          }),
        ],
      );
      const before = pointsOf("p2");
      expect(before[1].x).toBeLessThan(before[0].x - 1);
      const from = port("c", "1");
      const to = { x: 700, y: 500 };
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      expect(pointsOf("p2")).toEqual(before);
      await step("pointerup", to, 0);
    });

    it("should take a press within 9 screen pixels of a pipe", async () => {
      await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const zone = query(
        `.react-flow__edge[data-id="e"] .react-flow__edge-interaction`,
      );
      expect(getComputedStyle(zone).strokeWidth).toBe("18px");
    });
  });

  describe("splice", () => {
    const LINE = [valve("a", { x: 100, y: 100 }), valve("b", { x: 600, y: 100 })];
    const E = pipe("e", ["a", "2"], ["b", "1"]);

    it("should run a pipe through a symbol dragged onto it, and undo both in one step", async () => {
      const s = await renderSchematic([...LINE, valve("c", { x: 330, y: 300 })], [E]);
      const from = body("c");
      await drag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1", "c:2>b:1"]),
      );
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        expect(nodes.find((n) => n.key === "c")?.position).toEqual({ x: 330, y: 300 });
      });
    });

    it("should run a pipe through a symbol box-selected alone and dragged onto it", async () => {
      const s = await renderSchematic([...LINE, valve("c", { x: 330, y: 300 })], [E]);
      await boxSelect("c");
      const from = body("c");
      await drag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1", "c:2>b:1"]),
      );
    });

    it("should take back a drag onto a pipe with a pause in one undo step", async () => {
      const s = await renderSchematic([...LINE, valve("c", { x: 330, y: 300 })], [E]);
      const from = body("c");
      await pausedDrag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1", "c:2>b:1"]),
      );
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        expect(nodes.find((n) => n.key === "c")?.position).toEqual({ x: 330, y: 300 });
      });
    });

    it("should take back a symbol dropped onto a pipe in one undo step", async () => {
      const s = await renderSchematic(LINE, [E]);
      const config = {
        variant: "symbol",
        spec: { type: "builtin", name: "valve" },
        orientation: "left",
      } as const;
      await s.haul([Schematic.createHaulItem({ key: "c", config })], midpoint("e"));
      await waitFor(async () => expect((await s.stored()).edges).toHaveLength(2));
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.map((n) => n.key)).toEqual(["a", "b"]);
        expect(ends(edges)).toEqual(["a:2>b:1"]);
      });
    });

    it("should turn a symbol to run along the pipe it lands on", async () => {
      const s = await renderSchematic(
        [...LINE, valve("c", { x: 330, y: 300 }, "top")],
        [E],
      );
      const from = body("c");
      await drag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(edges).toHaveLength(2);
        expect(nodes.find((n) => n.key === "c")?.config).toMatchObject({
          orientation: "left",
        });
      });
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        const c = nodes.find((n) => n.key === "c");
        expect(c?.config).toMatchObject({ orientation: "top" });
        expect(c?.position).toEqual({ x: 330, y: 300 });
      });
    });
  });

  describe("junction", () => {
    const NODES = [
      valve("a", { x: 100, y: 100 }),
      valve("b", { x: 500, y: 100 }),
      valve("c", { x: 100, y: 300 }),
      valve("d", { x: 500, y: 300 }),
      junction("j", { x: 300, y: 118 }),
    ];
    const EDGES = [
      pipe("aj", ["a", "2"], ["j", "1"]),
      pipe("jb", ["j", "2"], ["b", "1"]),
      pipe("cd", ["c", "2"], ["d", "1"]),
    ];

    const bores = () =>
      document.querySelectorAll(
        `.${CSS.B("lines")} .${CSS.BE("lines", "core")}[stroke-width]`,
      );

    it.each([
      ["t_junction", 3],
      ["cross_junction", 4],
      ["block_tee", 4],
      ["olet_tee", 3],
    ] as const)(
      "should draw a loose %s with open pipe arms after a drop",
      async (listed, arms) => {
        const s = await renderSchematic([], [], [], {
          listed,
          theme: Theming.SYNNAX_DARK,
        });
        await s.haul(
          [
            Schematic.createHaulItem({
              key: "tee",
              config: { variant: "symbol", spec: { type: "builtin", name: listed } },
            }),
          ],
          center(query(".react-flow")),
        );
        const [tee] = await nodesOf(s, 1);
        await waitFor(() => expect(bores()).toHaveLength(arms));
        expect(port(tee.key, "1").y).toBeCloseTo(body(tee.key).y);
        expect(port(tee.key, "3").x).toBeCloseTo(body(tee.key).x);
        for (const path of bores())
          expect(Number(path.getAttribute("stroke-width"))).toBe(
            Tube.DEFAULT_WIDTH - 2 * Tube.WALL,
          );
        const from = xy.translate(body(tee.key), { x: -12, y: 0 });
        await drag(from, xy.translate(from, { x: 40, y: 0 }));
        await waitFor(async () =>
          expect((await s.stored()).nodes[0].position.x).toBeGreaterThan(
            tee.position.x,
          ),
        );
      },
    );

    it.each([
      ["t_junction", 3, 3],
      ["cross_junction", 4, 1],
      ["block_tee", 4, 4],
      ["olet_tee", 3, 3],
    ] as const)(
      "should update the arms of a placed %s on joining a pipe and undoing it",
      async (listed, loose, joined) => {
        const s = await renderSchematic([], [], [], {
          listed,
          theme: Theming.SYNNAX_LIGHT,
        });
        await s.add();
        const [tee] = await nodesOf(s, 1);
        await waitFor(() => expect(bores()).toHaveLength(loose));
        await s.haul(
          [
            Schematic.createHaulItem({
              key: "a",
              config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
            }),
          ],
          xy.translate(body(tee.key), { x: 180, y: 50 }),
        );
        await nodesOf(s, 2);
        await drag(port("a", "1"), port(tee.key, "2"));
        await waitFor(async () => {
          const { edges } = await s.stored();
          expect(edges).toHaveLength(1);
          expect(edges[0].target.node).toBe(tee.key);
          expect(bores()).toHaveLength(joined);
        });
        s.undo();
        await waitFor(async () => {
          expect((await s.stored()).edges).toHaveLength(0);
          expect(bores()).toHaveLength(loose);
        });
      },
    );

    it.each([1, 2])(
      "should leave a cross with %i lines to its pipes",
      async (count) => {
        await renderSchematic(NODES, EDGES.slice(0, count));
        expect(bores()).toHaveLength(count);
      },
    );

    it.each([
      [2, 4],
      [3, 3],
    ])("should draw a block tee with %i pipes as %i arms", async (count, arms) => {
      await renderSchematic(
        [...NODES.slice(0, 3), junction("j", { x: 300, y: 118 }, "block_tee")],
        [...EDGES.slice(0, 2), pipe("jc", ["j", "3"], ["c", "2"])].slice(0, count),
      );
      expect(bores()).toHaveLength(arms);
    });

    it("should size a junction's box to the junction, so its lines meet at its center", async () => {
      await renderSchematic(NODES, EDGES);
      const { width, height } = query(
        `.react-flow__node[data-id="j"]`,
      ).getBoundingClientRect();
      expect(width).toBeCloseTo(Schematic.Node.JUNCTION_SIZE);
      expect(height).toBeCloseTo(Schematic.Node.JUNCTION_SIZE);
      expect(xy.distance(toFlow(body("j")), { x: 300, y: 118 })).toBeLessThan(0.5);
    });

    const FOLLOWS = CSS.BEM("diagram-edge", "band", "follows");
    const tinted = (): string[] =>
      ["aj", "jb", "cd"].filter((e) =>
        query(
          `.react-flow__edge[data-id="${e}"] .${CSS.BE("diagram-edge", "band")}`,
        ).classList.contains(FOLLOWS),
      );
    const grip = (): Element =>
      query(`.react-flow__node[data-id="j"] .${CSS.B("tee")}`);

    it("should tint the lines that follow a tee under the pointer", async () => {
      await renderSchematic(NODES, EDGES);
      act(() => {
        fireEvent.pointerOver(grip());
      });
      expect(tinted()).toEqual(["aj", "jb"]);
      act(() => {
        fireEvent.pointerOut(grip());
      });
      expect(tinted()).toEqual([]);
    });

    it("should drop the tint of a tee that goes away under the pointer", async () => {
      const s = await renderSchematic(NODES, EDGES, ["j"]);
      act(() => {
        fireEvent.pointerOver(grip());
      });
      expect(tinted()).toEqual(["aj", "jb"]);
      fireEvent.contextMenu(query('.react-flow__node[data-id="j"]'));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      );
      await waitFor(async () =>
        expect((await s.stored()).nodes.map((n) => n.key)).not.toContain("j"),
      );
      s.undo();
      await waitFor(() => {
        grip();
        query('.react-flow__edge[data-id="jb"]');
      });
      await act(async () => await frame());
      expect(tinted()).toEqual([]);
    });

    it("should show every tee while a line is drawn", async () => {
      await renderSchematic(NODES, EDGES);
      const SHOWN = CSS.BM("tee", "shown");
      expect(grip().classList).not.toContain(SHOWN);
      const from = port("c", "1");
      await drag(from, xy.translate(from, { x: -60, y: 100 }));
      expect(grip().classList).toContain(SHOWN);
      await press("Escape");
      expect(grip().classList).not.toContain(SHOWN);
    });
  });
});
