// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { type location, xy } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { CSS } from "@/css";
import { Schematic } from "@/schematic";
import {
  agitator,
  body,
  BOXES,
  click,
  client,
  drag,
  ends,
  frame,
  glide,
  laid,
  pipe,
  pointsOf,
  port,
  query,
  type Rendered,
  renderSchematic,
  step,
  tank,
  toFlow,
  valve,
} from "@/schematic/editing/testutil";
import { Diagram } from "@/vis/diagram";

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("tank nozzles", () => {
    const VALVES = [valve("a", { x: 100, y: 100 }), valve("c", { x: 100, y: 420 })];

    /** wallAt returns the point on the screen where the wall of tank t meets the
     * given side, at a share of the side from its top or left end. */
    const wallAt = (side: location.Outer, share: number): xy.XY => {
      const r = query(
        `.react-flow__node[data-id="t"] .${CSS.B("tank")}`,
      ).getBoundingClientRect();
      if (side === "left") return { x: r.left, y: r.top + share * r.height };
      if (side === "right") return { x: r.right, y: r.top + share * r.height };
      if (side === "top") return { x: r.left + share * r.width, y: r.top };
      return { x: r.left + share * r.width, y: r.bottom };
    };

    const nozzlesOf = (s: schematic.Schematic): Record<string, schematic.Nozzle> => {
      const config = s.nodes.find((n) => n.key === "t")?.config;
      if (config?.variant !== "tank") throw new Error("no tank");
      return config.nozzles;
    };

    it("should form a nozzle where a pipe end drops on the wall, and keep the default point that holds a pipe", async () => {
      const s = await renderSchematic(
        [...VALVES, tank("t", { x: 400, y: 60 })],
        [pipe("e", ["c", "2"], ["t", "7"])],
      );
      await drag(port("a", "2"), wallAt("left", 0.2));
      await waitFor(async () => {
        const stored = await s.stored();
        const nozzles = nozzlesOf(stored);
        const added = Object.keys(nozzles).filter((k) => k !== "7");
        expect(added).toHaveLength(1);
        const [key] = added;
        expect(nozzles["7"]).toEqual({ edge: "left", at: 0.5, blind: false });
        expect(nozzles[key].edge).toBe("left");
        expect(Math.abs(nozzles[key].at - 0.2)).toBeLessThan(0.02);
        expect(ends(stored.edges)).toEqual([`a:2>t:${key}`, "c:2>t:7"]);
      });
    });

    it.each([
      ["drops", false],
      ["is clicked", true],
    ] as const)(
      "should join a handle beside a tank's wall when a line %s on it",
      async (_, clicked) => {
        const s = await renderSchematic([
          ...VALVES,
          tank("t", { x: 400, y: 60 }),
          valve("v", { x: 515, y: 120 }),
        ]);
        const target = port("v", "1");
        // The handle sits within the reach of the tank's wall.
        expect(Math.abs(target.x - wallAt("right", 0.5).x)).toBeLessThan(20);
        const from = port("a", "2");
        if (clicked) {
          const bend = xy.translate(from, { x: 60, y: 0 });
          await drag(from, bend);
          await glide(bend, target, 0);
          await click(target);
        } else await drag(from, target);
        await waitFor(async () => {
          const stored = await s.stored();
          expect(ends(stored.edges)).toEqual(["a:2>v:1"]);
          expect(nozzlesOf(stored)).toEqual({});
        });
      },
    );

    it("should make one pipe when a line drops on a wall beside a free handle", async () => {
      const s = await renderSchematic([
        ...VALVES,
        tank("t", { x: 400, y: 60 }),
        valve("v", { x: 515, y: 180 }),
      ]);
      // The drop lands on the wall, within React Flow's reach of the valve's handle.
      const at = { x: wallAt("right", 0.5).x, y: port("v", "1").y };
      expect(xy.distance(at, port("v", "1"))).toBeLessThan(30);
      await drag(port("a", "2"), at);
      await waitFor(async () => {
        const { edges } = await s.stored();
        const fromA = edges.filter(
          (e) => e.source.node === "a" || e.target.node === "a",
        );
        expect(fromA).toHaveLength(1);
      });
    });

    it("should make one pipe when a line drops on a handle that lies on a tank's wall", async () => {
      const at = { x: 600, y: 120 };
      const s = await renderSchematic([
        ...VALVES,
        tank("t", { x: 400, y: 60 }),
        valve("v", at),
      ]);
      // The valve moves until its handle lies on the wall, so a drop on the handle lies
      // as near the wall as the handle.
      const shift = toFlow(wallAt("right", 0.3)).x - toFlow(port("v", "1")).x;
      await act(async () => {
        await client.schematics.dispatch(
          s.key,
          schematic.setNodePosition({
            key: "v",
            position: xy.translate(at, { x: shift, y: 0 }),
          }),
        );
      });
      await waitFor(() =>
        expect(Math.abs(port("v", "1").x - wallAt("right", 0.3).x)).toBeLessThan(0.5),
      );
      await drag(port("a", "2"), port("v", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>v:1"]),
      );
    });

    it("should join a free handle of a tank from past the reach of its wall", async () => {
      const s = await renderSchematic([...VALVES, tank("t", { x: 400, y: 60 })]);
      // The drop lands 25 px out from the tank's right handle: past the reach of the
      // wall, but within React Flow's reach of the handle.
      const at = xy.translate(port("t", "8"), { x: 25, y: 0 });
      await drag(port("a", "2"), at);
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>t:8"]),
      );
    });

    it("should keep a new nozzle clear of the fillets of a wider pipe", async () => {
      const nozzles = { n: { edge: "left", at: 0.5, blind: false } } as const;
      const s = await renderSchematic(
        [...VALVES, tank("t", { x: 400, y: 60 }, nozzles)],
        [pipe("e", ["c", "2"], ["t", "n"], { strokeWidth: 4 })],
      );
      // The drop lands 22 px from the nozzle: clear of a 10 px pipe, but inside the
      // fillets of the 20 px pipe that holds it.
      const at = wallAt("left", 0.5);
      await drag(port("a", "2"), xy.translate(at, { x: 0, y: -22 }));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(stored.edges.some((e) => e.source.node === "a")).toBe(true);
        expect(Object.keys(nozzlesOf(stored))).toEqual(["n"]);
      });
    });

    it("should snap a nozzle to the middle of a side", async () => {
      const s = await renderSchematic([
        ...VALVES,
        tank("t", { x: 400, y: 60 }, { n: { edge: "top", at: 0.3, blind: true } }),
      ]);
      await drag(port("a", "2"), xy.translate(wallAt("left", 0.5), { x: 0, y: 5 }));
      await waitFor(async () => {
        const nozzles = nozzlesOf(await s.stored());
        const added = Object.entries(nozzles).filter(([k]) => k !== "n");
        expect(added.map(([, n]) => n)).toEqual([
          { edge: "left", at: 0.5, blind: false },
        ]);
      });
    });

    it("should snap a nozzle to the grid", async () => {
      const s = await renderSchematic(
        [
          ...VALVES,
          tank("t", { x: 400, y: 61 }, { n: { edge: "top", at: 0.3, blind: true } }),
        ],
        [],
        [],
        { snap: { disabled: false, mode: "partner" } },
      );
      await drag(port("a", "2"), wallAt("right", 0.27));
      await waitFor(async () => {
        const nozzles = nozzlesOf(await s.stored());
        const [added] = Object.entries(nozzles).filter(([k]) => k !== "n");
        expect(added?.[1].edge).toBe("right");
        // The nozzle's handle, where its pipe ends, sits on a grid line.
        const { y } = toFlow(port("t", added?.[0] ?? ""));
        expect(Math.abs(y - Math.round(y / 6) * 6)).toBeLessThan(0.1);
      });
    });

    it("should take a nozzle away with its pipe, and bring both back in one undo", async () => {
      const nozzles = { n: { edge: "left", at: 0.3, blind: false } } as const;
      const s = await renderSchematic(
        [...VALVES, tank("t", { x: 400, y: 60 }, nozzles)],
        [pipe("e", ["a", "2"], ["t", "n"])],
      );
      await drag(port("t", "n"), port("c", "2"));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["a:2>c:2"]);
        expect(nozzlesOf(stored)).toEqual({});
      });
      s.undo();
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["a:2>t:n"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });
    });

    it("should keep a blind nozzle when its pipe leaves", async () => {
      const nozzles = { n: { edge: "left", at: 0.3, blind: true } } as const;
      const s = await renderSchematic(
        [...VALVES, tank("t", { x: 400, y: 60 }, nozzles)],
        [pipe("e", ["a", "2"], ["t", "n"])],
      );
      await drag(port("t", "n"), port("c", "2"));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["a:2>c:2"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });
    });

    it("should join an agitator to a tank's top nozzle when its mount drops on it, as a pipe end does", async () => {
      const nozzles = { m: { edge: "top", at: 0.5, blind: false } } as const;
      // The mount stands one grid step above the middle of the tank's top.
      const s = await renderSchematic([
        tank("t", { x: 400, y: 160 }, nozzles),
        agitator("g", { x: 461, y: 155 }),
      ]);
      await drag(port("g", "4"), port("t", "m"));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["g:4>t:m"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });
      // The neck runs straight down from the mount into the nozzle.
      const { edges } = await s.stored();
      await waitFor(() => {
        const points = pointsOf(edges[0].key);
        expect(points).toHaveLength(2);
        expect(Math.abs(points[0].x - points[1].x)).toBeLessThan(0.5);
      });
    });

    it("should form a top nozzle where an agitator's mount drops on the wall", async () => {
      const side = { n: { edge: "left", at: 0.3, blind: true } } as const;
      const s = await renderSchematic([
        tank("t", { x: 400, y: 160 }, side),
        agitator("g", { x: 461, y: 155 }, "anchor_agitator"),
      ]);
      await drag(port("g", "4"), xy.translate(wallAt("top", 0.5), { x: 3, y: 0 }));
      await waitFor(async () => {
        const stored = await s.stored();
        const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
        expect(added.map(([, n]) => n)).toEqual([
          { edge: "top", at: 0.5, blind: false },
        ]);
        expect(ends(stored.edges)).toEqual([`g:4>t:${added[0][0]}`]);
      });
    });

    describe("an agitator that lands on a tank", () => {
      const SIDE = { n: { edge: "left", at: 0.3, blind: true } } as const;
      const TOP = { edge: "top", at: 0.5, blind: false } as const;
      /** LISTED is an agitator as the symbol list drops it. */
      const LISTED = {
        variant: "symbol",
        spec: { type: "builtin", name: "agitator" },
        orientation: "left",
      } as const;

      /** move drags agitator g by its body so its mount lands at `to`. The diagram
       * starts a drag once the pointer moves 5 px and measures it from there, so the
       * pointer first leads off by a few pixels. */
      const move = async (to: xy.XY): Promise<void> => {
        const from = body("g");
        const lead = { x: 0, y: 6 };
        const end = xy.translate(from, xy.sub(to, port("g", "4")), lead);
        await step("pointerdown", from, 1);
        await step("pointermove", xy.translate(from, lead), 1);
        await glide(xy.translate(from, lead), end, 1);
        await step("pointerup", end, 0);
      };

      /** dropAt returns where on the screen to drop an agitator from the list so that
       * its mount lands at mount. A drop puts the agitator's corner at the pointer. */
      const dropAt = (mount: xy.XY): xy.XY => {
        const { width, height, at } = BOXES.agitator;
        const unit = toFlow({ x: 1, y: 0 }).x - toFlow(xy.ZERO).x;
        const offset = { x: 1 + laid(width) * at.x, y: 1 + laid(height) * at.y };
        return xy.translate(mount, xy.scale(offset, -1 / unit));
      };

      /** stands checks that the mount of agitator g stands over nozzle on the tank's
       * top, with the neck between them straight. */
      const stands = async (s: Rendered, nozzle: string): Promise<void> => {
        const neck = (await s.stored()).edges[0].key;
        await waitFor(() => {
          const [mount, end] = [toFlow(port("g", "4")), toFlow(port("t", nozzle))];
          expect(Math.abs(mount.x - end.x)).toBeLessThan(0.5);
          expect(end.y - mount.y).toBeGreaterThan(4);
          expect(end.y - mount.y).toBeLessThan(14);
          const points = pointsOf(neck);
          expect(points).toHaveLength(2);
          expect(Math.abs(points[0].x - points[1].x)).toBeLessThan(0.5);
        });
      };

      it("should form a nozzle under an agitator dragged onto the top, and undo both in one step", async () => {
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }, SIDE),
          agitator("g", { x: 200, y: 100 }, "anchor_agitator"),
        ]);
        const before = (await s.stored()).nodes.find((n) => n.key === "g")?.position;
        // The mount lands a few pixels over the top, near its middle.
        await move(xy.translate(wallAt("top", 0.5), { x: 3, y: -5 }));
        let nozzle = "";
        await waitFor(async () => {
          const stored = await s.stored();
          const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
          expect(added.map(([, n]) => n)).toEqual([TOP]);
          [[nozzle]] = added;
          expect(ends(stored.edges)).toEqual([`g:4>t:${nozzle}`]);
        });
        await stands(s, nozzle);
        s.undo();
        await waitFor(async () => {
          const stored = await s.stored();
          expect(stored.edges).toEqual([]);
          expect(nozzlesOf(stored)).toEqual(SIDE);
          expect(stored.nodes.find((n) => n.key === "g")?.position).toEqual(before);
        });
      });

      it("should take a free nozzle that an agitator lands near", async () => {
        const nozzles = { m: TOP } as const;
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }, nozzles),
          agitator("g", { x: 200, y: 100 }),
        ]);
        await move(xy.translate(port("t", "m"), { x: -4, y: -10 }));
        await waitFor(async () => {
          const stored = await s.stored();
          expect(ends(stored.edges)).toEqual(["g:4>t:m"]);
          expect(nozzlesOf(stored)).toEqual(nozzles);
        });
        await stands(s, "m");
      });

      it("should leave an agitator where it lands near a nozzle that a pipe holds", async () => {
        const nozzles = { m: TOP } as const;
        const s = await renderSchematic(
          [
            tank("t", { x: 400, y: 160 }, nozzles),
            agitator("g", { x: 200, y: 100 }),
            valve("v", { x: 600, y: 40 }),
          ],
          [pipe("vt", ["v", "1"], ["t", "m"])],
        );
        await move(xy.translate(port("t", "m"), { x: -4, y: -10 }));
        await waitFor(async () => {
          const stored = await s.stored();
          expect(stored.nodes.find((n) => n.key === "g")?.position.x).toBeGreaterThan(
            300,
          );
        });
        await act(async () => {
          await frame();
          await frame();
        });
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["v:1>t:m"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });

      it("should join an agitator dropped from the symbol list onto the top, in one undo step", async () => {
        const s = await renderSchematic([tank("t", { x: 400, y: 160 }, SIDE)]);
        await s.haul(
          [Schematic.createHaulItem({ key: "g", config: LISTED })],
          dropAt(xy.translate(wallAt("top", 0.5), { x: 2, y: -3 })),
        );
        let nozzle = "";
        await waitFor(async () => {
          const stored = await s.stored();
          const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
          expect(added.map(([, n]) => n)).toEqual([TOP]);
          [[nozzle]] = added;
          expect(ends(stored.edges)).toEqual([`g:4>t:${nozzle}`]);
        });
        await stands(s, nozzle);
        s.undo();
        await waitFor(async () => {
          const stored = await s.stored();
          expect(stored.nodes.map((n) => n.key)).toEqual(["t"]);
          expect(stored.edges).toEqual([]);
          expect(nozzlesOf(stored)).toEqual(SIDE);
        });
      });

      it("should form the nozzle under the mount of an agitator dropped from the list", async () => {
        const s = await renderSchematic([tank("t", { x: 400, y: 160 }, SIDE)]);
        // A drop puts the agitator's corner at the pointer, so its mount lands half
        // its width right of the pointer, near the middle of the top.
        const at = xy.translate(wallAt("top", 0.2), { x: 0, y: -3 });
        const corner = toFlow(at);
        await s.haul([Schematic.createHaulItem({ key: "g", config: LISTED })], at);
        let nozzle = "";
        await waitFor(async () => {
          const stored = await s.stored();
          const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
          expect(added).toHaveLength(1);
          [[nozzle]] = added;
          expect(ends(stored.edges)).toEqual([`g:4>t:${nozzle}`]);
          // The agitator stands over the nozzle its mount forms, so it moves no more
          // than a grid step sideways from where it landed.
          const x = stored.nodes.find((n) => n.key === "g")?.position.x ?? Infinity;
          expect(Math.abs(x - corner.x)).toBeLessThanOrEqual(Diagram.snap.GRID);
        });
        await stands(s, nozzle);
      });

      it("should join a side entry agitator to the left wall it lands on", async () => {
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }, SIDE),
          agitator("g", { x: 200, y: 300 }, "side_entry_agitator"),
        ]);
        // The mount lands a few pixels left of the wall, below its blind nozzle.
        await move(xy.translate(wallAt("left", 0.7), { x: -5, y: 3 }));
        let nozzle = "";
        await waitFor(async () => {
          const stored = await s.stored();
          const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
          expect(added.map(([, n]) => n.edge)).toEqual(["left"]);
          [[nozzle]] = added;
          expect(ends(stored.edges)).toEqual([`g:4>t:${nozzle}`]);
        });
        // The mount stands one grid step left of the nozzle, level with it.
        await waitFor(() => {
          const [mount, end] = [toFlow(port("g", "4")), toFlow(port("t", nozzle))];
          expect(Math.abs(mount.y - end.y)).toBeLessThan(0.5);
          expect(end.x - mount.x).toBeGreaterThan(4);
          expect(end.x - mount.x).toBeLessThan(14);
        });
      });

      it("should take a free default point of a tank that stores no nozzles, and form none", async () => {
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }),
          agitator("g", { x: 200, y: 100 }),
        ]);
        await move(xy.translate(port("t", "2"), { x: -3, y: -10 }));
        await waitFor(async () => {
          const stored = await s.stored();
          expect(ends(stored.edges)).toEqual(["g:4>t:2"]);
          expect(nozzlesOf(stored)).toEqual({});
        });
        await stands(s, "2");
      });

      it("should leave an agitator where it lands away from a tank's wall", async () => {
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }, SIDE),
          agitator("g", { x: 200, y: 100 }),
        ]);
        await move(xy.translate(port("g", "4"), { x: 0, y: 120 }));
        await waitFor(async () => {
          const stored = await s.stored();
          expect(stored.nodes.find((n) => n.key === "g")?.position.y).toBeGreaterThan(
            100,
          );
        });
        await act(async () => {
          await frame();
          await frame();
        });
        const stored = await s.stored();
        expect(stored.edges).toEqual([]);
        expect(nozzlesOf(stored)).toEqual(SIDE);
      });
    });

    it("should join a pipe dropped on a blind nozzle to it", async () => {
      const nozzles = { n: { edge: "left", at: 0.3, blind: true } } as const;
      const s = await renderSchematic([
        ...VALVES,
        tank("t", { x: 400, y: 60 }, nozzles),
      ]);
      await drag(port("a", "2"), xy.translate(port("t", "n"), { x: -2, y: 6 }));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["a:2>t:n"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });
    });
  });
});
