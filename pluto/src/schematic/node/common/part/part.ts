// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";

import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";
import { Tube } from "@/schematic/tube";

const { WALL } = Tube;
/** FACE is the thickness of one flange ring. */
const FACE = 2.5;
/** SEAM is the gap between the two rings of a flange pair, as wide as a ring. */
const SEAM = 2.5;
/** HALF is half the length of a flange pair, from its seam to an outer face. */
const HALF = FACE + SEAM / 2;
/** FLANGE is the length of a flange pair along its pipe: two rings and their seam. */
export const FLANGE = 2 * FACE + SEAM;
/** OUT is how far a flange ring stands out of the pipe's walls. */
export const OUT = 3;

/** LIGHT is the strength of the lighter marks inside a part, such as its vanes. */
const LIGHT = 0.6;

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

const bar = (x: number, y0: number, y1: number): string => `M${n(x)} ${n(y0)}V${n(y1)}`;

/** capsule is a bar of half width r with round ends, from x0, y0 to x1, y1. */
const capsule = (x0: number, y0: number, x1: number, y1: number, r: number): string => {
  const len = Math.hypot(x1 - x0, y1 - y0);
  const [nx, ny] = [(-(y1 - y0) / len) * r, ((x1 - x0) / len) * r];
  const arc = `A${n(r)} ${n(r)} 0 0 0`;
  return (
    `M${n(x0 + nx)} ${n(y0 + ny)}L${n(x1 + nx)} ${n(y1 + ny)}` +
    `${arc} ${n(x1 - nx)} ${n(y1 - ny)}L${n(x0 - nx)} ${n(y0 - ny)}` +
    `${arc} ${n(x0 + nx)} ${n(y0 + ny)}Z`
  );
};

const dot = (x: number, y: number, r: number): string =>
  `M${n(x - r)} ${n(y)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r)} ${n(y)}` +
  `A${n(r)} ${n(r)} 0 1 0 ${n(x - r)} ${n(y)}Z`;

/** fill fills d in the part's color, or in the ground when ground is true. */
const fill = (d: string, ground: boolean = false): string =>
  ground ? Sketch.fill(d, Sketch.GROUND) : Sketch.fill(d, Sketch.COLOR, Custom.SOLID);

interface StrokeOptions {
  /** light draws the stroke at the strength of a part's lighter marks. */
  light?: boolean;
  cap?: "round" | "butt";
  /** dots draws the stroke as a row of dots. */
  dots?: boolean;
}

/** stroke strokes d in the part's color at width w. */
const stroke = (
  d: string,
  w: number,
  { light = false, cap = "round", dots = false }: StrokeOptions = {},
): string =>
  `<path d="${d}" fill="none" stroke="${Sketch.COLOR}" ` +
  `stroke-width="${n(w)}" stroke-linecap="${cap}"` +
  `${light ? ` opacity="${LIGHT}"` : ""}${dots ? ' stroke-dasharray="0.01 2.2"' : ""} />`;

const ring = (x0: number, x1: number, a: number, y: number = 0): string =>
  box(x0, x1, y - a - OUT, y + a + OUT, 0.75);

/** Flange is a flange pair as path data, along x on a pipe centered on y = 0 or on the
 * y that it names. */
export interface Flange {
  /** rings are the two rings. Fill them in the color of what owns them. */
  rings: [string, string];
  /** seam is the gap between the rings. Fill it with the ground, which hides the pipe
   * between them. */
  seam: string;
}

/** Mate is the half of a flange pair that a pipe draws against a flange face that a
 * symbol draws, as path data along x on a pipe centered on y = 0 or on the y that it
 * names. */
export interface Mate {
  /** ring is the pipe's ring. Fill it in the pipe's color. */
  ring: string;
  /** seam is the gap between the face and the ring. Fill it with the ground. */
  seam: string;
}

/** mate returns the half of a flange pair that meets a flange face at x0, on a pipe of
 * half width a along y: the seam, then one ring. */
export const mate = (x0: number, a: number, y: number = 0): Mate => ({
  ring: ring(x0 + SEAM, x0 + SEAM + FACE, a, y),
  seam: box(x0, x0 + SEAM, y - a - OUT, y + a + OUT),
});

/** flange returns the flange pair that starts at x0 on a pipe of half width a along y,
 * the drawing that every flange takes: on a part, at the end of a pipe, and on a
 * nozzle. */
export const flange = (x0: number, a: number, y: number = 0): Flange => {
  const { ring: second, seam } = mate(x0 + FACE, a, y);
  return { rings: [ring(x0, x0 + FACE, a, y), second], seam };
};

/** flanges draws a flange pair centered at x on a pipe of half width a. */
const flanges = (x: number, a: number): string => {
  const { rings, seam } = flange(x - HALF, a);
  return fill(rings[0]) + fill(seam, true) + fill(rings[1]);
};

/** Extent is how far a part reaches from the point its pipe meets, on each side. */
interface Extent {
  x0: number;
  x1: number;
  y0: number;
  y1: number;
}

/** Drawn is a part for one pipe width: its shapes, in pass order, and its extent. */
export interface Drawn extends Extent, Pick<Sketch.Sketch, "padding"> {
  shapes: string;
}

/** Part draws a part on a pipe of half width a, along x, with the pipe meeting it at
 * the origin. */
type Part = (a: number, px: number, tubes?: Custom.Tubes) => Drawn;

const around = (a: number, x: number): Extent => ({
  x0: -x,
  x1: x,
  y0: -a - OUT,
  y1: a + OUT,
});

/** body draws a closed body, such as a filter's, that hides the pipe inside it. */
const body = (d: string, inner: string): string => fill(d) + fill(inner, true);

interface ArrestorOptions {
  /** elements is the count of flame elements: two for a detonation arrestor. */
  elements?: number;
  /** heavy doubles the walls, so the body withstands an explosion inside it. */
  heavy?: boolean;
  /** hood domes the outlet, for an element rated to hold a flame that burns on it. */
  hood?: boolean;
}

const arrestor =
  ({ elements = 1, heavy = false, hood = false }: ArrestorOptions) =>
  (a: number, px: number, tubes?: Custom.Tubes): Drawn => {
    const wall = heavy ? 2 * WALL : WALL;
    // Size the body and its mesh in drawing units. Only the openings follow the pipe.
    const radius = a * px;
    const [L, T] = [4 * radius + 5 * (elements - 1), 6];
    const bore = (key: string) => ((tubes?.get(key) ?? 2 * radius) / 2 - WALL) / px;
    const inlet = bore("1");
    const outlet = bore("2");
    const height = 3 * radius - wall;
    const hi = Math.max(height, inlet, outlet);
    const end = (s: number): string =>
      hood
        ? `C${n(L - T + 9)} ${n(s * hi)} ${n(L + 2)} ${n(s * (outlet + 5))} ` +
          `${n(L + 2)} ${n(s * outlet)}`
        : `L${n(L)} ${n(s * outlet)}`;
    const side = (s: number): string =>
      `M${n(-L - 1)} ${n(s * inlet)}H${n(-L)}L${n(-L + T)} ${n(s * hi)}` +
      `H${n(L - T)}${end(s)}h1`;
    const back = hood
      ? `C${n(L + 2)} ${n(outlet + 5)} ${n(L - T + 9)} ${n(hi)} ${n(L - T)} ${n(hi)}`
      : `L${n(L - T)} ${n(hi)}`;
    const inside =
      `${side(-1)}V${n(outlet)}h-1${back}` +
      `H${n(-L + T)}L${n(-L)} ${n(inlet)}H${n(-L - 1)}Z`;
    const r = hi - 1.5;
    const steps = Math.max(2, Math.round((2 * (height - 1.5)) / 4.5));
    const rungs = Array.from(
      { length: steps - 1 },
      (_, k) => -r + ((k + 1) * 2 * r) / steps,
    );
    const element = (x: number): string => {
      const bars = rungs.map((y) => `M${n(x - 2.5)} ${n(y)}H${n(x + 2.5)}`).join("");
      return `M${n(x - 2.5)} ${n(-r)}V${n(r)}M${n(x + 2.5)} ${n(-r)}V${n(r)}${bars}`;
    };
    const xs = Array.from({ length: elements }, (_, k) => -5 * (elements - 1) + 10 * k);
    return {
      shapes:
        stroke(side(-1) + side(1), 2 * wall, { cap: "butt" }) +
        fill(inside, true) +
        stroke(xs.map(element).join(""), 0.75, { light: true, cap: "butt" }),
      x0: -L - 1,
      x1: L + (hood ? 3 : 1),
      y0: -hi - 2 * wall,
      y1: hi + 2 * wall,
      padding: { top: wall, bottom: wall, left: hood ? 2 : 0, right: 0 },
    };
  };

/** How far a thermowell reaches past the pipe center by default. */
export const WELL_TIP = 2;

export const well = (a: number, tip = WELL_TIP): Drawn => ({
  shapes:
    fill(box(-2.75, 2.75, -a - 7.5, -a - 5, 0.75)) +
    fill(box(-1.25, 1.25, -a - 5.5, tip, 1.25)),
  x0: -4,
  x1: 4,
  y0: -a - 7.5,
  y1: a,
});

/** PARTS draws each line part by its kind. */
const PARTS = {
  flange: (a) => ({ shapes: flanges(0, a), ...around(a, HALF) }),
  cap: (a, px) => {
    const wall = WALL / px;
    const r = a - wall;
    const depth = Math.max(5, wall + 0.5);
    const outer = `M-0.5 ${n(-a)}H1.5A${n(depth)} ${n(a)} 0 0 1 1.5 ${n(a)}H-0.5Z`;
    const inner = `M-1 ${n(-r)}H1.5A${n(depth - wall)} ${n(r)} 0 0 1 1.5 ${n(r)}H-1Z`;
    return { shapes: body(outer, inner), x0: -1, x1: 1.5 + depth, y0: -a, y1: a };
  },
  blind: (a) => ({ shapes: flanges(0, a), ...around(a, HALF) }),
  spectacle: (a, px) => spectacle(a, px, false),
  spectacleClosed: (a, px) => spectacle(a, px, true),
  strainer: (a) => ({
    shapes:
      body(capsule(-3, 0, 8, 11, 4.25), capsule(-3, 0, 8, 11, 4.25 - WALL)) +
      stroke("M2 5L7.5 10.5", 1.2, { light: true, dots: true }),
    x0: -8,
    x1: 13,
    y0: -a,
    y1: 16,
  }),
  bellows: (a, px) => {
    const h = a - WALL / px;
    const ribs = Array.from({ length: 4 }, (_, k) => bar(-6 + 4 * k, -h, h)).join("");
    return {
      shapes:
        stroke(ribs, 1, { light: true, cap: "butt" }) +
        flanges(-9.5, a) +
        flanges(9.5, a),
      ...around(a, 9.5 + HALF),
    };
  },
  union: (a) => {
    const h = a + 2.5;
    return {
      shapes:
        fill(box(-6.5, -4, -a - 1, a + 1, 0.75)) +
        fill(box(4, 6.5, -a - 1, a + 1, 0.75)) +
        fill(box(-4, 4, -h, h, 1)) +
        fill(box(-3.25, 3.25, -h / 2 - 0.375, -h / 2 + 0.375), true) +
        fill(box(-3.25, 3.25, h / 2 - 0.375, h / 2 + 0.375), true),
      x0: -6.5,
      x1: 6.5,
      y0: -h,
      y1: h,
    };
  },
  sight: (a, px) => {
    const r = a - WALL / px;
    // Each pair's inner ring laps the glass by 0.25, so the glass meets it.
    const x = 4.75 + HALF;
    return {
      shapes:
        flanges(-x, a) +
        flanges(x, a) +
        fill(box(-5, 5, -a, -r), true) +
        fill(box(-5, 5, r, a), true) +
        stroke(`M-5 ${n(-r + 0.4)}H5M-5 ${n(r - 0.4)}H5`, 0.75, {
          light: true,
          cap: "butt",
        }) +
        stroke(`M-5 ${n(-a - 1.75)}H5M-5 ${n(a + 1.75)}H5`, 1, { cap: "butt" }),
      ...around(a, x + HALF),
    };
  },
  vent: (a, px) => {
    // A gooseneck: the pipe turns back on itself and ends open, facing down the line.
    const D = a + 3.5;
    const leg = 5;
    const neck = (k: number, back: number): string => {
      const [R1, R2] = [D + a - k, D - a + k];
      return (
        `M${n(-back)} ${n(-a + k)}H0A${n(R1)} ${n(R1)} 0 0 1 0 ${n(2 * D + a - k)}` +
        `H${n(-leg - back)}V${n(2 * D - a + k)}H0A${n(R2)} ${n(R2)} 0 0 0 0 ${n(a - k)}` +
        `H${n(-back)}Z`
      );
    };
    return {
      shapes: body(neck(0, 0.5 / px), neck(WALL / px, 1 / px)),
      x0: -leg - 1 / px,
      x1: D + a,
      y0: -a,
      y1: 2 * D + a,
    };
  },
  drain: (a) => ({
    shapes: stroke(`M3 ${n(-a - 3)}L8 ${n(-a + 1)}V${n(a - 1)}L3 ${n(a + 3)}`, WALL),
    // The inlet reaches the origin. The drain itself starts three units past it.
    padding: { left: 10, right: 0, top: 0, bottom: 0 },
    x0: -1,
    x1: 9,
    y0: -a - 4,
    y1: a + 4,
  }),
  tap: (a, px) => {
    const top = -a - 6;
    const inside = -a + WALL / px;
    return {
      shapes:
        body(
          box(-2.25, 2.25, top, inside),
          box(-0.75, 0.75, top - 0.5, inside + 0.5 / px),
        ) +
        fill(box(-3.25, 3.25, top - 3.5, top, 0.75)) +
        fill(box(-1.5, -0.75, top - 3, top - 0.5), true) +
        fill(box(0.75, 1.5, top - 3, top - 0.5), true),
      x0: -4,
      x1: 4,
      y0: top - 3.5,
      y1: a,
    };
  },
  well: (a) => well(a),
  filter: (a) => {
    const h = a + 3;
    const count = 7;
    const y0 = -h + WALL + 1;
    const zig = Array.from(
      { length: count },
      (_, k) =>
        `${k > 0 ? "L" : "M"}${k % 2 === 1 ? 2 : -2} ${n(y0 + (k * -2 * y0) / (count - 1))}`,
    ).join("");
    return {
      shapes:
        body(
          box(-9, 9, -h, h, 3),
          box(-9 + WALL, 9 - WALL, -h + WALL, h - WALL, 3 - WALL),
        ) + stroke(zig, 1, { light: true }),
      x0: -9,
      x1: 9,
      y0: -h,
      y1: h,
    };
  },
  cone: (a, px) => ({
    shapes:
      flanges(-8, a) +
      stroke(
        `M-5 ${n(-a + (WALL + 0.5) / px)}L7 0L-5 ${n(a - (WALL + 0.5) / px)}`,
        1.2,
        {
          light: true,
          dots: true,
        },
      ),
    x0: -8 - HALF,
    x1: 8,
    y0: -a - OUT,
    y1: a + OUT,
  }),
  orifice: (a, px) => {
    const r = a - WALL / px;
    // The lips leave a 3 px opening, or half the bore of a pipe too thin for one.
    const open = Math.min(1.5, r / 2);
    const lip = (s: number): string =>
      `M-6 ${n(-s * r)}Q0 ${n(s * (r - 2 * open))} 6 ${n(-s * r)}Z`;
    return { shapes: fill(lip(1) + lip(-1)), x0: -6, x1: 6, y0: -a, y1: a };
  },
  plate: (a) => {
    const top = -a - OUT;
    return {
      shapes:
        flanges(0, a) +
        fill(box(-0.75, 0.75, top - 5, top + 0.5) + dot(0, top - 6.5, 2)) +
        fill(dot(0, top - 6.5, 0.9), true),
      x0: -HALF,
      x1: HALF,
      y0: top - 8.5,
      y1: a + OUT,
    };
  },
  straightener: (a, px) => {
    const r = a - WALL / px;
    const vanes = [-r / 2, 0, r / 2].map((y) => `M-5 ${n(y)}H5`).join("");
    return {
      shapes:
        flanges(-8, a) +
        flanges(8, a) +
        stroke(vanes, 0.75, { light: true, cap: "butt" }),
      ...around(a, 8 + HALF),
    };
  },
  heater: (a) => {
    const wraps = [-6, -2, 2, 6]
      .map((x) => `M${n(x - 1.5)} ${n(-a - 1)}L${n(x + 1.5)} ${n(a + 1)}`)
      .join("");
    return {
      shapes:
        stroke(wraps, WALL) +
        fill(box(-3, 3, -a - 7, -a - 2.5, 0.75) + box(-0.75, 0.75, -a - 3, -a + 0.5)),
      x0: -8,
      x1: 8,
      y0: -a - 7,
      y1: a + 2,
    };
  },
  spray: (a) => {
    const fan = [-4, 0, 4].map((y) => `M8 ${n(y / 3)}L14 ${n(y)}`).join("");
    return {
      shapes:
        fill(
          poly([
            [-0.5, -a],
            [0, -a],
            [5, -2],
            [5, 2],
            [0, a],
            [-0.5, a],
          ]),
        ) + stroke(fan, 1.2, { light: true, dots: true }),
      x0: -1,
      x1: 15,
      y0: -a,
      y1: a,
    };
  },
  bell: (a, px) => {
    const wall = WALL / px;
    const neck = Math.min(2, (a - wall) * 0.75);
    const half = (s: number, k: number): string =>
      `${n(s * (a - k))}L4 ${n(s * (a - neck - k))}Q10 ${n(s * (a - 0.75 * neck - k))} 16 ` +
      `${n(s * (a + 6 - k))}`;
    const back = (k: number): string =>
      `Q10 ${n(a - 0.75 * neck - k)} 4 ${n(a - neck - k)}L0 ${n(a - k)}`;
    const outer = `M-0.5 ${n(-a)}L0 ${half(-1, 0)}L16 ${n(a + 6)}${back(0)}L-0.5 ${n(a)}Z`;
    const inner =
      `M-1 ${n(-a + wall)}L0 ${half(-1, wall)}L16 ${n(a + 6 - wall)}${back(wall)}` +
      `L-1 ${n(a - wall)}Z`;
    return { shapes: body(outer, inner), x0: -1, x1: 16, y0: -a - 6, y1: a + 6 };
  },
  disc: (a, px) => ({
    shapes:
      flanges(0, a) +
      stroke(`M2.5 ${n(-a + WALL / px)}Q8 0 2.5 ${n(a - WALL / px)}`, WALL),
    x0: -HALF,
    x1: 8,
    y0: -a - OUT,
    y1: a + OUT,
  }),
  mixer: (a, px) => {
    const h = (a - WALL / px) * 0.6;
    const s = (k: number): string =>
      `M-8 ${n(-k * h)}C-4 ${n(-k * h)} -4 ${n(k * h)} 0 ${n(k * h)}` +
      `C4 ${n(k * h)} 4 ${n(-k * h)} 8 ${n(-k * h)}`;
    return {
      shapes:
        flanges(-11, a) + flanges(11, a) + stroke(s(1) + s(-1), 1, { light: true }),
      ...around(a, 11 + HALF),
    };
  },
  quick: (a) => {
    const lever = (k: number): string =>
      `M-1.5 ${n(k * (a + 2))}L-6.5 ${n(k * (a + 5))}`;
    return {
      shapes:
        fill(box(-4, 4, -a - 2, a + 2, 1.5)) +
        fill(box(-0.4, 0.4, -a - 2, a + 2), true) +
        stroke(lever(-1) + lever(1), 1.5) +
        fill(dot(-7, -a - 5.3, 1.3) + dot(-7, a + 5.3, 1.3)),
      x0: -8.5,
      x1: 4,
      y0: -a - 6.6,
      y1: a + 6.6,
    };
  },
  flameArrestor: arrestor({}),
  detonationArrestor: arrestor({ elements: 2 }),
  explosionArrestor: arrestor({ heavy: true }),
  fireArrestor: arrestor({ hood: true }),
  fireDetonationArrestor: arrestor({ elements: 2, hood: true }),
} as const satisfies Record<string, Part>;

function spectacle(a: number, px: number, closed: boolean): Drawn {
  const y = -a - 10;
  const solid = closed ? "" : ` class="${Custom.SOLID}"`;
  const paddle =
    `<circle cx="0" cy="${n(y)}" r="4.25" ` +
    `fill="${closed ? Sketch.GROUND : Sketch.COLOR}" ` +
    `stroke="${Sketch.COLOR}" stroke-width="${WALL}"${solid} />`;
  const shut = closed ? stroke(bar(0, -a + WALL / px, a - WALL / px), WALL) : "";
  return {
    shapes: `${flanges(0, a)}${shut}${stroke(bar(0, -a, y + 3), 3.2)}${paddle}`,
    x0: -5,
    x1: 5,
    y0: y - 5,
    y1: a + OUT,
  };
}

/** Kind names a line part. */
export type Kind = keyof typeof PARTS;

/** shapesOf returns the shapes of a part of kind on a pipe of half width a, along x,
 * with the pipe meeting it at the origin. px is the diagram pixels per drawing unit. */
export const shapesOf = (kind: Kind, a: number, px = 1): Drawn => PARTS[kind](a, px);

/** Port places a handle of a part on one side of its drawing. */
export type Port = [key: string, side: "left" | "right" | "top" | "bottom"];

/**
 * draw returns a part of kind for a pipe of outer width tube. Its drawing centers on
 * the point where the pipe meets it, so the pipe runs under the part to its center, and
 * its handles sit on the sides that ports name.
 */
const draw = (
  kind: Kind,
  ports: readonly Port[],
  tube: number = Tube.DEFAULT_WIDTH,
  scale?: number,
  tubes?: Custom.Tubes,
): schematic.symbol.Spec => {
  // Convert the pipe to drawing units. Its walls stay put as the part scales.
  const px = Primitive.resolveScale(scale);
  return specOf(PARTS[kind](tube / (2 * px), px, tubes), ports);
};

const specOf = (sketch: Drawn, ports: readonly Port[]): schematic.symbol.Spec =>
  Sketch.createBuiltin(
    Sketch.layoutOnLine(sketch, ports, 1),
    sketch.shapes.includes(Custom.SOLID) ? Custom.SOLID_SHAPES : {},
  );

/** Draw a thermowell with its insertion depth measured from the near wall. */
export const drawWell = (a: number, depth: number): schematic.symbol.Spec =>
  specOf({ ...well(a, depth - a), y1: Math.max(a, depth - a) }, INLINE);

/** INLINE places a handle where the pipe enters a part and one where it leaves. */
export const INLINE: readonly Port[] = [
  ["1", "left"],
  ["2", "right"],
];

/** END places the one handle of a part at the end of a pipe. */
export const END: readonly Port[] = [["1", "left"]];

/** Line maps the names of built-in line parts to the kind each draws and its
 * handles. */
export type Line = Record<string, readonly [Kind, readonly Port[]]>;

/** specs returns each part of line drawn for a pipe of the default width. */
export const specs = <L extends Line>(
  line: L,
): Record<keyof L, schematic.symbol.Spec> =>
  record.map(line, ([kind, ports]) => draw(kind, ports));

/** sized returns, for each part of line, the function that draws it for a pipe of a
 * given outer width. */
export const sized = <L extends Line>(
  line: L,
): Record<
  keyof L,
  (tube: number, scale?: number, tubes?: Custom.Tubes) => schematic.symbol.Spec
> =>
  record.map(
    line,
    ([kind, ports]) =>
      (tube: number, scale?: number, tubes?: Custom.Tubes) =>
        draw(kind, ports, tube, scale, tubes),
  );
