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

/** Look is what a pipe draws where it meets a part: the part's ends look, or a mate,
 * the pipe's own ring of a flange whose face the part draws. */
export type Look = schematic.Ends | "mate";

/** Fitting is the look a line draws at one of its ends, and where. */
export interface Fitting {
  look: Look;
  /** at is how far into the line from its end the look starts. */
  at: number;
}

/** STANDOFF is half the width of a symbol's outline, so a fitting at a symbol starts
 * outside it. */
export const STANDOFF = 1;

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

/** shapes returns what a pipe of half width a draws for the look where it meets a
 * part. */
export const shapes = (look: Look, a: number): Shapes => {
  switch (look) {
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

/** frame returns the SVG transform that draws shapes at the end of points, where first
 * is true for the end at points[0], starting at along the line. It returns null for a
 * line with no length. */
export const frame = (points: xy.XY[], first: boolean, at: number): string | null => {
  const start = first ? points[0] : points[points.length - 1];
  const step = first ? 1 : -1;
  for (let i = first ? 1 : points.length - 2; i >= 0 && i < points.length; i += step) {
    const len = xy.distance(start, points[i]);
    if (len === 0) continue;
    const u = xy.scale(xy.sub(points[i], start), 1 / len);
    const o = xy.translate(start, xy.scale(u, at));
    return `matrix(${n(u.x)} ${n(u.y)} ${n(-u.y)} ${n(u.x)} ${n(o.x)} ${n(o.y)})`;
  }
  return null;
};
