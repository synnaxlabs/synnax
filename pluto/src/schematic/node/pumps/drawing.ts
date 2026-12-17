// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { location } from "@synnaxlabs/x";

import { Flow } from "@/schematic/flow";
import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";
import { Tube } from "@/schematic/tube";

type Point = Sketch.Point;

const TAU = 2 * Math.PI;
/** FILLET is the radius where a pipe wall turns into a casing wall. */
const FILLET = 3;
const { WALL } = Tube;
/** SIZE is how much larger than its lines a pump draws, so it reads as a machine. */
const SIZE = 1.1;
/** UNIT is the size of one pixel of a pump's geometry in the units of its drawing.
 * Built-in drawings show at BASE_SCALE of their units. */
const UNIT = SIZE / Primitive.BASE_SCALE;
/** VOLUTE is how far above the suction axis a volute's discharge axis runs. */
const VOLUTE = 18;
/** CASE is the radius of a round casing. */
const CASE = 17;
/**
 * LAP is how far a pump's walls and casing run on past each port, in pixels on the
 * screen at any width and scale. A pipe ends half a pixel out of the port, so the pump
 * draws over the end of its pipe with no seam.
 */
const LAP = 1;
/** CASING_FILL is how strong a running pump's casing fills: 1.35 times the tint of a
 * liquid's bore, so a driven part stands out from the line it sits on. */
const CASING_FILL = 0.4;
/** LIQUID_FILL is how strong a liquid ring fills, the tint of a liquid's bore. */
const LIQUID_FILL = 0.3;
/** KEPT is how many drawings each pump keeps. */
const KEPT = 32;
/** TOLERANCE is how far a drawn outline may stray from its geometry. */
const TOLERANCE = 0.02;
/** TIE is how much farther from a line one point must be than another to win over it.
 * Two points of an arc can lie the same distance from a line, and the last bit of a
 * sine or a cosine, which differs from one host to the next, must not choose. */
const TIE = 1e-9;
const CASING = "pluto-pump__casing";
const ROTOR = "pluto-pump__rotor";
const WALL_CLASS = "pluto-pump__wall";

const { round: n } = Sketch;
const wrap = (a: number): number => a - TAU * Math.round(a / TAU);
const dist = (a: Point, b: Point): number => Math.hypot(a[0] - b[0], a[1] - b[1]);

const sweep = (c: Point, r: number, a0: number, a1: number, count = 24): Point[] =>
  Array.from({ length: count }, (_, i) => {
    const a = a0 + ((a1 - a0) * i) / (count - 1);
    return [c[0] + r * Math.cos(a), c[1] + r * Math.sin(a)];
  });

// offLine is how far p lies from the line through a and b.
const offLine = (p: Point, a: Point, b: Point): number => {
  const l = dist(a, b);
  if (l === 0) return dist(p, a);
  return Math.abs((b[0] - a[0]) * (a[1] - p[1]) - (a[0] - p[0]) * (b[1] - a[1])) / l;
};

// simplify drops the points of a dense polyline that lie within TOLERANCE of the line
// through the points kept around them.
const simplify = (pts: Point[]): Point[] => {
  if (pts.length < 3) return pts;
  const keep = new Set([0, pts.length - 1]);
  const spans: Array<[number, number]> = [[0, pts.length - 1]];
  for (let span = spans.pop(); span != null; span = spans.pop()) {
    const [i, j] = span;
    let [far, at] = [0, -1];
    for (let k = i + 1; k < j; k++) {
      const d = offLine(pts[k], pts[i], pts[j]);
      if (d > far + TIE) [far, at] = [d, k];
    }
    if (at < 0 || far <= TOLERANCE) continue;
    keep.add(at);
    spans.push([i, at], [at, j]);
  }
  return pts.filter((_, k) => keep.has(k));
};

const path = (pts: Point[]): string =>
  simplify(pts)
    .map(([x, y], i) => `${i === 0 ? "M" : "L"}${n(x)} ${n(y)}`)
    .join("");

// The board draws a pump's moving parts at SIZE, so their strokes are SIZE as wide.
const width = (w: number): number => n(w * SIZE);

const stroke = (d: string, w: number, extra = ""): string =>
  `<path d="${d}" fill="none" stroke-width="${w}" stroke-linejoin="round" ` +
  `stroke-linecap="round"${extra} />`;

const ring = (r: number, w: number): string =>
  `<circle r="${n(r)}" fill="none" stroke-width="${width(w)}" />`;

// hub is a dot of radius r. Strokes keep their width at any size, so a dot is the
// round cap of a line too short to see.
const hub = (r: number, cy = 0): string =>
  `<path d="M0 ${n(cy)}h0.01" fill="none" stroke-width="${width(2 * r)}" ` +
  `stroke-linecap="round" />`;

const nearest =
  (pts: Point[]) =>
  (q: Point): { d: number; p: Point; i: number } => {
    let best = { d: Infinity, p: pts[0], i: 0 };
    for (const [i, p] of pts.entries()) {
      const d = dist(p, q);
      if (d < best.d) best = { d, p, i };
    }
    return best;
  };

const smooth = (a: number, b: number, x: number): number => {
  const t = Math.min(1, Math.max(0, (x - a) / (b - a)));
  return t * t * (3 - 2 * t);
};

interface Fillet {
  pts: Point[];
  /** i is the index in the casing outline where the fillet meets it. */
  i: number;
}

/** fillet joins a straight pipe wall at height wy to the casing outline pts, on side sx
 * (-1 for suction, 1 for discharge). */
const fillet = (wy: number, sx: number, pts: Point[], port: number): Fillet => {
  const near = nearest(pts);
  const oy = Math.sign(wy);
  const fy = wy + oy * FILLET;
  const side = pts.filter(([x]) => Math.sign(x) === sx);
  const cross = side.reduce((a, b) =>
    Math.abs(b[1] - fy) < Math.abs(a[1] - fy) ? b : a,
  );
  let [lo, hi] = [cross[0] + sx * 4 * FILLET, cross[0]];
  for (let k = 0; k < 40; k++) {
    const mid = (lo + hi) / 2;
    if (near([mid, fy]).d > FILLET) lo = mid;
    else hi = mid;
  }
  const f: Point = [lo, fy];
  const { p: t, i } = near(f);
  const a0 = Math.atan2(-oy, 0);
  const a1 = a0 + wrap(Math.atan2(t[1] - fy, t[0] - lo) - a0);
  const arc = sweep(f, FILLET, a0, a1, 9);
  // Flatten the fillet as the pipe widens. Once it clears the casing, flare out
  // smoothly instead of pinching back in before the pipe.
  if (port > Math.abs(wy)) {
    const edge = arc[arc.length - 1][1];
    const flare = oy * port - edge;
    arc.forEach((p, k) => {
      const t =
        oy * flare > 0 ? smooth(arc.length - 1, 0, k) : (p[1] - edge) / (wy - edge);
      p[1] = edge + t * flare;
    });
  }
  return { pts: arc, i };
};

/** circle is a dense closed outline of a circle, clockwise on screen. */
const circle = (c: Point, r: number): Point[] =>
  sweep(c, r, -Math.PI, Math.PI, 721).slice(0, -1);

const toward = (a: Point, b: Point, d: number): Point => {
  const l = dist(a, b);
  return [a[0] + ((b[0] - a[0]) * d) / l, a[1] + ((b[1] - a[1]) * d) / l];
};

/** polygon is a dense closed outline through corners, clockwise, each rounded by r. */
const polygon = (corners: Point[], r: number): Point[] => {
  const out: Point[] = [];
  const count = corners.length;
  for (let i = 0; i < count; i++) {
    const [p, c, q] = [
      corners[(i + count - 1) % count],
      corners[i],
      corners[(i + 1) % count],
    ];
    const [a, b] = [toward(c, p, r), toward(c, q, r)];
    for (let k = 0; k <= 12; k++) {
      const t = k / 12;
      const at = (j: 0 | 1): number =>
        (1 - t) ** 2 * a[j] + 2 * (1 - t) * t * c[j] + t * t * b[j];
      out.push([at(0), at(1)]);
    }
    const e = toward(q, c, r);
    const m = Math.ceil(dist(b, e) / 0.4);
    for (let k = 1; k < m; k++)
      out.push([b[0] + ((e[0] - b[0]) * k) / m, b[1] + ((e[1] - b[1]) * k) / m]);
  }
  return out;
};

/** box is a dense closed outline of a rectangle with corners rounded by r. */
const box = (x0: number, y0: number, w: number, h: number, r: number): Point[] =>
  polygon(
    [
      [x0, y0],
      [x0 + w, y0],
      [x0 + w, y0 + h],
      [x0, y0 + h],
    ],
    r,
  );

interface Widths {
  left: number;
  right: number;
  bottom: number;
}

/** The casing holds the narrower half widths. Each wall widens to the attached pipe
 * before overlapping it by lap. */
interface Mouths extends Widths {
  pipe: Widths;
  lap: number;
}

/**
 * wall is one wall of a casing: the suction pipe wall at height wl, a fillet, the
 * casing outline on that side, a fillet, and the discharge pipe wall at height wr. poly
 * is a dense closed outline, clockwise, that each angle from its center crosses once.
 */
const wall = (poly: Point[], wl: number, wr: number, pipe: Widths): Point[] => {
  const mean = (j: 0 | 1): number => poly.reduce((a, q) => a + q[j], 0) / poly.length;
  const c: Point = [mean(0), mean(1)];
  const far = Math.sign(wl) * (Math.PI / 2) + Math.PI;
  let [start, best] = [0, Infinity];
  for (const [k, q] of poly.entries()) {
    const d = Math.abs(wrap(Math.atan2(q[1] - c[1], q[0] - c[0]) - far));
    if (d < best) [best, start] = [d, k];
  }
  const loop = [...poly.slice(start), ...poly.slice(0, start)];
  const a = fillet(wl, -1, loop, pipe.left);
  const b = fillet(wr, 1, loop, pipe.right);
  let arc = loop.slice(Math.min(a.i, b.i), Math.max(a.i, b.i) + 1);
  if (
    dist(arc[0], a.pts[a.pts.length - 1]) >
    dist(arc[arc.length - 1], a.pts[a.pts.length - 1])
  )
    arc = arc.reverse();
  return [...a.pts, ...arc, ...[...b.pts].reverse()];
};

/** Shell is a casing: the strokes of its walls, the outline the medium fills, and
 * where the pipe meets its walls on its axis. */
interface Shell {
  walls: Point[][];
  outline: Point[];
  ports: Pick<Pump["ports"], "left" | "right">;
}

/** shell is a casing on the axis, with the top wall on above and the bottom wall on
 * below. Both walls start and end where the pipes meet the casing, and run on past. */
const shell = (m: Mouths, above: Point[], below = above): Shell => {
  const [top, bottom] = [
    wall(above, -m.left, -m.right, m.pipe),
    wall(below, m.left, m.right, m.pipe),
  ];
  const last = (w: Point[]): Point => w[w.length - 1];
  const x0 = Math.min(top[0][0], bottom[0][0]);
  const x1 = Math.max(last(top)[0], last(bottom)[0]);
  for (const w of [top, bottom]) {
    w.unshift([x0 - m.lap, w[0][1]]);
    w.push([x1 + m.lap, last(w)[1]]);
  }
  return {
    walls: [top, bottom],
    outline: [...top, ...[...bottom].reverse()],
    ports: { left: [x0, 0], right: [x1, 0] },
  };
};

/** casing paints the inside of a shell with the ground, then the medium while the pump
 * runs, and strokes its walls. */
const casing = ({ walls, outline }: Pick<Shell, "walls" | "outline">): string => {
  const d = `${path(outline)}Z`;
  return (
    `<path d="${d}" fill="${Sketch.GROUND}" stroke="none" />` +
    `<path class="${CASING}" d="${d}" fill-opacity="${CASING_FILL}" ` +
    `stroke="none" />${walls
      .map((w) => stroke(path(w), WALL, ` class="${WALL_CLASS}"`))
      .join("")}`
  );
};

/** clip trims the segment from a to b to where each bound is zero or more. */
const clip = (a: Point, b: Point, bounds: Array<(p: Point) => number>): string => {
  let [t0, t1] = [0, 1];
  for (const g of bounds) {
    const [ga, gb] = [g(a), g(b)];
    if (ga < 0 && gb < 0) return "";
    if (ga < 0) t0 = Math.max(t0, ga / (ga - gb));
    else if (gb < 0) t1 = Math.min(t1, ga / (ga - gb));
  }
  if (t1 <= t0) return "";
  const at = (t: number): string =>
    `${n(a[0] + (b[0] - a[0]) * t)} ${n(a[1] + (b[1] - a[1]) * t)}`;
  return `M${at(t0)}L${at(t1)}`;
};

/** Pump is the geometry of a kind of pump, in pixels, with the suction axis on y = 0
 * and the center of the old symbol at the origin. */
interface Pump {
  markup: string;
  motion: {
    attribute: "transform" | "d" | "stroke-dashoffset";
    value: (turns: number) => string;
  };
  /** ports are where a pipe meets the pump on each side. */
  ports: Record<location.Outer, Point>;
  /** points are the points the drawing must hold. */
  points: Point[];
  /** pivot is the center that a rotor turns about, for a rotor that turns. */
  pivot?: Point;
  /** jet is true for a pump whose moving part is a jet, which shows only while the
   * pump runs. */
  jet?: boolean;
}

const SPIN: Pump["motion"] = {
  attribute: "transform",
  value: (t) => `rotate(${n(t * 360)})`,
};

/** Kind draws a kind of pump whose ports open to its mouths. */
interface Kind {
  draw: (m: Mouths) => Pump;
  /** room is the most half width of a mouth that the casing fits. */
  room: number;
  /** rotor names the part that moves. */
  rotor: string;
  /** stub is true for a kind whose bottom port opens into its casing. */
  stub?: boolean;
}

/** impeller draws six backward curved vanes around a hub. */
const impeller = (r: number): string => {
  const rh = r * 0.3;
  const rm = (rh + r) * 0.52;
  const vanes = Array.from({ length: 6 }, (_, k) => {
    const a = (k * TAU) / 6;
    const [b, m] = [a - 0.8, a - 0.22];
    return (
      `M${n(rh * Math.cos(a))} ${n(rh * Math.sin(a))}` +
      `Q${n(rm * Math.cos(m))} ${n(rm * Math.sin(m))} ${n(r * Math.cos(b))} ${n(r * Math.sin(b))}`
    );
  }).join("");
  return stroke(vanes, width(1.5)) + ring(rh, 1.5) + hub(1.3);
};

/**
 * centrifugal draws the casing as the pipe, curled: a spiral that widens from the
 * cutwater around the impeller and leaves at a tangent, VOLUTE above suction. The
 * impeller sits in the middle of the casing, not on the spiral's center, so the gap
 * around it looks even.
 */
const centrifugal = (m: Mouths): Pump => {
  const [r0, r1] = [VOLUTE - m.right, VOLUTE + m.right];
  const spiral = Array.from({ length: 721 }, (_, k): Point => {
    const t = (k / 720) * TAU;
    const r = r0 + ((r1 - r0) * t) / TAU;
    return [r * Math.sin(t), -r * Math.cos(t)];
  });
  const [low, high] = [
    fillet(m.left, -1, spiral, m.pipe.left),
    fillet(-m.left, -1, spiral, m.pipe.left),
  ];
  const mouth = Math.max(...[...low.pts, ...high.pts].map(([x]) => -x));
  const x = r1 * 0.95;
  const [inlet, outlet] = [-mouth - m.lap, x + m.lap];
  const discharge = (sign: number): Point[] => {
    const y = -VOLUTE + sign * m.pipe.right;
    const end: Point = [outlet, y];
    return m.pipe.right === m.right
      ? [end]
      : [end, [x, y], [x - 2 * FILLET, -VOLUTE + sign * m.right]];
  };
  const first: Point[] = [
    ...discharge(1),
    ...spiral.slice(0, low.i + 1),
    ...[...low.pts].reverse(),
    [inlet, low.pts[0][1]],
  ];
  const second: Point[] = [
    [inlet, high.pts[0][1]],
    ...high.pts,
    ...spiral.slice(high.i),
    ...discharge(-1).reverse(),
  ];
  const pivot: Point = [-0.38 * m.right, 0.49 * m.right];
  const outline = [...first, ...second];
  return {
    markup:
      `${casing({
        walls: [first, second],
        outline,
      })}<g class="${ROTOR}" transform="translate(${n(pivot[0])} ${n(pivot[1])})">` +
      `${impeller(r0 - 2.75)}</g>`,
    ports: {
      left: [-mouth, 0],
      right: [x, -VOLUTE],
      top: [0, -r1],
      bottom: [0, VOLUTE],
    },
    points: outline,
    motion: SPIN,
    pivot,
  };
};

const round = (m: Mouths): Shell => shell(m, circle([0, 0], CASE));

/** onRound places the top and bottom ports of a round casing. */
const onRound = (sh: Shell): Pump["ports"] => ({
  ...sh.ports,
  top: [0, -CASE],
  bottom: [0, CASE],
});

/** turbo draws a turbomolecular pump from its inlet: a ring of slanted blades. */
const turbo = (m: Mouths): Pump => {
  const sh = round(m);
  const blades = Array.from({ length: 14 }, (_, k) => {
    const t = (k * TAU) / 14;
    return (
      `M${n(5.2 * Math.cos(t))} ${n(5.2 * Math.sin(t))}` +
      `L${n(13.6 * Math.cos(t + 0.42))} ${n(13.6 * Math.sin(t + 0.42))}`
    );
  }).join("");
  return {
    markup: `${casing(
      sh,
    )}<g class="${ROTOR}">${stroke(blades, width(1.3))}${ring(4.2, 1.4)}${hub(1.3)}</g>`,
    ports: onRound(sh),
    points: sh.outline,
    motion: SPIN,
    pivot: [0, 0],
  };
};

/** vanes is the path of the vanes of a rotary vane pump. */
const vanes = (e: number, ri: number, rr: number, count: number, turns = 0): string => {
  let d = "";
  for (let k = 0; k < count; k++) {
    const t = (k / count + turns) * TAU;
    const [ux, uy] = [Math.cos(t), Math.sin(t)];
    const cu = e * uy;
    const reach = -cu + Math.sqrt(cu * cu - (e * e - ri * ri));
    const [a0, a1] = [rr - 2, reach - 0.9];
    d += `M${n(a0 * ux)} ${n(e + a0 * uy)}L${n(a1 * ux)} ${n(e + a1 * uy)}`;
  }
  return d;
};

/** vane draws a rotor set low in a round casing, which leaves a crescent above it, and
 * the vanes that slide out of the rotor to the wall. */
const vane = (m: Mouths): Pump => {
  const sh = round(m);
  const ri = CASE - WALL / 2 - 0.4;
  const e = 6;
  const rr = ri - e - 0.5;
  return {
    motion: { attribute: "d", value: (t) => vanes(e, ri, rr, 6, t) },
    markup:
      `${casing(sh)}<g class="${ROTOR}">${stroke(vanes(e, ri, rr, 6), width(1.6))}` +
      `<circle cy="${e}" r="${n(rr)}" fill="${Sketch.GROUND}" ` +
      `stroke-width="${width(1.4)}" />` +
      `${hub(1.3, e)}</g>`,
    ports: onRound(sh),
    points: sh.outline,
  };
};

/** liquidRing draws an impeller set low in a ring of liquid that lines the casing. */
const liquidRing = (m: Mouths): Pump => {
  const sh = round(m);
  const ri = CASE - WALL / SIZE / 2;
  const surface = ri - 4.5;
  const liquid =
    `M${n(-ri)} 0A${n(ri)} ${n(ri)} 0 1 0 ${n(ri)} 0A${n(ri)} ${n(ri)} 0 1 0 ${n(-ri)} 0Z` +
    `M${n(-surface)} 0A${n(surface)} ${n(surface)} 0 1 1 ${n(surface)} 0` +
    `A${n(surface)} ${n(surface)} 0 1 1 ${n(-surface)} 0Z`;
  const blades = Array.from({ length: 10 }, (_, k) => {
    const t = (k * TAU) / 10;
    return (
      `M${n(3 * Math.cos(t))} ${n(3 * Math.sin(t))}` +
      `L${n(10.5 * Math.cos(t))} ${n(10.5 * Math.sin(t))}`
    );
  }).join("");
  const pivot: Point = [0, 3];
  return {
    markup:
      `${casing(sh)}<path class="${CASING}" d="${liquid}" fill-rule="evenodd" ` +
      `fill-opacity="${LIQUID_FILL}" stroke="none" />${ring(
        surface,
        1,
      )}<g class="${ROTOR}" transform="translate(0 ${pivot[1]})">` +
      `${stroke(blades, width(1.4))}${ring(3, 1.4)}</g>`,
    ports: onRound(sh),
    points: sh.outline,
    motion: SPIN,
    pivot,
  };
};

/** screw draws two screws in a long casing. */
const screw = (m: Mouths): Pump => {
  const [l, h, p] = [27, 13, 6];
  const sh = shell(m, box(-l, -h, 2 * l, 2 * h, 7));
  const inside = [
    (q: Point): number => q[0] + l - 5,
    (q: Point): number => l - 5 - q[0],
  ];
  const threads = (t: number): string => {
    let result = "";
    for (const [yc, slant] of [
      [-6, 1.8],
      [6, -1.8],
    ])
      for (let x = -l - 2 * p + ((8 * t) % 1) * p; x <= l + 2 * p; x += p)
        result += clip([x - slant, yc - 4.5], [x + slant, yc + 4.5], inside);
    return result;
  };
  return {
    motion: { attribute: "d", value: threads },
    markup:
      `${casing(sh)}<g class="${ROTOR}">${stroke(threads(0), width(1.4))}` +
      `${stroke(`M${-l + 4} -6H${l - 4}M${-l + 4} 6H${l - 4}`, width(1.2))}</g>`,
    ports: { ...sh.ports, top: [0, -h], bottom: [0, h] },
    points: sh.outline,
  };
};

/** cavity draws a progressive cavity pump: a helical rotor in a long casing. */
const cavity = (m: Mouths): Pump => {
  const [l, h, p, a] = [27, 10, 16, 3];
  const sh = shell(m, box(-l, -h, 2 * l, 2 * h, 6));
  const xs = Array.from({ length: 2 * (l - 3) + 1 }, (_, k) => -l + 3 + k);
  const worm = (t: number): string =>
    xs
      .map(
        (x, i) =>
          `${i === 0 ? "M" : "L"}${x} ${n(a * Math.sin(TAU * (x / p - 4 * t)))}`,
      )
      .join("");
  return {
    motion: { attribute: "d", value: worm },
    markup:
      `${casing(
        sh,
      )}<g class="${ROTOR}"><path d="${worm(0)}" fill="none" stroke-width="${width(3.4)}" ` +
      `stroke-linejoin="round" /></g>`,
    ports: { ...sh.ports, top: [0, -h], bottom: [0, h] },
    points: sh.outline,
  };
};

/** chamber is a body on the axis with a part on top, given left to right. */
const chamber = (top: Point[]): Point[] => {
  const [w, h, r] = [17, 9, 4];
  const out: Point[] = [
    ...sweep([-w + r, -h + r], r, Math.PI, 1.5 * Math.PI, 10),
    ...top,
    ...sweep([w - r, -h + r], r, -0.5 * Math.PI, 0, 10),
    ...sweep([w - r, h - r], r, 0, 0.5 * Math.PI, 10),
    ...sweep([-w + r, h - r], r, 0.5 * Math.PI, Math.PI, 10),
  ];
  const dense: Point[] = [];
  for (let i = 0; i < out.length; i++) {
    const [a, b] = [out[i], out[(i + 1) % out.length]];
    const m = Math.max(1, Math.ceil(dist(a, b) / 0.4));
    for (let k = 0; k < m; k++)
      dense.push([a[0] + ((b[0] - a[0]) * k) / m, a[1] + ((b[1] - a[1]) * k) / m]);
  }
  return dense;
};

/** diaphragm draws a body with a dome on top, and the membrane at its base. */
const diaphragm = (m: Mouths): Pump => {
  const dome = sweep([0, -9], 11, Math.PI, TAU, 40).map(([x, y]): Point => [
    x,
    -9 + (y + 9) * (10 / 11),
  ]);
  const sh = shell(m, chamber(dome));
  return {
    motion: {
      attribute: "d",
      value: (t) => `M-10 -9Q0 ${n(-9 - 5.2 * Math.sin(TAU * t))} 10 -9`,
    },
    markup: `${casing(sh)}<g class="${ROTOR}">${stroke("M-10 -9H10", width(1.6))}</g>`,
    ports: { ...sh.ports, top: [0, -19], bottom: [0, 9] },
    points: sh.outline,
  };
};

/** piston draws a body with a cylinder on top, and the piston and its rod in it. */
const piston = (m: Mouths): Pump => {
  const sh = shell(
    m,
    chamber([
      [-7, -9],
      [-7, -25],
      [-5, -27],
      [5, -27],
      [7, -25],
      [7, -9],
    ]),
  );
  const rod = 33;
  return {
    motion: {
      attribute: "transform",
      value: (t) => `translate(0 ${n(3.5 * Math.sin(TAU * t))})`,
    },
    markup:
      `${casing(
        sh,
      )}<g class="${ROTOR}"><rect x="-5.2" y="-19.5" width="10.4" height="5" rx="1" ` +
      `fill="${Sketch.GROUND}" stroke-width="${width(1.4)}" />` +
      `${stroke(`M0 -19.5V${-rod}`, width(1.6))}</g>`,
    ports: { ...sh.ports, top: [0, -rod], bottom: [0, 9] },
    points: [...sh.outline, [0, -rod - 1]],
  };
};

/** EJECTOR is where an ejector's suction stub sits, and how far down it reaches. */
const EJECTOR = { x: -12, reach: 16 };

/**
 * ejector draws a jet pump: the motive pipe runs on as a nozzle into a chamber, which
 * draws the suction stub from below, then a throat and a diffuser. Only the jet moves.
 */
const ejector = (m: Mouths): Pump => {
  const h = (x: number): number =>
    m.left +
    (m.pipe.left - m.left) * smooth(-29, -32, x) +
    (9 - m.left) * smooth(-29, -22, x) -
    (9 - 3.2) * smooth(-2, 6, x) +
    (m.right - 3.2) * smooth(9, 26, x) +
    (m.pipe.right - m.right) * smooth(26, 30, x);
  const xs = Array.from({ length: 125 }, (_, k) => -32 + k * 0.5);
  const [x0, x1] = [xs[0], xs[xs.length - 1]];
  const { x: sx, reach } = EJECTOR;
  const [l, r] = [sx - m.bottom, sx + m.bottom];
  const top: Point[] = [
    [x0 - m.lap, -h(x0)],
    ...xs.map((x): Point => [x, -h(x)]),
    [x1 + m.lap, -h(x1)],
  ];
  const left: Point[] = [
    [x0 - m.lap, h(x0)],
    ...xs.filter((x) => x <= l - FILLET).map((x): Point => [x, h(x)]),
    ...sweep([l - FILLET, 9 + FILLET], FILLET, -Math.PI / 2, 0, 9).slice(1),
    [sx - m.pipe.bottom, reach],
    [sx - m.pipe.bottom, reach + m.lap],
  ];
  const right: Point[] = [
    [sx + m.pipe.bottom, reach + m.lap],
    [sx + m.pipe.bottom, reach],
    ...sweep([r + FILLET, 9 + FILLET], FILLET, Math.PI, 1.5 * Math.PI, 9).slice(0, -1),
    ...xs.filter((x) => x >= r + FILLET).map((x): Point => [x, h(x)]),
    [x1 + m.lap, h(x1)],
  ];
  const outline = [...top, ...[...right].reverse(), ...[...left].reverse()];
  // Strokes keep their width at any size, and so do their dashes.
  const dash = width(3);
  return {
    markup:
      `${
        casing({ walls: [top, left, right], outline }) +
        stroke(`M-29 ${n(-m.left)}L-5 -1.4M-29 ${n(m.left)}L-5 1.4`, width(1.4))
      }<path class="${ROTOR}" d="M-5 0H9" fill="none" stroke-width="${width(1.4)}" ` +
      `stroke-dasharray="${dash} ${dash}" stroke-dashoffset="${width(1)}" />`,
    ports: {
      left: [x0, 0],
      right: [x1, 0],
      top: [sx, -h(sx)],
      bottom: [sx, reach],
    },
    points: outline,
    jet: true,
    motion: {
      attribute: "stroke-dashoffset",
      value: (t) => String(n(width(1) - ((8 * t) % 1) * 2 * dash)),
    },
  };
};

/**
 * axial draws an axial compressor from the side: a casing that narrows toward
 * discharge, a drum, and rows of blades.
 */
const axial = (m: Mouths): Pump => {
  const sh = shell(
    m,
    polygon(
      [
        [-22, -15],
        [22, -8.5],
        [22, 8.5],
        [-22, 15],
      ],
      4,
    ),
  );
  const drum = (x: number): number => 2.4 - (0.8 * (x + 20)) / 40;
  // The passage inside the casing, which the blades stay in.
  const edge = (x: number): number => -13 + ((x + 20.5) * 5.7) / 41;
  const passage = [
    (q: Point): number => q[1] - edge(q[0]),
    (q: Point): number => -edge(q[0]) - q[1],
  ];
  const blades = (t: number): string => {
    let result = "";
    for (const x of [-13, -5, 3, 11])
      for (let y = -24 + ((12 * t) % 1) * 3.2; y <= 24; y += 3.2)
        result += clip([x - 1.1, y - 1], [x + 1.1, y + 1], passage);
    return result;
  };
  const d =
    `M-19 ${n(-drum(-19))}L19 ${n(-drum(19))}Q21 0 19 ${n(drum(19))}` +
    `L-19 ${n(drum(-19))}Q-21 0 -19 ${n(-drum(-19))}Z`;
  return {
    motion: { attribute: "d", value: blades },
    markup:
      // The drum's fills sit between its rotor's two groups, so the running look
      // strokes only the blades and the drum's outline.
      `${casing(sh)}<g class="${ROTOR}">${stroke(blades(0), width(1.2))}</g>` +
      `<path d="${d}" fill="${Sketch.GROUND}" stroke="none" />` +
      `<path class="${CASING}" d="${d}" fill-opacity="${CASING_FILL}" ` +
      `stroke="none" /><g class="${ROTOR}">${stroke(d, width(1.4))}</g>`,
    ports: { ...sh.ports, top: [0, -11.75], bottom: [0, 11.75] },
    points: sh.outline,
  };
};

/** KINDS draw each kind of pump. */
const KINDS = {
  centrifugal: { draw: centrifugal, room: 10, rotor: "Impeller" },
  axial: { draw: axial, room: 5, rotor: "Blades" },
  turbo: { draw: turbo, room: 13, rotor: "Rotor" },
  vane: { draw: vane, room: 13, rotor: "Rotor" },
  liquidRing: { draw: liquidRing, room: 13, rotor: "Impeller" },
  screw: { draw: screw, room: 9.5, rotor: "Screws" },
  cavity: { draw: cavity, room: 6.5, rotor: "Rotor" },
  diaphragm: { draw: diaphragm, room: 5.5, rotor: "Diaphragm" },
  piston: { draw: piston, room: 5.5, rotor: "Piston" },
  ejector: { draw: ejector, room: 6, rotor: "Jet", stub: true },
} as const satisfies Record<string, Kind>;

/** KindName names a kind of pump. */
export type KindName = keyof typeof KINDS;

const ACTIVE = "active";
const NOMINAL = 0.25;

const measured = (spec: schematic.symbol.Spec, value?: number): number => {
  const rate = spec.states.find((s) => s.key === Flow.RATE.key);
  if (rate?.type !== "number" || rate.bounds.upper <= 0) return 0;
  return value == null ? NOMINAL : Flow.speed(value / rate.bounds.upper, NOMINAL);
};

/** Derive the look of a pump driven by its rate alone. Its commands still read the
 * state binding. */
export const displayValues = (
  spec: schematic.symbol.Spec,
  value: ReadonlyMap<string, number>,
): ReadonlyMap<string, number> => {
  const rate = value.get(Flow.RATE.key);
  if (rate == null || value.has(ACTIVE)) return value;
  const moving = measured(spec, rate) !== 0;
  const active = spec.states.find((s) => s.key === ACTIVE);
  if (active?.type === "enumeration" && active.match.type === "within") {
    const { lower, upper } = active.match.bounds;
    return new Map(value).set(ACTIVE, moving ? lower : upper);
  }
  return new Map(value).set(ACTIVE, moving ? 1 : 0);
};

const cycle = ({ attribute, value }: Pump["motion"]): Custom.Cycle => ({
  ease: 0.6,
  speed: (spec, readings) => {
    const active = readings[ACTIVE];
    const rate = readings[Flow.RATE.key];
    if (
      active?.stale ||
      rate?.stale ||
      (rate != null && !Number.isFinite(rate.value)) ||
      (active != null && !Number.isFinite(active.value))
    )
      return undefined;
    if (active != null || rate == null) {
      const state = spec.states.find((s) => s.key === ACTIVE);
      if (state == null || Custom.matched(state, active?.value ?? NaN) !== 1) return 0;
    }
    return measured(spec, rate?.value);
  },
  mount: (drawing) => {
    const rotor = drawing.querySelector(`.${ROTOR}`)!;
    const el = attribute === "d" ? rotor.querySelector("path")! : rotor;
    const own = el.getAttribute(attribute);
    const prefix = attribute === "transform" && own != null ? `${own} ` : "";
    return {
      draw: (t) => el.setAttribute(attribute, prefix + value(t)),
      restore: () => {
        if (own == null) el.removeAttribute(attribute);
        else el.setAttribute(attribute, own);
      },
    };
  },
});

const RUNNING: schematic.symbol.Condition = {
  type: "equals",
  state: ACTIVE,
  values: [1],
};

const CASING_PART: schematic.symbol.Part = {
  key: "casing",
  name: "Casing",
  selectors: [`.${CASING}`],
};

/** MARGIN is the room around a pump's geometry for half its stroke, in pixels. */
const MARGIN = 1;

const SIDES: location.Outer[] = ["left", "right", "top", "bottom"];
const HANDLE_KEYS: Record<location.Outer, string> = {
  left: "1",
  right: "2",
  top: "3",
  bottom: "4",
};

/**
 * layout draws a kind of pump whose ports open to m. Its box centers on the axis, so
 * the center of the box a pump keeps stays on the line through its ports.
 */
const layout = (kind: Kind, m: Mouths): schematic.symbol.Spec => {
  const pump = kind.draw(m);
  let [x0, x1, y0, y1] = [Infinity, -Infinity, Infinity, -Infinity];
  for (const [x, y] of pump.points) {
    x0 = Math.min(x0, x);
    x1 = Math.max(x1, x);
    y0 = Math.min(y0, y);
    y1 = Math.max(y1, y);
  }
  const hx = Math.max(-x0, x1) + MARGIN;
  const hy = Math.max(-y0, y1) + MARGIN;
  const at = ([x, y]: Point): { x: number; y: number } => ({
    x: n(((x + hx) / (2 * hx)) * 1e6) / 1e6,
    y: n(((y + hy) / (2 * hy)) * 1e6) / 1e6,
  });
  const [w, h] = [n(2 * hx * UNIT), n(2 * hy * UNIT)];
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${w} ${h}">` +
    `<g transform="translate(${n(w / 2)} ${n(h / 2)}) scale(${n(UNIT * 1e4) / 1e4})">` +
    `${pump.markup}</g></svg>`;
  const rotor: schematic.symbol.Part = {
    key: "rotor",
    name: kind.rotor,
    selectors: [`.${ROTOR}`],
    ...(pump.pivot == null ? {} : { pivot: at(pump.pivot) }),
  };
  const jet = pump.jet === true;
  return Custom.createBuiltin({
    svg,
    padding: Sketch.paddingOf({ x0, x1, y0, y1 }, UNIT),
    family: "pump",
    states: [Custom.createFamilyState("pump"), Flow.RATE],
    cycle: cycle(pump.motion),
    handles: SIDES.map((side) => ({
      key: HANDLE_KEYS[side],
      position: at(pump.ports[side]),
      orientation: side,
    })),
    parts: [CASING_PART, rotor],
    looks: [
      Custom.STROKE_LOOK,
      Custom.createFillLook(1, CASING_PART.key),
      ...(jet ? [{ key: "still", part: rotor.key, hidden: true }] : []),
      {
        key: "running",
        part: rotor.key,
        when: RUNNING,
        stroke: Custom.LIT,
        ...(jet ? { hidden: false } : {}),
      },
    ],
  });
};

/**
 * sized returns a pump of a kind that draws for the widths of its pipes, inside the
 * box the pump had before, frame units square. Its casing keeps its size, and the walls
 * of each port meet the pipe on its handle at any scale. A port with no pipe opens to
 * the widest pipe on the pump.
 */
export const sized = (name: KindName, frame: number): Custom.Sized => {
  const kind: Kind = KINDS[name];
  const drawn = new Map<string, schematic.symbol.Spec>();
  return {
    frame: { dimensions: { width: frame, height: frame } },
    draw: (tubes, scale = 1) => {
      const px = SIZE * Primitive.resolveScale(scale);
      const widest = Custom.widest(tubes) ?? Tube.DEFAULT_WIDTH;
      const half = (side: location.Outer): number => {
        const tube = tubes?.get(HANDLE_KEYS[side]) ?? widest;
        return n((tube - WALL) / (2 * px));
      };
      const pipe = {
        left: half("left"),
        right: half("right"),
        bottom: kind.stub === true ? half("bottom") : 0,
      };
      const lap = n(LAP / px);
      const key = `${pipe.left} ${pipe.right} ${pipe.bottom} ${lap}`;
      let spec = drawn.get(key);
      if (spec == null) {
        spec = layout(kind, {
          left: Math.min(kind.room, pipe.left),
          right: Math.min(kind.room, pipe.right),
          bottom: Math.min(kind.room, pipe.bottom),
          pipe,
          lap,
        });
        // A resize draws at each scale it passes, so the oldest drawings give way.
        for (const old of drawn.keys()) {
          if (drawn.size < KEPT) break;
          drawn.delete(old);
        }
        drawn.set(key, spec);
      }
      return spec;
    },
  };
};
