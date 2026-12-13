// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";

import { Part } from "@/schematic/node/common/part";

const n = (v: number): number => Math.round(v * 100) / 100;

/** box is a rectangle from x0 to x1 and y0 to y1 with corners of radius r. */
const box = (x0: number, x1: number, y0: number, y1: number, r: number = 0): string => {
  const k = Math.min(r, (x1 - x0) / 2, (y1 - y0) / 2);
  if (k <= 0) return `M${n(x0)} ${n(y0)}H${n(x1)}V${n(y1)}H${n(x0)}Z`;
  const a = `A${n(k)} ${n(k)} 0 0 1`;
  return (
    `M${n(x0 + k)} ${n(y0)}H${n(x1 - k)}${a} ${n(x1)} ${n(y0 + k)}V${n(y1 - k)}` +
    `${a} ${n(x1 - k)} ${n(y1)}H${n(x0 + k)}${a} ${n(x0)} ${n(y1 - k)}V${n(y0 + k)}` +
    `${a} ${n(x0 + k)} ${n(y0)}Z`
  );
};

const poly = (points: Array<[number, number]>): string =>
  `M${points.map(([x, y]) => `${n(x)} ${n(y)}`).join("L")}Z`;

const dot = (x: number, y: number, r: number): string =>
  `M${n(x - r)} ${n(y)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r)} ${n(y)}` +
  `A${n(r)} ${n(r)} 0 1 0 ${n(x - r)} ${n(y)}Z`;

/** Look is what a line draws where it meets a part: the ends look of a symbol or a tee,
 * a mate, or the body of an olet or block tee. A mate is the pipe's own ring of a
 * flange whose face the symbol draws. */
export type Look = schematic.Ends | "mate" | "olet" | "block";

/** Fitting is the look a line draws at one of its ends, and where. */
export interface Fitting {
  look: Look;
  /** at is how far into the line from its end the look starts. */
  at: number;
  /** half is the half width the look draws for, the line's own when absent. */
  half?: number;
}

/** STANDOFF is half the width of a symbol's outline, so a fitting at a symbol starts
 * outside it. */
export const STANDOFF = 1;

/** RISE is how far each ends look stands out of the walls of its line. */
const RISE: Record<schematic.Ends, number> = {
  plain: 0,
  welded: 0.75,
  flanged: 3,
  socket_weld: 1.5,
  tri_clamp: 2,
  grooved: 4.5,
  compression: 2,
};

/** armAt returns how far from a tee's center the ends look starts on each arm, where
 * reach is the widest half width of the arms: past the fillets, and far enough out
 * that the looks on two arms at a right angle do not touch. */
export const armAt = (look: schematic.Ends, reach: number): number =>
  Math.max(reach + 2.5, reach + RISE[look] + 1.5);

/** LENGTH is how far along its line each look runs past where it starts. */
const LENGTH: Record<Exclude<Look, "block">, number> = {
  plain: 0,
  welded: 1.5,
  flanged: 7.5,
  socket_weld: 5.5,
  tri_clamp: 5,
  grooved: 6,
  compression: 5,
  mate: 4,
  olet: 4,
};

/** extent returns how far into a line of half width a from its end the fitting runs. A
 * block centers on where it starts, so it runs on for its half side. */
export const extent = ({ look, at, half }: Fitting, a: number): number =>
  at + (look === "block" ? (half ?? a) : LENGTH[look]);

/**
 * Shapes are what a pipe draws for a fitting at its end, in a frame where x runs from
 * the part's handle into the pipe and y runs across it. walls draw with the pipe's
 * walls, so its bore covers their middle. over draws over the whole pipe in its color,
 * and ground draws over that in the canvas's ground.
 */
export interface Shapes {
  walls: string;
  over: string;
  ground: string;
}

const NONE: Shapes = { walls: "", over: "", ground: "" };

/** shapes returns what a pipe of half width a draws for the look. A block draws a
 * square of half side a. */
const shapes = (look: Look, a: number): Shapes => {
  switch (look) {
    case "olet":
      return {
        ...NONE,
        walls: poly([
          [-1.5, -a - 3],
          [0, -a - 3],
          [4, -a],
          [4, a],
          [0, a + 3],
          [-1.5, a + 3],
        ]),
      };
    case "block":
      return { ...NONE, over: box(-a, a, -a, a, 2) };
    case "plain":
      return NONE;
    case "mate": {
      // The pipe ends under the part's outline, short of the face, so a seam from the
      // pipe's end shows from the face out, with no pipe between them.
      const { ring, seam } = Part.mate(-STANDOFF, a);
      return { ...NONE, over: ring, ground: seam };
    }
    case "welded":
      return { ...NONE, over: box(0, 1.5, -a - 0.75, a + 0.75, 0.75) };
    case "flanged": {
      const { rings, seam } = Part.flange(0, a);
      return { ...NONE, over: rings.join(""), ground: seam };
    }
    case "socket_weld":
      return {
        ...NONE,
        walls: poly([
          [0, -a - 1.5],
          [4, -a - 1.5],
          [5.5, -a],
          [5.5, a],
          [4, a + 1.5],
          [0, a + 1.5],
        ]),
      };
    case "tri_clamp":
      return {
        ...NONE,
        over:
          box(0, 5, -a - 2, a + 2, 2) +
          box(2, 3, -a - 4, -a - 1) +
          dot(2.5, -a - 4.5, 1.5),
      };
    case "grooved":
      return {
        ...NONE,
        over:
          box(0, 6, -a - 2, a + 2, 1.5) +
          box(1.5, 4.5, -a - 4.5, -a - 1, 0.75) +
          box(1.5, 4.5, a + 1, a + 4.5, 0.75),
      };
    case "compression": {
      const h = (a + 2) / 2;
      return {
        ...NONE,
        over: box(0, 5, -a - 2, a + 2, 0.75),
        ground:
          box(0.75, 4.25, -h - 0.375, -h + 0.375) +
          box(0.75, 4.25, h - 0.375, h + 0.375),
      };
    }
  }
};

/** frame returns the frame that draws shapes at the end of points, where first is true
 * for the end at points[0], starting at along the line. It returns null for a line
 * with no length. */
const frame = (points: xy.XY[], first: boolean, at: number): Part.Frame | null => {
  const start = first ? points[0] : points[points.length - 1];
  const step = first ? 1 : -1;
  for (let i = first ? 1 : points.length - 2; i >= 0 && i < points.length; i += step) {
    const len = xy.distance(start, points[i]);
    if (len === 0) continue;
    const u = xy.scale(xy.sub(points[i], start), 1 / len);
    const o = xy.translate(start, xy.scale(u, at));
    return {
      origin: { x: n(o.x), y: n(o.y) },
      along: { x: n(u.x), y: n(u.y) },
      across: { x: n(-u.y), y: n(u.x) },
    };
  }
  return null;
};

/** Placed is the shapes of a fitting at the end of its line, in the line's units. */
interface Placed {
  walls: Part.Placed;
  over: Part.Placed;
  ground: Part.Placed;
}

/** place returns the shapes of fitting at the end of points that first names, for a
 * line of half width half. It returns null for a line with no length. */
const place = (
  { look, at, half: own }: Fitting,
  points: xy.XY[],
  first: boolean,
  half: number,
): Placed | null => {
  const f = frame(points, first, at);
  if (f == null) return null;
  const { walls, over, ground } = shapes(look, own ?? half);
  return {
    walls: Part.place(walls, f),
    over: Part.place(over, f),
    ground: Part.place(ground, f),
  };
};

/** Paint is how a path of fittings fills: in the line's color, or in the ground. */
export type Paint = "color" | "ground";

/**
 * Painted is what the fittings at the ends of a line draw, in the line's units, in as
 * few paths as paint the same. walls draw with the line's walls in its color, and over
 * draws over every line, in paint order.
 */
export interface Painted {
  walls: string[];
  over: Array<Part.Joined<Paint>>;
}

/** paint returns what the fittings at the first and last points of a line of half
 * width half draw. A line with no length draws none. */
export const paint = (
  ends: Array<Fitting | undefined>,
  points: xy.XY[],
  half: number,
): Painted => {
  const walls: Array<Part.Piece<Paint>> = [];
  const over: Array<Part.Piece<Paint>> = [];
  ends.forEach((fitting, i) => {
    if (fitting == null) return;
    const placed = place(fitting, points, i === 0, half);
    if (placed == null) return;
    walls.push({ paint: "color", ...placed.walls });
    over.push(
      { paint: "color", ...placed.over },
      { paint: "ground", ...placed.ground },
    );
  });
  return { walls: Part.join(walls).map(({ d }) => d), over: Part.join(over) };
};
