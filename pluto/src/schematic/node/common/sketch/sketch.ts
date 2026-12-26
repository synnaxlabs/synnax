// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { dimensions, direction, location, xy as spatial } from "@synnaxlabs/x";

import { Flow } from "@/schematic/flow";
import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import { Tube } from "@/schematic/tube";

/** Point is a point in a sketch, in pixels. */
export type Point = [x: number, y: number];

const { WALL } = Tube;
/** FILLET is the radius where a body's wall turns into the wall of its pipe, as at a
 * tee or a pump's casing. */
export const FILLET = 3;
/** VESSEL_FILLET is the radius where a vessel's wall turns into the wall of a pipe that
 * enters it, as a tank's does. */
export const VESSEL_FILLET = 5;
/** NECK is the length of pipe between a nozzle's fillets and its face. */
export const NECK = 2.5;
/** STUB is how far a blind nozzle stands out of its wall, to the seam of its blind
 * flange. */
export const STUB = 12;
/** TAPER is the length over which a passage widens to the width of its pipe. */
export const TAPER = 6;
/**
 * LAP is how far a body that its pipe runs through draws on past each port, in pixels
 * on the screen at any width and scale. A pipe ends half a pixel out of the port, and
 * its ends look starts a pixel further on, so the body draws over the end of its pipe
 * with no seam and covers none of the look.
 */
export const LAP = 1;

/** LIQUID and GAS are how strongly a liquid and a gas tint what holds them. */
export const LIQUID = 0.3;
export const GAS = 0.1;
/** FROST is how strongly ice, or gas frozen on a cold surface, whitens it. */
export const FROST = 0.2;

/** GROUND is the color of the canvas, which a drawing paints where it clears a space,
 * such as the inside of a body or a bore. */
export const GROUND = "var(--pluto-gray-l0)";
/** COLOR is the node's color. */
export const COLOR = "var(--pluto-symbol-display)";
/** KEY is the brightest ink of the theme. */
export const KEY = "var(--pluto-gray-l11)";
/** REST is the ink of a mark at rest: a moving part while it is still, or a mark that
 * reads but is not lit. */
export const REST = "var(--pluto-gray-l9)";
/** QUIET is the ink of a faint mark, such as a lamp that is off or a display with
 * nothing on it. */
export const QUIET = "var(--pluto-gray-l7)";
/** HOLLOW paints the walls and flanges of a vacuum space. */
export const HOLLOW = "var(--pluto-gray-l7)";
/** WHITE is white in both themes, as light is. */
export const WHITE = "var(--pluto-white)";

export const SANS = "var(--pluto-font-family)";
export const MONO = "var(--pluto-code-font-family)";

export const round = (v: number): number => Math.round(v * 100) / 100;
/** rad converts degrees to radians. */
export const rad = (degrees: number): number => (degrees * Math.PI) / 180;
export const xy = ([x, y]: Point): string => `${round(x)} ${round(y)}`;

/** polyline is a path through pts. */
export const polyline = (pts: Point[]): string =>
  pts.map((p, i) => `${i === 0 ? "M" : "L"}${xy(p)}`).join("");

/** box is a rectangle from x0 to x1 and y0 to y1 with corners of radius r. */
export const box = (
  x0: number,
  x1: number,
  y0: number,
  y1: number,
  r: number = 0,
): string => rectangle(x0, x1, y0, y1, Math.min(r, (x1 - x0) / 2, (y1 - y0) / 2));

export const polygon = (points: Point[]): string => `M${points.map(xy).join("L")}Z`;

export const dot = (x: number, y: number, r: number): string =>
  `M${round(x - r)} ${round(y)}A${round(r)} ${round(r)} 0 1 0 ${round(x + r)} ${round(y)}` +
  `A${round(r)} ${round(r)} 0 1 0 ${round(x - r)} ${round(y)}Z`;

export const part = (
  key: string,
  name: string,
  className: string,
): schematic.symbol.Part => ({
  key,
  name,
  selectors: [`.${className}`],
});

export const px = (units: number): number => round(units * Primitive.BASE_SCALE);

/** rounded is a rectangle centered on (cx, cy), with corners of radius r. */
export const rounded = (
  cx: number,
  cy: number,
  w: number,
  h: number,
  r: number,
): string => rectangle(cx - w / 2, cx + w / 2, cy - h / 2, cy + h / 2, r);

/** rect is a rectangle with its top left at (x, y) and corners of radius r. */
export const rect = (
  x: number,
  y: number,
  w: number,
  h: number,
  r: number = 0,
): string => rounded(x + w / 2, y + h / 2, w, h, Math.min(r, w / 2, h / 2));

const rectangle = (
  x0: number,
  x1: number,
  y0: number,
  y1: number,
  r: number,
): string => {
  if (r <= 0)
    return `M${round(x0)} ${round(y0)}H${round(x1)}V${round(y1)}H${round(x0)}Z`;
  const a = `A${round(r)} ${round(r)} 0 0 1`;
  return (
    `M${round(x0 + r)} ${round(y0)}H${round(x1 - r)}${a} ${round(x1)} ${round(y0 + r)}V${round(y1 - r)}` +
    `${a} ${round(x1 - r)} ${round(y1)}H${round(x0 + r)}${a} ${round(x0)} ${round(y1 - r)}V${round(y0 + r)}` +
    `${a} ${round(x0 + r)} ${round(y0)}Z`
  );
};

export interface StrokeOptions {
  cap?: "round" | "butt";
  className?: string;
  /** extra holds more attributes, each with a leading space. */
  extra?: string;
}

/** stroke draws d in the color c, w wide. */
export const stroke = (
  d: string,
  c: string,
  w: number,
  { cap = "round", className, extra = "" }: StrokeOptions = {},
): string =>
  `<path${className == null ? "" : ` class="${className}"`} d="${d}" fill="none" ` +
  `stroke="${c}" stroke-width="${round(w)}" stroke-linecap="${cap}" ` +
  `stroke-linejoin="round"${extra} />`;

/** fill fills d in the color c. extra holds more attributes, each with a leading
 * space. */
export const fill = (d: string, c: string, className?: string, extra = ""): string =>
  `<path${className == null ? "" : ` class="${className}"`} d="${d}" fill="${c}" ` +
  `stroke="none"${extra} />`;

/** tint fills d with the medium that a drawing holds, at opacity: by default as a pipe
 * at rest tints its bore. className marks the medium. */
export const tint = (
  d: string,
  opacity: number = Flow.TINT.rest,
  className: string = Custom.SOLID,
): string => fill(d, COLOR, className, ` fill-opacity="${opacity}"`);

/** ACTIVE_FILL is how strongly a body fills while it is active, as an open valve or a
 * running pump, so it stands out from a line at rest. */
export const ACTIVE_FILL = 0.4;

/** overTint is the opacity of a fill over the medium's tint that brings the two to
 * strength together. */
export const overTint = (strength: number): number =>
  round(1 - (1 - strength) / (1 - Flow.TINT.rest));

/** inside paints the inside d of a body: the ground, then the medium, as tint does. */
export const inside = (d: string, opacity?: number, className?: string): string =>
  fill(d, GROUND) + tint(d, opacity, className);

/** bore paints the inside of a tube along d, w wide: the ground, then the medium at
 * opacity. className marks the tube's walls, whose color the medium takes. */
export const bore = (
  d: string,
  w: number,
  className: string,
  opacity: number = Flow.TINT.rest,
  cap: StrokeOptions["cap"] = "butt",
): string =>
  stroke(d, GROUND, w, { cap }) +
  stroke(d, COLOR, w, { cap, className, extra: ` stroke-opacity="${opacity}"` });

/** group wraps body in a group with attrs, each with a leading space. */
export const group = (attrs: string, body: string): string => `<g${attrs}>${body}</g>`;

/** marked wraps body in a group of the class, so a look can show or move it whole. */
export const marked = (className: string, body: string): string =>
  group(` class="${className}"`, body);

/**
 * curve draws a polyline through pts that bends at each inner point on a curve of
 * radius r.
 */
export const curve = (pts: Point[], r: number): string => {
  let d = `M${round(pts[0][0])} ${round(pts[0][1])}`;
  for (let i = 1; i < pts.length - 1; i++) {
    const [[px, py], [cx, cy], [nx, ny]] = [pts[i - 1], pts[i], pts[i + 1]];
    const [l1, l2] = [Math.hypot(cx - px, cy - py), Math.hypot(nx - cx, ny - cy)];
    const [a, b] = [Math.min(r, l1 / 2), Math.min(r, l2 / 2)];
    const [ux, uy] = [(cx - px) / l1, (cy - py) / l1];
    const [vx, vy] = [(nx - cx) / l2, (ny - cy) / l2];
    d +=
      `L${round(cx - ux * a)} ${round(cy - uy * a)}` +
      `Q${round(cx)} ${round(cy)} ${round(cx + vx * b)} ${round(cy + vy * b)}`;
  }
  const [lx, ly] = pts[pts.length - 1];
  return `${d}L${round(lx)} ${round(ly)}`;
};

/** arcPoints returns count points on an ellipse around c, from angle a0 to a1. */
export const arcPoints = (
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

/**
 * capsulePoints is the outline of a capsule, clockwise, whose short sides end in
 * elliptical domes dome deep. The domes are round when dome is half the short side,
 * which it is by default.
 */
export const capsulePoints = (
  cx: number,
  cy: number,
  w: number,
  h: number,
  dome: number = Math.min(w, h) / 2,
): Point[] => {
  const q = Math.PI / 2;
  if (w >= h)
    return [
      ...arcPoints([cx + w / 2 - dome, cy], dome, h / 2, -q, q),
      ...arcPoints([cx - w / 2 + dome, cy], dome, h / 2, q, 3 * q),
    ];
  return [
    ...arcPoints([cx, cy - h / 2 + dome], w / 2, dome, 2 * q, 4 * q),
    ...arcPoints([cx, cy + h / 2 - dome], w / 2, dome, 0, 2 * q),
  ];
};

/** boxPoints is the outline of a rectangle, clockwise, with corners of radius r. */
export const boxPoints = (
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
    ...arcPoints([x1, y0], r, r, -q, 0, 8),
    ...arcPoints([x1, y1], r, r, 0, q, 8),
    ...arcPoints([x0, y1], r, r, q, 2 * q, 8),
    ...arcPoints([x0, y0], r, r, 2 * q, 3 * q, 8),
  ];
};

/** OUT is the way out of a body through each of its sides. */
const OUT: Record<location.Outer, Point> = {
  left: [-1, 0],
  right: [1, 0],
  top: [0, -1],
  bottom: [0, 1],
};

/** Opening is a pipe that leaves the outline of a body square to one side. */
export interface Opening {
  side: location.Outer;
  /** at is where the pipe's axis crosses the side, along it. */
  at: number;
  /** size is the outer width of the pipe. */
  size?: number;
  /** portSize widens the opening from size at the body to this width at the port. */
  portSize?: number;
  /** fillet is the radius where the outline turns into the pipe's walls: FILLET when
   * absent, or VESSEL_FILLET where the outline is a vessel's wall. */
  fillet?: number;
  /** reach is how far past the outline the pipe's walls run to its port, where its
   * line meets them: past the fillets when absent. */
  reach?: number;
}

/** Opened is an outline with pipes that leave it: its walls, the outline that its
 * medium fills, the port of each pipe, and that outline as points. */
export interface Opened {
  walls: string;
  outline: string;
  ports: Point[];
  /** points follow the outline, with each fillet in a few straight steps. */
  points: Point[];
}

/** Crossing is where a pipe's wall crosses an outline: its distance along the outline,
 * and its point. */
interface Crossing {
  s: number;
  at: Point;
}

/** STEPS are the points along a fillet, past its start, that Opened.points holds. */
const STEPS = [0.25, 0.5, 0.75, 1];

/** quad returns the points of the curve from p through control c to q, past p. */
const quad = (p: Point, c: Point, q: Point): Point[] =>
  STEPS.map((t) => [
    (1 - t) ** 2 * p[0] + 2 * (1 - t) * t * c[0] + t * t * q[0],
    (1 - t) ** 2 * p[1] + 2 * (1 - t) * t * c[1] + t * t * q[1],
  ]);

/**
 * open cuts each opening into the closed outline pts, which runs clockwise. Each pipe
 * wall turns into the outline through a fillet of the opening's radius. The outline
 * that the medium fills closes across each pipe at its port.
 */
export const open = (pts: Point[], openings: Opening[]): Opened => {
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
    return { walls: d, outline: d, ports: [], points: pts };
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
    fillet: number;
  }
  const cuts: Cut[] = openings.map((o) => {
    const fillet = o.fillet ?? FILLET;
    const a = (o.size ?? Tube.DEFAULT_WIDTH) / 2 - WALL / 2;
    const [p, q] = [cross(o, -a), cross(o, a)];
    const [start, end] = wrap(q.s - p.s) < total / 2 ? [p, q] : [q, p];
    const out = OUT[o.side];
    const li = out[0] === 0 ? 0 : 1;
    const sign = out[0] + out[1];
    const far = sign * Math.max(sign * p.at[1 - li], sign * q.at[1 - li]);
    const reach = far + sign * (o.reach ?? fillet);
    const along = (lateral: number): Point =>
      li === 0 ? [lateral, reach] : [reach, lateral];
    return {
      start,
      end,
      out,
      fillet,
      pipe: (c) =>
        along(
          o.portSize == null
            ? c.at[li]
            : o.at + (Math.sign(c.at[li] - o.at) * (o.portSize - WALL)) / 2,
        ),
      port: along(o.at),
    };
  });
  const order = cuts.toSorted((a, b) => wrap(a.start.s) - wrap(b.start.s));
  const bend = (c: Crossing, out: Point, r: number): Point => [
    c.at[0] + out[0] * r,
    c.at[1] + out[1] * r,
  ];
  const points: Point[] = [];
  const walls = order.map((from, k) => {
    const to = order[(k + 1) % order.length];
    const [s0, s1] = [from.end.s + from.fillet, to.start.s - to.fillet];
    const span = wrap(s1 - s0);
    const inner = pts
      .map((p, i): [Point, number] => [p, wrap(cum[i] - s0)])
      .filter(([, d]) => d > 0 && d < span)
      .sort((p, q) => p[1] - q[1])
      .map(([p]) => p);
    const [leaving, entering] = [
      bend(from.end, from.out, from.fillet),
      bend(to.start, to.out, to.fillet),
    ];
    points.push(
      from.pipe(from.end),
      leaving,
      ...quad(leaving, from.end.at, pointAt(s0)),
      ...inner,
      pointAt(s1),
      ...quad(pointAt(s1), to.start.at, entering),
      to.pipe(to.start),
    );
    const leave =
      `M${xy(from.pipe(from.end))}L${xy(leaving)}` +
      `Q${xy(from.end.at)} ${xy(pointAt(s0))}`;
    const around = inner.map((p) => `L${xy(p)}`).join("");
    const enter =
      `L${xy(pointAt(s1))}Q${xy(to.start.at)} ${xy(entering)}` +
      `L${xy(to.pipe(to.start))}`;
    return leave + around + enter;
  });
  return {
    walls: walls.join(""),
    outline: `${walls.map((w, i) => (i === 0 ? w : `L${w.slice(1)}`)).join("")}Z`,
    ports: cuts.map((c) => c.port),
    points,
  };
};

/**
 * reachTo returns how far past the closed outline pts the walls of an opening run to
 * meet a line at `at` along its axis, such as the wall of a jacket around the outline.
 */
export const reachTo = (pts: Point[], opening: Opening, at: number): number => {
  const [port] = open(pts, [{ ...opening, reach: 0 }]).ports;
  const [dx, dy] = OUT[opening.side];
  return (dx + dy) * (at - (dx === 0 ? port[1] : port[0]));
};

/**
 * cut keeps the part of the closed outline pts on one side of the line across it at
 * `at` along axis: at or past it when side is 1, and at or before it when side is -1.
 */
export const cut = (
  pts: Point[],
  axis: direction.Direction,
  at: number,
  side: 1 | -1 = 1,
): Point[] => {
  const k = axis === "x" ? 0 : 1;
  const keeps = (p: Point): boolean => side * (p[k] - at) >= 0;
  return pts.flatMap((p, i): Point[] => {
    const q = pts[(i + 1) % pts.length];
    const out: Point[] = keeps(p) ? [p] : [];
    if (keeps(p) !== keeps(q)) {
      const t = (at - p[k]) / (q[k] - p[k]);
      out.push(
        axis === "x" ? [at, p[1] + (q[1] - p[1]) * t] : [p[0] + (q[0] - p[0]) * t, at],
      );
    }
    return out;
  });
};

/** surfaceOf is the height of the surface of a liquid that fills the share level of a
 * body from y0 to y1. */
export const surfaceOf = (y0: number, y1: number, level: number): number =>
  y1 - level * (y1 - y0);

/** chord is the line across the closed outline pts at y. */
export const chord = (pts: Point[], y: number): string => {
  const xs = pts.flatMap((p, i) => {
    const q = pts[(i + 1) % pts.length];
    if (p[1] >= y === q[1] >= y) return [];
    return [p[0] + ((q[0] - p[0]) * (y - p[1])) / (q[1] - p[1])];
  });
  return `M${round(Math.min(...xs))} ${round(y)}H${round(Math.max(...xs))}`;
};

/** Steel paints a solid part: its fill, its edge, and the line on its lit edge. */
export interface Steel {
  fill: string;
  edge: string;
  lit?: string;
}

/** STEEL paints a part in front, in the grays that a vessel's supports take. */
export const STEEL: Required<Steel> = {
  fill: "var(--pluto-gray-l4)",
  edge: "var(--pluto-gray-l6)",
  lit: "var(--pluto-gray-l8)",
};

/** BACK paints steel behind the front face, such as a cabinet's mounting plate. */
export const BACK: Steel = {
  fill: "var(--pluto-gray-l2)",
  edge: "var(--pluto-gray-l4)",
};

/** Shape is the outline of a solid part, and the line along its lit edge. */
export interface Shape {
  d: string;
  lit?: string;
}

/** plate is a rectangle with its top left at (x, y) and corners of radius r, whose lit
 * edge is its top. */
export const plate = (
  x: number,
  y: number,
  w: number,
  h: number,
  r: number = 1,
): Shape => ({
  d: rect(x, y, w, h, r),
  lit: `M${round(x + 1.2)} ${round(y + 0.6)}H${round(x + w - 1.2)}`,
});

/** member is a straight bar of width w from one point to another, lit on its upper
 * left edge. */
export const member = (
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  w: number,
): Shape => {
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
export const paint = (look: Steel, ...shapes: Shape[]): string => {
  const d = shapes.map((s) => s.d).join("");
  const filled =
    `<path d="${d}" fill="${look.fill}" stroke="${look.edge}" stroke-width="1" ` +
    `stroke-linejoin="round" />`;
  const lit = shapes.flatMap((s) => (s.lit == null ? [] : [s.lit])).join("");
  if (look.lit == null || lit === "") return filled;
  return filled + stroke(lit, look.lit, 1);
};

export const front = (...shapes: Shape[]): string => paint(STEEL, ...shapes);

/**
 * display draws the bars of a display along d, w wide: a quiet track, and the bar that
 * fills along it with the value a part reads, marked with the class reading.
 */
export const display = (d: string, w: number, reading: string): string =>
  stroke(d, QUIET, w) + stroke(d, COLOR, w, { className: reading });

/** housing draws the round housing of a transmitter's head at (x, y), with its
 * display, whose bar the class reading marks. */
export const housing = (x: number, y: number, reading: string): string => {
  const at = `cx="${round(x)}" cy="${round(y)}"`;
  const rim = `M${round(x - 5.2)} ${round(y - 5)}A7.5 7.5 0 0 1 ${round(x + 5.2)} ${round(y - 5)}`;
  const bar = display(`M${round(x - 2.4)} ${round(y)}H${round(x + 2.4)}`, 1.4, reading);
  return (
    `<circle ${at} r="7.5" fill="${STEEL.fill}" stroke="${STEEL.edge}" ` +
    `stroke-width="1" stroke-linejoin="round" />${stroke(rim, STEEL.lit, 1)}` +
    `<circle ${at} r="4.8" fill="${GROUND}" stroke="none" />${bar}`
  );
};

/** HEAD is how far a transmitter's head reaches above the top of its neck. */
export const HEAD = 19.5;

/**
 * head draws a transmitter's head on a neck from (x, y) up: the round housing that
 * flowmeters and sensors take. The housing covers the lit edge of the neck.
 */
export const head = (x: number, y: number, reading: string): string =>
  paint(STEEL, { d: plate(x - 2.5, y - 4.6, 5, 5, 0.5).d }) +
  housing(x, y - 11.5, reading);

/** Box bounds a drawing and half its strokes. */
export interface Box {
  x0: number;
  x1: number;
  y0: number;
  y1: number;
}

/** union is the box around two boxes. */
export const union = (a: Box, b: Box): Box => ({
  x0: Math.min(a.x0, b.x0),
  x1: Math.max(a.x1, b.x1),
  y0: Math.min(a.y0, b.y0),
  y1: Math.max(a.y1, b.y1),
});

/** Handle places where a line meets a body, and the side the line leaves from. */
export type Handle = [key: string, side: location.Outer, at: Point];

/** Sketch is a body drawn in pixels, around the point where it meets its line or its
 * base. */
export interface Sketch extends Box, Pick<Custom.BuiltinParams, "padding"> {
  shapes: string;
  /** handles place where lines meet a body that is not a line part. */
  handles?: Handle[];
}

/** MARGIN is the room around a drawing for half its widest stroke. */
const MARGIN = 1;

/** create sketches the shapes in their bounds, with room around them for strokes. */
export const create = (
  shapes: string,
  [x0, y0, x1, y1]: [number, number, number, number],
  handles: Handle[],
): Sketch => ({
  shapes,
  x0: x0 - MARGIN,
  y0: y0 - MARGIN,
  x1: x1 + MARGIN,
  y1: y1 + MARGIN,
  handles,
});

/** Port places a handle of a body on a line on one side of its drawing. */
export type Port = [key: string, side: location.Outer];

/** Layout is a sketch laid out in its box: the markup of its drawing, the size of the
 * drawing, and its handles. */
export interface Layout
  extends dimensions.Dimensions, Pick<Custom.BuiltinParams, "padding"> {
  svg: string;
  handles: schematic.symbol.Handle[];
}

/** svgOf returns the markup of a drawing in box, with its shapes drawn at scale times
 * their size. */
export const svgOf = (
  { x0, x1, y0, y1 }: Box,
  shapes: string,
  scale: number = 1,
): string => {
  const scaled = scale === 1 ? "" : ` scale(${round(scale * 1e4) / 1e4})`;
  return (
    `<svg xmlns="http://www.w3.org/2000/svg" ` +
    `viewBox="0 0 ${round(x1 - x0)} ${round(y1 - y0)}">` +
    `<g transform="translate(${round(-x0)} ${round(-y0)})${scaled}">${shapes}</g></svg>`
  );
};

/** shareOf returns a point in box as a share of the size of the box from its top
 * left. */
export const shareOf = ({ x0, x1, y0, y1 }: Box, [x, y]: Point): spatial.XY => ({
  x: round(((x - x0) / (x1 - x0)) * 1e6) / 1e6,
  y: round(((y - y0) / (y1 - y0)) * 1e6) / 1e6,
});

/** layout lays out a sketch that keeps one size in its own box, with a handle at each
 * point that the sketch places one. */
export const layout = ({
  shapes,
  x0,
  x1,
  y0,
  y1,
  handles = [],
  padding,
}: Sketch): Layout => {
  const [w, h] = [round(x1 - x0), round(y1 - y0)];
  const box: Box = { x0, x1: x0 + w, y0, y1: y0 + h };
  return {
    padding,
    svg: svgOf(box, shapes),
    width: w,
    height: h,
    handles: handles.map(([key, side, at]) => ({
      key,
      position: shareOf(box, at),
      orientation: side,
    })),
  };
};

/** snap rounds the box and the handles of a sketch alike, so a handle on the edge of
 * the box stays on it. */
export const snap = ({ x0, x1, y0, y1, handles, ...rest }: Sketch): Sketch => ({
  ...rest,
  x0: round(x0),
  x1: round(x1),
  y0: round(y0),
  y1: round(y1),
  handles: handles?.map(([key, side, [x, y]]) => [key, side, [round(x), round(y)]]),
});

/** POSITIONS place the handles of a body on a line, on the sides of its box. */
const POSITIONS: Record<location.Outer, { x: number; y: number }> = {
  left: { x: 0, y: 0.5 },
  right: { x: 1, y: 0.5 },
  top: { x: 0.5, y: 0 },
  bottom: { x: 0.5, y: 1 },
};

/** paddingOf returns the extra space that centers a body on its pipe. */
export const paddingOf = (
  { x0, x1, y0, y1 }: Box,
  k: number = 1,
): Layout["padding"] => {
  const x = round(k * (x1 + x0));
  const y = round(k * (y1 + y0));
  if (x === 0 && y === 0) return undefined;
  return {
    left: Math.max(0, x),
    right: Math.max(0, -x),
    top: Math.max(0, y),
    bottom: Math.max(0, -y),
  };
};

/**
 * layoutOnLine lays out a sketch of a body on a line in a box centered on the point
 * where its pipe meets it, margin past its farthest shape, so the pipe runs under the
 * body to its center. Its handles sit on the sides that ports name.
 */
export const layoutOnLine = (
  { shapes, x0, x1, y0, y1, padding }: Sketch,
  ports: readonly Port[],
  margin: number = 0,
): Layout => {
  const X = Math.max(-x0, x1) + margin;
  const Y = Math.max(-y0, y1) + margin;
  return {
    svg: svgOf({ x0: -X, x1: X, y0: -Y, y1: Y }, shapes),
    width: 2 * X,
    height: 2 * Y,
    padding: padding ?? paddingOf({ x0, x1, y0, y1 }),
    handles: ports.map(([key, side]) => ({
      key,
      position: POSITIONS[side],
      orientation: side,
    })),
  };
};

// A sketch is in pixels, so it undoes the scale that built-in drawings take.
const PIXELS = 1 / Primitive.BASE_SCALE;

/** BuiltinParams are the params of a built-in drawn from a sketch, past its markup and
 * its handles. */
export interface BuiltinParams extends Omit<
  Custom.BuiltinParams,
  "svg" | "handles" | "scale"
> {}

/** createBuiltin returns the spec of a built-in drawn from a sketch laid out in its
 * box, at one pixel to each unit of the sketch. */
export const createBuiltin = (
  { svg, handles, padding }: Layout,
  params: BuiltinParams,
): schematic.symbol.Spec =>
  Custom.createBuiltin({ svg, handles, padding, scale: PIXELS, ...params });

/** clearance is the smallest scale at which attached pipes clear one another. */
export const clearance = (
  handles: Handle[],
  widths: (number | undefined)[],
  scale: number,
): number => {
  for (const [i, [, side, a]] of handles.entries()) {
    const w = widths[i];
    if (w == null) continue;
    for (let j = 0; j < i; j++) {
      const v = widths[j];
      if (v == null) continue;
      const [, other, b] = handles[j];
      const dx = Math.abs(a[0] - b[0]);
      const dy = Math.abs(a[1] - b[1]);
      const horizontal = OUT[side][0] !== 0;
      if (side === other) {
        const span = horizontal ? dy : dx;
        if (span > 0) scale = Math.max(scale, ((w + v) / 2 + WALL) / span);
      } else if (horizontal !== (OUT[other][0] !== 0) && dx > 0 && dy > 0) {
        // Perpendicular ends clear if either axis leaves room for the other pipe.
        const [x, y] = horizontal ? [v, w] : [w, v];
        scale = Math.max(scale, Math.min((x / 2 + WALL) / dx, (y / 2 + WALL) / dy));
      }
    }
  }
  return scale;
};

/** expand enlarges the artwork around its saved frame. Strokes keep their widths. */
export const expand = (e: Sketch, factor: number): Sketch & { handles: Handle[] } => ({
  shapes: group(` transform="scale(${factor})"`, e.shapes),
  x0: e.x0 * factor,
  y0: e.y0 * factor,
  x1: e.x1 * factor,
  y1: e.y1 * factor,
  padding:
    e.padding == null
      ? undefined
      : {
          top: e.padding.top * factor,
          right: e.padding.right * factor,
          bottom: e.padding.bottom * factor,
          left: e.padding.left * factor,
        },
  handles: (e.handles ?? []).map(([key, side, [x, y]]) => [
    key,
    side,
    [x * factor, y * factor],
  ]),
});

/** Width is the local outside width for a port. Unconnected ports keep their
 * original drawing size. */
export type Width = (key: string, fallback?: number) => number;

/** natural draws every port at its original size. */
export const natural: Width = (_, fallback = Tube.DEFAULT_WIDTH) => fallback;

/** sized keeps the original frame while fitting each opening to its own pipe. */
export const sized = (
  draw: (width: Width, px: number, tubes?: Custom.Tubes) => Sketch,
  build: (layout: Layout) => schematic.symbol.Spec,
  frame?: Custom.Frame,
): Custom.Sized => {
  const initial = draw(natural, 1);
  const base = build(layout(initial));
  const handles = initial.handles ?? [];
  const cached = Custom.createSpecCache();
  return {
    spec: base,
    frame: frame ?? {
      dimensions: {
        width: round(initial.x1 - initial.x0),
        height: round(initial.y1 - initial.y0),
      },
    },
    draw: (tubes, scale) => {
      if (tubes == null || tubes.size === 0) return base;
      const px = Primitive.resolveScale(scale);
      const widths = handles.map(([key]) => tubes.get(key));
      const id = `${px}:${widths.join(",")}`;
      return cached(id, () => {
        const factor = clearance(handles, widths, px);
        const sketch = draw(
          (key, fallback) => {
            const width = tubes.get(key);
            // The wall stroke stays constant on screen. Scale the distance between
            // wall centers, then restore the stroke that open subtracts.
            return width == null
              ? natural(key, fallback)
              : (width - WALL) / factor + WALL;
          },
          factor,
          tubes,
        );
        const artwork = factor === px ? sketch : expand(sketch, factor / px);
        return build(layout(artwork));
      });
    },
  };
};

/** fit keeps the cut in the body at its original width so a curved wall does not
 * move the port. A different pipe width tapers through the last half of the neck. */
export const fit = (
  portSize: number,
  size: number,
  fillet = FILLET,
): Pick<Opening, "size" | "fillet" | "portSize" | "reach"> =>
  portSize === size
    ? { size, fillet }
    : { size, portSize, fillet: fillet / 2, reach: fillet };

/** taper joins a constant-width stroke inside a drawing to a pipe at the port, TAPER
 * long.
 * Overlap both ends by a pixel and the bore by one more to hide the join. */
export const taper = (
  at: Point,
  side: location.Outer,
  bore: number,
  width: number,
  px: number,
): { outer: string; inner: string } => {
  const [dx, dy] = OUT[side];
  const path = (inset: number): string => {
    const a = (bore / 2 - inset) / px;
    const b = (width / 2 - inset) / px;
    const start = -TAPER - (inset === 0 ? 1 : 2) / px;
    const pt = (u: number, v: number): string =>
      xy([at[0] + dx * v + Math.abs(dy) * u, at[1] + dy * v + Math.abs(dx) * u]);
    return (
      `M${pt(-a, start)}L${pt(a, start)}L${pt(a, -TAPER)}L${pt(b, 0)}` +
      `L${pt(b, 1 / px)}L${pt(-b, 1 / px)}L${pt(-b, 0)}L${pt(-a, -TAPER)}Z`
    );
  };
  return { outer: path(0), inner: path(WALL) };
};
