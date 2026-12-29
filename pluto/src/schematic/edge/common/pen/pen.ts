// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";

/** EPS is the distance under which two points count as one. */
const EPS = 0.01;

/** AIM is how far off a direction, in degrees, the cursor may sit and still draw one
 * straight part along it. */
const AIM = 8;
const TAN_AIM = Math.tan((AIM * Math.PI) / 180);

/** Posture is the axis of the first part of a two-part bend. */
export type Posture = "x" | "y";

export const flip = (p: Posture): Posture => (p === "x" ? "y" : "x");

/** DIRECTIONS are the eight directions a drawn part may run in, as steps. */
const DIRECTIONS: readonly xy.XY[] = [
  { x: 1, y: 0 },
  { x: 1, y: 1 },
  { x: 0, y: 1 },
  { x: -1, y: 1 },
  { x: -1, y: 0 },
  { x: -1, y: -1 },
  { x: 0, y: -1 },
  { x: 1, y: -1 },
];

/** heading returns the direction from a to b as a step of -1, 0, or 1 on each axis. */
export const heading = (a: xy.XY, b: xy.XY): xy.XY => ({
  x: Math.abs(b.x - a.x) < EPS ? 0 : Math.sign(b.x - a.x),
  y: Math.abs(b.y - a.y) < EPS ? 0 : Math.sign(b.y - a.y),
});

const cross = (a: xy.XY, b: xy.XY): number => a.x * b.y - a.y * b.x;

const along = (o: xy.XY, d: xy.XY, t: number): xy.XY => ({
  x: o.x + d.x * t,
  y: o.y + d.y * t,
});

/** project returns where p lands on the line from o along the step d. */
const project = (o: xy.XY, d: xy.XY, p: xy.XY): xy.XY =>
  along(o, d, xy.dot(xy.sub(p, o), d) / xy.dot(d, d));

/** aim returns the direction that v points along, when v sits within pull of it. */
const aim = (v: xy.XY, pull: number): xy.XY | null => {
  const len = Math.hypot(v.x, v.y);
  if (len < EPS) return null;
  const tolerance = Math.min(len * TAN_AIM, pull);
  let best: xy.XY | null = null;
  let off = Infinity;
  for (const d of DIRECTIONS) {
    const n = Math.hypot(d.x, d.y);
    if (xy.dot(v, d) <= 0) continue;
    const o = Math.abs(cross(v, d)) / n;
    if (o < off) [best, off] = [d, o];
  }
  return off <= tolerance ? best : null;
};

export interface TailParams {
  /** from is the last point placed. */
  from: xy.XY;
  /** heading is the direction of the part that ends at from. When from is a handle, it
   * is the handle's outward direction. */
  heading: xy.XY;
  /** leaving is true when from is a handle, so the first part runs straight out. */
  leaving: boolean;
  /** to is the cursor. */
  to: xy.XY;
  posture: Posture;
  /** pull is how far off a direction the cursor may sit and still draw one part. */
  pull: number;
  /** stub is the shortest part out of a handle. */
  stub: number;
}

/**
 * tail returns the points after from that a click at to would place. It is one part
 * when to lines up with one of eight directions, and otherwise two parts with one 90°
 * bend, posture first. Every part runs at 0°, 45°, or 90°, and no part turns straight
 * back on the one before it. A tail out of a handle leaves along the handle's side.
 */
export const tail = (p: TailParams): xy.XY[] => (p.leaving ? leave(p) : bend(p));

const elbow = (from: xy.XY, to: xy.XY, first: Posture): xy.XY =>
  first === "x" ? { x: to.x, y: from.y } : { x: from.x, y: to.y };

const bend = ({ from, heading: h, to, posture, pull }: TailParams): xy.XY[] => {
  const v = xy.sub(to, from);
  if (Math.hypot(v.x, v.y) < EPS) return [];
  const d = aim(v, pull);
  if (d != null) return [project(from, d, to)];
  const back = (first: Posture): boolean =>
    xy.dot(heading(from, elbow(from, to, first)), h) < 0;
  const first = back(posture) && !back(flip(posture)) ? flip(posture) : posture;
  return [elbow(from, to, first), to];
};

const leave = ({ from, heading: h, to, pull, stub }: TailParams): xy.XY[] => {
  const v = xy.sub(to, from);
  const n = { x: -h.y, y: h.x };
  const out = Math.max(xy.dot(v, h), stub);
  const off = xy.dot(v, n);
  const d = aim(v, pull);
  if (Math.abs(off) < EPS || (d != null && d.x === h.x && d.y === h.y))
    return [along(from, h, out)];
  const s = along(from, h, stub);
  const diagonal = aim(xy.sub(to, s), pull);
  if (diagonal != null && xy.dot(diagonal, h) > 0 && cross(diagonal, h) !== 0)
    return [s, project(s, diagonal, to)];
  const c = along(from, h, out);
  return [c, along(c, n, off)];
};

/**
 * clean drops repeated points and the middle point of any two parts that run along one
 * line, in the same direction or back over each other.
 */
export const clean = (points: xy.XY[]): xy.XY[] => {
  const out: xy.XY[] = [];
  for (const p of points) {
    if (out.length > 0 && xy.distance(out[out.length - 1], p) < EPS) continue;
    out.push(p);
    while (out.length >= 3) {
      const [a, b, c] = out.slice(-3);
      const ab = xy.sub(b, a);
      const bc = xy.sub(c, b);
      if (
        Math.abs(cross(ab, bc)) >
        EPS * (Math.hypot(ab.x, ab.y) + Math.hypot(bc.x, bc.y))
      )
        break;
      out.splice(out.length - 2, 1);
      if (xy.distance(out[out.length - 2], out[out.length - 1]) < EPS) out.pop();
    }
  }
  return out;
};

/** INSET is how far inside a box a part must reach to run through it. */
const INSET = 2;

/** through reports whether the part from a to b runs through the inside of bx. */
export const through = (a: xy.XY, b: xy.XY, bx: box.Box): boolean => {
  const lo = { x: box.left(bx) + INSET, y: box.top(bx) + INSET };
  const hi = { x: box.right(bx) - INSET, y: box.bottom(bx) - INSET };
  if (lo.x >= hi.x || lo.y >= hi.y) return false;
  const d = xy.sub(b, a);
  let t0 = 0;
  let t1 = 1;
  const clip = (p: number, q: number): boolean => {
    if (p === 0) return q >= 0;
    const t = q / p;
    if (p < 0) t0 = Math.max(t0, t);
    else t1 = Math.min(t1, t);
    return t0 < t1;
  };
  return (
    clip(-d.x, a.x - lo.x) &&
    clip(d.x, hi.x - a.x) &&
    clip(-d.y, a.y - lo.y) &&
    clip(d.y, hi.y - a.y)
  );
};

/** Carried is an edge whose drawn corners may move with its symbols. An edge variant
 * with no corners leaves bends out. */
export interface Carried {
  key: string;
  source: { node: string };
  target: { node: string };
  config: { bends?: xy.XY[] };
}

/**
 * carry moves the corners of each drawn path whose two symbols move by the same delta,
 * so the path moves with them. A path with one end moved keeps its corners, and the leg
 * into the moved symbol re-routes.
 */
export const carry = (
  edges: Carried[],
  deltas: ReadonlyMap<string, xy.XY>,
): { key: string; bends: xy.XY[] }[] =>
  edges.flatMap(({ key, source, target, config: { bends = [] } }) => {
    const d = deltas.get(source.node);
    const e = deltas.get(target.node);
    if (bends.length === 0 || d == null || e == null || !xy.equals(d, e, EPS))
      return [];
    if (xy.equals(d, xy.ZERO)) return [];
    return [{ key, bends: bends.map((b) => xy.translate(b, d)) }];
  });

/** PARALLEL is the sine of the widest angle, about 6°, at which two lines run side by
 * side. Pen parts turn by 45° or 90°, so a smaller angle is drift. */
const PARALLEL = 0.1;

/** meet returns where the line from p along u meets the line from q along w, or null
 * when the lines run side by side. */
const meet = (p: xy.XY, u: xy.XY, q: xy.XY, w: xy.XY): xy.XY | null => {
  const den = cross(u, w);
  if (Math.abs(den) <= PARALLEL * Math.hypot(u.x, u.y) * Math.hypot(w.x, w.y))
    return null;
  return along(p, u, cross(xy.sub(q, p), w) / den);
};

/**
 * follow moves the first corners of a drawn path after its handle moves. The first
 * corner slides onto the line out of the handle, at least a stub out, and the part
 * after it keeps its angle to meet the next one. It returns null when a part would turn
 * back. `rest` is the point after the corners, where the other leg starts.
 */
export const follow = (
  handle: xy.XY,
  out: xy.XY,
  bends: xy.XY[],
  rest: xy.XY,
  stub: number,
): xy.XY[] | null => {
  const [b0, b1] = bends;
  const c = along(handle, out, Math.max(xy.dot(xy.sub(b0, handle), out), stub));
  if (xy.distance(c, b0) < EPS) return bends;
  if (b1 == null) return [c];
  const b2 = bends[2] ?? rest;
  const u = xy.sub(b1, b0);
  const m = meet(c, u, b2, xy.sub(b1, b2));
  if (m == null || xy.dot(xy.sub(m, c), u) <= EPS) return null;
  if (xy.dot(xy.sub(b2, m), xy.sub(b2, b1)) <= EPS) return null;
  return [c, m, ...bends.slice(2)];
};

/**
 * slide moves part i of a path, from points[i] to points[i + 1], sideways by `by` along
 * its normal. The parts beside it keep their directions and stretch to meet it. An end
 * of the path stays on its handle through a new part, a stub long, that steps across.
 */
export const slide = (
  points: xy.XY[],
  i: number,
  by: number,
  stub: number,
): xy.XY[] => {
  const a = points[i];
  const b = points[i + 1];
  const n = xy.normal(xy.sub(b, a));
  const u = xy.sub(b, a);
  const shifted = along(a, n, by);
  const ends = (end: xy.XY, inward: xy.XY): xy.XY[] => {
    const len = Math.hypot(inward.x, inward.y);
    const s = along(end, { x: inward.x / len, y: inward.y / len }, stub);
    return [s, along(s, n, by)];
  };
  const before =
    i === 0
      ? [a, ...ends(a, u)]
      : [
          ...points.slice(0, i),
          meet(points[i - 1], xy.sub(a, points[i - 1]), shifted, u) ?? shifted,
        ];
  const after =
    i + 2 >= points.length
      ? [...ends(b, xy.scale(u, -1)).reverse(), b]
      : [
          meet(points[i + 2], xy.sub(b, points[i + 2]), shifted, u) ?? along(b, n, by),
          ...points.slice(i + 2),
        ];
  return [...before, ...after];
};

/**
 * slidTo returns the middle of part i after {@link slide} moves it by `by`. A part
 * beside it at a slant, or a new part at an end, shortens it on one side.
 */
export const slidTo = (points: xy.XY[], i: number, by: number, stub: number): xy.XY => {
  const next = slide(points, i, by, stub);
  // The step out of the first handle adds two points before the part.
  const start = i === 0 ? 2 : i;
  return xy.scale(xy.translate(next[start], next[start + 1]), 0.5);
};

/**
 * close snaps a slide of part i, `by` along its normal, onto the slide that closes a
 * part beside it, when the two are within pull. The slid part then runs through the
 * corner past the closed part, and clean merges the two parts there when they run along
 * one line. Parts at the ends never close: the line would leave its handle sideways.
 * @returns the slide to use.
 */
export const close = (points: xy.XY[], i: number, by: number, pull: number): number => {
  const n = xy.normal(xy.sub(points[i + 1], points[i]));
  const closes: number[] = [];
  if (i >= 2) closes.push(xy.dot(xy.sub(points[i - 1], points[i]), n));
  if (i + 2 <= points.length - 2)
    closes.push(xy.dot(xy.sub(points[i + 2], points[i + 1]), n));
  let best = by;
  let reach = pull;
  for (const c of closes) {
    const d = Math.abs(c - by);
    if (d >= reach) continue;
    best = c;
    reach = d;
  }
  return best;
};

/**
 * corner moves corner i of a path, points[i], by delta. The parts on each side slide to
 * follow it and keep their directions, so the corner lands on points[i] + delta unless
 * the two parts run parallel.
 */
export const corner = (
  points: xy.XY[],
  i: number,
  delta: xy.XY,
  stub: number,
): xy.XY[] => {
  const step = (p: xy.XY[], part: number): xy.XY[] => {
    const by = xy.dot(delta, xy.normal(xy.sub(p[part + 1], p[part])));
    return Math.abs(by) < EPS ? p : slide(p, part, by, stub);
  };
  return step(step(points, i), i - 1);
};

/** CUT is how far along each part a cut corner starts. */
const CUT = 24;

/** unit returns the direction from a to b as a unit vector, or null when a is b. */
const unit = (a: xy.XY, b: xy.XY): xy.XY | null => {
  const d = xy.sub(b, a);
  const len = Math.hypot(d.x, d.y);
  return len < EPS ? null : { x: d.x / len, y: d.y / len };
};

const cut = (points: xy.XY[], i: number, stub: number): xy.XY[] | null => {
  const [a, p, b] = [points[i - 1], points[i], points[i + 1]];
  const u = unit(a, p);
  const w = unit(p, b);
  if (u == null || w == null || Math.abs(xy.dot(u, w)) > EPS) return null;
  // An end keeps a stub out of its handle. A part between two corners keeps half of its
  // length for a cut at the other one.
  const room = (from: xy.XY, to: xy.XY, end: boolean): number =>
    end ? xy.distance(from, to) - stub : xy.distance(from, to) / 2;
  const reach = Math.min(CUT, room(a, p, i === 1), room(p, b, i === points.length - 2));
  if (reach < CUT / 4) return null;
  return [
    ...points.slice(0, i),
    along(p, u, -reach),
    along(p, w, reach),
    ...points.slice(i + 1),
  ];
};

const square = (points: xy.XY[], i: number): xy.XY[] | null => {
  for (const j of [i - 1, i]) {
    if (j < 1 || j + 2 >= points.length) continue;
    const [before, a, b, after] = points.slice(j - 1, j + 3);
    const u = unit(before, a);
    const m = unit(a, b);
    const w = unit(b, after);
    if (u == null || m == null || w == null) continue;
    if (Math.abs(Math.abs(xy.dot(u, m)) - Math.SQRT1_2) > EPS) continue;
    if (Math.abs(xy.dot(u, w)) < EPS) {
      const c = meet(a, u, b, w);
      if (c == null || xy.dot(xy.sub(c, a), u) <= EPS || xy.dot(xy.sub(b, c), w) <= EPS)
        continue;
      return clean([...points.slice(0, j), c, ...points.slice(j + 2)]);
    }
    if (xy.dot(u, w) < 1 - EPS) continue;
    // A 45° step between parallel parts squares into a step across at corner i.
    const d = xy.sub(b, a);
    const forward = xy.scale(u, xy.dot(d, u));
    const c = xy.translate(a, j === i ? xy.sub(d, forward) : forward);
    return clean([...points.slice(0, j + 1), c, ...points.slice(j + 1)]);
  }
  return null;
};

/** Toggled is a path after a corner of it changed shape. */
export interface Toggled {
  points: xy.XY[];
  /** cut is true when the corner became a 45° cut, and false when it became square. */
  cut: boolean;
}

/**
 * toggleCorner cuts corner i of a path, points[i], with a 45° part when the corner is
 * square. When a 45° part meets the corner, it squares the corner instead. It returns
 * null when the corner can do neither, or when the parts beside it are too short.
 */
export const toggleCorner = (
  points: xy.XY[],
  i: number,
  stub: number,
): Toggled | null => {
  if (i < 1 || i > points.length - 2) return null;
  const cutPoints = cut(points, i, stub);
  if (cutPoints != null) return { points: cutPoints, cut: true };
  const squared = square(points, i);
  return squared == null ? null : { points: squared, cut: false };
};

export interface StraightenOptions {
  /** reach is the widest step to remove. */
  reach: number;
  /** stub is the shortest part to leave at a handle. */
  stub: number;
  /** accept returns whether a path may lose a step and run through these points. */
  accept?: (points: xy.XY[]) => boolean;
}

/** turnsBack reports whether a path runs back over itself at any corner. */
const turnsBack = (points: xy.XY[]): boolean => {
  const steps = points.slice(1).flatMap((p, i) => unit(points[i], p) ?? []);
  return steps.some((s, i) => i > 0 && xy.dot(steps[i - 1], s) < EPS - 1);
};

/**
 * fits reports whether a change of the path from to next still draws as a line: next
 * never runs back over itself, and it leaves each handle the way from does, a stub long
 * unless from is shorter there.
 */
const fits = (next: xy.XY[], from: xy.XY[], stub: number): boolean => {
  if (next.length < 2 || turnsBack(next)) return false;
  const leaves = (a: xy.XY[], b: xy.XY[]): boolean => {
    const out = unit(b[0], b[1]);
    if (out == null) return false;
    const length = Math.min(stub, xy.distance(b[0], b[1]));
    return xy.dot(xy.sub(a[1], a[0]), out) >= length - EPS;
  };
  return leaves(next, from) && leaves(next.toReversed(), from.toReversed());
};

export interface NudgeParams {
  /** index is the part from points[index], or the corner at points[index]. */
  index: number;
  corner: boolean;
  /** by is how far the part or the corner moves from where points has it. */
  by: xy.XY;
  stub: number;
}

/**
 * nudge moves a part of a path sideways, or a corner, by a set distance, as the arrow
 * keys do. A part within half a pixel of the slide that closes a part beside it closes
 * it. It returns null when the path has no room for the move: a part at a handle keeps
 * a stub there.
 */
export const nudge = (
  points: xy.XY[],
  { index, corner: atCorner, by, stub }: NudgeParams,
): xy.XY[] | null => {
  const across = (i: number): number =>
    xy.dot(by, xy.normal(xy.sub(points[i + 1], points[i])));
  const moved = (atCorner ? [index - 1, index] : [index]).filter(
    (i) => Math.abs(across(i)) > EPS,
  );
  if (moved.length === 0) return points;
  const hasRoom = moved.every((i) => {
    const stubs = [i === 0, i === points.length - 2].filter(Boolean).length;
    return xy.distance(points[i], points[i + 1]) > stubs * stub;
  });
  if (!hasRoom) return null;
  const next = atCorner
    ? corner(points, index, by, stub)
    : slide(points, index, close(points, index, across(index), 0.5), stub);
  return fits(next, points, stub) ? clean(next) : null;
};

/**
 * withoutStep returns the paths that slide a part beside part i onto the line of the
 * part on its other side, the slide of the shorter part first. It returns none when
 * part i is not a step.
 */
const withoutStep = (
  points: xy.XY[],
  i: number,
  { reach, stub }: StraightenOptions,
): xy.XY[][] => {
  const [a, b, c, d] = points.slice(i - 1, i + 3);
  const u = unit(a, b);
  const w = unit(c, d);
  if (u == null || w == null || xy.dot(u, w) < 1 - EPS) return [];
  const across = xy.normal(u);
  const width = xy.dot(xy.sub(c, b), across);
  if (Math.abs(width) > reach) return [];
  const last = points.length - 2;
  const slides = [
    { part: i - 1, by: width, length: xy.distance(a, b) },
    { part: i + 1, by: -width, length: xy.distance(c, d) },
  ].filter(({ part }) => part > 0 && part < last);
  slides.sort((s, t) => s.length - t.length);
  return slides.flatMap(({ part, by }) => {
    const next = slide(points, part, by, stub);
    return fits(next, points, stub) ? [clean(next)] : [];
  });
};

/**
 * straighten removes the small steps of a path: each part that moves it sideways by no
 * more than reach between two parts that run the same way. The shorter of those two
 * parts slides onto the line of the other. A part at a handle never slides, so a step
 * between two handles stays.
 */
export const straighten = (points: xy.XY[], options: StraightenOptions): xy.XY[] => {
  const { accept = () => true } = options;
  let path = clean(points);
  let i = 1;
  while (i < path.length - 2) {
    const next = withoutStep(path, i, options).find(accept);
    if (next == null) i++;
    else {
      path = next;
      i = 1;
    }
  }
  return path;
};
