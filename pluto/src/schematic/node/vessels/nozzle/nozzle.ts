// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type location, xy } from "@synnaxlabs/x";

import { Part } from "@/schematic/node/common/part";
import { Tube } from "@/schematic/tube";

/** FILLET is the radius of the curve that joins each pipe wall to a vessel wall. */
const FILLET = 5;
const { WALL } = Tube;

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

/** CLEAR is the length of neck between the end of the fillets and a nozzle's face. */
const CLEAR = 2.5;

/** LAP is how far a neck runs on under the flange on its face, in screen pixels, so no
 * seam shows where they meet. */
const LAP = 1;

/** STUB is how far a blind nozzle stands out of the wall, to the seam of its flange. */
const STUB = 12;

/** BLIND is the tube of a blind nozzle that no pipe holds, as a part draws for when no
 * pipe holds it. */
export const BLIND: Tube.Tube = { width: Tube.DEFAULT_WIDTH };

/** Flange is the flange of a nozzle, in the units of the vessel's drawing. */
export interface Flange {
  /** rings are the two rings. Fill them in the vessel's color. */
  rings: Part.Placed;
  /** seam is the gap between the rings. Fill it with the ground. */
  seam: Part.Placed;
}

/**
 * Neck is the short pipe of a nozzle, which is part of the vessel. The vessel draws it
 * on from its fillets to the face where the nozzle's pipe begins.
 */
export interface Neck {
  /** flanged stands a flange pair on the face. */
  flanged?: boolean;
  /** blind runs the neck of a nozzle that no pipe holds on as a stub, closed by a blind
   * flange when it is flanged and by a round cap when it is not. */
  blind?: boolean;
}

/** Opening is what a vessel draws where a pipe enters it. */
export interface Opening {
  /** covers are where the vessel wall opens across the pipe, where the fillets replace
   * the pipe walls, and the bore of the neck. Cut them from the wall. Outside what the
   * vessel holds, fill them with the ground, then with the vessel's fill. */
  covers: Part.Placed[];
  /** fillets are the two curves that join the pipe walls to the vessel wall. Stroke
   * them in the vessel's color. */
  fillets: string;
  /** necks are the walls of the neck, from the end of each fillet to the face, with
   * the cap that closes a blind stub. Stroke them in the vessel's color with flat ends,
   * so a pipe's look meets them at the face. Empty for an opening with no neck. */
  necks: string;
  /** flange is the nozzle's flange, in the vessel's color. Absent when it has none. On
   * a blind nozzle, it is the blind flange that closes the stub. */
  flange?: Flange;
  /** start is how far out of the frame's point, along the pipe, in screen pixels, the
   * face of a neck stands, clear of the fillets. The pipe and its look begin there. */
  start: number;
  /** stub is how far a blind stub stands out of the frame's point, to the outer face of
   * its blind flange or the outer edge of its cap, and how wide it is there, in screen
   * pixels. Absent for an opening that a pipe holds. */
  stub?: { reach: number; width: number };
}

const round = (v: number): number => Math.round(v * 100) / 100;

const pt = (p: xy.XY): string => `${round(p.x)},${round(p.y)}`;

// The tank and all of its covers must wind clockwise to form a single clip.
const poly = (points: xy.XY[]): string => {
  let area = 0;
  let prev = points[points.length - 1];
  for (const p of points) {
    area += prev.x * p.y - p.x * prev.y;
    prev = p;
  }
  if (area < 0) points.reverse();
  return `M${points.map(pt).join("L")}Z`;
};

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
 * short curve, and the curve never runs past the end of the wall's side. With a neck,
 * the vessel draws its nozzle: both pipe walls run on from their curves to a face clear
 * of the longer curve, where the pipe begins, and a flanged nozzle stands a flange pair
 * on the face. A blind nozzle that no pipe holds stands out of the wall as a stub,
 * closed by a blind flange when it is flanged and by a round cap when it is not. With
 * no neck, as on a cylinder, the opening ends at its curves. The frame is in the units
 * of the vessel's drawing, and scale is the screen pixels in one unit.
 */
export const opening = (
  { at, out, across, wall, reach }: Frame,
  tube: Tube.Tube,
  strokeWidth: number,
  scale: number = 1,
  nozzle?: Neck,
): Opening => {
  const P = (s: number, v: number): xy.XY =>
    xy.translate(at, xy.scale(across, s), xy.scale(out, v));
  const half = tube.width / 2 / scale;
  const pipeWall = WALL / scale;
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
  // The face stands clear of the fillets, as on a real nozzle. A blind flange sits on
  // the end of its stub, with its seam at the stub's length.
  const start = neck * scale + CLEAR;
  const flanged = nozzle?.flanged === true;
  const capped = nozzle?.blind === true && !flanged;
  const face =
    (nozzle?.blind === true ? Math.max(start, STUB - Part.FLANGE / 2) : start) / scale;
  // Where a round cap starts to close a blind stub.
  const end = Math.max(neck, STUB / scale - sp);
  // The neck runs on under the flange on its face.
  const top = nozzle == null ? neck : face + (flanged ? LAP / scale : 0);
  const outer = capped
    ? range(0, Math.PI, 9).map((t) => P(bore * Math.cos(t), end + bore * Math.sin(t)))
    : [P(bore, top), P(-bore, top)];
  const covers = [
    poly([...range(-bore, bore, SAMPLES).map((s) => P(s, wall(s) - deep)), ...outer]),
  ];
  let fillets = "";
  for (const { side, along, se, ve, vc, slope, start: from } of sides) {
    const Q = (s: number, v: number): xy.XY => P(side * s, v);
    const s1 = s0 - edge / 2;
    const len = Math.hypot(1, slope);
    const lift = (s: number): number =>
      deep * Math.hypot(1, (along(s + 0.25) - along(s - 0.25)) / 0.5);
    const curve = (t: number): xy.XY =>
      Q(
        (1 - t) ** 2 * sp + 2 * (1 - t) * t * sp + t * t * se,
        (1 - t) ** 2 * from + 2 * (1 - t) * t * vc + t * t * ve,
      );
    covers.push(
      poly([
        ...range(s1, se, SAMPLES)
          .slice(0, -1)
          .map((s) => Q(s, along(s) - lift(s))),
        Q(se + (slope * deep) / len, ve - deep / len),
        ...range(1, 0, 9).map(curve),
        Q(s0, from),
        Q(s0, along(s0) + edge),
        Q(s1, along(s1) + edge),
      ]),
    );
    fillets += `M${pt(Q(sp, from))}Q${pt(Q(sp, vc))} ${pt(Q(se, ve))}`;
  }
  // Each pipe wall runs on from the end of its own curve, so a curved wall that ends
  // one curve short of the other leaves no gap.
  const sweep = across.x * out.y - across.y * out.x > 0 ? 0 : 1;
  const [left, right] = sides.map(({ start: from }) => from);
  let necks = "";
  if (capped)
    necks =
      `M${pt(P(-sp, left))}L${pt(P(-sp, end))}` +
      `A${round(sp)},${round(sp)} 0 0 ${sweep} ${pt(P(sp, end))}L${pt(P(sp, right))}`;
  else if (nozzle != null)
    necks = sides
      .map(
        ({ side, start: from }) =>
          `M${pt(P(side * sp, from))}L${pt(P(side * sp, top))}`,
      )
      .join("");
  // Covers of many openings join into few paths, so each holds the box it fills.
  const placed = covers.map((d) => ({
    d,
    box: Part.bounds(d, { perPixel: 1 / scale }),
  }));
  const stub =
    nozzle?.blind === true
      ? {
          reach: capped ? (end + half) * scale : face * scale + Part.FLANGE,
          width: tube.width + (flanged ? 2 * Part.OUT : 0),
        }
      : undefined;
  if (!flanged) return { covers: placed, fillets, necks, start, stub };
  // The flange's frame runs in screen pixels along the pipe and across it.
  const k = 1 / scale;
  const f: Part.Frame = {
    origin: { x: round(at.x), y: round(at.y) },
    along: { x: round(out.x * k), y: round(out.y * k) },
    across: { x: round(across.x * k), y: round(across.y * k) },
  };
  const { rings, seam } = Part.flange(face * scale, tube.width / 2);
  return {
    covers: placed,
    fillets,
    necks,
    start,
    stub,
    flange: { rings: Part.place(rings.join(""), f), seam: Part.place(seam, f) },
  };
};
