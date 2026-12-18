// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { xy } from "@synnaxlabs/x";

import { GroupBox } from "@/schematic/node/groupBox";

/** Wall is the wall of a container, as lines see it. */
export interface Wall {
  kind: schematic.WallKind;
  /** rings are the lines along the middle of the wall, in diagram units. The container
   * holds what any ring encloses, so a ring inside another, such as a window in a
   * hull, crosses nothing. */
  rings: GroupBox.Ring[];
}

/** Keyed is a wall and the key of its container. */
export interface Keyed extends Wall {
  key: string;
}

/** Run is the path of one line. */
export interface Run {
  key: string;
  points: xy.XY[];
  /** wire is true for a line that carries a signal on a conductor. */
  wire: boolean;
}

/** Crossing is a point where a line passes through a wall that marks it. */
export interface Crossing {
  /** wall is the key of the container whose wall the line passes through. */
  wall: string;
  mark: GroupBox.Mark;
  /** at is where the line crosses the middle of the wall. */
  at: xy.XY;
  /** out is the unit direction of the line at at, out of the container. */
  out: xy.XY;
  /** depth is how far each face of the wall is from at, along the line. */
  depth: number;
  /** pins are where the wires that share the mark cross the wall, across the line,
   * from at. Absent where another line draws the mark this line passes through. */
  pins?: number[];
}

/** ON is how close to a ring a point may be and lie on it. */
const ON = 0.01;

/** SLANT is the least sine of the angle between a line and a wall that sets how deep
 * the wall is along the line, so a line that grazes a wall draws its mark at most
 * twice as deep as one that runs square to it. */
const SLANT = 0.5;

interface Bounds {
  x0: number;
  y0: number;
  x1: number;
  y1: number;
}

const boundsOf = (a: xy.XY, b: xy.XY, grow: number): Bounds => ({
  x0: Math.min(a.x, b.x) - grow,
  y0: Math.min(a.y, b.y) - grow,
  x1: Math.max(a.x, b.x) + grow,
  y1: Math.max(a.y, b.y) + grow,
});

const join = (a: Bounds, b: Bounds): Bounds => ({
  x0: Math.min(a.x0, b.x0),
  y0: Math.min(a.y0, b.y0),
  x1: Math.max(a.x1, b.x1),
  y1: Math.max(a.y1, b.y1),
});

const overlaps = (a: Bounds, b: Bounds): boolean =>
  a.x0 <= b.x1 && b.x0 <= a.x1 && a.y0 <= b.y1 && b.y0 <= a.y1;

/** CHUNK is how many segments of a ring share one box, so a test skips whole stretches
 * of a long ring, such as the trace of a custom outline. */
const CHUNK = 16;

/** Chunk is a run of segments of a ring, from from up to to, and their box. */
interface Chunk {
  from: number;
  to: number;
  bounds: Bounds;
}

/** Prepared is a wall with the bounds of its rings and the chunks of each ring. */
interface Prepared extends Keyed {
  bounds: Bounds;
  chunks: Chunk[][];
}

const chunksOf = ({ points }: GroupBox.Ring): Chunk[] => {
  const chunks: Chunk[] = [];
  for (let from = 0; from < points.length; from += CHUNK) {
    const to = Math.min(from + CHUNK, points.length);
    let bounds = boundsOf(points[from], points[(from + 1) % points.length], ON);
    for (let j = from + 1; j < to; j++)
      bounds = join(bounds, boundsOf(points[j], points[(j + 1) % points.length], ON));
    chunks.push({ from, to, bounds });
  }
  return chunks;
};

const prepare = (wall: Keyed): Prepared[] => {
  const chunks = wall.rings.map(chunksOf);
  const all = chunks.flat();
  if (all.length === 0) return [];
  return [{ ...wall, chunks, bounds: all.map((c) => c.bounds).reduce(join) }];
};

/** Hit is where a line meets a ring: s counts the line's segments, so the point lies
 * a share s - i along segment i, and seg is the segment of the ring. */
interface Hit {
  s: number;
  ring: number;
  seg: number;
}

// meet adds where the segment a to b, the line's segment i, meets the segment p to q,
// the ring's segment j, to hits. A segment that runs along the ring meets it at both
// ends of their overlap.
const meet = (
  a: xy.XY,
  b: xy.XY,
  i: number,
  p: xy.XY,
  q: xy.XY,
  ring: number,
  j: number,
  hits: Hit[],
): void => {
  const rx = b.x - a.x;
  const ry = b.y - a.y;
  const sx = q.x - p.x;
  const sy = q.y - p.y;
  const dx = p.x - a.x;
  const dy = p.y - a.y;
  const r = Math.hypot(rx, ry);
  const s = Math.hypot(sx, sy);
  const den = rx * sy - ry * sx;
  if (Math.abs(den) <= 1e-9 * r * s) {
    if (Math.abs(dx * ry - dy * rx) / r > ON) return;
    const t0 = (dx * rx + dy * ry) / (r * r);
    const t1 = ((q.x - a.x) * rx + (q.y - a.y) * ry) / (r * r);
    const lo = Math.max(0, Math.min(t0, t1));
    const hi = Math.min(1, Math.max(t0, t1));
    if (lo <= hi) hits.push({ s: i + lo, ring, seg: j }, { s: i + hi, ring, seg: j });
    return;
  }
  const t = (dx * sy - dy * sx) / den;
  const u = (dx * ry - dy * rx) / den;
  const [et, eu] = [ON / r, ON / s];
  if (t < -et || t > 1 + et || u < -eu || u > 1 + eu) return;
  hits.push({ s: i + Math.min(1, Math.max(0, t)), ring, seg: j });
};

/** pointAt returns the point a share s along the segments of points. */
const pointAt = (points: xy.XY[], s: number): xy.XY => {
  const i = Math.min(Math.floor(s), points.length - 2);
  const t = s - i;
  const [a, b] = [points[i], points[i + 1]];
  return { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t };
};

/** directionAt returns the unit direction of the segment of points just past s, or
 * just before it. */
const directionAt = (points: xy.XY[], s: number, past: boolean): xy.XY => {
  const i = past ? Math.floor(s + 1e-9) : Math.ceil(s - 1e-9) - 1;
  const k = Math.min(Math.max(i, 0), points.length - 2);
  const [a, b] = [points[k], points[k + 1]];
  const len = Math.hypot(b.x - a.x, b.y - a.y);
  return { x: (b.x - a.x) / len, y: (b.y - a.y) / len };
};

const distance = (a: xy.XY, b: xy.XY): number => Math.hypot(b.x - a.x, b.y - a.y);

const holds = (b: Bounds, p: xy.XY): boolean =>
  p.x >= b.x0 && p.x <= b.x1 && p.y >= b.y0 && p.y <= b.y1;

/** onRing returns whether p lies within ON of a segment of a ring of wall. */
const onRing = (p: xy.XY, wall: Prepared): boolean =>
  wall.rings.some(({ points }, r) =>
    wall.chunks[r].some(({ from, to, bounds }) => {
      if (!holds(bounds, p)) return false;
      for (let j = from; j < to; j++) {
        const a = points[j];
        const b = points[(j + 1) % points.length];
        const [vx, vy] = [b.x - a.x, b.y - a.y];
        const len2 = vx * vx + vy * vy;
        const t =
          len2 === 0
            ? 0
            : Math.min(1, Math.max(0, ((p.x - a.x) * vx + (p.y - a.y) * vy) / len2));
        if (Math.hypot(a.x + vx * t - p.x, a.y + vy * t - p.y) <= ON) return true;
      }
      return false;
    }),
  );

/** inside returns whether p lies inside ring r of wall, by the even-odd rule along a
 * ray to the right of p. A chunk wholly above, below, or left of p cannot meet it. */
const inside = (p: xy.XY, wall: Prepared, r: number): boolean => {
  const { points } = wall.rings[r];
  let within = false;
  for (const { from, to, bounds } of wall.chunks[r]) {
    if (bounds.y0 > p.y || bounds.y1 < p.y || bounds.x1 < p.x) continue;
    for (let j = from; j < to; j++) {
      const a = points[j];
      const b = points[(j + 1) % points.length];
      if (
        a.y > p.y !== b.y > p.y &&
        p.x < ((b.x - a.x) * (p.y - a.y)) / (b.y - a.y) + a.x
      )
        within = !within;
    }
  }
  return within;
};

type Side = "in" | "out" | "on";

const sideOf = (p: xy.XY, wall: Prepared): Side => {
  if (onRing(p, wall)) return "on";
  return wall.rings.some((_, r) => inside(p, wall, r)) ? "in" : "out";
};

/**
 * passes calls through for each point where points pass into or out of what the rings
 * of wall enclose: the hit, and whether the line leaves there. Each stretch of the line
 * between two hits lies inside, outside, or along a ring, and the line passes through
 * the wall where it goes from one side to the other, over any stretch along a ring. So
 * a line that touches a ring, or runs along it, and turns back passes nothing.
 */
const passes = (
  points: xy.XY[],
  wall: Prepared,
  through: (hit: Hit, leaving: boolean) => void,
): void => {
  const hits: Hit[] = [];
  for (let i = 0; i + 1 < points.length; i++) {
    const [a, b] = [points[i], points[i + 1]];
    const span = boundsOf(a, b, ON);
    if (!overlaps(span, wall.bounds)) continue;
    wall.rings.forEach(({ points: ring }, r) => {
      for (const { from, to, bounds } of wall.chunks[r]) {
        if (!overlaps(span, bounds)) continue;
        for (let j = from; j < to; j++)
          meet(a, b, i, ring[j], ring[(j + 1) % ring.length], r, j, hits);
      }
    });
  }
  if (hits.length === 0) return;
  hits.sort((x, y) => x.s - y.s);
  const merged: Hit[] = [];
  for (const h of hits) {
    const last = merged.at(-1);
    if (last == null || distance(pointAt(points, last.s), pointAt(points, h.s)) > ON)
      merged.push(h);
  }
  const end = points.length - 1;
  let before: Side | null = null;
  let stretch = -1;
  for (let k = 0; k <= merged.length; k++) {
    const s0 = k === 0 ? 0 : merged[k - 1].s;
    const s1 = k === merged.length ? end : merged[k].s;
    const short = distance(pointAt(points, s0), pointAt(points, s1)) <= ON;
    const side = short ? "on" : sideOf(pointAt(points, (s0 + s1) / 2), wall);
    if (side === "on") continue;
    if (before != null && side !== before) through(merged[stretch], before === "in");
    before = side;
    stretch = k;
  }
};

const round = (v: number): number => Math.round(v * 100) / 100;

/** Found is a crossing, the line it lies on, and how far along the line. */
interface Found {
  line: string;
  s: number;
  crossing: Crossing;
}

/**
 * share gives each crossing the pins of the mark it draws. Wires that pass a straight
 * part of a wall side by side, closer than their marks are wide, share one mark, which
 * the line of the least key draws. Every other crossing draws its own mark.
 */
const share = (found: Found[]): void => {
  const sides = new Map<
    string,
    Array<{ line: string; crossing: Crossing; a: number }>
  >();
  for (const { line, crossing } of found) {
    const { mark, out, at, wall } = crossing;
    if (GroupBox.SHARE[mark] === 0) {
      crossing.pins = [0];
      continue;
    }
    // Crossings that point one way from one line square to that way sit side by side
    // on a straight part of the wall.
    const station = round(at.x * out.x + at.y * out.y);
    const key = `${wall} ${mark} ${round(out.x)} ${round(out.y)} ${station}`;
    const side = sides.get(key) ?? [];
    side.push({ line, crossing, a: at.y * out.x - at.x * out.y });
    sides.set(key, side);
  }
  for (const side of sides.values()) {
    side.sort((p, q) => p.a - q.a);
    let start = 0;
    for (let k = 1; k <= side.length; k++) {
      const { mark } = side[start].crossing;
      if (k < side.length && side[k].a - side[k - 1].a < GroupBox.SHARE[mark]) continue;
      const group = side.slice(start, k);
      const drawer = group.reduce((p, q) => (q.line < p.line ? q : p));
      drawer.crossing.pins = group.map((m) => round(m.a - drawer.a));
      start = k;
    }
  }
};

/** clean returns points without the points that repeat the one before them. */
const clean = (points: xy.XY[]): xy.XY[] =>
  points.filter((p, i) => i === 0 || distance(p, points[i - 1]) > 1e-9);

/**
 * cross finds where each run passes through the wall of a container whose kind marks
 * it, in order along the run. A run that starts or ends inside a container passes its
 * wall once, and a run that passes through it passes twice. Each run takes one pass
 * over the walls, and tests a wall in full only where their bounds overlap.
 */
export const cross = (runs: Run[], walls: Keyed[]): Map<string, Crossing[]> => {
  const out = new Map<string, Crossing[]>();
  const marked = walls.filter((w) => GroupBox.marks(w.kind)).flatMap(prepare);
  if (marked.length === 0) return out;
  const found: Found[] = [];
  for (const run of runs) {
    const points = clean(run.points);
    if (points.length < 2) continue;
    let bounds = boundsOf(points[0], points[1], 0);
    for (let i = 2; i < points.length; i++)
      bounds = join(bounds, boundsOf(points[i - 1], points[i], 0));
    const own: Found[] = [];
    for (const wall of marked) {
      if (!overlaps(bounds, wall.bounds)) continue;
      const mark = GroupBox.markOf(wall.kind, run.wire);
      if (mark == null) continue;
      passes(points, wall, ({ s, ring: r, seg }, leaving) => {
        const toward = directionAt(points, s, leaving);
        // 0 - v keeps a zero positive, so a turned direction equals its twin.
        const dir = leaving ? toward : { x: 0 - toward.x, y: 0 - toward.y };
        const { points: ring, halves } = wall.rings[r];
        const [p, q] = [ring[seg], ring[(seg + 1) % ring.length]];
        const len = distance(p, q);
        const sin =
          len === 0 ? 1 : Math.abs(dir.x * (q.y - p.y) - dir.y * (q.x - p.x)) / len;
        const at = pointAt(points, s);
        own.push({
          line: run.key,
          s,
          crossing: {
            wall: wall.key,
            mark,
            at: { x: round(at.x), y: round(at.y) },
            out: dir,
            depth: round(halves[seg] / Math.max(sin, SLANT)),
          },
        });
      });
    }
    if (own.length === 0) continue;
    own.sort((a, b) => a.s - b.s);
    out.set(
      run.key,
      own.map((f) => f.crossing),
    );
    found.push(...own);
  }
  share(found);
  return out;
};
