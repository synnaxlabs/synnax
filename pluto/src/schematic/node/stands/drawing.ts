// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { color, type location } from "@synnaxlabs/x";

import { Custom } from "@/schematic/node/common/custom";
import { Part } from "@/schematic/node/common/part";
import { Primitive } from "@/schematic/node/common/primitive";

type Point = [x: number, y: number];

/** WALL is the width of a pipe's wall, and of the walls of a body. */
const WALL = 1.5;
/** PIPE is the outer width of the pipe that a port opens for. */
const PIPE = 10;
/** FILLET is the radius where a body's wall turns into the wall of its pipe. */
const FILLET = 3;
/** LIQUID and GAS are how strongly a liquid and a gas tint what holds them. */
const LIQUID = 0.3;
const GAS = 0.1;
/** HOT is how strongly burning gas tints a chamber. */
const HOT = 0.22;
/** CASING_FILL is how strongly a running machine fills a casing that is its pipe, as a
 * running pump does. */
const CASING_FILL = 0.4;
/** GRAIN is how strongly a motor's propellant grain fills in its color. */
const GRAIN = 0.45;

const GROUND = "var(--pluto-gray-l0)";
const COLOR = "var(--pluto-symbol-display)";
/** KEY is the brightest ink of the theme. */
const KEY = "var(--pluto-gray-l11)";
/** REST is the ink of a mark that reads, but less than a lit one. */
const REST = "var(--pluto-gray-l9)";
/** FLAME is the gray of burning gas, and of the walls that hold it. */
const FLAME = "var(--pluto-gray-l9)";
/** GLOW is the light gray of burning gas where it is brightest. */
const GLOW = "var(--pluto-gray-l10)";
/** SHAFT is the gray of a shaft or a rod, with a lighter line along its lit edge. */
const SHAFT = { fill: "var(--pluto-gray-l8)", lit: "var(--pluto-gray-l10)" };

/** Steel paints a solid part: its fill, its edge, and the line on its lit edge. */
interface Steel {
  fill: string;
  edge: string;
  lit?: string;
}

/** STEEL paints the steel in front, in the grays that a vessel's supports take. */
const STEEL: Steel = {
  fill: "var(--pluto-gray-l4)",
  edge: "var(--pluto-gray-l6)",
  lit: "var(--pluto-gray-l8)",
};

/** BACK paints the steel behind, darker than the steel in front. */
const BACK: Steel = { fill: "var(--pluto-gray-l2)", edge: "var(--pluto-gray-l4)" };

/** SOLID marks the fills in the node's color: the medium that a body holds. */
const SOLID = "pluto--solid";
/** WALL_CLASS marks the walls and marks in the node's color. */
const WALL_CLASS = "pluto-stand__wall";
/** CASING marks the walls of a machine whose casing is its pipe. They take the color
 * of its state, as a pump's do. */
const CASING = "pluto-stand__casing";
/** FILL marks the inside of a casing that fills while its machine runs. */
const FILL = "pluto-stand__fill";
/** ROTOR marks the part of a machine that moves, which is lit while it runs. */
const ROTOR = "pluto-stand__rotor";
/** HEATER marks a heater, which is lit while its machine runs. */
const HEATER = "pluto-stand__heater";
/** FIRE marks burning gas, a spark, and a flame, which show only while on. */
const FIRE = "pluto-stand__fire";
/** MATED and DEMATED mark the two halves of a quick disconnect in each state. */
const MATED = "pluto-stand__mated";
const DEMATED = "pluto-stand__demated";
/** ROD marks the piston, rod, and rod eye of an actuator, which move together. */
const ROD = "pluto-stand__rod";

const n = (v: number): number => Math.round(v * 100) / 100;
const rad = (deg: number): number => (deg * Math.PI) / 180;
const xy = ([x, y]: Point): string => `${n(x)} ${n(y)}`;

/** polyline is a path through pts. */
const polyline = (pts: Point[]): string =>
  pts.map((p, i) => `${i === 0 ? "M" : "L"}${xy(p)}`).join("");

const rounded = (cx: number, cy: number, w: number, h: number, r: number): string => {
  const [x0, x1, y0, y1] = [cx - w / 2, cx + w / 2, cy - h / 2, cy + h / 2];
  if (r <= 0) return `M${n(x0)} ${n(y0)}H${n(x1)}V${n(y1)}H${n(x0)}Z`;
  const a = `A${n(r)} ${n(r)} 0 0 1`;
  return (
    `M${n(x0 + r)} ${n(y0)}H${n(x1 - r)}${a} ${n(x1)} ${n(y0 + r)}V${n(y1 - r)}` +
    `${a} ${n(x1 - r)} ${n(y1)}H${n(x0 + r)}${a} ${n(x0)} ${n(y1 - r)}V${n(y0 + r)}` +
    `${a} ${n(x0 + r)} ${n(y0)}Z`
  );
};

/** box is a rectangle with its top left at (x, y), with corners of radius r. */
const box = (x: number, y: number, w: number, h: number, r: number = 0): string =>
  rounded(x + w / 2, y + h / 2, w, h, Math.min(r, w / 2, h / 2));

/** capsule is a rectangle whose short sides end in elliptical domes dome deep. */
const capsule = (
  cx: number,
  cy: number,
  w: number,
  h: number,
  dome: number,
): string => {
  const [x0, y0] = [cx - w / 2, cy - h / 2];
  if (w >= h) {
    const [rx, ry] = [Math.min(dome, w / 2), h / 2];
    return (
      `M${n(x0 + rx)} ${n(y0)}H${n(x0 + w - rx)}A${n(rx)} ${n(ry)} 0 0 1 ` +
      `${n(x0 + w - rx)} ${n(y0 + h)}H${n(x0 + rx)}A${n(rx)} ${n(ry)} 0 0 1 ` +
      `${n(x0 + rx)} ${n(y0)}Z`
    );
  }
  const [rx, ry] = [w / 2, Math.min(dome, h / 2)];
  return (
    `M${n(x0)} ${n(y0 + ry)}A${n(rx)} ${n(ry)} 0 0 1 ${n(x0 + w)} ${n(y0 + ry)}` +
    `V${n(y0 + h - ry)}A${n(rx)} ${n(ry)} 0 0 1 ${n(x0)} ${n(y0 + h - ry)}Z`
  );
};

/** dot is a circle of radius r at (x, y). */
const dot = (x: number, y: number, r: number): string =>
  `M${n(x - r)} ${n(y)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r)} ${n(y)}` +
  `A${n(r)} ${n(r)} 0 1 0 ${n(x - r)} ${n(y)}Z`;

interface StrokeOptions {
  cap?: "round" | "butt";
  className?: string;
  /** extra holds more attributes, each with a leading space. */
  extra?: string;
}

const stroke = (
  d: string,
  c: string,
  w: number,
  { cap = "round", className, extra = "" }: StrokeOptions = {},
): string =>
  `<path${className == null ? "" : ` class="${className}"`} d="${d}" fill="none" ` +
  `stroke="${c}" stroke-width="${n(w)}" stroke-linecap="${cap}" ` +
  `stroke-linejoin="round"${extra} />`;

const fill = (d: string, c: string, className?: string, extra = ""): string =>
  `<path${className == null ? "" : ` class="${className}"`} d="${d}" fill="${c}" ` +
  `stroke="none"${extra} />`;

/** wall strokes d in the node's color, at the width of a pipe's wall. */
const wall = (d: string, w: number = WALL, opacity: number = 1): string =>
  stroke(d, COLOR, w, {
    className: WALL_CLASS,
    extra: opacity < 1 ? ` opacity="${opacity}"` : "",
  });

/** tint fills d with the ground, then with the node's color at opacity, as a medium
 * fills what holds it. */
const tint = (d: string, opacity: number): string =>
  fill(d, GROUND) + fill(d, COLOR, SOLID, ` fill-opacity="${opacity}"`);

/** casingFill is the inside of a casing that is its pipe. It has no fill until its
 * machine runs. */
const casingFill = (d: string): string =>
  `<path class="${FILL}" d="${d}" fill-opacity="${CASING_FILL}" stroke="none" />`;

/** burning fills d with the gray of burning gas, while it burns. */
const burning = (d: string, opacity: number = HOT): string =>
  fill(d, FLAME, FIRE, ` fill-opacity="${opacity}"`);

/** group wraps body in a group with attrs, each with a leading space. */
const group = (attrs: string, body: string): string => `<g${attrs}>${body}</g>`;

/** Shape is the outline of a solid part, and the line along its lit edge. */
interface Shape {
  d: string;
  lit?: string;
}

/** plate is a rounded rectangle whose lit edge is its top. */
const plate = (x: number, y: number, w: number, h: number, r: number = 1): Shape => ({
  d: box(x, y, w, h, r),
  lit: `M${n(x + 1.2)} ${n(y + 0.6)}H${n(x + w - 1.2)}`,
});

/** member is a straight bar of width w from one point to another, lit on its upper
 * left edge. */
const member = (x1: number, y1: number, x2: number, y2: number, w: number): Shape => {
  const len = Math.hypot(x2 - x1, y2 - y1);
  let [nx, ny] = [-(y2 - y1) / len, (x2 - x1) / len];
  if (nx > 0 || (nx === 0 && ny > 0)) [nx, ny] = [-nx, -ny];
  const [ox, oy] = [(nx * w) / 2, (ny * w) / 2];
  const [tx, ty] = [(x2 - x1) / len, (y2 - y1) / len];
  const k = w / 2 - 0.6;
  return {
    d: polyline([
      [x1 + ox, y1 + oy],
      [x2 + ox, y2 + oy],
      [x2 - ox, y2 - oy],
      [x1 - ox, y1 - oy],
    ]).concat("Z"),
    lit: polyline([
      [x1 + nx * k + tx * 0.6, y1 + ny * k + ty * 0.6],
      [x2 + nx * k - tx * 0.6, y2 + ny * k - ty * 0.6],
    ]),
  };
};

/**
 * paint fills each shape in look and edges it, then draws their lit edges. The shapes
 * share one path for their fills and one for their lit edges, so they must not
 * overlap.
 */
const paint = (look: Steel, ...shapes: Shape[]): string => {
  const d = shapes.map((s) => s.d).join("");
  const filled =
    `<path d="${d}" fill="${look.fill}" stroke="${look.edge}" stroke-width="1" ` +
    `stroke-linejoin="round" />`;
  const lit = shapes.flatMap((s) => (s.lit == null ? [] : [s.lit])).join("");
  if (look.lit == null || lit === "") return filled;
  return filled + stroke(lit, look.lit, 1);
};

/** F paints shapes in the steel in front. */
const F = (...shapes: Shape[]): string => paint(STEEL, ...shapes);

/** B paints shapes in the steel behind. */
const B = (...shapes: Shape[]): string => paint(BACK, ...shapes);

/** shaft draws a shaft of radius r from x0 to x1 along the axis. */
const shaft = (x0: number, x1: number, r: number = 3.5): string =>
  fill(box(x0, -r, x1 - x0, 2 * r, 0.5), SHAFT.fill) +
  stroke(`M${n(x0 + 0.5)} ${n(-r + 0.8)}H${n(x1 - 0.5)}`, SHAFT.lit, 0.8);

/** Box bounds a drawing and half its strokes. */
interface Box {
  x0: number;
  x1: number;
  y0: number;
  y1: number;
}

/** Handle places where a line meets a body, and the side the line leaves from. */
type Handle = [key: string, side: location.Outer, at: Point];

/** Sketch is a body drawn in pixels. */
interface Sketch extends Box {
  shapes: string;
  /** handles place where lines meet a body that is not a line part. */
  handles?: Handle[];
}

// ---- Openings

/** OUT is the way out of a body through each of its sides. */
const OUT: Record<location.Outer, Point> = {
  left: [-1, 0],
  right: [1, 0],
  top: [0, -1],
  bottom: [0, 1],
};

/** Opening is a pipe that leaves the outline of a body square to one side. */
interface Opening {
  side: location.Outer;
  /** at is where the pipe's axis crosses the side, along it. */
  at: number;
  /** size is the outer width of the pipe. */
  size?: number;
  /** reach is how far past the outline the pipe's walls run to its port, where its
   * line meets them. */
  reach?: number;
}

/** Opened is an outline with pipes that leave it: its walls, the outline that its
 * medium fills, and the port of each pipe. */
interface Opened {
  walls: string;
  outline: string;
  ports: Point[];
}

/** Crossing is where a pipe's wall crosses an outline: its distance along the outline,
 * and its point. */
interface Crossing {
  s: number;
  at: Point;
}

/**
 * open cuts each opening into the closed outline pts, which runs clockwise. Each pipe
 * wall turns into the outline through a fillet, as a pipe meets a tank. The outline
 * that the medium fills closes across each pipe at its port.
 */
const open = (pts: Point[], openings: Opening[]): Opened => {
  const count = pts.length;
  const seg = (i: number): number => {
    const [p, q] = [pts[i], pts[(i + 1) % count]];
    return Math.hypot(q[0] - p[0], q[1] - p[1]);
  };
  const cum: number[] = [0];
  for (let i = 0; i < count; i++) cum.push(cum[i] + seg(i));
  const total = cum[count];
  const wrap = (s: number): number => ((s % total) + total) % total;
  const pointAt = (s: number): Point => {
    const t = wrap(s);
    let i = 0;
    while (i < count - 1 && cum[i + 1] < t) i++;
    const [p, q] = [pts[i], pts[(i + 1) % count]];
    const f = seg(i) === 0 ? 0 : (t - cum[i]) / seg(i);
    return [p[0] + (q[0] - p[0]) * f, p[1] + (q[1] - p[1]) * f];
  };
  if (openings.length === 0) {
    const d = `${polyline(pts)}Z`;
    return { walls: d, outline: d, ports: [] };
  }
  const cross = (o: Opening, offset: number): Crossing => {
    const [dx, dy] = OUT[o.side];
    const li = dx === 0 ? 0 : 1;
    const oi = 1 - li;
    const sign = dx + dy;
    const v = o.at + offset;
    let best: Crossing | undefined;
    for (let i = 0; i < count; i++) {
      const [p, q] = [pts[i], pts[(i + 1) % count]];
      const [a, b] = [p[li] - v, q[li] - v];
      if (a * b > 0 || a === b) continue;
      const t = a / (a - b);
      const at: Point = [p[0] + (q[0] - p[0]) * t, p[1] + (q[1] - p[1]) * t];
      if (best == null || sign * at[oi] > sign * best.at[oi])
        best = { s: cum[i] + t * seg(i), at };
    }
    if (best == null) throw new Error(`no wall on the ${o.side} side at ${v}`);
    return best;
  };
  interface Cut {
    start: Crossing;
    end: Crossing;
    /** pipe returns where the pipe's wall through a crossing meets its port. */
    pipe: (c: Crossing) => Point;
    port: Point;
    out: Point;
  }
  const cuts: Cut[] = openings.map((o) => {
    const a = (o.size ?? PIPE) / 2 - WALL / 2;
    const [p, q] = [cross(o, -a), cross(o, a)];
    const [start, end] = wrap(q.s - p.s) < total / 2 ? [p, q] : [q, p];
    const out = OUT[o.side];
    const li = out[0] === 0 ? 0 : 1;
    const sign = out[0] + out[1];
    const far = sign * Math.max(sign * p.at[1 - li], sign * q.at[1 - li]);
    const reach = far + sign * (o.reach ?? FILLET);
    const along = (lateral: number): Point =>
      li === 0 ? [lateral, reach] : [reach, lateral];
    return {
      start,
      end,
      out,
      pipe: (c) => along(c.at[li]),
      port: along(o.at),
    };
  });
  const order = cuts.toSorted((a, b) => wrap(a.start.s) - wrap(b.start.s));
  const walls = order.map((from, k) => {
    const to = order[(k + 1) % order.length];
    const [s0, s1] = [from.end.s + FILLET, to.start.s - FILLET];
    const span = wrap(s1 - s0);
    const inner = pts
      .map((p, i): [Point, number] => [p, wrap(cum[i] - s0)])
      .filter(([, d]) => d > 0 && d < span)
      .sort((p, q) => p[1] - q[1])
      .map(([p]) => p);
    const bend = (c: Crossing, out: Point): Point => [
      c.at[0] + out[0] * FILLET,
      c.at[1] + out[1] * FILLET,
    ];
    const leave =
      `M${xy(from.pipe(from.end))}L${xy(bend(from.end, from.out))}` +
      `Q${xy(from.end.at)} ${xy(pointAt(s0))}`;
    const around = inner.map((p) => `L${xy(p)}`).join("");
    const enter =
      `L${xy(pointAt(s1))}Q${xy(to.start.at)} ${xy(bend(to.start, to.out))}` +
      `L${xy(to.pipe(to.start))}`;
    return leave + around + enter;
  });
  return {
    walls: walls.join(""),
    outline: `${walls.map((w, i) => (i === 0 ? w : `L${w.slice(1)}`)).join("")}Z`,
    ports: cuts.map((c) => c.port),
  };
};

/** arc returns count points on an ellipse around c, from angle a0 to a1. */
const arc = (
  c: Point,
  rx: number,
  ry: number,
  a0: number,
  a1: number,
  count: number = 24,
): Point[] =>
  Array.from({ length: count }, (_, i) => {
    const a = a0 + ((a1 - a0) * i) / (count - 1);
    return [c[0] + rx * Math.cos(a), c[1] + ry * Math.sin(a)];
  });

/** capsulePoints is the outline of a capsule, clockwise, with round domes. */
const capsulePoints = (cx: number, cy: number, w: number, h: number): Point[] => {
  if (w >= h) {
    const r = h / 2;
    return [
      ...arc([cx + w / 2 - r, cy], r, r, -Math.PI / 2, Math.PI / 2),
      ...arc([cx - w / 2 + r, cy], r, r, Math.PI / 2, (3 * Math.PI) / 2),
    ];
  }
  const r = w / 2;
  return [
    ...arc([cx, cy - h / 2 + r], r, r, Math.PI, 2 * Math.PI),
    ...arc([cx, cy + h / 2 - r], r, r, 0, Math.PI),
  ];
};

/** boxPoints is the outline of a rectangle, clockwise, with corners of radius r. */
const boxPoints = (
  cx: number,
  cy: number,
  w: number,
  h: number,
  r: number,
): Point[] => {
  const [x0, x1, y0, y1] = [
    cx - w / 2 + r,
    cx + w / 2 - r,
    cy - h / 2 + r,
    cy + h / 2 - r,
  ];
  const q = Math.PI / 2;
  return [
    ...arc([x1, y0], r, r, -q, 0, 8),
    ...arc([x1, y1], r, r, 0, q, 8),
    ...arc([x0, y1], r, r, q, 2 * q, 8),
    ...arc([x0, y0], r, r, 2 * q, 3 * q, 8),
  ];
};

// ---- Engines

/** Chamber sets a combustion chamber in pixels: its injector head's length and radius,
 * the chamber's radius and length, the convergent, the throat, the bell and its exit
 * radius, the cooling jacket, where the fuel manifold sits past the throat, and its
 * half width. */
interface Chamber {
  head: number;
  headR: number;
  rc: number;
  lc: number;
  conv: number;
  rt: number;
  bell: number;
  re: number;
  jacket: number;
  manifold: number;
  lobe: number;
}

/**
 * ENGINE is a thrust chamber with a contraction ratio of 4.7 and an expansion ratio of
 * 12, as on a small regenerative engine. On a 10 px line, the chamber is about 290 mm
 * across.
 */
const ENGINE: Chamber = {
  head: 10,
  headR: 20,
  rc: 13,
  lc: 40,
  conv: 16,
  rt: 6,
  bell: 52,
  re: 21,
  jacket: 6,
  manifold: 12,
  lobe: 11,
};

/** GENERATOR is a gas generator: a short chamber that narrows into its outlet pipe. */
const GENERATOR: Chamber = {
  head: 16,
  headR: 16,
  rc: 11,
  lc: 46,
  conv: 12,
  rt: PIPE / 2 - WALL / 2,
  bell: 0,
  re: 0,
  jacket: 0,
  manifold: 0,
  lobe: 0,
};

/** bez is the point at t on the quadratic curve from a through b to c. */
const bez = (a: Point, b: Point, c: Point, t: number): Point => [
  (1 - t) ** 2 * a[0] + 2 * (1 - t) * t * b[0] + t * t * c[0],
  (1 - t) ** 2 * a[1] + 2 * (1 - t) * t * b[1] + t * t * c[1],
];

/**
 * profile returns a chamber's inner wall as [x, r] from the injector face: the barrel,
 * a smooth convergent, an arc past the throat, and a bell that leaves at 30° and exits
 * at 8°. With no bell it ends at the throat.
 */
const profile = (g: Chamber): Point[] => {
  const throat = g.lc + g.conv;
  const out: Point[] = [];
  for (let x = 0; x < g.lc; x += 4) out.push([x, g.rc]);
  for (let x = g.lc; x <= throat; x += 2)
    out.push([
      x,
      g.rt + ((g.rc - g.rt) * (1 + Math.cos((Math.PI * (x - g.lc)) / g.conv))) / 2,
    ]);
  if (g.bell === 0) return out;
  const r = g.rt * 0.8;
  for (let a = 6; a <= 30; a += 6)
    out.push([throat + r * Math.sin(rad(a)), g.rt + r * (1 - Math.cos(rad(a)))]);
  const nozzle = out[out.length - 1];
  const exit: Point = [throat + g.bell, g.re];
  const [tn, te] = [Math.tan(Math.PI / 6), Math.tan(rad(8))];
  const qx = (exit[1] - nozzle[1] - te * exit[0] + tn * nozzle[0]) / (tn - te);
  const q: Point = [qx, nozzle[1] + tn * (qx - nozzle[0])];
  for (let i = 1; i <= 16; i++) out.push(bez(nozzle, q, exit, i / 16));
  return out;
};

/** radius returns the radius of the wall at x. */
const radius = (w: Point[], x: number): number => {
  const i = w.findIndex(([px]) => px >= x);
  if (i <= 0) return w[Math.max(0, i)][1];
  const [[x0, r0], [x1, r1]] = [w[i - 1], w[i]];
  return r0 + ((r1 - r0) * (x - x0)) / (x1 - x0);
};

/** offset moves the wall out by d along its normal, up to x = until. */
const offset = (w: Point[], d: number, until: number): Point[] =>
  w
    .filter(([x]) => x <= until)
    .map(([x, r], i, list) => {
      const [a, b] = [list[Math.max(0, i - 1)], list[Math.min(list.length - 1, i + 1)]];
      const slope = (b[1] - a[1]) / (b[0] - a[0] || 1);
      const s = Math.hypot(1, slope);
      return [x - (d * slope) / s, r + d / s];
    });

/** side draws the wall on the side k of the axis, from the head. */
const side = (list: Point[], k: number): string =>
  polyline(list.map(([x, r]) => [x, k * r]));

/** back draws the wall on the side k of the axis, back to the head. */
const back = (list: Point[], k: number): string =>
  list
    .toReversed()
    .map(([x, r]) => `L${xy([x, k * r])}`)
    .join("");

interface HeadOptions {
  oxSize?: number;
  /** fuelTop opens a fuel port on top of the head at this x. */
  fuelTop?: number;
  fuelSize?: number;
  /** closed closes the face of a head with no chamber. */
  closed?: boolean;
}

/**
 * head draws an injector head against its face at x = 0: a fuel manifold around an
 * oxidizer dome whose line enters on the axis. Both propellants take the node's color.
 */
const head = (
  g: Chamber,
  { oxSize = PIPE, fuelTop, fuelSize = PIPE, closed = false }: HeadOptions,
): string => {
  const { head: h, headR: R, rc } = g;
  const t = g.jacket;
  const po = oxSize / 2 - WALL / 2;
  const cav = Math.max(po + 2, Math.round(rc * 0.66));
  const body =
    `M${-h + 4} ${-R}H0V${R}H${-h + 4}Q${-h} ${R} ${-h} ${R - 4}` +
    `V${-R + 4}Q${-h} ${-R} ${-h + 4} ${-R}Z`;
  // Each port's mouth fills to where its pipe meets it, so no ground shows between.
  let mouths = box(-h - FILLET, -po, FILLET + 1, 2 * po);
  let top = "H0";
  if (fuelTop != null) {
    const pf = fuelSize / 2 - WALL / 2;
    const [a, b] = [fuelTop - pf, fuelTop + pf];
    mouths += box(a, -R - 2, b - a, 3);
    top =
      `H${n(a - FILLET + 1)}Q${n(a)} ${-R} ${n(a)} ${-R - 2}` +
      `M${n(b)} ${-R - 2}Q${n(b)} ${-R} ${n(b + FILLET - 1)} ${-R}H0`;
  }
  const right = closed ? `V${R}` : `V${n(-rc - t)}M0 ${n(rc + t)}V${R}`;
  const shell =
    `M${-h} ${n(-po - FILLET)}V${-R + 4}Q${-h} ${-R} ${-h + 4} ${-R}${top}${right}` +
    `H${-h + 4}Q${-h} ${R} ${-h} ${R - 4}V${n(po + FILLET)}`;
  const fillets =
    `M${-h} ${n(-po - FILLET)}Q${-h} ${n(-po)} ${-h - FILLET} ${n(-po)}` +
    `M${-h} ${n(po + FILLET)}Q${-h} ${n(po)} ${-h - FILLET} ${n(po)}`;
  const dome = [-1, 1]
    .map((k) => `M${-h} ${n(k * po)}L${-h + 5} ${k * cav}H-1.5`)
    .join("");
  return (
    tint(body + mouths, LIQUID) +
    wall(shell + fillets + dome) +
    (closed ? "" : stroke(`M0 ${-rc}V${rc}`, FLAME, WALL))
  );
};

/** PLUME is how far the exhaust reaches past the exit of a thrust chamber. */
const PLUME = 110;

/** FADE is how strongly each quarter of a plume fills, from the exit out. */
const FADE = [0.3, 0.2, 0.12, 0.05];

/**
 * plume draws the exhaust past an exit at x0 of radius r: a glow that fades over its
 * length in four steps, and shock diamonds on the axis. It shows while the engine
 * fires.
 */
const plume = (x0: number, r: number, length: number): string => {
  const spread = r * 0.6;
  const reach = (t: number): Point =>
    [
      [x0, r],
      [x0 + length * 0.35, r + spread * 0.7],
      [x0 + length * 0.7, r + spread],
      [x0 + length, r + spread],
    ].reduce<Point>(
      (acc, p, i) => {
        const w = [(1 - t) ** 3, 3 * (1 - t) ** 2 * t, 3 * (1 - t) * t * t, t ** 3][i];
        return [acc[0] + w * p[0], acc[1] + w * p[1]];
      },
      [0, 0],
    );
  const edge = Array.from({ length: 33 }, (_, i) => reach(i / 32));
  const at = (x: number): number => {
    const i = edge.findIndex(([px]) => px >= x);
    if (i <= 0) return edge[Math.max(0, i)][1];
    const [[xa, ya], [xb, yb]] = [edge[i - 1], edge[i]];
    return ya + ((yb - ya) * (x - xa)) / (xb - xa);
  };
  const steps = FADE.map((opacity, k) => {
    const [a, b] = [x0 + (length * k) / 4, x0 + (length * (k + 1)) / 4];
    const xs = [a, ...edge.map(([x]) => x).filter((x) => x > a && x < b), b];
    const upper: Point[] = xs.map((x) => [x, -at(x)]);
    const lower: Point[] = xs.toReversed().map((x) => [x, at(x)]);
    return fill(
      `${polyline([...upper, ...lower])}Z`,
      FLAME,
      undefined,
      ` fill-opacity="${opacity}"`,
    );
  }).join("");
  const [sx, sy] = [length / 160, r / 40];
  const diamond = ([a, b, h]: number[]): string =>
    `M${n(x0 + a * sx)} 0L${n(x0 + ((a + b) / 2) * sx)} ${n(-h * sy)}` +
    `L${n(x0 + b * sx)} 0L${n(x0 + ((a + b) / 2) * sx)} ${n(h * sy)}Z`;
  const near = [
    [8, 52, 15],
    [56, 96, 12],
  ];
  const far = [
    [100, 132, 9],
    [136, 160, 6],
  ];
  return group(
    ` class="${FIRE}"`,
    steps +
      fill(near.map(diamond).join(""), GLOW, undefined, ' fill-opacity="0.24"') +
      fill(far.map(diamond).join(""), GLOW, undefined, ' fill-opacity="0.1"'),
  );
};

/**
 * thrust draws a regeneratively cooled thrust chamber firing along +x: the injector
 * head, the chamber, the throat, and the bell. Fuel enters a manifold past the throat
 * and cools the walls on its way to the head. The plume and the burning gas show while
 * it fires.
 */
const thrust = (): Sketch => {
  const g = ENGINE;
  const w = profile(g);
  const throat = g.lc + g.conv;
  const exit = throat + g.bell;
  const M = throat + g.manifold;
  const t = g.jacket;
  const pipe = PIPE / 2 - WALL / 2;
  const jin = w.filter(([x]) => x <= M);
  const jout = offset(w, t, M);
  const ro = jout[jout.length - 1][1];
  const ri = radius(w, M);
  const [m0, m1] = [M - g.lobe, M + g.lobe];
  const shown = jout.filter(([x]) => x <= m0);
  const r0 = shown[shown.length - 1][1];
  const top = ro + 5;
  const channels = [-1, 1].map((k) => `${side(jin, k)}${back(jout, k)}Z`).join("");
  const lobe = (k: number): string =>
    `M${n(m0)} ${n(k * (ri - 2))}V${n(k * (top - 3))}Q${n(m0)} ${n(k * top)} ` +
    `${n(m0 + 3)} ${n(k * top)}H${n(m1 - 3)}Q${n(m1)} ${n(k * top)} ${n(m1)} ` +
    `${n(k * (top - 3))}V${n(k * (radius(w, m1) - 2))}Z`;
  const r1 = radius(w, m1);
  const edges =
    `M${n(m0)} ${n(-r0)}V${n(-(top - 3))}Q${n(m0)} ${n(-top)} ${n(m0 + 3)} ${n(-top)}` +
    `H${n(m1 - 3)}Q${n(m1)} ${n(-top)} ${n(m1)} ${n(-(top - 3))}V${n(-r1)}` +
    `M${n(m0)} ${n(r0)}V${n(top - 3)}Q${n(m0)} ${n(top)} ${n(m0 + 3)} ${n(top)}` +
    `H${n(M - pipe - FILLET)}Q${n(M - pipe)} ${n(top)} ` +
    `${n(M - pipe)} ${n(top + FILLET)}` +
    `M${n(M + pipe)} ${n(top + FILLET)}Q${n(M + pipe)} ${n(top)} ` +
    `${n(M + pipe + FILLET)} ${n(top)}H${n(m1 - 3)}Q${n(m1)} ${n(top)} ${n(m1)} ` +
    `${n(top - 3)}V${n(r1)}`;
  const core = `${side(w, -1)}${back(w, 1)}Z`;
  const shapes =
    plume(exit - 1, g.re, PLUME) +
    tint(channels, LIQUID) +
    tint(lobe(-1) + lobe(1) + box(M - pipe, top - 1, 2 * pipe, FILLET + 1), LIQUID) +
    fill(core, GROUND) +
    burning(core) +
    stroke(side(w, -1) + side(w, 1), FLAME, WALL) +
    wall(edges + side(shown, -1) + side(shown, 1)) +
    head(g, {});
  const y = n(top + FILLET + WALL / 2);
  return {
    shapes,
    x0: -g.head - FILLET - WALL / 2,
    x1: exit + WALL / 2,
    y0: -y,
    y1: y,
    handles: [
      ["1", "left", [-g.head - FILLET, 0]],
      ["2", "right", [exit, 0]],
      ["3", "top", [M, -top]],
      ["4", "bottom", [M, top + FILLET]],
    ],
  };
};

/** streams draws a spray of streams from the points ys on the face at x = 1.5, which
 * spread to spread times their height at reach and fade on their way. */
const streams = (ys: number[], reach: number, spread: number): string => {
  const half = reach / 2;
  const line = (y: number, x0: number, x1: number): string =>
    `M${n(x0)} ${n(y * (1 + ((spread - 1) * (x0 - 1.5)) / (reach - 1.5)))}` +
    `L${n(x1)} ${n(y * (1 + ((spread - 1) * (x1 - 1.5)) / (reach - 1.5)))}`;
  const dots = (x0: number, x1: number, opacity: number): string =>
    stroke(ys.map((y) => line(y, x0, x1)).join(""), COLOR, 1.8, {
      className: WALL_CLASS,
      extra: ` stroke-dasharray="0.01 2.99" opacity="${opacity}"`,
    });
  return dots(1.5, half, 0.8) + dots(half, reach, 0.35);
};

/**
 * injector draws an injector alone on a cold flow stand: the head of a thrust chamber
 * with its face open to the air. Its streams leave the face, spread, and fade.
 */
const injector = (): Sketch => {
  const g: Chamber = { ...ENGINE, head: 20, headR: 24, rc: 15, jacket: 0 };
  const ys = [-12, -7.2, -2.4, 2.4, 7.2, 12];
  const reach = 70;
  const spread = 2.6;
  const y = 12 * spread + 0.9;
  return {
    shapes:
      head(g, { fuelTop: -10, closed: true }) +
      fill(ys.map((v) => dot(0, v, 0.85)).join(""), GROUND) +
      streams(ys, reach, spread),
    x0: -g.head - FILLET - WALL / 2,
    x1: reach + 0.9,
    y0: -y,
    y1: y,
    handles: [
      ["1", "left", [-g.head - FILLET, 0]],
      ["2", "top", [-10, -g.headR - 2]],
    ],
  };
};

/**
 * generator draws a gas generator: an injector head and a short chamber that narrows
 * into its outlet pipe. The burning gas shows while it fires.
 */
const generator = (): Sketch => {
  const g = GENERATOR;
  const w = profile(g);
  const throat = g.lc + g.conv;
  const core = `${side(w, -1)}${back(w, 1)}Z`;
  return {
    shapes:
      fill(core, GROUND) +
      burning(core) +
      stroke(side(w, -1) + side(w, 1), FLAME, WALL) +
      head(g, { oxSize: 6, fuelTop: -8, fuelSize: 6 }),
    x0: -g.head - FILLET - WALL / 2,
    x1: throat + WALL / 2,
    y0: -g.headR - 2 - WALL / 2,
    y1: g.headR + WALL / 2,
    handles: [
      ["1", "left", [-g.head - FILLET, 0]],
      ["2", "top", [-8, -g.headR - 2]],
      ["3", "right", [throat, 0]],
    ],
  };
};

/**
 * igniter draws a torch igniter: a small chamber with a spark plug at its back,
 * oxidizer and fuel ports, and the port of the torch tube that carries its flame into
 * the engine. The spark jumps the gap, and the chamber burns, while it fires. A spark,
 * hypergolic, or pyrotechnic igniter draws the same body with no propellant lines.
 */
const igniter = (): Sketch => {
  const [w, h] = [30, 22];
  const x0 = -w / 2;
  const { walls, outline, ports } = open(capsulePoints(0, 0, w, h), [
    { side: "top", at: -2, size: 6 },
    { side: "bottom", at: -2, size: 6 },
    { side: "right", at: 0, size: 8 },
  ]);
  const [ox, fuel, torch] = ports;
  const spark = "M-7 0L-5.6 -2L-4.2 1.6L-2.8 -1.4L-1.6 0";
  const shapes =
    fill(outline, GROUND) +
    burning(outline) +
    stroke(walls, FLAME, WALL) +
    stroke(`M${x0 + 2} 0H-7`, REST, 1.3) +
    stroke("M-1.6 0H1V3", REST, 1.1) +
    stroke(spark, KEY, 1.3, { className: FIRE }) +
    F(plate(x0 - 12, -6.5, 13, 13, 1.5)) +
    stroke(`M${x0 - 8} -6V6M${x0 - 4} -6V6`, STEEL.edge, 1, { cap: "butt" }) +
    fill(box(x0 - 23, -3.4, 11.5, 6.8, 2), REST) +
    F(plate(x0 - 28, -2, 5.5, 4, 1));
  return {
    shapes,
    x0: x0 - 28.5,
    x1: torch[0] + WALL / 2,
    y0: ox[1] - WALL / 2,
    y1: fuel[1] + WALL / 2,
    handles: [
      ["1", "left", [x0 - 28, 0]],
      ["2", "right", torch],
      ["3", "top", ox],
      ["4", "bottom", fuel],
    ],
  };
};

/** hatch draws short diagonal strokes that fill the bands from r0 to r1 above and
 * below the axis, between x0 and x1. */
const hatch = (x0: number, x1: number, r0: number, r1: number): string => {
  let d = "";
  for (const k of [-1, 1])
    for (let y = r0 + 1.6; y <= r1 - 1; y += 3.2)
      for (let x = x0 + 1.5; x < x1 - 0.9; x += 4)
        d += `M${n(x - 1.1)} ${n(k * y - 1)}L${n(x + 1.1)} ${n(k * y + 1)}`;
  return d;
};

/**
 * turbopump draws one shaft that carries an oxidizer pump, a fuel pump, and the
 * turbine that drives them, seen from the side, each housing cut away. Each pump's
 * casing is its pipe and fills while it runs, as a pump's does, and the turbine burns.
 * The impellers and the turbine's blades are lit while it runs. The fuel pump's center
 * is the origin.
 */
const turbopump = (): Sketch => {
  const housing = (cx: number, w: number, h: number, openings: Opening[]): Opened =>
    open(
      capsulePoints(cx, 0, w, h),
      openings.map((o) => ({
        ...o,
        at: o.at + (o.side === "top" || o.side === "bottom" ? cx : 0),
      })),
    );
  const ox = housing(-46, 28, 56, [
    { side: "left", at: 0 },
    { side: "top", at: 0 },
  ]);
  const fuel = housing(0, 28, 56, [
    { side: "bottom", at: 0 },
    { side: "top", at: 0 },
  ]);
  const turbine = housing(48, 30, 64, [
    { side: "bottom", at: 0 },
    { side: "right", at: 0, size: 14 },
  ]);
  const pumps = ox.outline + fuel.outline;
  let vanes = "";
  for (let y = 19; y <= 27; y += 3.2)
    vanes += `M37.4 ${n(y + 1)}L39.6 ${n(y - 1)}M37.4 ${n(-y + 1)}L39.6 ${n(-y - 1)}`;
  const disc = (x: number, r: number): string =>
    `M${n(x)} ${n(-r + 1.2)}V${n(r - 1.2)}`;
  const shapes =
    fill(pumps, GROUND) +
    casingFill(pumps) +
    stroke(ox.walls + fuel.walls, COLOR, WALL, { className: CASING }) +
    fill(turbine.outline, GROUND) +
    burning(turbine.outline) +
    stroke(turbine.walls, FLAME, WALL) +
    shaft(-40, 52, 2.4) +
    F(plate(-29, -6, 10, 12, 1.5), plate(19, -6, 10, 12, 1.5)) +
    stroke(
      hatch(-50, -42, 3.5, 20) + hatch(-4, 4, 3.5, 20) + hatch(42, 49, 18.5, 27),
      REST,
      1.2,
      {
        className: ROTOR,
      },
    ) +
    stroke(disc(-41, 21) + disc(5, 21) + disc(50, 27.5), REST, 2.4, {
      className: ROTOR,
    }) +
    stroke(vanes, FLAME, 1.3);
  const [oxIn, oxOut] = ox.ports;
  const [fuelIn, fuelOut] = fuel.ports;
  const [gasIn, exhaust] = turbine.ports;
  return {
    shapes,
    x0: oxIn[0] - WALL / 2,
    x1: exhaust[0] + WALL / 2,
    y0: oxOut[1] - WALL / 2,
    y1: gasIn[1] + WALL / 2,
    handles: [
      ["1", "left", oxIn],
      ["2", "top", oxOut],
      ["3", "bottom", fuelIn],
      ["4", "top", fuelOut],
      ["5", "bottom", gasIn],
      ["6", "right", exhaust],
    ],
  };
};

// ---- Motors

interface MotorOptions {
  /** hybrid draws one fuel grain and an injector that sprays oxidizer into a chamber
   * ahead of it. Otherwise the motor has four cast segments and an igniter. */
  hybrid?: boolean;
}

/** MOTOR is a motor's length, its case's radius, and the reach of its plume. */
const MOTOR = { L: 140, R: 14, plume: 70 };

/**
 * motor draws a solid or hybrid rocket motor firing along +x: a steel case with its
 * closures, the grain with its port, and the nozzle. The grain takes the node's color.
 * While it fires, the port burns, its burning surface is lit, and the plume shows.
 */
const motor = ({ hybrid = false }: MotorOptions): Sketch => {
  const { L, R } = MOTOR;
  const cw = 2.5;
  const ri = R - cw;
  const bore = hybrid ? 6 : 5.2;
  const inside = box(1, -ri, L - 2, 2 * ri);
  const noz = (k: number): string =>
    `M${L - 3} ${n(k * ri)}L${L + 8} ${n(k * 4.6)}Q${L + 11} ${n(k * 4.2)} ${L + 14} ` +
    `${n(k * 4.8)}L${L + 38} ${n(k * 12)}`;
  const nozIn =
    `M${L - 3} ${-ri}L${L + 8} -4.6Q${L + 11} -4.2 ${L + 14} -4.8L${L + 38} -12V12` +
    `L${L + 14} 4.8Q${L + 11} 4.2 ${L + 8} 4.6L${L - 3} ${ri}Z`;
  const gas = inside + nozIn;
  const segs: Point[] = hybrid
    ? [[24, L - 20]]
    : [0, 1, 2, 3].map((i) => [
        5 + i * ((L - 11) / 4) + 1,
        5 + (i + 1) * ((L - 11) / 4) - 1,
      ]);
  const grains = segs
    .map(([a, b]) => box(a, -ri, b - a, ri - bore) + box(a, bore, b - a, ri - bore))
    .join("");
  // The burning surface is the port of each grain, and the ends of each segment.
  const faces = segs
    .map(([a, b]) => {
      const port = `M${n(a)} ${-bore}H${n(b)}M${n(a)} ${bore}H${n(b)}`;
      if (hybrid) return port;
      const ends =
        `M${n(a)} ${-ri}V${-bore}M${n(b)} ${-ri}V${-bore}` +
        `M${n(a)} ${bore}V${ri}M${n(b)} ${bore}V${ri}`;
      return port + ends;
    })
    .join("");
  let shapes =
    plume(L + 37, 12, MOTOR.plume) +
    fill(gas, GROUND) +
    burning(gas) +
    fill(grains, GROUND) +
    fill(grains, COLOR, SOLID, ` fill-opacity="${GRAIN}"`) +
    stroke(faces, GLOW, 1, { cap: "butt", className: FIRE, extra: ' opacity="0.7"' }) +
    stroke(noz(-1) + noz(1), FLAME, WALL) +
    F(
      plate(0, -R, L, cw + 0.5, 1),
      plate(0, R - cw - 0.5, L, cw + 0.5, 1),
      plate(-3, -R - 1, 6, 2 * R + 2, 2),
      plate(L - 4, -R - 1, 7, 2 * R + 2, 2),
    );
  let x0 = -9;
  if (hybrid) {
    const dome = "M-3 -7H-9Q-13 -7 -13 -3V-2.25M-13 2.25V3Q-13 7 -9 7H-3";
    const domeIn = "M-3 -7H-9Q-13 -7 -13 -3V3Q-13 7 -9 7H-3Z";
    const holes = [-8, -4, 0, 4, 8];
    const spray = holes.map((y) => `M7 ${y}L${n(24)} ${n(y * 1.25)}`).join("");
    shapes +=
      tint(domeIn, LIQUID) +
      wall(dome) +
      fill(box(3, -ri, 3.5, 2 * ri, 1), STEEL.fill) +
      fill(holes.map((y) => box(3, y - 0.6, 3.5, 1.2)).join(""), GROUND) +
      stroke(spray, COLOR, 1.4, {
        className: `${WALL_CLASS} ${FIRE}`,
        extra: ' stroke-dasharray="0.01 2.99" opacity="0.6"',
      });
    x0 = -13;
  } else shapes += F(plate(-9, -4.5, 6.5, 9, 1.5));
  return {
    shapes,
    x0: x0 - WALL / 2,
    x1: L + 38 + WALL / 2,
    y0: -R - 1.5,
    y1: R + 1.5,
    handles: [["1", "left", [x0, 0]]],
  };
};

// ---- Pressure bottles

/**
 * composite draws a composite overwrapped bottle: a dark overwrap of fiber around its
 * liner, with a polar boss at each end. Its line leaves the top boss.
 */
const composite = (): Sketch => {
  const [w, h, neck] = [34, 104, 6];
  const cy = neck + h / 2;
  const body = capsule(0, cy, w, h, w / 2);
  const wrap = (k: number): string => capsule(0, cy, w + k, h + k, (w + k) / 2);
  return {
    shapes:
      fill(wrap(5), STEEL.fill) +
      stroke(wrap(2.6), STEEL.lit ?? REST, 2.4, {
        cap: "butt",
        extra: ' stroke-dasharray="0.7 2.3" opacity="0.55"',
      }) +
      stroke(wrap(5), STEEL.edge, 1) +
      tint(body, GAS) +
      wall(body) +
      F(plate(-4, 0, 8, neck + 2, 1), plate(-3, neck + h + 1, 6, 4, 1)),
    x0: -(w + 5) / 2 - 0.5,
    x1: (w + 5) / 2 + 0.5,
    y0: -0.5,
    y1: neck + h + 5.5,
    handles: [["1", "top", [0, 0]]],
  };
};

/** steel draws a steel gas bottle with its cylinder valve on top. Its line leaves the
 * valve. */
const steel = (): Sketch => {
  const [w, h, neck] = [20, 110, 10];
  const body = capsule(0, neck + h / 2, w, h, w / 2);
  return {
    shapes:
      tint(body, GAS) +
      wall(body) +
      F(plate(-4.5, 0, 9, neck + 1, 1.2), plate(4.5, 2, 2.5, 6, 0.8)) +
      F(plate(-7, neck - 1, 14, 2.5, 1)),
    x0: -7.5,
    x1: 7.5,
    y0: -0.5,
    y1: neck + h + WALL / 2,
    handles: [["1", "top", [0, 0]]],
  };
};

// ---- Stacks

/** STACK is a stack's height from its base, its pipe's outer width, and where its inlet
 * tees in above the base. */
const STACK = { height: 300, size: 14, tee: 34 };

interface StackOptions {
  /** flare draws a flare with a tip and a pilot, and a flame while it is lit. */
  flare?: boolean;
}

/**
 * stack draws a vent or flare stack: a tall pipe on a base, with its inlet teed in from
 * the side over a drain leg. A vent ends open. A flare ends in a tip with a pilot, and
 * a flame stands on the tip while it is lit. The base is the origin.
 */
const stack = ({ flare = false }: StackOptions): Sketch => {
  const { height, size, tee } = STACK;
  const a = size / 2 - WALL / 2;
  const top = -height;
  // A vent's inlet tees in from the left, a flare's from the right, where its pilot
  // line runs.
  const k = flare ? 1 : -1;
  const p = PIPE / 2 - WALL / 2;
  const y0 = -6;
  const inlet = -tee;
  const end = flare ? top + 3 : top;
  // The wall on the inlet's side opens for the inlet's pipe, through fillets.
  const opened =
    `M${n(k * a)} ${y0}V${n(inlet + p + FILLET)}Q${n(k * a)} ${n(inlet + p)} ` +
    `${n(k * (a + FILLET))} ${n(inlet + p)}M${n(k * (a + FILLET))} ${n(inlet - p)}` +
    `Q${n(k * a)} ${n(inlet - p)} ${n(k * a)} ${n(inlet - p - FILLET)}V${n(end)}`;
  // The inlet's mouth fills to where its pipe meets the stack.
  const mouth = box(Math.min(k * a, k * (a + FILLET)), inlet - p, FILLET, 2 * p);
  const tube = box(-a, end, 2 * a, y0 - end) + mouth;
  let shapes =
    tint(tube, GAS) +
    wall(`M${n(-k * a)} ${y0}V${n(end)}${opened}`) +
    F(plate(-13, -8, 26, 6, 1.5)) +
    B(plate(-26, -2, 52, 9, 1.5));
  const ports: Handle[] = [["1", flare ? "right" : "left", [k * (a + FILLET), inlet]]];
  let y = top - 0.75;
  if (flare) {
    const f0 = top - 14;
    const H = 74;
    const flame =
      `M-8 ${f0}C-17 ${f0 - 18} -12 ${f0 - 46} 0 ${f0 - H}` +
      `C12 ${f0 - 46} 17 ${f0 - 18} 8 ${f0}Z`;
    const core =
      `M-5 ${f0}C-10 ${f0 - 12} -6 ${f0 - 30} 0 ${f0 - 44}` +
      `C6 ${f0 - 30} 10 ${f0 - 12} 5 ${f0}Z`;
    const pilot =
      `M11 ${top - 8}C9 ${top - 12} 12 ${top - 17} 13 ${top - 20}` +
      `C14 ${top - 17} 17 ${top - 12} 15 ${top - 8}Z`;
    shapes +=
      group(
        ` class="${FIRE}"`,
        fill(flame, FLAME, undefined, ' fill-opacity="0.35"') +
          fill(core, GLOW, undefined, ' fill-opacity="0.45"') +
          fill(pilot, GLOW, undefined, ' fill-opacity="0.6"'),
      ) +
      F(plate(-11, top - 14, 22, 17, 2.5)) +
      stroke(`M-9 ${top - 9}H9`, STEEL.edge, 1);
    ports.push(["2", "right", [11, top - 6]]);
    // The box holds the flame, so the label above a lit flare stays clear of it.
    y = f0 - H - 0.5;
  }
  return { shapes, x0: -26.5, x1: 26.5, y0: y, y1: 7.5, handles: ports };
};

// ---- Actuators

/** TRAVEL is how far an actuator's rod moves each way from its middle. */
const TRAVEL = 9;

/**
 * actuator draws a hydraulic linear actuator: a barrel cut away to show the oil and the
 * piston, a rod to an eye at each end, and a servo valve on top that takes the
 * command. The piston, rod, and rod eye move together with the actuator's position.
 * The cap end's eye is the origin.
 */
const actuator = (): Sketch => {
  const [x0, x1, r] = [14, 84, 11];
  const bore = box(x0, -r, x1 - x0, 2 * r);
  const eye = (x: number): string =>
    F(plate(x - 7, -7, 14, 14, 7)) + fill(dot(x, 0, 2.8), GROUND);
  const rod = group(
    ` class="${ROD}"`,
    shaft(50, 140, 4) +
      F(plate(42, -r + WALL, 8, 2 * r - 2 * WALL, 1), plate(137, -5.5, 6, 11, 1)) +
      stroke(`M43.6 ${-r + 2}V${r - 2}M48.4 ${-r + 2}V${r - 2}`, STEEL.edge, 1, {
        cap: "butt",
      }) +
      eye(148),
  );
  return {
    shapes:
      F(plate(-15, -15, 5, 30, 1.5), plate(-11, -4, 8, 8, 1)) +
      eye(0) +
      F(plate(5, -5, 10, 10, 1)) +
      tint(bore, LIQUID) +
      rod +
      wall(`M${x0} ${-r}H${x1}M${x0} ${r}H${x1}`) +
      F(
        plate(x0 - 4, -r - 2, 6, 2 * r + 4, 1.5),
        plate(x1 - 2, -r - 2, 9, 2 * r + 4, 1.5),
        plate(30, -r - 13, 36, 12, 1.5),
        plate(41, -r - 21, 14, 8.5, 3),
        plate(45.5, -r - 25, 5, 4.5, 1),
      ),
    x0: -15.5,
    x1: 155 + TRAVEL + 0.5,
    y0: -r - 25.5,
    y1: 15.5,
    handles: [
      ["1", "top", [35, -r - 13]],
      ["2", "top", [61, -r - 13]],
      ["3", "top", [48, -r - 25]],
    ],
  };
};

// ---- Thermal test and machines

/** blade is one blade of a fan seen from its side, centered at (x, y). */
const blade = (x: number, y: number, flip: boolean, l: number, rise: number): string =>
  `M${n(x - l)} ${n(y + (flip ? -rise : rise))}` +
  `L${n(x + l)} ${n(y + (flip ? rise : -rise))}`;

/**
 * blades draws the three blades of a fan seen from its side, at rest: one in front
 * and two behind, which draw fainter. The fan turns about (cx, cy), r out, along x, or
 * along y when upright.
 */
const blades = (
  cx: number,
  cy: number,
  r: number,
  { l = 5, rise = 1.4, w = 2.6, upright = false } = {},
): string => {
  const place = (u: number, flip: boolean): string => {
    if (!upright) return blade(cx + u, cy, flip, l, rise);
    const [ax, ay] = [-rise * (flip ? -1 : 1), l];
    return `M${n(cx - ax)} ${n(cy + u - ay)}L${n(cx + ax)} ${n(cy + u + ay)}`;
  };
  const front = place(-r / 2, false);
  const behind = place(r, true) + place(-r / 2, true);
  return (
    stroke(behind, REST, w, { className: ROTOR, extra: ' opacity="0.65"' }) +
    stroke(front, REST, w, { className: ROTOR })
  );
};

/** heater draws a resistive heater on its lead, lit while its machine runs. */
const heater = (x: number, y: number): string =>
  stroke(`M${x} ${y - 16}v4l4.5 2.5l-9 4.5l9 4.5l-9 4.5l9 4.5l-4.5 2.5v4`, REST, 1.3, {
    className: HEATER,
  });

/**
 * climate draws an environmental test chamber in section: an insulated cabinet over its
 * machine bay. The workspace holds a test item on a shelf, with its cable out through a
 * gland in the left wall. Behind a perforated baffle, the plenum holds the fan, the
 * heater, the cooling coil, and the LN2 boost nozzle, fed through the right wall. The
 * cabinet's top left is the origin.
 */
const climate = (): Sketch => {
  const [W, H] = [150, 184];
  const [ix0, iy0, ix1, iy1] = [10, 10, W - 10, 138];
  const room = box(ix0, iy0, ix1 - ix0, iy1 - iy0, 3);
  const bx = W - 46;
  const px = (bx + ix1) / 2;
  const fanY = iy0 + 20;
  const slot = rounded(px, fanY, 32, 6, 1);
  const [nx, ny] = [ix1 - 4, 92];
  const ln2 = 6 / 2 - WALL / 2;
  const feed = box(nx, ny - ln2, W - nx, 2 * ln2);
  const gland =
    F(
      plate(10, 88 - 7.5, 2.6, 15, 0.6),
      {
        d:
          `M-6 ${88 - 6.5}L-11 ${88 - 4}Q-12 ${88 - 3.7} -12 ${88 - 2.5}` +
          `V${88 + 2.5}Q-12 ${88 + 3.7} -11 ${88 + 4}L-6 ${88 + 6.5}Z`,
      },
      plate(-6, 88 - 7.5, 6, 15, 1),
    ) + stroke(`M-1 ${88 - 2.5}H-5M-1 ${88 + 2.5}H-5`, STEEL.edge, 1);
  return {
    shapes:
      F(plate(0, 0, W, H, 4)) +
      tint(room, GAS) +
      wall(room) +
      stroke(
        [0, 1, 2, 3, 4].map((i) => `M14 ${152 + i * 6}H${W - 14}`).join(""),
        BACK.fill,
        2.5,
        { cap: "butt" },
      ) +
      stroke(`M${bx} ${iy0 + 14}V${iy1 - 14}`, STEEL.lit ?? REST, 1.5, {
        cap: "butt",
        extra: ' stroke-dasharray="3 2.4"',
      }) +
      F(
        plate(ix0 + 2, 104, bx - ix0 - 8, 3.5, 1),
        plate(ix0 + 18, 70, 48, 34, 3),
        plate(ix0 + 26, 64, 7, 6, 1),
        plate(ix0 + 51, 64, 7, 6, 1),
      ) +
      stroke(`M${ix0 + 18} 88H0`, REST, 1.5) +
      fill(slot, GROUND) +
      blades(px, fanY, 10) +
      stroke(slot, STEEL.edge, 1) +
      F(plate(px - 1.2, fanY + 3, 2.4, 4), plate(px - 5, fanY + 7, 10, 8, 1.5)) +
      heater(px, 60) +
      F(plate(px - 12, 108, 24, 20, 2)) +
      stroke(
        [0, 1, 2, 3].map((i) => `M${px - 10} ${112 + i * 4}H${px + 10}`).join(""),
        STEEL.lit ?? REST,
        0.9,
        { extra: ' opacity="0.7"' },
      ) +
      tint(feed, LIQUID) +
      wall(`M${nx + 2} ${n(ny - ln2)}H${W}M${nx + 2} ${n(ny + ln2)}H${W}`) +
      fill(
        `M${nx + 4} ${ny - 3}H${nx - 2}L${nx - 5} ${ny}L${nx - 2} ${ny + 3}H${nx + 4}Z`,
        COLOR,
        SOLID,
      ) +
      gland,
    x0: -12.5,
    x1: W + 0.5,
    y0: -0.5,
    y1: H + 0.5,
    handles: [
      ["1", "left", [-12, 88]],
      ["2", "right", [W, ny]],
    ],
  };
};

/**
 * impeller draws a small impeller seen from its side, at rest: a blade to each side, a
 * blade toward the viewer, and the hub. It is lit while its machine runs.
 */
const impeller = (x: number, y: number): string =>
  stroke(`M${x + 2} ${y}H${x + 7.5}M${x - 7.5} ${y}H${x - 2}`, REST, 2.9, {
    cap: "butt",
    className: ROTOR,
  }) +
  stroke(`M${x - 1.7} ${y - 1.45}L${x + 1.7} ${y + 1.45}`, REST, 1.4, {
    className: ROTOR,
  }) +
  stroke(`M${x} ${y - 1.2}V${y + 1.2}`, REST, 3.6, { className: ROTOR });

/**
 * bath draws a refrigerated and heated circulating bath: an open tank of bath fluid in
 * a steel housing, with the control head on a bridge. Under the head, the pump's
 * impeller turns in the fluid beside the heater coil, and the pump sends the fluid out
 * to an external loop and takes it back. The tank's center is the origin.
 */
const bath = (): Sketch => {
  const [w, h, r] = [112, 62, 8];
  const tank = rounded(0, 0, w, h, r);
  const level = h / 2 - 0.74 * h;
  const inner = r - WALL / 2;
  const liquid =
    `M${-w / 2 + 0.75} ${n(level)}H${w / 2 - 0.75}V${n(h / 2 - r)}` +
    `A${inner} ${inner} 0 0 1 ${w / 2 - r} ${n(h / 2 - 0.75)}H${-w / 2 + r}` +
    `A${inner} ${inner} 0 0 1 ${-w / 2 + 0.75} ${n(h / 2 - r)}Z`;
  const top = -h / 2;
  const hx = 8;
  return {
    shapes:
      F(plate(-66, -38, 132, 82, 4), plate(-50, 44, 8, 4, 1), plate(42, 44, 8, 4, 1)) +
      fill(tank, GROUND) +
      fill(liquid, COLOR, SOLID, ` fill-opacity="${LIQUID}"`) +
      wall(`M${-w / 2 + 1.5} ${n(level)}H${w / 2 - 1.5}`) +
      wall(tank) +
      F(plate(-58, top - 4, 116, 5, 1.5), plate(hx + 20, top, 8, 40, 1.5)) +
      impeller(hx + 24, top + 44) +
      heater(hx + 42, top + 30) +
      stroke(`M${hx + 42} ${top + 14}V${top + 1}`, REST, 1.3) +
      F(
        plate(hx, top - 26, 56, 24, 3),
        plate(hx + 56, top - 20, 6, 6, 1),
        plate(hx + 56, top - 10, 6, 6, 1),
      ) +
      F(plate(hx + 6, top - 21, 22, 11, 2)) +
      fill(box(hx + 8, top - 19, 18, 7, 1.5), GROUND) +
      wall(`M${hx + 11} ${top - 15.5}H${hx + 23}`, 1.4),
    x0: -66.5,
    x1: hx + 62.5,
    y0: top - 26.5,
    y1: 48.5,
    handles: [
      ["1", "right", [hx + 62, top - 17]],
      ["2", "right", [hx + 62, top - 7]],
    ],
  };
};

/**
 * chiller draws an air cooled process chiller: a steel cabinet with a condenser fan on
 * top, louvers, and a display, cut away to show the evaporator. The process fluid
 * leaves cold at the evaporator's head and returns warm at its foot, through the right
 * side. The cabinet's top left is the origin.
 */
const chiller = (): Sketch => {
  const [W, H] = [150, 110];
  const win = box(84, 12, 56, 88, 3);
  const [cx, cy] = [112, 56];
  const evap = open(boxPoints(cx, cy, 26, 66, 8), [
    { side: "right", at: cy - 20, reach: W - cx - 13 },
    { side: "right", at: cy + 20, reach: W - cx - 13 },
  ]);
  const slot = rounded(70, -7, 76, 8, 1);
  const [supply, back] = evap.ports;
  return {
    shapes:
      F(plate(0, 0, W, H, 3), plate(4, H, 10, 4, 1), plate(W - 14, H, 10, 4, 1)) +
      fill(win, GROUND) +
      stroke(win, STEEL.edge, 1) +
      stroke(
        [0, 1, 2, 3, 4, 5].map((i) => `M12 ${52 + i * 7}H70`).join(""),
        BACK.fill,
        2.5,
        { cap: "butt" },
      ) +
      F(plate(12, 14, 30, 16, 2)) +
      fill(box(15, 17, 24, 10, 1.5), GROUND) +
      wall("M19 22H33", 1.4) +
      tint(evap.outline, LIQUID) +
      wall(evap.walls) +
      wall(
        [-7, -2.5, 2, 6.5].map((x) => `M${cx + x} ${cy - 24}V${cy + 24}`).join(""),
        1,
        0.55,
      ) +
      F(plate(26, -14, 88, 14, 2)) +
      fill(slot, GROUND) +
      blades(70, -7, 30, { l: 6, rise: 1.6, w: 3 }) +
      stroke(slot, STEEL.edge, 1),
    x0: -0.5,
    x1: W + 0.5,
    y0: -14.5,
    y1: H + 4.5,
    handles: [
      ["1", "right", supply],
      ["2", "right", back],
    ],
  };
};

/**
 * coupling draws two bolted shaft hubs at x, at rest: a bolt in front and two behind.
 * The bolts are lit while the machine runs.
 */
const coupling = (x: number, r: number = 10, w: number = 8): string =>
  F(
    plate(x - w / 2, -r, w / 2 - 0.5, 2 * r, 1.5),
    plate(x + 0.5, -r, w / 2 - 0.5, 2 * r, 1.5),
  ) +
  stroke(`M${x - 2.8} ${-r + 3}H${x + 2.8}M${x - 2.8} ${r - 3}H${x + 2.8}`, REST, 2, {
    className: ROTOR,
    extra: ' opacity="0.65"',
  }) +
  stroke(`M${x - 2.8} 0H${x + 2.8}`, REST, 2, { className: ROTOR });

/**
 * machine draws an electric motor or generator from the side: a finned frame with end
 * shields, a fan cowl, a terminal box, and feet, with its shaft and a coupling half on
 * the drive end. The drive end face, on the shaft, is the origin.
 */
const machine = (): string =>
  F(plate(-58, -14.5, 15, 29, 6)) +
  stroke([-54, -50.5, -47].map((x) => `M${x} -8V8`).join(""), BACK.fill, 1.6) +
  F(plate(-45, -13, 6, 26, 1.5), plate(-40, -16, 38, 32, 2)) +
  stroke(
    [-11.5, -7.5, -3.5, 0.5, 4.5, 8.5, 12.5].map((y) => `M-37 ${y}H-5`).join(""),
    STEEL.edge,
    1,
    { cap: "butt" },
  ) +
  F(
    plate(-3, -13, 6, 26, 1.5),
    plate(-30, -24.5, 17, 9, 1.5),
    plate(-24.5, -28.5, 6, 4.5, 1),
    plate(-37, 15, 10, 7, 1),
    plate(-15, 15, 10, 7, 1),
  ) +
  shaft(3, 14) +
  coupling(17.5);

/** electric draws an electric machine on a short shaft. A motor takes power through its
 * terminal box, and a generator gives it. */
const electric = (): Sketch => ({
  shapes: machine(),
  x0: -58.5,
  x1: 22,
  y0: -29,
  y1: 22.5,
  handles: [["1", "top", [-21.5, -28.5]]],
});

/**
 * dyno draws a cradled AC dynamometer: its body hangs on trunnions in two pedestals on
 * a bed, and a link from its side to a load cell on the bed measures the torque. Its
 * shaft leaves the left end through a coupling. The dynamometer's center, on the
 * shaft, is the origin.
 */
const dyno = (): Sketch => {
  const R = 26;
  const bed = 40;
  const [l, r] = [-65, 65];
  const pedestal = (x: number): Shape => ({
    d: `M${x - 7} -6H${x + 7}L${x + 13} ${bed}H${x - 13}Z`,
    lit: `M${x - 6} -5H${x + 6}`,
  });
  return {
    shapes:
      F(plate(l - 19, bed, r - l + 38, 9, 2), pedestal(l), pedestal(r)) +
      shaft(-79, -61, 3.2) +
      coupling(-81) +
      F(plate(-59, -R, 118, 2 * R, 5)) +
      stroke([-18, -10, -2, 6, 14].map((y) => `M-51 ${y}H51`).join(""), STEEL.edge, 1, {
        cap: "butt",
      }) +
      F(plate(-63, -21, 6, 42, 2), plate(57, -21, 6, 42, 2)) +
      F({ d: dot(l, 0, 7) }, { d: dot(r, 0, 7) }) +
      F(
        plate(17, -R - 16, 30, 16, 2),
        plate(-39, -R - 9, 22, 9, 1.5),
        plate(-31, -R - 13, 6, 4.5, 1),
        plate(-5, R - 2, 12, 6, 1.5),
        member(1, R + 4, 1, R + 8, 3),
        plate(-5, R + 8, 12, 6, 2),
      ) +
      stroke(
        [0, 1, 2, 3].map((i) => `M${22 + i * 6} ${-R - 13}V${-R - 3}`).join(""),
        BACK.fill,
        1.6,
      ),
    x0: -85.5,
    x1: r + 19.5,
    y0: -R - 16.5,
    y1: bed + 9.5,
    handles: [["1", "top", [-28, -R - 13]]],
  };
};

// ---- On a line

/** LineKind draws a body that sits on a pipe of half width a, along x, with the pipe
 * meeting it at the origin. */
type LineKind = (a: number) => Sketch;

/**
 * disconnect draws a quick disconnect cut away, from the ground side on the left to the
 * vehicle side on the right: a coupler with a release collar and a nipple, each with a
 * poppet. Mated, the halves meet, and the poppets stand open in the brightest ink.
 * Demated, the halves stand apart, each poppet seals its face, and the ground shows
 * between them.
 */
const disconnect: LineKind = (a) => {
  const w = a - WALL / 2;
  const [R1, R2] = [a + 5, a + 3];
  const ph = 0.96 * a;
  const halves = (gap: number, mated: boolean): string => {
    const [l, r] = [(x: number): number => x - gap, (x: number): number => x + gap];
    const coupler = (k: number): string =>
      `M${n(l(-34))} ${n(k * w)}L${n(l(-29))} ${n(k * R1)}H${n(l(-1.6))}` +
      `Q${n(l(0))} ${n(k * R1)} ${n(l(0))} ${n(k * (R1 - 1.6))}V${n(k * w)}`;
    const nipple = (k: number): string =>
      `M${n(r(0))} ${n(k * w)}V${n(k * (R2 - 1.6))}Q${n(r(0))} ${n(k * R2)} ` +
      `${n(r(1.6))} ${n(k * R2)}H${n(r(17))}L${n(r(22))} ${n(k * w)}`;
    const inside =
      `M${n(l(-34))} ${n(-w)}L${n(l(-29))} ${n(-R1)}H${n(l(0))}V${n(R1)}` +
      `H${n(l(-29))}L${n(l(-34))} ${n(w)}Z` +
      `M${n(r(0))} ${n(-R2)}H${n(r(17))}L${n(r(22))} ${n(-w)}V${n(w)}` +
      `L${n(r(17))} ${n(R2)}H${n(r(0))}Z`;
    const poppet = (x: number, k: number): string =>
      box(x, -ph, 3, 2 * ph, 1.2) +
      box(k < 0 ? x - 8 : x + 3, -0.2 * a, 8, 0.4 * a, 0.5);
    const sleeve = (x0: number, x1: number, rr: number): string =>
      box(x0, -rr - 3.5, x1 - x0, 2.75, 0.75) + box(x0, rr + 0.75, x1 - x0, 2.75, 0.75);
    return (
      (gap > 0
        ? fill(box(l(0) + WALL, -a - 0.5, 2 * gap - 2 * WALL, 2 * a + 1), GROUND)
        : "") +
      tint(inside, LIQUID) +
      fill(
        poppet(l(mated ? -16 : -3), -1) + poppet(r(mated ? 9 : 0), 1),
        mated ? KEY : REST,
      ) +
      wall(coupler(-1) + coupler(1) + nipple(-1) + nipple(1)) +
      fill(sleeve(l(-22), l(-12), R1) + sleeve(r(5), r(12), R2), COLOR, SOLID)
    );
  };
  return {
    shapes:
      group(` class="${MATED}"`, halves(0, true)) +
      group(` class="${DEMATED}"`, halves(9, false)),
    x0: -43.75,
    x1: 31.75,
    y0: -R1 - 4,
    y1: R1 + 4,
  };
};

/**
 * fan draws an axial fan in a duct, cut away: a casing a size larger than the duct,
 * with flanges, and a motor in the hub on two struts. Its casing is its pipe: the
 * walls take the color of its state and the casing fills while it runs, as a pump's
 * does. The blades are lit while it runs.
 */
const fan: LineKind = (a) => {
  const w = a - WALL / 2;
  const Rc = Math.max(a, 10) + 5;
  const taper = Math.max(6, Rc - w);
  const e = 24 + taper;
  const side = (k: number): string =>
    `M${n(-e)} ${n(k * w)}L-24 ${n(k * Rc)}H24L${n(e)} ${n(k * w)}`;
  const inside =
    `M${n(-e - 0.5)} ${n(-w)}L-24 ${n(-Rc)}H24L${n(e + 0.5)} ${n(-w)}V${n(w)}` +
    `L24 ${n(Rc)}H-24L${n(-e - 0.5)} ${n(w)}Z`;
  const half = Part.FLANGE / 2;
  const [left, right] = [Part.flange(-e - half, a), Part.flange(e - half, a)];
  return {
    shapes:
      fill(inside, GROUND) +
      casingFill(inside) +
      F(member(-8, -5, -8, -Rc + 0.8, 2.4), member(-8, 5, -8, Rc - 0.8, 2.4)) +
      F({ d: capsule(-7, 0, 20, 12, 6), lit: "M-11 -5.4H-3" }) +
      blades(8, 0, 8, { upright: true }) +
      F(plate(5.5, -3.5, 5, 7, 2)) +
      stroke(side(-1) + side(1), COLOR, WALL, { className: CASING }) +
      fill([...left.rings, ...right.rings].join(""), COLOR, SOLID) +
      fill(left.seam + right.seam, GROUND),
    x0: -e - half - 0.5,
    x1: e + half + 0.5,
    y0: -Rc - 0.75,
    y1: Rc + 0.75,
  };
};

const LINE = { disconnect, fan } as const satisfies Record<string, LineKind>;

/** LineKindName names a kind of body that sits on a line. */
export type LineKindName = keyof typeof LINE;

const FIXED = {
  thrust,
  injector,
  igniter,
  turbopump,
  generator,
  solidMotor: () => motor({}),
  hybridMotor: () => motor({ hybrid: true }),
  composite,
  steel,
  vent: () => stack({}),
  flare: () => stack({ flare: true }),
  actuator,
  climate,
  bath,
  chiller,
  electric,
  dyno,
} as const satisfies Record<string, () => Sketch>;

/** FixedKindName names a kind of body that keeps one size. */
export type FixedKindName = keyof typeof FIXED;

// ---- Specs

/**
 * Behavior names what a body shows: a fire, a machine that runs, a part that reports
 * its state, a position it follows, or nothing.
 */
export type Behavior = "fire" | "machine" | "report" | "position" | "still";

/** VALUE is the key of the number state that holds an actuator's position. */
const VALUE = "value";
const ACTIVE = "active";

const POSITION_STATES: schematic.symbol.State[] = [
  { type: "number", key: VALUE, name: "Value", bounds: { lower: 0, upper: 100 } },
];

const NODE: schematic.symbol.Paint = { type: "node" };
const ENTRY: schematic.symbol.Paint = { type: "entry", state: ACTIVE };
/** LIT is the ink of a running rotor: the theme draws white as its brightest mark, so
 * it is white on a dark theme and black on a light one. */
const LIT: schematic.symbol.Paint = {
  type: "color",
  value: { type: "fixed", value: color.construct("#ffffff") },
};

const when = (value: number): schematic.symbol.Condition => ({
  type: "equals",
  state: ACTIVE,
  values: [value],
});

const part = (key: string, name: string, className: string): schematic.symbol.Part => ({
  key,
  name,
  selectors: [`.${className}`],
});

/**
 * looksOf returns the parts and looks of a body whose drawing is shapes, width wide.
 * The medium takes the node's color. A fire shows only while on. A machine's moving
 * parts and heater are lit, and a casing that is its pipe fills, while it runs. A quick
 * disconnect shows the halves of its state, and an actuator's rod moves with its
 * position.
 */
const looksOf = (
  shapes: string,
  width: number,
): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts: schematic.symbol.Part[] = [];
  const looks: schematic.symbol.Look[] = [];
  const has = (className: string): boolean => shapes.includes(className);
  if (has(SOLID)) {
    parts.push(part("solid", "Medium", SOLID));
    looks.push({ key: "solid", part: "solid", fill: NODE });
  }
  if (has(WALL_CLASS)) {
    parts.push(part("wall", "Walls", WALL_CLASS));
    looks.push({ key: "wall", part: "wall", stroke: NODE });
  }
  if (has(CASING)) {
    parts.push(part("casing", "Casing", CASING), part("fill", "Fill", FILL));
    looks.push(
      { key: "casing", part: "casing", stroke: ENTRY },
      { key: "fill", part: "fill", when: when(1), fill: ENTRY },
    );
  }
  if (has(ROTOR)) {
    parts.push(part("rotor", "Rotor", ROTOR));
    looks.push({ key: "rotor", part: "rotor", when: when(1), stroke: LIT });
  }
  if (has(HEATER)) {
    parts.push(part("heater", "Heater", HEATER));
    looks.push({ key: "heater", part: "heater", when: when(1), stroke: LIT });
  }
  if (has(FIRE)) {
    parts.push(part("fire", "Fire", FIRE));
    looks.push({ key: "fire", part: "fire", when: when(0), hidden: true });
  }
  if (has(MATED)) {
    parts.push(part("mated", "Mated", MATED), part("demated", "Demated", DEMATED));
    looks.push(
      { key: "mated", part: "mated", when: when(0), hidden: true },
      { key: "demated", part: "demated", when: when(1), hidden: true },
    );
  }
  if (has(ROD)) {
    parts.push(part("rod", "Rod", ROD));
    const travel = n((TRAVEL / width) * 1e4) / 1e4;
    looks.push({
      key: "rod",
      part: "rod",
      motion: {
        type: "move",
        state: VALUE,
        from: { x: -travel, y: 0 },
        to: { x: travel, y: 0 },
      },
    });
  }
  return { parts, looks };
};

// The drawing is in pixels, so it undoes the scale that built-in drawings take.
const PIXELS = 1 / Primitive.BASE_SCALE;

/** BEHAVIORS give each behavior its states, commands, and clicks. */
const BEHAVIORS: Record<
  Behavior,
  Pick<Custom.BuiltinParams, "family" | "states" | "interactions">
> = {
  // A fire takes its commands but no click, as the thruster always has.
  fire: { family: "switch", interactions: [] },
  machine: { family: "pump" },
  report: { family: "contact" },
  position: { states: POSITION_STATES, interactions: [] },
  still: {},
};

const build = (
  svg: string,
  shapes: string,
  width: number,
  behavior: Behavior,
  handles: schematic.symbol.Handle[],
): schematic.symbol.Spec =>
  Custom.createBuiltin({
    svg,
    handles,
    scale: PIXELS,
    ...BEHAVIORS[behavior],
    ...looksOf(shapes, width),
  });

const POSITIONS: Record<location.Outer, { x: number; y: number }> = {
  left: { x: 0, y: 0.5 },
  right: { x: 1, y: 0.5 },
  top: { x: 0.5, y: 0 },
  bottom: { x: 0.5, y: 1 },
};

/** TUBE is the outer width of the pipe a body on a line draws for when none holds
 * it. */
const TUBE = 10;

/**
 * drawOnLine returns a body of kind that sits on a pipe of outer width tube. Its
 * drawing centers on the point where the pipe meets it, so the pipe runs under it to
 * its center, and its handles sit where the pipe enters and leaves.
 */
export const drawOnLine = (
  kind: LineKindName,
  behavior: Behavior,
  tube: number = TUBE,
): schematic.symbol.Spec => {
  const { shapes, x0, x1, y0, y1 } = LINE[kind](tube / 2);
  const X = Math.max(-x0, x1);
  const Y = Math.max(-y0, y1);
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${n(2 * X)} ${n(2 * Y)}">` +
    `<g transform="translate(${n(X)} ${n(Y)})">${shapes}</g></svg>`;
  const sides: location.Outer[] = ["left", "right"];
  return build(
    svg,
    shapes,
    2 * X,
    behavior,
    sides.map((side, i) => ({
      key: String(i + 1),
      position: POSITIONS[side],
      orientation: side,
    })),
  );
};

/** drawFixed returns a body of kind, which keeps one size. */
export const drawFixed = (
  kind: FixedKindName,
  behavior: Behavior,
): schematic.symbol.Spec => {
  const { shapes, x0, x1, y0, y1, handles = [] } = FIXED[kind]();
  const [w, h] = [n(x1 - x0), n(y1 - y0)];
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${w} ${h}">` +
    `<g transform="translate(${n(-x0)} ${n(-y0)})">${shapes}</g></svg>`;
  return build(
    svg,
    shapes,
    w,
    behavior,
    handles.map(([key, side, [x, y]]) => ({
      key,
      position: { x: n(((x - x0) / w) * 1e6) / 1e6, y: n(((y - y0) / h) * 1e6) / 1e6 },
      orientation: side,
    })),
  );
};
