// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Part } from "@/schematic/node/common/part";
import { Sketch } from "@/schematic/node/common/sketch";

/**
 * Mark is the part a wall draws where a line passes through it. A port is a flange
 * pair that sits on the outside of the wall, around a line that carries fluid. A
 * feedthrough is a stub with a flange and a ceramic insulator that the pins of its
 * wires pass through. A gland is a lock nut inside the wall, and a hex body and a dome
 * cap outside it that grip the cable.
 */
export type Mark = "port" | "feedthrough" | "gland";

/** MARKS holds the mark each kind of wall draws for a pipe and for a wire. A shield
 * and a scope draw none. */
const MARKS: Record<schematic.WallKind, Record<"pipe" | "wire", Mark | null>> = {
  sealed: { pipe: "port", wire: "feedthrough" },
  shield: { pipe: null, wire: null },
  enclosure: { pipe: "port", wire: "gland" },
  scope: { pipe: null, wire: null },
};

/** markOf returns the mark that a wall of kind draws where a wire, or a line that
 * carries fluid, passes through it, or null for none. */
export const markOf = (kind: schematic.WallKind, wire: boolean): Mark | null =>
  MARKS[kind][wire ? "wire" : "pipe"];

/** marks returns whether a wall of kind draws a mark for any line. */
export const marks = (kind: schematic.WallKind): boolean =>
  MARKS[kind].pipe != null || MARKS[kind].wire != null;

/** SHARE holds how close two lines that pass through a wall side by side may be before
 * they share one mark: a little more than the mark is wide. Each pipe takes its own
 * port. */
export const SHARE: Record<Mark, number> = { port: 0, feedthrough: 20, gland: 17 };

/**
 * MarkPlacement is how a mark sits on its line. The mark draws in a frame where x runs
 * along the line out of the container, from where the line crosses the middle of the
 * wall, and y runs across the line.
 */
export interface MarkPlacement {
  /** half is half the width of the line. */
  half: number;
  /** depth is how far each face of the wall is from the middle of the wall, along the
   * line. */
  depth: number;
  /** pins are where the wires that share the mark cross the wall, across the line.
   * The line that draws the mark is at 0. */
  pins: number[];
}

/** MarkShape is one path of a mark and how it paints. */
export interface MarkShape {
  d: string;
  fill?: string;
  stroke?: string;
  /** width is the width of the stroke. */
  width?: number;
  /** cap is the cap of the stroke, butt when absent. */
  cap?: "round";
}

const GROUND = "var(--pluto-gray-l0)";
const REST = "var(--pluto-gray-l9)";
/** HOLLOW is the gray of a port's flange: the rest gray at half strength on the
 * ground, as the wall of a vacuum space is. */
const HOLLOW = "var(--pluto-gray-l7)";
/** CERAMIC paints the insulator of a feedthrough: alumina, warm and matte, the same
 * in each theme. Its fill is oklch(60% 0.022 80) and its edge oklch(70% 0.022 80). */
const CERAMIC = { fill: "#877f72", edge: "#a69d8f" };

/** PEN is the width of the walls of a feedthrough's stub, as of a pipe's wall. */
const PEN = 1.5;
/** THICK is the depth past which a wall is a plate, which a feedthrough sits on. */
const THICK = 3;
/** CER is the length of a feedthrough's insulator, and TIP its pins past it. */
const CER = 8;
const TIP = 3.5;
/** NUT and BODY are how thick a gland's lock nut and its hex body are. */
const NUT = 2.6;
const BODY = 6;
/** CAP is how far a gland's dome cap reaches past its body. */
const CAP = 6;

const n = (v: number): number => Math.round(v * 100) / 100;

/** middle returns the center of the pins and how far they spread from it. */
const middle = (pins: number[]): [center: number, spread: number] => {
  const lo = Math.min(...pins);
  const hi = Math.max(...pins);
  return [(lo + hi) / 2, (hi - lo) / 2];
};

/** steel paints a solid part in the steel of a vessel's supports, lit on the edge at
 * its least x. */
const steel = (x: number, y: number, w: number, h: number, r: number): MarkShape[] => [
  {
    d: Sketch.rounded(x + w / 2, y + h / 2, w, h, Math.min(r, w / 2, h / 2)),
    fill: Sketch.STEEL.fill,
    stroke: Sketch.STEEL.edge,
    width: 1,
  },
  {
    d: `M${n(x + 0.6)} ${n(y + 1.2)}V${n(y + h - 1.2)}`,
    stroke: Sketch.STEEL.lit,
    width: 1,
    cap: "round",
  },
];

/** stubOf returns where a feedthrough's stub ends for a wall depth deep. */
const stubOf = (depth: number): number => depth + (depth > THICK ? 3 : 9);

const port = ({ half, depth }: MarkPlacement): MarkShape[] => {
  const { rings, seam } = Part.flange(depth, half);
  return [
    { d: rings.join(""), fill: HOLLOW },
    { d: seam, fill: GROUND },
  ];
};

// feedthrough draws the stub out of the wall in the hollow gray, its flange, then the
// insulator. On a plate, the stub stands on the plate. The pins show inside the stub
// and past the insulator, where the wires meet them.
const feedthrough = ({ depth, pins }: MarkPlacement): MarkShape[] => {
  const [c, spread] = middle(pins);
  const hw = Math.max(6, spread + 5);
  const plate = depth > THICK;
  const start = plate ? depth : -depth;
  const stub = stubOf(depth);
  const r = hw - PEN / 2;
  const { rings, seam } = Part.flange(stub - Part.FLANGE / 2, hw, c);
  const ceramic = stub + Part.FLANGE / 2;
  const inside = plate ? start : -depth - 0.5;
  return [
    {
      d: `M${n(start)} ${n(c - r)}H${n(stub)}V${n(c + r)}H${n(start)}Z`,
      fill: GROUND,
    },
    {
      d: `M${n(start)} ${n(c - r)}H${n(stub)}M${n(start)} ${n(c + r)}H${n(stub)}`,
      stroke: HOLLOW,
      width: PEN,
    },
    { d: rings.join(""), fill: HOLLOW },
    { d: seam, fill: GROUND },
    {
      d: pins.map((y) => `M${n(inside)} ${n(y)}H${n(stub - 3)}`).join(""),
      stroke: REST,
      width: 1,
    },
    {
      d: Sketch.rounded(ceramic + CER / 2, c, CER, 2 * hw - 5, 2.5),
      fill: CERAMIC.fill,
      stroke: CERAMIC.edge,
      width: 1,
    },
    {
      d: `M${n(ceramic + CER / 2)} ${n(c - hw + 3.5)}V${n(c + hw - 3.5)}`,
      stroke: GROUND,
      width: 1,
    },
    {
      d: pins
        .map((y) => `M${n(ceramic + CER - 1)} ${n(y)}H${n(ceramic + CER + TIP)}`)
        .join(""),
      stroke: REST,
      width: 1.3,
    },
  ];
};

// gland draws the lock nut on the inside face of the wall, then the dome cap and the
// hex body on the outside face, with two facets on the body.
const gland = ({ depth, pins }: MarkPlacement): MarkShape[] => {
  const [c, spread] = middle(pins);
  const cw = spread + 2.5;
  const nut = cw + 5;
  const t = depth;
  const tip = t + BODY + CAP;
  const cap =
    `M${n(t + BODY)} ${n(c - cw - 4)}L${n(tip - 1)} ${n(c - cw - 1.5)}` +
    `Q${n(tip)} ${n(c - cw - 1.2)} ${n(tip)} ${n(c - cw)}V${n(c + cw)}` +
    `Q${n(tip)} ${n(c + cw + 1.2)} ${n(tip - 1)} ${n(c + cw + 1.5)}` +
    `L${n(t + BODY)} ${n(c + cw + 4)}Z`;
  const facets = [-nut / 3, nut / 3]
    .map((y) => `M${n(t + 1)} ${n(c + y)}H${n(t + 5)}`)
    .join("");
  return [
    ...steel(-t - NUT, c - nut, NUT, 2 * nut, 0.6),
    { d: cap, fill: Sketch.STEEL.fill, stroke: Sketch.STEEL.edge, width: 1 },
    ...steel(t, c - nut, BODY, 2 * nut, 1),
    { d: facets, stroke: Sketch.STEEL.edge, width: 1 },
  ];
};

const DRAW: Record<Mark, (p: MarkPlacement) => MarkShape[]> = {
  port,
  feedthrough,
  gland,
};

/** drawMark returns the shapes of a mark, in paint order, in the frame of its
 * placement. */
export const drawMark = (mark: Mark, placement: MarkPlacement): MarkShape[] =>
  DRAW[mark](placement);

/** reachOf returns how far a mark reaches along its line, from its inside end to its
 * outside end, in the frame of its placement. */
export const reachOf = (mark: Mark, depth: number): [number, number] => {
  switch (mark) {
    case "port":
      return [depth, depth + Part.FLANGE];
    case "feedthrough": {
      const end = stubOf(depth) + Part.FLANGE / 2 + CER + TIP;
      return [depth > THICK ? depth : -depth - 0.5, end];
    }
    case "gland":
      return [-depth - NUT, depth + BODY + CAP];
  }
};
