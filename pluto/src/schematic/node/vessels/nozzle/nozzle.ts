// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type location, xy } from "@synnaxlabs/x";

import type { Handle } from "@/schematic/node/common/handle";

/** FILLET is the radius of the curve that joins each pipe wall to a vessel wall. */
const FILLET = 5;

/** SAMPLES is how many points a cover takes along a curved vessel wall. */
const SAMPLES = 13;

/** OUT is the direction out of a vessel through each of its sides. */
const OUT: Record<location.Outer, xy.XY> = {
  top: { x: 0, y: -1 },
  bottom: { x: 0, y: 1 },
  left: { x: -1, y: 0 },
  right: { x: 1, y: 0 },
};

/** Frame is where a pipe meets the wall of a vessel. */
export interface Frame {
  /** at is where the pipe's center line meets the middle of the wall. */
  at: xy.XY;
  /** out is the direction out of the vessel, along the pipe. */
  out: xy.XY;
  /** across is the direction across the pipe. */
  across: xy.XY;
  /** wall returns how far out of at the middle of the wall sits, at a distance across
   * the pipe. */
  wall: (s: number) => number;
}

/**
 * frame returns the frame of a pipe that leaves a vessel through side at the point at
 * on the middle of its wall. wall is where the wall sits across the pipe, straight
 * when absent.
 */
export const frame = (
  at: xy.XY,
  side: location.Outer,
  wall: (s: number) => number = () => 0,
): Frame => ({
  at,
  out: OUT[side],
  across: side === "top" || side === "bottom" ? { x: 1, y: 0 } : { x: 0, y: 1 },
  wall,
});

/** FACE is the thickness of one flange ring. */
const FACE = 2.5;
/** SEAM is the gap between the two rings of a flange pair. */
const SEAM = 1.5;
/** RIM is how far a flange ring stands out of the pipe's walls. */
const RIM = 3;
/** CLEAR is the length of pipe between the end of the fillets and a nozzle's flange. */
const CLEAR = 2.5;

/** Opening is what a vessel draws where a pipe enters it. */
export interface Opening {
  /** covers hide the vessel wall across the pipe, and the pipe walls where the fillets
   * replace them. Fill them with the ground, then with the vessel's fill. */
  covers: string[];
  /** fillets are the two curves that join the pipe walls to the vessel wall. Stroke
   * them in the vessel's color. */
  fillets: string;
  /** rings are the two rings of the nozzle's flange, empty when it has none. Fill them
   * in the vessel's color. */
  rings: string[];
  /** seam is the gap between the rings, empty when the nozzle has no flange. Fill it
   * with the ground. */
  seam: string;
}

const round = (v: number): number => Math.round(v * 100) / 100;

const pt = (p: xy.XY): string => `${round(p.x)},${round(p.y)}`;

const poly = (points: xy.XY[]): string => `M${points.map(pt).join("L")}Z`;

const range = (a: number, b: number, n: number): number[] =>
  Array.from({ length: n }, (_, i) => a + ((b - a) * i) / (n - 1));

/**
 * opening opens a vessel wall of stroke width strokeWidth where a pipe of tube enters
 * it. The wall opens between the pipe walls, and each pipe wall turns into the vessel
 * wall through a curve that meets the vessel wall along its tangent. A flanged nozzle
 * also draws a flange pair clear of the curves. The frame is in the units of the
 * vessel's drawing, and scale is the screen pixels in one unit.
 */
export const opening = (
  { at, out, across, wall }: Frame,
  tube: Handle.Tube,
  strokeWidth: number,
  scale: number = 1,
  flanged: boolean = false,
): Opening => {
  const P = (s: number, v: number): xy.XY =>
    xy.translate(at, xy.scale(across, s), xy.scale(out, v));
  const half = tube.width / 2 / scale;
  const pipeWall = tube.wall / scale;
  const fillet = FILLET / scale;
  // The middle and the inner edge of each pipe wall.
  const [sp, s0] = [half - pipeWall / 2, half - pipeWall];
  // The wall opens across the bore. In a jacket, the bore is the inner tube's, so the
  // inner tube's walls run on into the vessel wall.
  const bore = (tube.inner == null ? half : tube.inner / 2 / scale) - pipeWall;
  // How far into the vessel a cover reaches past the middle of its wall, so it hides
  // the whole stroke.
  const deep = (strokeWidth / 2 + 0.5) / scale;
  const edge = 1 / scale;
  const sides = ([-1, 1] as const).map((side) => {
    const along = (s: number): number => wall(side * s);
    const se = sp + fillet;
    const ve = along(se);
    const slope = along(se + 0.5) - along(se - 0.5);
    const vc = ve - slope * fillet;
    return { side, along, se, ve, vc, slope, start: vc + fillet };
  });
  const neck = Math.max(...sides.map(({ start }) => start));
  const covers = [
    poly([
      ...range(-bore, bore, SAMPLES).map((s) => P(s, wall(s) - deep)),
      P(bore, neck),
      P(-bore, neck),
    ]),
  ];
  let fillets = "";
  for (const { side, along, se, ve, vc, slope, start } of sides) {
    const Q = (s: number, v: number): xy.XY => P(side * s, v);
    const s1 = s0 - edge / 2;
    const len = Math.hypot(1, slope);
    const lift = (s: number): number =>
      deep * Math.hypot(1, (along(s + 0.25) - along(s - 0.25)) / 0.5);
    const curve = (t: number): xy.XY =>
      Q(
        (1 - t) ** 2 * sp + 2 * (1 - t) * t * sp + t * t * se,
        (1 - t) ** 2 * start + 2 * (1 - t) * t * vc + t * t * ve,
      );
    covers.push(
      poly([
        ...range(s1, se, SAMPLES)
          .slice(0, -1)
          .map((s) => Q(s, along(s) - lift(s))),
        Q(se + (slope * deep) / len, ve - deep / len),
        ...range(1, 0, 9).map(curve),
        Q(s0, start),
        Q(s0, along(s0) + edge),
        Q(s1, along(s1) + edge),
      ]),
    );
    fillets += `M${pt(Q(sp, start))}Q${pt(Q(sp, vc))} ${pt(Q(se, ve))}`;
  }
  if (!flanged) return { covers, fillets, rings: [], seam: "" };
  // The flange stands clear of the fillets, as on a real nozzle.
  const v0 = neck + CLEAR / scale;
  const reach = half + RIM / scale;
  const band = (v1: number, v2: number): string =>
    poly([P(-reach, v1), P(reach, v1), P(reach, v2), P(-reach, v2)]);
  const [face, seamWidth] = [FACE / scale, SEAM / scale];
  return {
    covers,
    fillets,
    rings: [
      band(v0, v0 + face),
      band(v0 + face + seamWidth, v0 + 2 * face + seamWidth),
    ],
    seam: band(v0 + face, v0 + face + seamWidth),
  };
};
