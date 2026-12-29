// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { walls } from "@/schematic/edge/common/lines/walls";
import { GroupBox } from "@/schematic/node/groupBox";

const BOX = { type: "builtin", name: "outline_box" } as const;

/** wall is a container 200 wide and 100 tall with its top left at origin. Its box
 * outline draws a wall 3.6 wide, so the middle of the wall runs 1.8 in from its edge,
 * from 101.8 to 298.2 across and from 101.8 to 198.2 down at the default origin. */
const wall = (
  key: string,
  kind: schematic.WallKind = "sealed",
  origin: xy.XY = { x: 100, y: 100 },
  dimensions = { width: 200, height: 100 },
  outline: schematic.symbol.Ref = BOX,
): walls.Keyed => ({
  key,
  kind,
  rings: GroupBox.boundaryOf({ kind, outline, dimensions }, origin),
});

/** ring is a closed ring through points with a wall 1 wide. */
const ring = (...points: xy.XY[]): GroupBox.Ring => ({
  points,
  halves: points.map(() => 0.5),
});

const pipe = (key: string, ...points: xy.XY[]): walls.Run => ({
  key,
  points,
  wire: false,
});

const wire = (key: string, ...points: xy.XY[]): walls.Run => ({
  key,
  points,
  wire: true,
});

const DOWN = { x: 0, y: 1 };
const UP = { x: 0, y: -1 };

describe("walls.cross", () => {
  describe("crossings", () => {
    it("should mark a pipe that leaves once, on the middle of the wall", () => {
      const out = walls.cross(
        [pipe("p", { x: 150, y: 150 }, { x: 150, y: 300 })],
        [wall("c")],
      );
      expect(out).toEqual(
        new Map([
          [
            "p",
            [
              {
                wall: "c",
                mark: "port",
                at: { x: 150, y: 198.2 },
                out: DOWN,
                depth: 1.8,
                pins: [0],
              },
            ],
          ],
        ]),
      );
    });

    it("should point the mark of a pipe that enters out of the container", () => {
      const [c] =
        walls
          .cross([pipe("p", { x: 150, y: 300 }, { x: 150, y: 150 })], [wall("c")])
          .get("p") ?? [];
      expect(c.at).toEqual({ x: 150, y: 198.2 });
      expect(c.out).toEqual(DOWN);
    });

    it("should mark a pipe that passes through twice, in order along it", () => {
      const found =
        walls
          .cross([pipe("p", { x: 150, y: 0 }, { x: 150, y: 300 })], [wall("c")])
          .get("p") ?? [];
      expect(found.map(({ at, out }) => ({ at, out }))).toEqual([
        { at: { x: 150, y: 101.8 }, out: UP },
        { at: { x: 150, y: 198.2 }, out: DOWN },
      ]);
    });

    it("should mark a line once where its corner lies on the wall", () => {
      const found =
        walls
          .cross(
            [pipe("p", { x: 120, y: 150 }, { x: 150, y: 198.2 }, { x: 150, y: 300 })],
            [wall("c")],
          )
          .get("p") ?? [];
      expect(found).toHaveLength(1);
      expect(found[0].at).toEqual({ x: 150, y: 198.2 });
      expect(found[0].out).toEqual(DOWN);
    });

    it("should mark a line once where it crosses a rounded corner of the wall", () => {
      const found =
        walls
          .cross([pipe("p", { x: 150, y: 150 }, { x: 50, y: 50 })], [wall("c")])
          .get("p") ?? [];
      expect(found).toHaveLength(1);
      // The corner of radius 10 about (111.8, 111.8) meets the line at 45°.
      const r = 111.8 - 10 * Math.SQRT1_2;
      expect(found[0].at.x).toBeCloseTo(r, 0);
      expect(found[0].at.y).toBeCloseTo(r, 0);
      expect(found[0].out.x).toBeCloseTo(-Math.SQRT1_2);
      expect(found[0].out.y).toBeCloseTo(-Math.SQRT1_2);
      expect(found[0].depth).toBeCloseTo(1.8, 1);
    });

    it("should measure the depth of the wall along a slanted line", () => {
      const [c] =
        walls
          .cross(
            [pipe("p", { x: 150, y: 150 }, { x: 250, y: 150 + 100 * Math.sqrt(3) })],
            [wall("c")],
          )
          .get("p") ?? [];
      expect(c.depth).toBeCloseTo(1.8 / Math.sin(Math.PI / 3), 2);
    });

    it("should not mark a line that runs along the wall and turns back out", () => {
      const out = walls.cross(
        [
          pipe(
            "p",
            { x: 150, y: 300 },
            { x: 150, y: 198.2 },
            { x: 250, y: 198.2 },
            { x: 250, y: 300 },
          ),
        ],
        [wall("c")],
      );
      expect(out.size).toBe(0);
    });

    it("should not mark a line whose corner touches the wall and turns back", () => {
      const out = walls.cross(
        [pipe("p", { x: 150, y: 300 }, { x: 150, y: 198.2 }, { x: 170, y: 300 })],
        [wall("c")],
      );
      expect(out.size).toBe(0);
    });

    it("should not mark a line that ends on the wall", () => {
      const out = walls.cross(
        [pipe("p", { x: 150, y: 300 }, { x: 150, y: 198.2 })],
        [wall("c")],
      );
      expect(out.size).toBe(0);
    });

    it("should not mark a line that stays inside or outside", () => {
      const out = walls.cross(
        [
          pipe("in", { x: 120, y: 120 }, { x: 280, y: 180 }),
          pipe("out", { x: 0, y: 0 }, { x: 400, y: 0 }),
        ],
        [wall("c")],
      );
      expect(out.size).toBe(0);
    });

    it("should mark each wall a line passes through where containers nest", () => {
      const outer = wall(
        "outer",
        "sealed",
        { x: 0, y: 0 },
        { width: 400, height: 300 },
      );
      const found =
        walls
          .cross(
            [pipe("p", { x: 150, y: 150 }, { x: 150, y: 400 })],
            [outer, wall("inner")],
          )
          .get("p") ?? [];
      expect(found.map(({ wall: w, at }) => [w, at.y])).toEqual([
        ["inner", 198.2],
        ["outer", 298.2],
      ]);
    });

    it("should cross a can at its top plate, as deep as the plate", () => {
      const can = wall("can", "sealed", { x: 100, y: 100 }, undefined, {
        type: "builtin",
        name: "outline_can",
      });
      const [c] =
        walls
          .cross([pipe("p", { x: 200, y: 150 }, { x: 200, y: 0 })], [can])
          .get("p") ?? [];
      // The plate runs 10 down from 0.5 below the top of the container.
      expect(c.at).toEqual({ x: 200, y: 105.5 });
      expect(c.out).toEqual(UP);
      expect(c.depth).toBe(5);
    });
  });

  describe("drawn rings", () => {
    /** HULL is a diamond whose corners touch the middle of each side of the box from
     * (0, 0) to (200, 100), and WINDOW a square inside it. */
    const HULL = ring(
      { x: 0, y: 50 },
      { x: 100, y: 0 },
      { x: 200, y: 50 },
      {
        x: 100,
        y: 100,
      },
    );
    const WINDOW = ring(
      { x: 90, y: 40 },
      { x: 110, y: 40 },
      { x: 110, y: 60 },
      {
        x: 90,
        y: 60,
      },
    );

    it("should mark a line where it crosses an angled edge, away from the box", () => {
      const [c] =
        walls
          .cross(
            [pipe("p", { x: 50, y: 50 }, { x: 50, y: -50 })],
            [{ key: "c", kind: "sealed", rings: [HULL] }],
          )
          .get("p") ?? [];
      // The edge from (0, 50) to (100, 0) passes x = 50 at y = 25.
      expect(c.at).toEqual({ x: 50, y: 25 });
      expect(c.out).toEqual(UP);
      expect(c.depth).toBeCloseTo(0.5 / Math.sin(Math.atan2(100, 50)), 2);
    });

    it("should mark a line where it leaves a hull, not at a window in it", () => {
      const found =
        walls
          .cross(
            [pipe("p", { x: 100, y: 50 }, { x: 100, y: 200 })],
            [{ key: "c", kind: "sealed", rings: [HULL, WINDOW] }],
          )
          .get("p") ?? [];
      expect(found.map((c) => c.at)).toEqual([{ x: 100, y: 100 }]);
    });

    it("should mark nothing for a wall with no ring", () => {
      const out = walls.cross(
        [pipe("p", { x: 50, y: 50 }, { x: 50, y: -50 })],
        [{ key: "c", kind: "sealed", rings: [] }],
      );
      expect(out.size).toBe(0);
    });
  });

  describe("marks", () => {
    const through = (kind: schematic.WallKind, run: walls.Run): walls.Crossing[] =>
      walls.cross([run], [wall("c", kind)]).get(run.key) ?? [];
    const leaving = {
      at: [
        { x: 150, y: 150 },
        { x: 150, y: 300 },
      ],
    };

    it.each([
      ["sealed", false, "port"],
      ["sealed", true, "feedthrough"],
      ["enclosure", false, "port"],
      ["enclosure", true, "gland"],
    ] as const)(
      "should mark a %s wall with the mark of its kind (wire: %s)",
      (kind, w, mark) => {
        const run = w ? wire("l", ...leaving.at) : pipe("l", ...leaving.at);
        expect(through(kind, run).map((c) => c.mark)).toEqual([mark]);
      },
    );

    it.each(["shield", "scope"] as const)(
      "should not mark a line or a wire that passes a %s",
      (kind) => {
        expect(through(kind, pipe("p", ...leaving.at))).toEqual([]);
        expect(through(kind, wire("w", ...leaving.at))).toEqual([]);
      },
    );
  });

  describe("sharing", () => {
    it("should give wires side by side one feedthrough, drawn by the least key", () => {
      const out = walls.cross(
        [
          wire("b", { x: 157.5, y: 150 }, { x: 157.5, y: 300 }),
          wire("a", { x: 150, y: 150 }, { x: 150, y: 300 }),
        ],
        [wall("c")],
      );
      // Pins run across the line, which points left of a line that leaves downward.
      expect(out.get("a")?.[0].pins).toEqual([-7.5, 0]);
      expect(out.get("b")?.[0].pins).toBeUndefined();
    });

    it("should give wires that pass far apart a mark each", () => {
      const out = walls.cross(
        [
          wire("a", { x: 150, y: 150 }, { x: 150, y: 300 }),
          wire("b", { x: 180, y: 150 }, { x: 180, y: 300 }),
        ],
        [wall("c")],
      );
      expect(out.get("a")?.[0].pins).toEqual([0]);
      expect(out.get("b")?.[0].pins).toEqual([0]);
    });

    it("should chain wires that each pass close to the next into one mark", () => {
      const out = walls.cross(
        [0, 1, 2, 3].map((i) =>
          wire(`w${i}`, { x: 150 + 7.5 * i, y: 150 }, { x: 150 + 7.5 * i, y: 300 }),
        ),
        [wall("c", "enclosure")],
      );
      expect(out.get("w0")?.[0].pins).toEqual([-22.5, -15, -7.5, 0]);
      for (const k of ["w1", "w2", "w3"]) expect(out.get(k)?.[0].pins).toBeUndefined();
    });

    it("should not share a mark between wires that leave by opposite sides", () => {
      const out = walls.cross(
        [
          wire("a", { x: 150, y: 150 }, { x: 150, y: 300 }),
          wire("b", { x: 155, y: 150 }, { x: 155, y: 0 }),
        ],
        [wall("c")],
      );
      expect(out.get("a")?.[0].pins).toEqual([0]);
      expect(out.get("b")?.[0].pins).toEqual([0]);
    });

    it("should give each pipe its own port, however close", () => {
      const out = walls.cross(
        [
          pipe("a", { x: 150, y: 150 }, { x: 150, y: 300 }),
          pipe("b", { x: 160, y: 150 }, { x: 160, y: 300 }),
        ],
        [wall("c")],
      );
      expect(out.get("a")?.[0].pins).toEqual([0]);
      expect(out.get("b")?.[0].pins).toEqual([0]);
    });
  });

  describe("moves", () => {
    it("should move a crossing with its container", () => {
      const line = pipe("p", { x: 150, y: 150 }, { x: 150, y: 400 });
      const before = walls.cross([line], [wall("c")]).get("p")?.[0].at;
      const after = walls
        .cross([line], [wall("c", "sealed", { x: 100, y: 140 })])
        .get("p")?.[0].at;
      expect(before).toEqual({ x: 150, y: 198.2 });
      expect(after).toEqual({ x: 150, y: 238.2 });
    });

    it("should move a crossing along the wall with its line", () => {
      const at = (x: number): xy.XY | undefined =>
        walls
          .cross([pipe("p", { x, y: 150 }, { x, y: 300 })], [wall("c")])
          .get("p")?.[0].at;
      expect(at(150)).toEqual({ x: 150, y: 198.2 });
      expect(at(230)).toEqual({ x: 230, y: 198.2 });
    });

    it("should drop a crossing when its line leaves the container", () => {
      const out = walls.cross(
        [pipe("p", { x: 50, y: 150 }, { x: 50, y: 300 })],
        [wall("c")],
      );
      expect(out.size).toBe(0);
    });
  });
});
