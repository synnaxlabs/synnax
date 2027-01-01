// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

/** Run is the drawn path of one line and its full width. */
export interface Run {
  key: string;
  points: xy.XY[];
  width: number;
  /** rank sets which line passes over where two lines cross: the higher rank. Lines of
   * equal rank cross by the default rule. Defaults to 0. */
  rank?: number;
}

/** Bridge is a point where a line passes over another. */
export interface Bridge {
  at: xy.XY;
  /** under is the full width of the line passed over. */
  under: number;
  /** direction is the unit direction of the line passed over. */
  direction: xy.XY;
}

/** Gap is a point where another line passes over a line. */
export interface Gap {
  at: xy.XY;
  /** over is the full width of the line that passes over. */
  over: number;
  /** direction is the unit direction of the line that passes over. */
  direction: xy.XY;
}

/** Crossings are the bridges and the gaps of each line, keyed by line. */
export interface Crossings {
  bridges: Map<string, Bridge[]>;
  gaps: Map<string, Gap[]>;
}

/** AXIS is the off-axis drift that still counts as a straight run. */
const AXIS = 0.5;

/** TOUCH is how close to the end of a run a meeting counts as a touch, not a cross. */
const TOUCH = 0.5;

/** Part is one straight run of a line. */
interface Part {
  key: string;
  width: number;
  rank: number;
  a: xy.XY;
  b: xy.XY;
}

/** Span is a part that runs across or down. */
interface Span extends Part {
  /** at is the y of a horizontal span, or the x of a vertical one. */
  at: number;
  lo: number;
  hi: number;
}

const partsOf = (
  run: Run,
  horizontal: Span[],
  vertical: Span[],
  slants: Part[],
): void => {
  for (let i = 1; i < run.points.length; i++) {
    const a = run.points[i - 1];
    const b = run.points[i];
    const dx = Math.abs(b.x - a.x);
    const dy = Math.abs(b.y - a.y);
    const part = { key: run.key, width: run.width, rank: run.rank ?? 0, a, b };
    if (dy <= AXIS && dx > AXIS)
      horizontal.push({
        ...part,
        at: a.y,
        lo: Math.min(a.x, b.x),
        hi: Math.max(a.x, b.x),
      });
    else if (dx <= AXIS && dy > AXIS)
      vertical.push({
        ...part,
        at: a.x,
        lo: Math.min(a.y, b.y),
        hi: Math.max(a.y, b.y),
      });
    else if (dx > AXIS && dy > AXIS) slants.push(part);
  }
};

const inside = (v: number, s: Span): boolean => v > s.lo + TOUCH && v < s.hi - TOUCH;

/** meet returns where two parts cross clear of their ends, or null when they do not. */
const meet = (p: Part, q: Part): xy.XY | null => {
  const r = xy.sub(p.b, p.a);
  const s = xy.sub(q.b, q.a);
  const den = r.x * s.y - r.y * s.x;
  if (den === 0) return null;
  const d = xy.sub(q.a, p.a);
  const t = (d.x * s.y - d.y * s.x) / den;
  const u = (d.x * r.y - d.y * r.x) / den;
  const clear = (f: number, length: number): boolean =>
    f * length > TOUCH && f * length < length - TOUCH;
  if (!clear(t, Math.hypot(r.x, r.y)) || !clear(u, Math.hypot(s.x, s.y))) return null;
  return xy.translate(p.a, xy.scale(r, t));
};

const unit = ({ a, b }: Part): xy.XY => xy.normalize(xy.sub(b, a));

/** steepness is 0 for a horizontal part and 1 for a vertical one. */
const steepness = ({ a, b }: Part): number => Math.abs(b.y - a.y) / xy.distance(a, b);

/** order returns the part that passes over first: the higher rank, else the wider, else
 * the flatter, else the part of the line with the lesser key. */
const order = (p: Part, q: Part): [Part, Part] => {
  if (p.rank !== q.rank) return p.rank > q.rank ? [p, q] : [q, p];
  if (p.width !== q.width) return p.width > q.width ? [p, q] : [q, p];
  const [sp, sq] = [steepness(p), steepness(q)];
  if (sp !== sq) return sp < sq ? [p, q] : [q, p];
  return p.key < q.key ? [p, q] : [q, p];
};

/** firstPast returns the index of the first span placed past at, among spans sorted by
 * place. */
const firstPast = (spans: { v: Span }[], at: number): number => {
  let lo = 0;
  let hi = spans.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (spans[mid].v.at > at) hi = mid;
    else lo = mid + 1;
  }
  return lo;
};

const push = <T>(map: Map<string, T[]>, key: string, value: T): void => {
  const list = map.get(key);
  if (list == null) map.set(key, [value]);
  else list.push(value);
};

/**
 * cross finds every point where two lines cross. The line that passes over is the one
 * of higher rank, else the wider one, else the flatter one. A line that ends on
 * another, or a corner that meets a corner, touches and does not cross.
 */
export const cross = (runs: Run[]): Crossings => {
  const horizontal: Span[] = [];
  const vertical: Span[] = [];
  const slants: Part[] = [];
  for (const run of runs) partsOf(run, horizontal, vertical, slants);
  const out: Crossings = { bridges: new Map(), gaps: new Map() };
  const add = (p: Part, q: Part, at: xy.XY): void => {
    const [over, under] = order(p, q);
    push(out.bridges, over.key, { at, under: under.width, direction: unit(under) });
    push(out.gaps, under.key, { at, over: over.width, direction: unit(over) });
  };
  // Sorted by place, so each part across reads only the parts down that it spans. The
  // parts down that it crosses still go in the order of the lines.
  const down = vertical.map((v, i) => ({ v, i })).sort((a, b) => a.v.at - b.v.at);
  for (const h of horizontal) {
    const crossed: typeof down = [];
    for (let j = firstPast(down, h.lo + TOUCH); j < down.length; j++) {
      const { v } = down[j];
      if (v.at >= h.hi - TOUCH) break;
      if (h.key !== v.key && inside(h.at, v)) crossed.push(down[j]);
    }
    crossed.sort((a, b) => a.i - b.i);
    for (const { v } of crossed) add(h, v, { x: v.at, y: h.at });
  }
  // Few parts slant, so only they take the general test.
  for (let i = 0; i < slants.length; i++) {
    const s = slants[i];
    const test = (q: Part): void => {
      if (q.key === s.key) return;
      const at = meet(s, q);
      if (at != null) add(s, q, at);
    };
    for (const h of horizontal) test(h);
    for (const v of vertical) test(v);
    for (let j = i + 1; j < slants.length; j++) test(slants[j]);
  }
  return out;
};
