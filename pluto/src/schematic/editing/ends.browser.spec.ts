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
import { box, type color, xy } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { CSS } from "@/css";
import {
  agitator,
  client,
  frame,
  junction,
  type NewNode,
  pipe,
  pixels,
  pointsOf,
  port,
  query,
  renderSchematic,
  valve,
  viewOf,
} from "@/schematic/editing/testutil";
import { srgb } from "@/schematic/testutil";

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("pipe ends", () => {
    it("should join a regulator straight to a nearby check valve inside their frames", async () => {
      const vertical = (name: string, y: number): NewNode => ({
        key: name,
        position: { x: 74, y },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name },
          orientation: "bottom",
        },
      });
      await renderSchematic(
        [vertical("regulator", 15.1), vertical("check_valve", 70.1)],
        [pipe("short", ["regulator", "2"], ["check_valve", "1"])],
      );
      const points = pointsOf("short");
      expect(points).toHaveLength(2);
      expect(Math.abs(points[0].x - points[1].x)).toBeLessThan(0.5);
      expect(points[0].y).toBeLessThan(points[1].y);
    });

    /** Piece is one subpath of a path that pipes draw over every line, measured on the
     * screen and in the units of the diagram. */
    interface Piece {
      screen: DOMRect;
      box: DOMRect;
    }

    /** passes returns the passes that the lines draw in, in paint order. */
    const passes = (): Element[] => [
      ...document.querySelectorAll(`.${CSS.B("lines")} > g:nth-of-type(2) > g`),
    ];

    /** measure returns each subpath of paths. A pipe joins the shapes of both its ends
     * into one path of each paint, so each subpath is measured on its own. */
    const measure = (paths: SVGPathElement[]): Piece[] =>
      paths.flatMap((path) =>
        (path.getAttribute("d") ?? "")
          .split(/(?=M)/)
          .filter((d) => d !== "")
          .map((d) => {
            const probe = path.cloneNode() as SVGPathElement;
            probe.setAttribute("d", d);
            path.after(probe);
            const piece = {
              screen: probe.getBoundingClientRect(),
              box: probe.getBBox(),
            };
            probe.remove();
            return piece;
          }),
      );

    /** pieces returns each subpath of the paths that pipes draw over every line where
     * they meet symbols: the seams in the ground when ground is true, and the rings in
     * the pipe's color when it is not. */
    const pieces = (ground: boolean): Piece[] => {
      const over = passes().at(-1);
      if (over == null) return [];
      const seam = CSS.BE("lines", "ground");
      const sel = ground ? `path.${seam}` : `path:not(.${seam})`;
      return measure([...over.querySelectorAll<SVGPathElement>(sel)]);
    };

    /** looks returns each look that pipes draw where they meet symbols, as the box on
     * the screen that holds it. A look fills paths in the third pass, beside the
     * stroked walls of the pipes, or in the pass over every line. The subpaths of one
     * look touch, and the looks at the two ends of a pipe stand apart. */
    const looks = (): box.Box[] => {
      const all = passes();
      const paths = [
        ...(all[2]?.querySelectorAll<SVGPathElement>("path:not([stroke-width])") ?? []),
        ...(all.at(-1)?.querySelectorAll<SVGPathElement>("path") ?? []),
      ];
      const touches = (a: box.Box, b: box.Box): boolean =>
        box.left(a) <= box.right(b) &&
        box.left(b) <= box.right(a) &&
        box.top(a) <= box.bottom(b) &&
        box.top(b) <= box.bottom(a);
      let found: box.Box[] = [];
      for (const { screen } of measure(paths)) {
        const piece = box.construct(screen);
        const near = found.filter((f) => touches(f, piece));
        found = [
          ...found.filter((f) => !near.includes(f)),
          box.bound([piece, ...near]),
        ];
      }
      return found;
    };

    /** flanges returns the flanges that pipes draw where they meet symbols, as the seam
     * that each flange holds. */
    const flanges = (): Piece[] => pieces(true);
    const setEnds = async (key: string, value: schematic.Ends): Promise<void> =>
      await act(async () => {
        await client.schematics.dispatch(key, schematic.set({ path: ["ends"], value }));
      });

    it("should draw the schematic's ends where a pipe meets a symbol, and redraw them when they change", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 100 })],
        [pipe("ab", ["a", "2"], ["b", "1"])],
      );
      expect(flanges()).toHaveLength(0);
      await setEnds(s.key, "flanged");
      await waitFor(() => expect(flanges()).toHaveLength(2));
      await setEnds(s.key, "plain");
      await waitFor(() => expect(flanges()).toHaveLength(0));
    });

    // A tank draws its own flange, and a pipe draws any other look from where that
    // flange would stand: 2.5 px past the end of the nozzle's fillets.
    const half = { x: 50, y: 50 };
    const ROUND = {
      topLeft: half,
      topRight: half,
      bottomLeft: half,
      bottomRight: half,
    };
    const tank = (
      key: string,
      position: xy.XY,
      config: Partial<schematic.TankNodeConfig> = {},
    ): NewNode => ({ key, position, config: { variant: "tank", ...config } });
    const PLACED: Record<string, schematic.Nozzle> = {
      q: { edge: "right", at: 0.3, blind: false },
    };
    describe.each([
      { name: "the flat side of a tank", round: false, port: "8", up: false },
      { name: "the head of a tank", round: false, port: "2", up: true },
      { name: "the head of a round tank", round: true, port: "2", up: true },
      {
        name: "a nozzle placed off the default points",
        round: false,
        port: "q",
        up: false,
        nozzles: PLACED,
      },
    ])("at $name", ({ round, port, up, nozzles }) => {
      it.each([
        "welded",
        "socket_weld",
        "tri_clamp",
        "grooved",
        "compression",
      ] as const)(
        "should draw %s from where the tank's flange would stand",
        async (ends) => {
          await renderSchematic(
            [
              tank(
                "a",
                { x: 100, y: 300 },
                {
                  ends,
                  ...(round ? { borderRadius: ROUND } : {}),
                  ...(nozzles == null ? {} : { nozzles }),
                },
              ),
              tank("b", up ? { x: 100, y: -100 } : { x: 500, y: 300 }),
            ],
            [pipe("p", ["a", port], ["b", up ? "4" : "7"])],
          );
          await waitFor(() => {
            const fillets = query(
              `.react-flow__node[data-id="a"] .pluto-nozzle__fillets`,
            ).getBoundingClientRect();
            const drawn = looks();
            expect(drawn).toHaveLength(1);
            const [look] = drawn;
            const gap = up
              ? fillets.top - box.bottom(look)
              : box.left(look) - fillets.right;
            expect(gap).toBeCloseTo(2.5, 0);
          });
        },
      );
    });

    it("should draw a nozzle's own look over the tank's", async () => {
      await renderSchematic(
        [
          tank(
            "a",
            { x: 100, y: 100 },
            {
              ends: "flanged",
              nozzles: { q: { edge: "right", at: 0.5, blind: false, ends: "welded" } },
            },
          ),
          tank("b", { x: 500, y: 100 }),
        ],
        [pipe("p", ["a", "q"], ["b", "7"])],
      );
      await waitFor(() => expect(looks()).toHaveLength(1));
    });

    it("should draw no pipe look at a nozzle whose own ends are flanged", async () => {
      await renderSchematic(
        [
          tank(
            "a",
            { x: 100, y: 100 },
            {
              ends: "welded",
              nozzles: { q: { edge: "right", at: 0.5, blind: false, ends: "flanged" } },
            },
          ),
          tank("b", { x: 500, y: 100 }),
        ],
        [pipe("p", ["a", "q"], ["b", "7"])],
      );
      await waitFor(() => {
        expect(
          document.querySelector(`.react-flow__node[data-id="a"] .pluto-nozzle__ring`),
        ).not.toBeNull();
        // The pipe's walls show that it drew, looks and all.
        expect(passes()[2]?.querySelector("path[stroke-width]")).not.toBeNull();
      });
      expect(looks()).toHaveLength(0);
    });

    it("should draw no pipe look at a flanged tank, which draws its own flange", async () => {
      await renderSchematic(
        [
          tank("a", { x: 100, y: 100 }, { ends: "flanged" }),
          tank("b", { x: 500, y: 100 }),
        ],
        [pipe("p", ["a", "8"], ["b", "7"])],
      );
      await waitFor(() =>
        expect(
          document.querySelector(`.react-flow__node[data-id="a"] .pluto-nozzle__ring`),
        ).not.toBeNull(),
      );
      expect(flanges()).toHaveLength(0);
    });

    it("should take a symbol's own ends over the schematic's", async () => {
      const s = await renderSchematic(
        [
          {
            key: "a",
            position: { x: 100, y: 100 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "valve" },
              orientation: "left",
              ends: "plain",
            },
          },
          valve("b", { x: 400, y: 100 }),
        ],
        [pipe("ab", ["a", "2"], ["b", "1"])],
      );
      await setEnds(s.key, "flanged");
      await waitFor(() => expect(flanges()).toHaveLength(1));
    });

    it.each([
      ["heat_exchanger_plate", "1", 1],
      ["cryopump", "1", 1],
      ["cryopump", "2", 2],
      ["cold_trap", "2", 1],
      ["cold_trap", "3", 2],
    ] as const)(
      "should respect built-in flanges at %s port %s",
      async (name, handle, count) => {
        const symbol = (key: string, position: xy.XY): NewNode => ({
          key,
          position,
          config: {
            variant: "symbol",
            spec: { type: "builtin", name },
          },
        });
        const s = await renderSchematic(
          [valve("a", { x: 100, y: 100 }), symbol("b", { x: 400, y: 140 })],
          [pipe("ab", ["a", "2"], ["b", handle])],
        );
        await setEnds(s.key, "flanged");
        // Wait for the valve's ring before counting. Measuring flanges changes the
        // DOM and would trigger a retry on every failed count.
        await waitFor(() => expect(flanges().length).toBeGreaterThan(0));
        expect(flanges()).toHaveLength(count);
      },
    );

    /** flangeAt returns the count of rings and the width of the seam of the flange
     * that a pipe draws at a port, and where its seam and its first ring start on the
     * screen. */
    const flangeAt = (
      node: string,
      param: string,
    ): { rings: number; seam: number; from: number; ring: number } => {
      const at = port(node, param);
      const center = ({ screen: r }: Piece): xy.XY => ({
        x: r.left + r.width / 2,
        y: r.top + r.height / 2,
      });
      const seam = flanges().reduce((a, b) =>
        xy.distance(center(a), at) <= xy.distance(center(b), at) ? a : b,
      );
      // The rings of the flange stand against its seam, well short of the other end of
      // the pipe.
      const rings = pieces(false).filter(
        (r) => xy.distance(center(r), center(seam)) < 3 * seam.screen.width + 2,
      );
      return {
        rings: rings.length,
        seam: seam.box.width,
        from: seam.screen.left,
        ring: Math.min(...rings.map(({ screen }) => screen.left)),
      };
    };

    /** faceOf returns where the outline of a symbol's drawing ends on its right, on the
     * screen. */
    const faceOf = (node: string): number => {
      const shapes = [
        ...query(
          `.react-flow__node[data-id="${node}"] svg`,
        ).querySelectorAll<SVGGraphicsElement>("path, circle"),
      ];
      return Math.max(
        ...shapes.map((el) => {
          const style = getComputedStyle(el);
          const width = style.stroke === "none" ? 0 : parseFloat(style.strokeWidth);
          return el.getBoundingClientRect().right + (width * el.getScreenCTM()!.a) / 2;
        }),
      );
    };

    it("should draw only the pipe's ring at a valve, whose flat ends are flange faces, and a whole flange at a pump", async () => {
      const s = await renderSchematic(
        [
          {
            key: "a",
            position: { x: 100, y: 100 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "ball_valve" },
              orientation: "left",
            },
          },
          {
            key: "p",
            position: { x: 400, y: 80 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "pump" },
              orientation: "left",
            },
          },
        ],
        [pipe("ap", ["a", "2"], ["p", "1"])],
      );
      await setEnds(s.key, "flanged");
      await waitFor(() => expect(flanges()).toHaveLength(2));
      const valve = flangeAt("a", "2");
      expect(valve).toMatchObject({ rings: 1, seam: 2.5 });
      // The seam starts at the valve's flat end, and the ring stands a seam's width
      // from it, each within half a pixel.
      const face = faceOf("a");
      expect(valve.from).toBeLessThan(face + 0.5);
      expect(valve.ring - face).toBeCloseTo(2.5, 0);
      expect(flangeAt("p", "1")).toMatchObject({ rings: 2, seam: 2.5 });
    });

    it("should leave the ends at an agitator to the agitator, which draws its flange", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 300 }), agitator("g", { x: 400, y: 200 })],
        [pipe("ga", ["g", "4"], ["a", "1"])],
      );
      await setEnds(s.key, "flanged");
      // Only the valve's end draws a flange: the pipe's ring against its face.
      await waitFor(() => expect(flanges()).toHaveLength(1));
      expect(flangeAt("a", "1")).toMatchObject({ rings: 1 });
    });

    describe("at a tank's nozzle", () => {
      /** RED is the pipe's color, which no gray of the theme takes, so a sample tells
       * the pipe from the tank and the ground. */
      const RED = { type: "fixed" as const, value: [255, 0, 0, 1] as color.RGBA };
      const ZOOM = 3;

      // A pixel on a thin curve can blend the wall and its background at unit zoom.
      const wallColor = (): number[] => {
        const ring = query(`.react-flow__node[data-id="a"] .${CSS.BE("tank", "ring")}`);
        return srgb(getComputedStyle(ring).fill).slice(0, 3);
      };

      /** Wall is where one pipe wall of a nozzle leaves its fillet, on the screen, and
       * the direction out of the tank along it. */
      interface Wall {
        from: xy.XY;
        out: xy.XY;
      }

      /** wallsOf returns where each pipe wall of tank a's one opening leaves its
       * fillet. Each fillet runs from that point into the tank, so it gives the way
       * out. */
      const wallsOf = (): Wall[] => {
        const curves = query(
          `.react-flow__node[data-id="a"] .${CSS.BE("nozzle", "fillets")}`,
        ) as SVGPathElement;
        const ctm = curves.getScreenCTM();
        if (ctm == null) throw new Error("no screen transform");
        const points = [
          ...(curves.getAttribute("d") ?? "").matchAll(/(-?[\d.]+),(-?[\d.]+)/g),
        ].map(([, x, y]) => new DOMPoint(Number(x), Number(y)).matrixTransform(ctm));
        const [a, ca, , b, cb] = points;
        return [
          [a, ca],
          [b, cb],
        ].map(([from, control]) => ({
          from: { x: from.x, y: from.y },
          out: xy.normalize({ x: from.x - control.x, y: from.y - control.y }),
        }));
      };

      /** faceAt returns how far out along a wall a shape starts: the flange of a
       * flanged nozzle, given as its element, or a pipe's look, given as its box on the
       * screen. */
      const faceAt = ({ from, out }: Wall, shape: Element | box.Box): number => {
        const b =
          shape instanceof Element
            ? box.construct(shape.getBoundingClientRect())
            : shape;
        const near = {
          x: out.x > 0 ? box.left(b) : out.x < 0 ? box.right(b) : from.x,
          y: out.y > 0 ? box.top(b) : out.y < 0 ? box.bottom(b) : from.y,
        };
        return xy.dot(xy.sub(near, from), out);
      };

      /** zoomIn zooms the view in about the nozzle, as a pinch does, until one unit of
       * the schematic spans at least ZOOM pixels. It returns the zoom it reached. */
      const zoomIn = async (): Promise<number> => {
        const at = port("a", "q");
        const scale = (): number => new DOMMatrix(viewOf()).a;
        for (let i = 0; i < 20 && scale() < ZOOM; i++) {
          const before = viewOf();
          await act(async () => {
            (document.elementFromPoint(at.x, at.y) ?? document.body).dispatchEvent(
              new WheelEvent("wheel", {
                bubbles: true,
                cancelable: true,
                clientX: at.x,
                clientY: at.y,
                deltaY: -100,
                ctrlKey: true,
              }),
            );
          });
          await waitFor(() => expect(viewOf()).not.toEqual(before));
        }
        // Lines lay out a frame after the view moves.
        await act(async () => {
          await frame();
          await frame();
        });
        return scale();
      };

      /** chroma returns how far a color sits from a gray. */
      const chroma = (c: number[]): number => Math.max(...c) - Math.min(...c);

      const SIDE = { edge: "right", at: 0.5, blind: false } as const;
      // A sphere's wall slopes steeply here, so one fillet ends well out of the other.
      const SLOPE = { edge: "left", at: 0.2, blind: false } as const;

      it.each([
        { name: "a flanged nozzle on a flat side", nozzle: SIDE, sphere: false },
        { name: "a flanged nozzle where a sphere slopes", nozzle: SLOPE, sphere: true },
      ])(
        "should draw the neck of $name in the tank's color, with no pipe between the flange and the wall",
        async ({ nozzle, sphere }) => {
          await renderSchematic(
            [
              tank(
                "a",
                { x: 150, y: 20 },
                {
                  ends: "flanged",
                  ...(sphere
                    ? { shape: "sphere", dimensions: { width: 120, height: 120 } }
                    : {}),
                  nozzles: { q: nozzle },
                },
              ),
              valve("b", { x: sphere ? 0 : 400, y: 0 }),
            ],
            [pipe("p", ["a", "q"], ["b", sphere ? "2" : "1"], { strokeColor: RED })],
            [],
            { theme: Theming.SYNNAX_LIGHT },
          );
          const color = wallColor();
          const zoom = await zoomIn();
          const ring = await waitFor(() =>
            query(`.react-flow__node[data-id="a"] .${CSS.BE("nozzle", "ring")}`),
          );
          const walls = wallsOf();
          // Each wall runs from its fillet to the flange in the tank's color.
          for (const [i, wall] of walls.entries()) {
            const face = faceAt(wall, ring);
            const steps = Math.floor(face / 0.5);
            const on = Array.from({ length: steps }, (_, k) =>
              xy.translate(wall.from, xy.scale(wall.out, k * 0.5)),
            );
            for (const [k, c] of (await pixels(on)).entries())
              expect(
                Math.hypot(...c.map((v, j) => v - color[j])),
                `wall ${i} at ${k}: ${c.join(",")}`,
              ).toBeLessThan(48);
          }
          // No pipe shows between the flange and the inside of the wall, across the
          // whole pipe.
          const [a, b] = walls;
          const { out } = a;
          const across = xy.normalize(xy.sub(b.from, a.from));
          const middle = xy.scale(xy.translate(a.from, b.from), 0.5);
          const handle = port("a", "q");
          const back = xy.dot(xy.sub(handle, middle), out) - 2 * zoom;
          const face = Math.min(...walls.map((w) => faceAt(w, ring)));
          const half = xy.distance(a.from, b.from) / 2 + 2 * zoom;
          const grid: xy.XY[] = [];
          for (let v = back; v < face - 0.5; v += 1)
            for (let s = -half; s <= half; s += 1)
              grid.push(xy.translate(middle, xy.scale(out, v), xy.scale(across, s)));
          for (const [k, c] of (await pixels(grid)).entries())
            expect(chroma(c), `${c.join(",")} at ${k}`).toBeLessThan(32);
        },
      );

      it("should draw the neck of a welded nozzle in the tank's color up to the pipe's weld", async () => {
        await renderSchematic(
          [
            tank("a", { x: 150, y: 20 }, { ends: "welded", nozzles: { q: SIDE } }),
            valve("b", { x: 400, y: 0 }),
          ],
          [pipe("p", ["a", "q"], ["b", "1"], { strokeColor: RED })],
          [],
          { theme: Theming.SYNNAX_LIGHT },
        );
        const color = wallColor();
        const zoom = await zoomIn();
        const at = port("a", "q");
        const weld = await waitFor(() => {
          const found = looks();
          expect(found).not.toHaveLength(0);
          return found.reduce((a, b) =>
            xy.distance(box.center(a), at) <= xy.distance(box.center(b), at) ? a : b,
          );
        });
        const walls = wallsOf();
        for (const [i, wall] of walls.entries()) {
          const face = faceAt(wall, weld);
          // The weld starts 2.5 px past the fillets, where the neck ends.
          expect(face / zoom).toBeCloseTo(2.5, 0);
          const on = Array.from({ length: Math.floor(face / 0.5) }, (_, k) =>
            xy.translate(wall.from, xy.scale(wall.out, k * 0.5)),
          );
          for (const [k, c] of (await pixels(on)).entries())
            expect(
              Math.hypot(...c.map((v, j) => v - color[j])),
              `wall ${i} at ${k}: ${c.join(",")}`,
            ).toBeLessThan(48);
        }
      });
    });

    it("should leave the ends at a junction to the junction, and at a tank to the tank", async () => {
      const s = await renderSchematic(
        [
          { key: "t", position: xy.ZERO, config: { variant: "tank" } },
          valve("a", { x: 400, y: 0 }),
          junction("j", { x: 300, y: 300 }),
          valve("b", { x: 500, y: 282 }),
        ],
        [pipe("ta", ["t", "8"], ["a", "1"]), pipe("jb", ["j", "2"], ["b", "1"])],
      );
      await setEnds(s.key, "flanged");
      await waitFor(() => {
        expect(flanges()).toHaveLength(2);
        // The tank joins the rings of its flanges into one path.
        const rings = [...document.querySelectorAll(`.${CSS.BE("nozzle", "ring")}`)];
        expect(
          rings.flatMap((r) => r.getAttribute("d")?.match(/M/g) ?? []),
        ).toHaveLength(2);
      });
    });
  });
});
