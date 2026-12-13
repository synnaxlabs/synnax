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
import { Part } from "@/schematic/node/common/part";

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
  /** reach is how far across the pipe the wall runs before it turns onto the next side,
   * against across and then along it. */
  reach: [number, number];
}

/**
 * frame returns the frame of a pipe that leaves a vessel through side at the point at
 * on the middle of its wall. wall is where the wall sits across the pipe, straight
 * when absent, and reach is how far across the pipe it runs, with no end when absent.
 */
export const frame = (
  at: xy.XY,
  side: location.Outer,
  wall: (s: number) => number = () => 0,
  reach: [number, number] = [Infinity, Infinity],
): Frame => ({
  at,
  out: OUT[side],
  across: side === "top" || side === "bottom" ? { x: 1, y: 0 } : { x: 0, y: 1 },
  wall,
  reach,
});

/** CLEAR is the length of pipe between the end of the fillets and a nozzle's flange. */
const CLEAR = 2.5;

/** STUB is how far a blind nozzle stands out of the wall, to the seam of its flange. */
const STUB = 12;

/** BLIND is the tube of a blind nozzle that no pipe holds, as a part draws for when no
 * pipe holds it. */
export const BLIND: Handle.Tube = { width: 10, wall: 1.5 };

/** STUB_REACH is how far a blind stub reaches out of the middle of the wall, to the
 * outer face of its flange. */
export const STUB_REACH = STUB + Part.FLANGE / 2;

/** STUB_WIDTH is the width of a blind stub across its flange. */
export const STUB_WIDTH = BLIND.width + 2 * Part.OUT;

/** Flange is the flange of a nozzle, in the units of the vessel's drawing. */
export interface Flange {
  /** rings are the two rings. Fill them in the vessel's color. */
  rings: Part.Placed;
  /** seam is the gap between the rings. Fill it with the ground. */
  seam: Part.Placed;
}

/** Stub is the short pipe of a blind nozzle that no pipe holds. */
export interface Stub {
  /** bore is the inside of the stub. Fill it with the ground, then with the vessel's
   * fill. */
  bore: string;
  /** walls are the walls of the stub, with the cap that closes it when it has no
   * flange. Stroke them in the vessel's color. */
  walls: string;
}

/** Opening is what a vessel draws where a pipe enters it. */
export interface Opening {
  /** covers are where the vessel wall opens across the pipe, and where the fillets
   * replace the pipe walls. Cut them from the wall. Outside what the vessel holds, fill
   * them with the ground, then with the vessel's fill. */
  covers: Part.Placed[];
  /** fillets are the two curves that join the pipe walls to the vessel wall. Stroke
   * them in the vessel's color. */
  fillets: string;
  /** flange is the nozzle's flange, in the vessel's color. Absent when it has none. On
   * a blind nozzle, it is the blind flange that closes the stub. */
  flange?: Flange;
  /** stub is the stub of a blind nozzle that no pipe holds. */
  stub?: Stub;
  /** start is how far out of the frame's point, along the pipe, in screen pixels, the
   * flange stands, clear of the fillets. A pipe's other looks start there too. */
  start: number;
}

const round = (v: number): number => Math.round(v * 100) / 100;

const pt = (p: xy.XY): string => `${round(p.x)},${round(p.y)}`;

const poly = (points: xy.XY[]): string => `M${points.map(pt).join("L")}Z`;

const range = (a: number, b: number, n: number): number[] =>
  Array.from({ length: n }, (_, i) => a + ((b - a) * i) / (n - 1));

/** STEPS is how many halvings find where a fillet meets a curved vessel wall. */
const STEPS = 12;

/**
 * extent returns how far across the pipe, from s, a fillet of arms no longer than
 * fillet can meet the wall along, at most most. slope is the wall's slope.
 */
const extent = (
  slope: (s: number) => number,
  s: number,
  fillet: number,
  most: number,
): number => {
  const arm = (f: number): number => f * Math.hypot(1, slope(s + f));
  if (arm(most) <= fillet) return most;
  let [lo, hi] = [0, most];
  for (let i = 0; i < STEPS; i++) {
    const mid = (lo + hi) / 2;
    if (arm(mid) <= fillet) lo = mid;
    else hi = mid;
  }
  return lo;
};

/**
 * opening opens a vessel wall of stroke width strokeWidth where a pipe of tube enters
 * it. The wall opens between the pipe walls, and each pipe wall turns into the vessel
 * wall through a curve that meets the vessel wall along its tangent. The curve's two
 * arms are as long as each other and no longer than a fillet, so a steep wall gets a
 * short curve, and the curve never runs past the end of the wall's side. A flanged
 * nozzle also draws a flange pair clear of the curves. A blind nozzle that no pipe
 * holds stands out of the wall as a stub, closed by a blind flange when it is flanged
 * and by a round cap when it is not. The frame is in the units of the vessel's drawing,
 * and scale is the screen pixels in one unit.
 */
export const opening = (
  { at, out, across, wall, reach }: Frame,
  tube: Handle.Tube,
  strokeWidth: number,
  scale: number = 1,
  flanged: boolean = false,
  blind: boolean = false,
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
  const sides = ([-1, 1] as const).map((side, i) => {
    const along = (s: number): number => wall(side * s);
    const slopeAt = (s: number): number => along(s + 0.5) - along(s - 0.5);
    const most = Math.min(fillet, Math.max(0, reach[i] - sp));
    const f = extent(slopeAt, sp, fillet, most);
    const se = sp + f;
    const ve = along(se);
    const slope = slopeAt(se);
    const vc = ve - slope * f;
    return { side, along, se, ve, vc, slope, start: vc + f * Math.hypot(1, slope) };
  });
  const neck = Math.max(...sides.map(({ start }) => start));
  const covers: string[] = [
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
  // Covers of many openings join into few paths, so each holds the box it fills.
  const placed = covers.map((d) => ({
    d,
    box: Part.bounds(d, { perPixel: 1 / scale }),
  }));
  // The flange stands clear of the fillets, as on a real nozzle. Its frame runs in
  // screen pixels along the pipe and across it.
  const k = 1 / scale;
  const f: Part.Frame = {
    origin: { x: round(at.x), y: round(at.y) },
    along: { x: round(out.x * k), y: round(out.y * k) },
    across: { x: round(across.x * k), y: round(across.y * k) },
  };
  const flangeAt = (x0: number): Flange => {
    const { rings, seam } = Part.flange(x0, tube.width / 2);
    return { rings: Part.place(rings.join(""), f), seam: Part.place(seam, f) };
  };
  const start = neck * scale + CLEAR;
  if (!blind) {
    if (!flanged) return { covers: placed, fillets, start };
    return { covers: placed, fillets, start, flange: flangeAt(start) };
  }
  // A blind flange sits on the end of the stub, with its seam at the stub's length.
  const face = Math.max(start, STUB - Part.FLANGE / 2) / scale;
  const sweep = across.x * out.y - across.y * out.x > 0 ? 0 : 1;
  const cap = `A${round(sp)},${round(sp)} 0 0 ${sweep} `;
  const end = Math.max(neck, STUB / scale - sp);
  const inside = flanged
    ? poly([P(-sp, neck - edge), P(-sp, face), P(sp, face), P(sp, neck - edge)])
    : `M${pt(P(-sp, neck - edge))}L${pt(P(-sp, end))}${cap}${pt(P(sp, end))}` +
      `L${pt(P(sp, neck - edge))}Z`;
  const walls = flanged
    ? `M${pt(P(-sp, neck))}L${pt(P(-sp, face))}M${pt(P(sp, neck))}L${pt(P(sp, face))}`
    : `M${pt(P(-sp, neck))}L${pt(P(-sp, end))}${cap}${pt(P(sp, end))}L${pt(P(sp, neck))}`;
  const stub = { bore: inside, walls };
  if (!flanged) return { covers: placed, fillets, stub, start };
  return { covers: placed, fillets, stub, start, flange: flangeAt(face * scale) };
};
