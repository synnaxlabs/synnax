// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { type location, uuid, xy } from "@synnaxlabs/x";
import { assert, describe, expect, it } from "vitest";

import { Tank } from "@/schematic/node/vessels/tank";

const SIZE = { width: 120, height: 200 };

const nozzle = (edge: location.Outer, at: number, blind = false): schematic.Nozzle => ({
  edge,
  at,
  blind,
});

type Nozzles = Record<string, schematic.Nozzle>;

const tank = (
  nozzles: Nozzles = {},
  rest: Partial<schematic.TankNodeConfig> = {},
): schematic.TankNodeConfig =>
  schematic.tankNodeConfigZ.parse({
    variant: "tank",
    dimensions: SIZE,
    nozzles,
    ...rest,
  });

describe("Tank nozzles", () => {
  describe("add", () => {
    /** add returns the nozzles that a tank stores once it gets one more. */
    const add = (stored: Nozzles, held: string[], added: schematic.Nozzle): Nozzles => {
      const config = tank(stored);
      const node = { key: "t", position: xy.ZERO, config };
      const actions = Tank.add({
        tank: "t",
        config,
        held: new Set(held),
        key: "n",
        nozzle: added,
      });
      const s = schematic.schematicZ.parse({
        key: uuid.create(),
        name: "S",
        nodes: [node],
      });
      const { config: next } = schematic.reduceAll(s, actions).next.nodes[0];
      assert(next.variant === "tank");
      return next.nozzles ?? {};
    };

    it("should keep each default point that holds a pipe with the first nozzle", () => {
      expect(add({}, ["4", "7"], nozzle("right", 0.3))).toEqual({
        "4": nozzle("bottom", 0.5),
        "7": nozzle("left", 0.5),
        n: nozzle("right", 0.3),
      });
    });

    it("should keep no default point that holds no pipe", () => {
      expect(add({}, [], nozzle("top", 0.4))).toEqual({
        n: nozzle("top", 0.4),
      });
    });

    it("should keep the stored nozzles of a tank that has some", () => {
      const stored = { a: nozzle("left", 0.3, true) };
      expect(add(stored, ["4"], nozzle("top", 0.4))).toEqual({
        a: nozzle("left", 0.3, true),
        n: nozzle("top", 0.4),
      });
    });
  });

  describe("clearance", () => {
    it("should keep two nozzles both half pipes and two fillets apart", () => {
      expect(Tank.clearance(5, 5)).toBe(20);
      expect(Tank.clearance(5, 10)).toBe(25);
    });
  });

  describe("spot", () => {
    const ORIGIN = { x: 300, y: 600 };
    const spotAt = (
      cursor: xy.XY,
      rest: Partial<Parameters<typeof Tank.spot>[0]> = {},
    ): Tank.Spot | null =>
      Tank.spot({
        outline: tank(),
        cursor,
        origin: ORIGIN,
        pull: 8,
        reach: 20,
        half: 5,
        ...rest,
      });

    it("should form a nozzle on the side the cursor is nearest", () => {
      const found = spotAt({ x: -4, y: 70 });
      expect(found?.nozzle).toEqual(nozzle("left", 70 / SIZE.height));
      expect(found?.point).toEqual({ x: 0, y: 70 });
    });

    it("should snap to the middle of a side within the pull", () => {
      expect(spotAt({ x: 2, y: SIZE.height / 2 + 7 })?.nozzle.at).toBe(0.5);
    });

    it("should snap to the grid that the origin sits on", () => {
      const found = spotAt({ x: 0, y: 71 }, { grid: 6 });
      expect(found).not.toBeNull();
      const y = ORIGIN.y + (found?.nozzle.at ?? 0) * SIZE.height;
      expect(y % 6).toBeCloseTo(0);
      expect(Math.abs(y - (ORIGIN.y + 71))).toBeLessThanOrEqual(3);
    });

    it("should find no wall further than reach from it", () => {
      expect(spotAt({ x: 60, y: 100 })).toBeNull();
      expect(spotAt({ x: -30, y: 100 })).toBeNull();
    });

    it("should keep the pipe on the run where the wall turns at most 45°", () => {
      const dished = tank({}, { heads: "dished" });
      // The top of a dished head turns past 45° near its ends.
      const found = spotAt({ x: 1, y: 30 }, { outline: dished });
      expect(found?.nozzle.edge).not.toBe("top");
      const top = spotAt({ x: 3, y: 10 }, { outline: dished });
      if (top?.nozzle.edge === "top") {
        const along = top.nozzle.at * SIZE.width;
        expect(along).toBeGreaterThan(5);
      }
    });

    it.each([
      ["a sphere", { shape: "sphere", dimensions: { width: 120, height: 120 } }],
      ["a dished tank", { heads: "dished" }],
      ["a round tank", { heads: "round" }],
      ["a cone", { heads: "cone" }],
      ["a flat tank", { heads: "flat" }],
      [
        "a tank lying down",
        {
          shape: "horizontal",
          heads: "dished",
          dimensions: { width: 200, height: 90 },
        },
      ],
    ] as const)("should sit each nozzle on the wall of %s", (_, rest) => {
      const outline = tank({}, rest);
      const { width, height } = outline.dimensions;
      const sides: Array<[xy.XY, location.Outer]> = [
        [{ x: width * 0.4, y: -3 }, "top"],
        [{ x: width * 0.6, y: height + 3 }, "bottom"],
        [{ x: -3, y: height * 0.4 }, "left"],
        [{ x: width + 3, y: height * 0.6 }, "right"],
      ];
      for (const [cursor, edge] of sides) {
        const found = spotAt(cursor, { outline });
        if (found == null) throw new Error(`no wall near ${cursor.x},${cursor.y}`);
        expect(found.nozzle.edge).toBe(edge);
        expect(found.point.x).toBeGreaterThanOrEqual(0);
        expect(found.point.x).toBeLessThanOrEqual(width);
        expect(found.point.y).toBeGreaterThanOrEqual(0);
        expect(found.point.y).toBeLessThanOrEqual(height);
        // A drop on the point it found finds the same point, so it lies on the wall.
        expect(spotAt(found.point, { outline })).toEqual(found);
      }
    });
  });

  describe("release", () => {
    const pipe = (key: string, param: string, node = "t"): schematic.Edge => ({
      key,
      source: { node, param },
      target: { node: "v", param: "1" },
      zIndex: 0,
      name: "",
      config: { variant: "pipe", strokeWidth: 2, segments: [], bends: [] } as never,
    });

    const doc = (nozzles: Nozzles, edges: schematic.Edge[]): schematic.Schematic =>
      schematic.schematicZ.parse({
        key: "00000000-0000-0000-0000-000000000000",
        name: "s",
        nodes: [
          { key: "t", position: { x: 0, y: 0 }, config: tank(nozzles) },
          {
            key: "v",
            position: { x: 0, y: 0 },
            config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
          },
        ],
        edges: edges.map((e) => ({
          ...e,
          config: { variant: "pipe" },
        })),
      });

    const nozzlesAfter = (
      current: schematic.Schematic,
      actions: schematic.Action[],
    ): Nozzles => {
      const { next } = schematic.reduceAll(current, Tank.release(current, actions));
      const config = next.nodes.find((n) => n.key === "t")?.config;
      if (config?.variant !== "tank") throw new Error("no tank");
      return config.nozzles;
    };

    it("should take a nozzle away with its pipe", () => {
      const current = doc({ n: nozzle("left", 0.3), m: nozzle("top", 0.5) }, [
        pipe("p", "n"),
        pipe("q", "m"),
      ]);
      expect(nozzlesAfter(current, [schematic.removeEdge({ key: "p" })])).toEqual({
        m: nozzle("top", 0.5),
      });
    });

    it("should keep a blind nozzle when its pipe goes", () => {
      const current = doc({ n: nozzle("left", 0.3, true) }, [pipe("p", "n")]);
      expect(nozzlesAfter(current, [schematic.removeEdge({ key: "p" })])).toEqual({
        n: nozzle("left", 0.3, true),
      });
    });

    it("should take a nozzle away when the symbol at the other end goes", () => {
      const current = doc({ n: nozzle("left", 0.3) }, [pipe("p", "n")]);
      expect(nozzlesAfter(current, [schematic.removeNode({ key: "v" })])).toEqual({});
    });

    it("should take a nozzle with no pipe away once it is no longer blind", () => {
      const current = doc({ n: nozzle("left", 0.3, true) }, []);
      const actions = schematic.setChanged({
        key: "t",
        base: tank({ n: nozzle("left", 0.3, true) }),
        next: tank({ n: nozzle("left", 0.3) }),
      });
      expect(nozzlesAfter(current, actions)).toEqual({});
    });

    it("should keep a nozzle that a pipe moved to it in the same actions", () => {
      const current = doc({ n: nozzle("left", 0.3) }, [pipe("p", "n")]);
      const moved = { ...pipe("p", "m") };
      const actions = [
        ...schematic.setChanged({
          key: "t",
          base: tank({ n: nozzle("left", 0.3) }),
          next: tank({ n: nozzle("left", 0.3), m: nozzle("right", 0.6) }),
        }),
        schematic.removeEdge({ key: "p" }),
        schematic.addEdge({ edge: { ...moved, config: current.edges[0].config } }),
      ];
      expect(nozzlesAfter(current, actions)).toEqual({ m: nozzle("right", 0.6) });
    });

    describe("on a pasted tank", () => {
      const NOZZLES = { n: nozzle("left", 0.3), b: nozzle("top", 0.5, true) };
      const pasted = schematic.nodeZ.parse({
        key: "c",
        position: xy.ZERO,
        config: tank(NOZZLES),
      });
      const pastedNozzles = (actions: schematic.Action[]): Nozzles => {
        const current = doc({}, []);
        const { next } = schematic.reduceAll(current, Tank.release(current, actions));
        const config = next.nodes.find((n) => n.key === "c")?.config;
        if (config?.variant !== "tank") throw new Error("no pasted tank");
        return config.nozzles;
      };

      it("should keep only its blind nozzles when no pipe comes with it", () => {
        expect(pastedNozzles([schematic.setNode({ node: pasted })])).toEqual({
          b: NOZZLES.b,
        });
      });

      it("should keep a nozzle that a pipe pasted with it holds", () => {
        const held = {
          ...pipe("p", "n", "c"),
          config: doc({}, [pipe("x", "4")]).edges[0].config,
        };
        expect(
          pastedNozzles([
            schematic.setNode({ node: pasted }),
            schematic.addEdge({ edge: held }),
          ]),
        ).toEqual(NOZZLES);
      });
    });

    it("should leave actions that take no pipe from a nozzle as they are", () => {
      const current = doc({ n: nozzle("left", 0.3) }, [pipe("p", "n")]);
      const actions = [schematic.setNodePosition({ key: "v", position: xy.ZERO })];
      expect(Tank.release(current, actions)).toBe(actions);
    });

    it("should change nothing on a tank with no nozzles", () => {
      const current = doc({}, [pipe("p", "4")]);
      const actions = [schematic.removeEdge({ key: "p" })];
      expect(Tank.release(current, actions)).toEqual(actions);
    });
  });
});
