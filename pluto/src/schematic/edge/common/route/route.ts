// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type location, xy } from "@synnaxlabs/x";

import { rect } from "@/schematic/edge/common/rect";
import type { diagram } from "@/vis/diagram/aether";

/** Request asks for an orthogonal path between two handles. */
export interface Request {
  key: string;
  source: diagram.EdgeEndpoint;
  target: diagram.EdgeEndpoint;
  sourceBox: box.Box;
  targetBox: box.Box;
  /** sourceFree routes from the source box's center, in any direction. */
  sourceFree?: boolean;
  /** targetFree routes to the target box's center, from any direction. */
  targetFree?: boolean;
  /** sourceCentered routes from the source box's center, out of the source's side. A
   * first step aside, shorter than SNAP, lines the path up with the far end. */
  sourceCentered?: boolean;
  /** targetCentered routes to the target box's center, into the target's side. A last
   * step aside, shorter than SNAP, lines the path up with the far end. */
  targetCentered?: boolean;
  /** width is the full width the line draws. Defaults to 2. */
  width?: number;
  /** owner is the line this request draws one leg of. Lines of one owner do not keep
   * clear of each other. Defaults to key. */
  owner?: string;
}

/** Options tune the router. All lengths are in diagram units. */
export interface Options {
  /** margin is the clearance kept around every symbol. */
  margin: number;
  /** stub is the shortest straight run out of a handle. */
  stub: number;
  /** bend is the cost of one corner, in units of length. */
  bend: number;
  /** gap is the clear space between the sides of two lines that run side by side. */
  gap: number;
  /** cross is the cost of crossing another line, in units of length. */
  cross: number;
  /** close is the extra cost of each unit of length run closer than the gap to another
   * line. */
  close: number;
}

export const DEFAULT_OPTIONS: Options = {
  margin: 12,
  stub: 14,
  bend: 60,
  gap: 6,
  cross: 120,
  close: 8,
};

/** OUTWARD is the unit step straight out of a handle on each side of a symbol. */
export const OUTWARD: Record<location.Outer, xy.XY> = {
  left: { x: -1, y: 0 },
  right: { x: 1, y: 0 },
  top: { x: 0, y: -1 },
  bottom: { x: 0, y: 1 },
};

/** DEFAULT_WIDTH is the width of a line whose request sets none. */
const DEFAULT_WIDTH = 2;

/** PAD is how far past its ends a line first looks for a path. */
const PAD = 260;

/** NEAR is how close two coordinates sit and still count as one line of the grid. */
const NEAR = 0.5;

/** EPS is the distance under which two coordinates count as one. */
const EPS = 0.01;

const strictlyInside = (r: rect.Rect, p: xy.XY): boolean =>
  p.x > r.left && p.x < r.right && p.y > r.top && p.y < r.bottom;

/** TUCK is how far a line runs under the symbol its handle sits on. */
export const TUCK = 2;

/** SNAP is the widest step aside that a line takes next to a junction. */
export const SNAP = 12;

const tuck = (end: diagram.EdgeEndpoint): xy.XY => {
  const d = OUTWARD[end.orientation];
  return { x: end.position.x - d.x * TUCK, y: end.position.y - d.y * TUCK };
};

/** BACK_FACE is how near the face behind it a handle sits on that face, as a share of
 * its symbol's depth along the way out of the handle. */
const BACK_FACE = 0.1;

/**
 * stubEnd runs out of a handle until it clears the handle's own symbol, whose box is
 * own grown by margin. A handle on the face behind it faces into its own symbol, so it
 * runs out the stub alone: its line leaves through the symbol's drawing, as an
 * agitator's neck leaves its mount down through the box that holds its shaft. A handle
 * inside its symbol, as on an actuator, still runs clear of it.
 */
const stubEnd = (
  end: diagram.EdgeEndpoint,
  own: rect.Rect,
  { margin, stub }: Options,
): xy.XY => {
  const d = OUTWARD[end.orientation];
  const p = end.position;
  const [ahead, behind] =
    d.x > 0
      ? [own.right - p.x, p.x - own.left]
      : d.x < 0
        ? [p.x - own.left, own.right - p.x]
        : d.y > 0
          ? [own.bottom - p.y, p.y - own.top]
          : [p.y - own.top, own.bottom - p.y];
  const depth = ahead + behind - 2 * margin;
  const len = behind - margin <= BACK_FACE * depth ? stub : Math.max(stub, ahead + 1);
  return { x: p.x + d.x * len, y: p.y + d.y * len };
};

const uniqSorted = (values: number[]): number[] => {
  const s = Float64Array.from(values).sort();
  const out: number[] = [];
  for (const v of s)
    if (out.length === 0 || Math.abs(v - out[out.length - 1]) > NEAR) out.push(v);
  return out;
};

/**
 * gridOf returns the sorted lines of a search grid, with lines closer than NEAR merged.
 * A line through an end always wins its merge, so a path leaves and meets each end on
 * the end's own line, never on a lane beside it.
 */
const gridOf = (ends: number[], rest: number[]): number[] =>
  uniqSorted([
    ...ends,
    ...rest.filter((v) => ends.every((e) => Math.abs(v - e) > NEAR)),
  ]);

/** Heap is a binary min-heap of search states by f. Of two equal states, the one
 * farther along comes first. */
class Heap {
  private f = new Float64Array(256);
  private g = new Float64Array(256);
  private id = new Int32Array(256);

  /** size is the number of states in the heap. */
  size = 0;

  /** popped is the cost so far of the state that pop returned last. */
  popped = 0;

  clear(): void {
    this.size = 0;
  }

  push(f: number, g: number, id: number): void {
    if (this.size === this.id.length) this.grow();
    const { f: F, g: G, id: I } = this;
    let i = this.size++;
    while (i > 0) {
      const p = (i - 1) >> 1;
      if (!(f < F[p] || (f === F[p] && g > G[p]))) break;
      F[i] = F[p];
      G[i] = G[p];
      I[i] = I[p];
      i = p;
    }
    F[i] = f;
    G[i] = g;
    I[i] = id;
  }

  pop(): number {
    const { f: F, g: G, id: I } = this;
    const top = I[0];
    this.popped = G[0];
    const n = --this.size;
    const f = F[n];
    const g = G[n];
    const id = I[n];
    let i = 0;
    for (;;) {
      const l = 2 * i + 1;
      if (l >= n) break;
      const r = l + 1;
      const m = r < n && (F[r] < F[l] || (F[r] === F[l] && G[r] > G[l])) ? r : l;
      if (!(F[m] < f || (F[m] === f && G[m] > g))) break;
      F[i] = F[m];
      G[i] = G[m];
      I[i] = I[m];
      i = m;
    }
    F[i] = f;
    G[i] = g;
    I[i] = id;
    return top;
  }

  private grow(): void {
    const f = new Float64Array(this.f.length * 2);
    const g = new Float64Array(this.g.length * 2);
    const id = new Int32Array(this.id.length * 2);
    f.set(this.f);
    g.set(this.g);
    id.set(this.id);
    this.f = f;
    this.g = g;
    this.id = id;
  }
}

/** lowerIndex returns the first index whose coordinate is at least v - NEAR. */
const lowerIndex = (coords: number[], v: number): number => {
  let lo = 0;
  let hi = coords.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (coords[mid] < v - NEAR) lo = mid + 1;
    else hi = mid;
  }
  return lo;
};

/** Placed is a line already laid down, which later lines keep clear of. */
interface Placed {
  points: xy.XY[];
  width: number;
  owner: string;
}

/** Slant is a run of a placed line at neither 0° nor 90°, which a routed line crosses
 * but never runs along. */
interface Slant {
  a: xy.XY;
  b: xy.XY;
}

/** Band is the strip around one run of a placed line that no parallel line enters. */
interface Band {
  /** at is the y of a horizontal run, or the x of a vertical one. */
  at: number;
  lo: number;
  hi: number;
  /** clear is how far a parallel line stays from the run. */
  clear: number;
}

/** outside returns the parts of [lo, hi] that lie outside every cut. */
const outside = (
  lo: number,
  hi: number,
  cuts: [number, number][],
): [number, number][] => {
  let parts: [number, number][] = [[lo, hi]];
  for (const [from, to] of cuts)
    parts = parts.flatMap(([a, b]): [number, number][] => {
      if (to <= a || from >= b) return [[a, b]];
      const kept: [number, number][] = [];
      if (from > a) kept.push([a, from]);
      if (to < b) kept.push([to, b]);
      return kept;
    });
  return parts;
};

/** bandsOf returns the bands of every placed run. A run has no band where it passes
 * through a rect in shared, so lines that meet the same symbol may come together. */
const bandsOf = (
  placed: Placed[],
  width: number,
  gap: number,
  shared: rect.Rect[],
): { horizontal: Band[]; vertical: Band[]; slants: Slant[] } => {
  const horizontal: Band[] = [];
  const vertical: Band[] = [];
  const slants: Slant[] = [];
  for (const line of placed) {
    const clear = (width + line.width) / 2 + gap;
    for (let i = 1; i < line.points.length; i++) {
      const a = line.points[i - 1];
      const b = line.points[i];
      if (Math.abs(a.y - b.y) < EPS) {
        const cuts = shared
          .filter((r) => a.y >= r.top && a.y <= r.bottom)
          .map((r): [number, number] => [r.left, r.right]);
        for (const [lo, hi] of outside(Math.min(a.x, b.x), Math.max(a.x, b.x), cuts))
          horizontal.push({ at: a.y, lo, hi, clear });
      } else if (Math.abs(a.x - b.x) < EPS) {
        const cuts = shared
          .filter((r) => a.x >= r.left && a.x <= r.right)
          .map((r): [number, number] => [r.top, r.bottom]);
        for (const [lo, hi] of outside(Math.min(a.y, b.y), Math.max(a.y, b.y), cuts))
          vertical.push({ at: a.x, lo, hi, clear });
      } else slants.push({ a, b });
    }
  }
  return { horizontal, vertical, slants };
};

/** Blocks holds, for one grid line, what stops or slows the search along it. */
interface Blocks {
  /** gaps marks each gap between neighboring coordinates that an obstacle covers. */
  gaps: Uint8Array;
  /** points marks each coordinate strictly inside an obstacle. */
  points: Uint8Array;
  /** close marks each gap that runs inside the band of a parallel line. */
  close: Uint8Array;
  /** crossings counts the placed lines that each gap crosses. */
  crossings: Uint8Array;
}

/** Field is what one search keeps clear of. */
interface Field {
  rects: rect.Rect[];
  horizontal: Band[];
  vertical: Band[];
  slants: Slant[];
}

/** Spans holds where each rect and band of a field falls among the coordinates of one
 * axis, so each grid line along that axis builds without a search. */
interface Spans {
  rectFrom: Int32Array;
  rectTo: Int32Array;
  bandFrom: Int32Array;
  bandTo: Int32Array;
  crossAt: Int32Array;
}

const spansOf = (coords: number[], field: Field, horizontal: boolean): Spans => {
  const n = Math.max(coords.length - 1, 0);
  const [along, across] = horizontal
    ? [field.horizontal, field.vertical]
    : [field.vertical, field.horizontal];
  const rectFrom = new Int32Array(field.rects.length);
  const rectTo = new Int32Array(field.rects.length);
  field.rects.forEach((r, k) => {
    rectFrom[k] = lowerIndex(coords, horizontal ? r.left : r.top);
    rectTo[k] = lowerIndex(coords, horizontal ? r.right : r.bottom);
  });
  const bandFrom = new Int32Array(along.length);
  const bandTo = new Int32Array(along.length);
  along.forEach((b, k) => {
    bandFrom[k] = Math.max(lowerIndex(coords, b.lo - b.clear) - 1, 0);
    bandTo[k] = Math.min(lowerIndex(coords, b.hi + b.clear), n - 1);
  });
  const crossAt = new Int32Array(across.length);
  across.forEach((b, k) => {
    crossAt[k] = lowerIndex(coords, b.at);
  });
  return { rectFrom, rectTo, bandFrom, bandTo, crossAt };
};

/** blocksOf returns the blocks of the grid line at line, which runs along coords. */
const blocksOf = (
  coords: number[],
  line: number,
  spans: Spans,
  field: Field,
  horizontal: boolean,
): Blocks => {
  const n = Math.max(coords.length - 1, 0);
  const gaps = new Uint8Array(n);
  const points = new Uint8Array(coords.length);
  const close = new Uint8Array(n);
  const crossings = new Uint8Array(n);
  const { rects } = field;
  for (let k = 0; k < rects.length; k++) {
    const r = rects[k];
    const lo = horizontal ? r.top : r.left;
    const hi = horizontal ? r.bottom : r.right;
    if (!(line > lo + NEAR && line < hi - NEAR)) continue;
    const from = spans.rectFrom[k];
    const to = spans.rectTo[k];
    for (let i = from; i < to && i < n; i++) gaps[i] = 1;
    for (let i = from + 1; i < to; i++) points[i] = 1;
  }
  const [along, across] = horizontal
    ? [field.horizontal, field.vertical]
    : [field.vertical, field.horizontal];
  for (let k = 0; k < along.length; k++) {
    const b = along[k];
    if (Math.abs(line - b.at) >= b.clear - NEAR) continue;
    const lo = b.lo - b.clear;
    const hi = b.hi + b.clear;
    for (let i = spans.bandFrom[k]; i <= spans.bandTo[k]; i++)
      if (coords[i + 1] > lo + NEAR && coords[i] < hi - NEAR) close[i] = 1;
  }
  for (let k = 0; k < across.length; k++) {
    const b = across[k];
    if (!(line > b.lo + NEAR && line < b.hi - NEAR)) continue;
    const i = spans.crossAt[k];
    if (i > 0 && i < coords.length) crossings[i - 1]++;
  }
  for (const { a, b } of field.slants) {
    const [p, q] = horizontal
      ? [a, b]
      : [
          { x: a.y, y: a.x },
          { x: b.y, y: b.x },
        ];
    if (!(line > Math.min(p.y, q.y) + NEAR && line < Math.max(p.y, q.y) - NEAR))
      continue;
    const i = lowerIndex(coords, p.x + ((line - p.y) * (q.x - p.x)) / (q.y - p.y));
    if (i > 0 && i < coords.length) crossings[i - 1]++;
  }
  return { gaps, points, close, crossings };
};

const inRegion = (b: Band, horizontal: boolean, region: rect.Rect | null): boolean => {
  if (region == null) return true;
  const [lo, hi, at] = [b.lo - b.clear, b.hi + b.clear, b.at];
  return horizontal
    ? hi > region.left && lo < region.right && at > region.top && at < region.bottom
    : hi > region.top && lo < region.bottom && at > region.left && at < region.right;
};

/**
 * corners is the fewest corners a path still needs: it must still run along x when
 * needX, along y when needY, it leaves along axis, and it must arrive along end. Axis 0
 * is free. Arriving along the wrong axis costs one corner at the stub.
 */
const corners = (needX: boolean, needY: boolean, axis: number, end: number): number => {
  if (needX && needY) return axis !== 0 && axis === end ? 2 : 1;
  const along = needX ? 1 : needY ? 2 : 0;
  if (along === 0) return axis !== 0 && end !== 0 && axis !== end ? 1 : 0;
  return (axis !== 0 && axis !== along ? 1 : 0) + (end !== 0 && end !== along ? 1 : 0);
};

type Axis = "x" | "y";

/** End is where the first or last run of a path must still reach, along axis, or along
 * either axis when axis is null. */
interface End {
  at: xy.XY;
  axis: Axis | null;
}

/** Room holds what bounds the slide of the middle runs of one path. */
interface Room extends Field {
  first: End;
  last: End;
}

const lowOf = (r: rect.Rect, axis: Axis): number => (axis === "x" ? r.left : r.top);
const highOf = (r: rect.Rect, axis: Axis): number =>
  axis === "x" ? r.right : r.bottom;

const reach = (end: End, axis: Axis): number | null =>
  end.axis == null || end.axis === axis ? end.at[axis] : null;

/**
 * center moves each run between two corners that turn the same way to the middle of the
 * widest space between symbols that it can take. A run keeps its corners, its
 * crossings, and its gap to other lines, so runs in one space line up a gap apart.
 */
const center = (points: xy.XY[], room: Room): xy.XY[] => {
  const out = points.map((p) => ({ ...p }));
  for (let i = 1; i + 2 < out.length; i++) {
    const a = out[i];
    const b = out[i + 1];
    const vertical = Math.abs(a.x - b.x) < EPS;
    if (!vertical && Math.abs(a.y - b.y) >= EPS) continue;
    // The run lies along v and moves along u.
    const u: Axis = vertical ? "x" : "y";
    const v: Axis = vertical ? "y" : "x";
    const at = a[u];
    const turn = Math.sign(at - out[i - 1][u]);
    if (turn === 0 || Math.sign(out[i + 2][u] - at) !== turn) continue;
    const from = i === 1 ? reach(room.first, u) : out[i - 1][u];
    const to = i + 2 === out.length - 1 ? reach(room.last, u) : out[i + 2][u];
    if (from == null || to == null) continue;
    const near = Math.min(a[v], b[v]);
    const far = Math.max(a[v], b[v]);
    const beside = (lo: number, hi: number): boolean =>
      hi > near + NEAR && lo < far - NEAR;
    const crosses = (r: rect.Rect, line: number): boolean =>
      line > lowOf(r, v) + NEAR && line < highOf(r, v) - NEAR;
    // Other lines bound the run to the side of each that it is on now.
    let lo = Math.min(from, to);
    let hi = Math.max(from, to);
    let stuck = false;
    const keepSide = (l: number, h: number): void => {
      if (h <= at + NEAR) lo = Math.max(lo, h);
      else if (l >= at - NEAR) hi = Math.min(hi, l);
      else stuck = true;
    };
    const [along, across] = vertical
      ? [room.vertical, room.horizontal]
      : [room.horizontal, room.vertical];
    for (const band of along)
      if (beside(band.lo - band.clear, band.hi + band.clear))
        keepSide(band.at - band.clear, band.at + band.clear);
    for (const band of across) {
      if (band.at > near + NEAR && band.at < far - NEAR)
        if (band.lo < at && band.hi > at) {
          lo = Math.max(lo, band.lo);
          hi = Math.min(hi, band.hi);
        } else keepSide(band.lo, band.hi);
      // The runs before and after must not grow along a line they run beside.
      if (
        Math.abs(band.at - near) < band.clear - NEAR ||
        Math.abs(band.at - far) < band.clear - NEAR
      )
        keepSide(band.lo - band.clear, band.hi + band.clear);
    }
    for (const s of room.slants)
      if (beside(Math.min(s.a[v], s.b[v]), Math.max(s.a[v], s.b[v])))
        keepSide(Math.min(s.a[u], s.b[u]), Math.max(s.a[u], s.b[u]));
    if (stuck || hi < lo) continue;
    // Symbols may sit on either side of the run, so it can move past them as long as
    // the runs before and after it stay clear.
    const cuts: [number, number][] = [];
    for (const r of room.rects) {
      const l = lowOf(r, u);
      const h = highOf(r, u);
      if (beside(lowOf(r, v), highOf(r, v))) cuts.push([l, h]);
      if (crosses(r, a[v]))
        if (turn > 0 && l >= from - NEAR) cuts.push([l, Infinity]);
        else if (turn < 0 && h <= from + NEAR) cuts.push([-Infinity, h]);
      if (crosses(r, b[v]))
        if (turn > 0 && h <= to + NEAR) cuts.push([-Infinity, h]);
        else if (turn < 0 && l >= to - NEAR) cuts.push([l, Infinity]);
    }
    const spaces = outside(Math.min(from, to), Math.max(from, to), cuts).filter(
      ([l, h]) => h >= lo && l <= hi,
    );
    if (spaces.length === 0) continue;
    const [l, h] = spaces.reduce((w, s) => (s[1] - s[0] > w[1] - w[0] ? s : w));
    a[u] = b[u] = Math.min(Math.max((l + h) / 2, Math.max(l, lo)), Math.min(h, hi));
  }
  return simplify(out);
};

/** Search holds the buffers of one search, kept between the searches of a pass. A state
 * holds a cost only while its stamp is the stamp of the current search. */
interface Search {
  g: Float64Array;
  prev: Int32Array;
  stamps: Uint32Array;
  stamp: number;
  heap: Heap;
  /** steps counts the states every search of the pass has taken from the heap. */
  steps: number;
}

const createSearch = (): Search => ({
  g: new Float64Array(0),
  prev: new Int32Array(0),
  stamps: new Uint32Array(0),
  stamp: 0,
  heap: new Heap(),
  steps: 0,
});

/** begin readies search for a search over size states. */
const begin = (search: Search, size: number): void => {
  if (search.stamps.length < size) {
    search.g = new Float64Array(size);
    search.prev = new Int32Array(size);
    search.stamps = new Uint32Array(size);
  }
  search.stamp++;
  search.heap.clear();
};

interface Clearance extends rect.Rect {
  body: box.Box | null;
}

const routeOne = (
  req: Request,
  all: Clearance[],
  opts: Options,
  region: rect.Rect | null,
  placed: Placed[],
  search: Search,
): xy.XY[] | null => {
  const own = rect.construct(req.sourceBox, opts.margin);
  const other = rect.construct(req.targetBox, opts.margin);
  const sFree = req.sourceFree === true;
  const tFree = req.targetFree === true;
  const sCentered = req.sourceCentered === true;
  const tCentered = req.targetCentered === true;
  const sd = OUTWARD[req.source.orientation];
  const td = OUTWARD[req.target.orientation];
  const s0 = sFree || sCentered ? box.center(req.sourceBox) : tuck(req.source);
  const t0 = tFree || tCentered ? box.center(req.targetBox) : tuck(req.target);
  const s1 = sFree
    ? s0
    : sCentered
      ? xy.translate(s0, xy.scale(sd, opts.stub))
      : stubEnd(req.source, own, opts);
  const t1 = tFree
    ? t0
    : tCentered
      ? xy.translate(t0, xy.scale(td, opts.stub))
      : stubEnd(req.target, other, opts);
  // When the stubs pass each other, searching between them can send a short pipe
  // backwards around its own valves. Join the ports within their shared clearance.
  if (
    !sFree &&
    !tFree &&
    !sCentered &&
    !tCentered &&
    sd.x === -td.x &&
    sd.y === -td.y
  ) {
    const a = req.source.position;
    const b = req.target.position;
    const axis = sd.x !== 0 ? "x" : "y";
    const across = axis === "x" ? "y" : "x";
    if (
      (b[axis] - a[axis]) * sd[axis] >= 0 &&
      (t1[axis] - s1[axis]) * sd[axis] <= 0 &&
      Math.abs(a[across] - b[across]) <= NEAR
    ) {
      const span = bounds([a, b], 0);
      const blocks = (r: Clearance): boolean =>
        overlaps(span, r) &&
        (r.body == null ||
          (!box.equals(r.body, req.sourceBox) && !box.equals(r.body, req.targetBox)));
      if (!all.some(blocks)) return [s0, t0];
      // A stub that crosses a name would start the search inside it or on the far
      // side. Stop each stub at the near edge and trim only the margin past a port.
      const [first, last] = sd[axis] > 0 ? [s1, t1] : [t1, s1];
      const lo = lowOf(span, axis);
      const hi = highOf(span, axis);
      all = all.map((r) => {
        if (!blocks(r)) return r;
        const start = lowOf(r, axis);
        const end = highOf(r, axis);
        if (start + opts.margin < lo || end - opts.margin > hi) return r;
        const from = Math.max(start, lo);
        const to = Math.min(end, hi);
        first[axis] = Math.min(first[axis], from);
        last[axis] = Math.max(last[axis], to);
        return axis === "x"
          ? { ...r, left: from, right: to }
          : { ...r, top: from, bottom: to };
      });
    }
  }
  const rects = all.filter(
    (r) =>
      !strictlyInside(r, s1) &&
      !strictlyInside(r, t1) &&
      (region == null ||
        (r.right > region.left &&
          r.left < region.right &&
          r.bottom > region.top &&
          r.top < region.bottom)),
  );
  const xEnds = [s1.x, t1.x, s0.x, t0.x];
  const yEnds = [s1.y, t1.y, s0.y, t0.y];
  const xsRaw: number[] = [];
  const ysRaw: number[] = [];
  for (const r of rects) {
    xsRaw.push(r.left, r.right);
    ysRaw.push(r.top, r.bottom);
  }
  if (region != null) {
    xsRaw.push(region.left, region.right);
    ysRaw.push(region.top, region.bottom);
  }
  // Midlines between neighboring obstacle edges give routes a channel center to use.
  const xs = uniqSorted([...xEnds, ...xsRaw]);
  const ys = uniqSorted([...yEnds, ...ysRaw]);
  for (let i = 1; i < xs.length; i++) xsRaw.push((xs[i] + xs[i - 1]) / 2);
  for (let j = 1; j < ys.length; j++) ysRaw.push((ys[j] + ys[j - 1]) / 2);
  const owner = req.owner ?? req.key;
  const bands = bandsOf(
    placed.filter((p) => p.owner !== owner),
    req.width ?? DEFAULT_WIDTH,
    opts.gap,
    [own, other],
  );
  const horizontal = bands.horizontal.filter((b) => inRegion(b, true, region));
  const vertical = bands.vertical.filter((b) => inRegion(b, false, region));
  // A line may run just clear of a placed run.
  for (const b of horizontal) ysRaw.push(b.at - b.clear, b.at + b.clear);
  for (const b of vertical) xsRaw.push(b.at - b.clear, b.at + b.clear);
  const X = gridOf(xEnds, xsRaw);
  const Y = gridOf(yEnds, ysRaw);
  const nx = X.length;
  const ny = Y.length;
  // The search visits few rows and columns of a large grid, so each builds on demand.
  const rows: (Blocks | undefined)[] = new Array(ny);
  const cols: (Blocks | undefined)[] = new Array(nx);
  const field: Field = { rects, horizontal, vertical, slants: bands.slants };
  const alongX = spansOf(X, field, true);
  const alongY = spansOf(Y, field, false);
  const row = (j: number): Blocks =>
    (rows[j] ??= blocksOf(X, Y[j], alongX, field, true));
  const col = (i: number): Blocks =>
    (cols[i] ??= blocksOf(Y, X[i], alongY, field, false));
  const ix = (x: number): number => X.findIndex((v) => Math.abs(v - x) <= NEAR);
  const iy = (y: number): number => Y.findIndex((v) => Math.abs(v - y) <= NEAR);
  const si = ix(s1.x);
  const sj = iy(s1.y);
  const ti = ix(t1.x);
  const tj = iy(t1.y);
  if (si < 0 || sj < 0 || ti < 0 || tj < 0) return null;
  // State: cell index * 3 + axis (0 none, 1 horizontal, 2 vertical).
  const startAxis = sFree ? 0 : sd.x !== 0 ? 1 : 2;
  const endAxis = tFree ? 0 : td.x !== 0 ? 1 : 2;
  // A path to a centered target ends in one extra state, the sink, from its stub or
  // from a step aside.
  const sink = nx * ny * 3;
  begin(search, sink + 1);
  const { g, prev, stamps, stamp, heap } = search;
  const costOf = (id: number): number => (stamps[id] === stamp ? g[id] : Infinity);
  const set = (id: number, cost: number, from: number): void => {
    stamps[id] = stamp;
    g[id] = cost;
    prev[id] = from;
  };
  const cell = (i: number, j: number): number => j * nx + i;
  // A path to a centered target ends through its stub, or steps aside into its center
  // along the end axis and turns, so its estimate is the lesser of the two.
  const h = (i: number, j: number, axis: number): number => {
    const dx = Math.abs(X[i] - X[ti]);
    const dy = Math.abs(Y[j] - Y[tj]);
    const viaStub = dx + dy + opts.bend * corners(dx > NEAR, dy > NEAR, axis, endAxis);
    if (!tCentered) return viaStub;
    const turn = axis !== 0 && axis !== endAxis ? opts.bend : 0;
    const aside = Math.abs(X[i] - t0.x) + Math.abs(Y[j] - t0.y) + opts.bend + turn;
    return Math.min(viaStub + opts.stub, aside);
  };
  /** steps are the cells beside center p, across a run along axis and within SNAP, and
   * the cost to step aside to each. */
  const steps = (p: xy.XY, axis: number): Map<number, number> => {
    const out = new Map<number, number>();
    const i = ix(p.x);
    const j = iy(p.y);
    const across = axis === 1 ? Y : X;
    const at = axis === 1 ? p.y : p.x;
    across.forEach((v, k) => {
      const d = Math.abs(v - at);
      if (d < NEAR || d >= SNAP) return;
      out.set(axis === 1 ? cell(i, k) : cell(k, j), d + opts.bend);
    });
    return out;
  };
  /** along is true when a move by (di, dj) goes the way of d. */
  const along = (d: xy.XY, di: number, dj: number): boolean => d.x === di && d.y === dj;
  const ends = tCentered ? steps(t0, endAxis) : null;
  const into = { x: -td.x, y: -td.y };
  /** endCost is what a path that reaches cell c along axis by a move (di, dj) adds to
   * end at a centered target: the stub and any turn into it, or a step aside into the
   * center from outside its side. */
  const endCost = (c: number, axis: number, di: number, dj: number): number | null => {
    if (c === cell(ti, tj))
      return along(td, di, dj) ? null : opts.stub + (axis !== endAxis ? opts.bend : 0);
    if (axis !== endAxis || !along(into, di, dj)) return null;
    return ends?.get(c) ?? null;
  };
  // relax steps from state id to the neighbor (ni, nj) over gap of lane.
  const relax = (
    id: number,
    base: number,
    axis: number,
    ni: number,
    nj: number,
    nAxis: number,
    len: number,
    lane: Blocks,
    gap: number,
  ): void => {
    const nid = (nj * nx + ni) * 3 + nAxis;
    const cost =
      base +
      len * (1 + lane.close[gap] * opts.close) +
      lane.crossings[gap] * opts.cross +
      (axis !== 0 && axis !== nAxis ? opts.bend : 0);
    if (cost >= costOf(nid)) return;
    set(nid, cost, id);
    heap.push(cost + h(ni, nj, nAxis), cost, nid);
  };
  // The stub out of a center costs its length, as a step aside does.
  const exit = cell(si, sj);
  const starts = new Map([[exit, sCentered ? opts.stub : 0]]);
  if (sCentered) for (const [c, cost] of steps(s0, startAxis)) starts.set(c, cost);
  for (const [c, cost] of starts) {
    const id = c * 3 + startAxis;
    set(id, cost, -1);
    heap.push(cost + h(c % nx, Math.floor(c / nx), startAxis), cost, id);
  }
  // A centered source never turns back into its center, and a path that steps aside
  // leaves out of the source's side.
  const back = { x: -sd.x, y: -sd.y };
  const allowed = (c: number, last: number, di: number, dj: number): boolean => {
    if (!sCentered || last >= 0) return true;
    return c === exit ? !along(back, di, dj) : along(sd, di, dj);
  };
  let goal = -1;
  while (heap.size > 0) {
    const id = heap.pop();
    search.steps++;
    const reached = heap.popped;
    if (reached > costOf(id)) continue;
    if (id === sink) {
      goal = prev[sink];
      break;
    }
    const axis = id % 3;
    const c = (id - axis) / 3;
    const i = c % nx;
    const j = (c - i) / nx;
    if (!tCentered && i === ti && j === tj) {
      goal = id;
      break;
    }
    const last = prev[id];
    if (tCentered && last >= 0) {
      const from = Math.floor(last / 3);
      const di = Math.sign(i - (from % nx));
      const dj = Math.sign(j - Math.floor(from / nx));
      const end = endCost(c, axis, di, dj);
      if (end != null && reached + end < costOf(sink)) {
        set(sink, reached + end, id);
        heap.push(g[sink], g[sink], sink);
      }
    }
    const across = row(j);
    const down = col(i);
    if (
      i + 1 < nx &&
      !across.gaps[i] &&
      !across.points[i + 1] &&
      allowed(c, last, 1, 0)
    )
      relax(id, reached, axis, i + 1, j, 1, X[i + 1] - X[i], across, i);
    if (
      i > 0 &&
      !across.gaps[i - 1] &&
      !across.points[i - 1] &&
      allowed(c, last, -1, 0)
    )
      relax(id, reached, axis, i - 1, j, 1, X[i] - X[i - 1], across, i - 1);
    if (j + 1 < ny && !down.gaps[j] && !down.points[j + 1] && allowed(c, last, 0, 1))
      relax(id, reached, axis, i, j + 1, 2, Y[j + 1] - Y[j], down, j);
    if (j > 0 && !down.gaps[j - 1] && !down.points[j - 1] && allowed(c, last, 0, -1))
      relax(id, reached, axis, i, j - 1, 2, Y[j] - Y[j - 1], down, j - 1);
  }
  if (goal < 0) return null;
  const path: xy.XY[] = [];
  for (let id = goal; id >= 0; id = prev[id]) {
    const c = Math.floor(id / 3);
    const i = c % nx;
    const j = (c - i) / nx;
    path.push({ x: X[i], y: Y[j] });
  }
  path.reverse();
  // Keep the grid's tolerance here. A merged lane can sit just off an end, leaving
  // the path to double back over the stub when the exact end goes back on.
  return center(simplify([s0, ...path, t0], NEAR), {
    rects,
    horizontal,
    vertical,
    slants: bands.slants,
    first: sFree ? { at: s0, axis: null } : { at: s1, axis: sd.x !== 0 ? "x" : "y" },
    last: tFree ? { at: t0, axis: null } : { at: t1, axis: td.x !== 0 ? "x" : "y" },
  });
};

/** simplify drops repeated points and points in the middle of a straight run. */
export const simplify = (points: xy.XY[], tolerance = EPS): xy.XY[] => {
  const dedup: xy.XY[] = [];
  for (const p of points) {
    const last = dedup[dedup.length - 1];
    if (last == null || Math.abs(last.x - p.x) > EPS || Math.abs(last.y - p.y) > EPS)
      dedup.push(p);
  }
  const out: xy.XY[] = [];
  for (const p of dedup) {
    while (out.length >= 2) {
      const a = out[out.length - 2];
      const b = out[out.length - 1];
      const collinear =
        (Math.abs(a.x - b.x) <= tolerance && Math.abs(b.x - p.x) <= tolerance) ||
        (Math.abs(a.y - b.y) <= tolerance && Math.abs(b.y - p.y) <= tolerance);
      if (!collinear) break;
      out.pop();
    }
    out.push(p);
  }
  return out;
};

/** Obstacle is a box that lines keep clear of, keyed so a cache sees which moved. */
export interface Obstacle {
  key: string;
  box: box.Box;
  /** body is the frame a drawing belongs to. It defaults to the obstacle itself. A
   * name or support has no frame and passes null so even an attached line avoids it. */
  body?: box.Box | null;
}

/** Kept is a routed path that a later pass may reuse. */
interface Kept {
  signature: string;
  points: xy.XY[];
  width: number;
  /** steps is what the search for the path spent, the estimate for its next search. */
  steps: number;
}

/** Cache keeps the paths of one schematic between passes, so a pass re-routes only the
 * lines a change touches. */
export interface Cache {
  paths: Map<string, Kept>;
  rects: Map<string, Clearance>;
  fixed: Map<string, Fixed>;
  /** owed holds kept lines that might get better: lines a budget kept, or kept lines
   * beside a line that moved off. */
  owed: Set<string>;
}

export const createCache = (): Cache => ({
  paths: new Map(),
  rects: new Map(),
  fixed: new Map(),
  owed: new Set(),
});

/** owes is true when the last pass left lines that might get better: lines a budget
 * kept, or kept lines beside a line that moved off. A pass without a budget routes
 * them. */
export const owes = (cache: Cache): boolean => cache.owed.size > 0;

/** DRIFT is how far a measured box may drift, from rounding at another zoom, and still
 * count as unmoved. */
const DRIFT = 0.75;

const sameRect = (a: Clearance, b: Clearance): boolean =>
  (a.body == null) === (b.body == null) &&
  Math.abs(a.left - b.left) < DRIFT &&
  Math.abs(a.right - b.right) < DRIFT &&
  Math.abs(a.top - b.top) < DRIFT &&
  Math.abs(a.bottom - b.bottom) < DRIFT;

/** bounds returns the box around points[from] up to points[to - 1], grown by m on each
 * side. */
const bounds = (
  points: xy.XY[],
  m: number,
  from = 0,
  to = points.length,
): rect.Rect => {
  let left = Infinity;
  let right = -Infinity;
  let top = Infinity;
  let bottom = -Infinity;
  for (let i = from; i < to; i++) {
    const { x, y } = points[i];
    left = Math.min(left, x);
    right = Math.max(right, x);
    top = Math.min(top, y);
    bottom = Math.max(bottom, y);
  }
  return { left: left - m, right: right + m, top: top - m, bottom: bottom + m };
};

const overlaps = (a: rect.Rect, b: rect.Rect): boolean =>
  a.right > b.left && a.left < b.right && a.bottom > b.top && a.top < b.bottom;

/** runsOf returns the box around each run of a path, grown by m on each side. */
const runsOf = (points: xy.XY[], m: number): rect.Rect[] => {
  const out: rect.Rect[] = [];
  for (let i = 1; i < points.length; i++) out.push(bounds(points, m, i - 1, i + 1));
  return out;
};

const anyOverlap = (a: rect.Rect[], b: rect.Rect[]): boolean =>
  a.some((r) => b.some((q) => overlaps(r, q)));

const endKey = ({ position, orientation }: diagram.EdgeEndpoint): string =>
  `${position.x},${position.y},${orientation}`;

const boxKey = ({ one, two, root }: box.Box): string =>
  `${one.x},${one.y},${two.x},${two.y},${root.x},${root.y}`;

/** signatureOf returns a key that changes when anything the path of req depends on
 * changes. The owner goes last, as no other field can hold a comma. */
const signatureOf = (req: Request): string =>
  `${endKey(req.source)},${endKey(req.target)},` +
  `${boxKey(req.sourceBox)},${boxKey(req.targetBox)},` +
  `${req.sourceFree === true},${req.targetFree === true},` +
  `${req.sourceCentered === true},${req.targetCentered === true},` +
  `${req.width ?? DEFAULT_WIDTH},${req.owner ?? req.key}`;

/** length is the straight-line distance a request spans, by its handles. */
const length = (req: Request): number =>
  Math.abs(req.source.position.x - req.target.position.x) +
  Math.abs(req.source.position.y - req.target.position.y);

/** Fixed is a line drawn by hand, which routed lines keep clear of. */
export interface Fixed {
  key: string;
  points: xy.XY[];
  /** width is the full width the line draws. */
  width: number;
}

export interface Params {
  requests: Request[];
  obstacles: Obstacle[];
  fixed?: Fixed[];
  options?: Options;
  cache?: Cache;
  /** budget caps the search steps a pass spends on lines that only might get better,
   * such as a line beside one that moved away. A line whose last search would pass it
   * keeps its path. */
  budget?: number;
}

const changed = (a: xy.XY[], b: xy.XY[]): boolean =>
  a.length !== b.length || a.some((p, i) => !xy.equals(p, b[i], DRIFT));

/**
 * route finds orthogonal paths for every request that keep clear of every obstacle and
 * fixed line. It lays lines down one at a time, shortest first, and keeps each clear of
 * the lines before it: a line runs alongside another closer than the gap, or crosses
 * it, only when going around costs more. A request with no path is left out. With a
 * cache, a path is kept while its ends stay put, nothing arrives on it, and nothing
 * leaves the box around it.
 */
export const route = ({
  requests,
  obstacles,
  fixed = [],
  options: opts = DEFAULT_OPTIONS,
  cache = createCache(),
  budget = Infinity,
}: Params): Map<string, xy.XY[]> => {
  const rects = new Map<string, Clearance>();
  for (const { key, box: b, body = b } of obstacles)
    rects.set(key, { ...rect.construct(b, opts.margin), body });
  // A path must leave what arrives on it, and may get better where something leaves.
  const taken: rect.Rect[] = [];
  const freed: rect.Rect[] = [];
  for (const [key, r] of rects) {
    const prev = cache.rects.get(key);
    if (prev != null && sameRect(prev, r)) continue;
    taken.push(r);
    if (prev != null) freed.push(prev);
  }
  for (const [key, prev] of cache.rects) if (!rects.has(key)) freed.push(prev);
  const reach = (width: number): number => width / 2 + opts.gap;
  const lines = new Map(fixed.map((f) => [f.key, f]));
  for (const [key, f] of lines) {
    const prev = cache.fixed.get(key);
    if (prev != null && prev.width === f.width && !changed(prev.points, f.points))
      continue;
    taken.push(...runsOf(f.points, reach(f.width)));
    if (prev != null) freed.push(...runsOf(prev.points, reach(prev.width)));
  }
  for (const [key, prev] of cache.fixed)
    if (!lines.has(key)) freed.push(...runsOf(prev.points, reach(prev.width)));
  const signatures = new Map(requests.map((r) => [r.key, signatureOf(r)]));
  for (const [key, prev] of cache.paths)
    if (signatures.get(key) !== prev.signature)
      freed.push(...runsOf(prev.points, reach(prev.width)));
  const all = [...rects.values()];
  const out = new Map<string, xy.XY[]>();
  const paths = new Map<string, Kept>();
  const placed: Placed[] = fixed.map(({ key, points, width }) => ({
    points,
    width,
    owner: key,
  }));
  const keep = (req: Request, prev: Kept): void => {
    out.set(req.key, prev.points);
    paths.set(req.key, prev);
    placed.push({
      points: prev.points,
      width: prev.width,
      owner: req.owner ?? req.key,
    });
  };
  // A line must route when its ends move or something arrives on it, and may route when
  // it might get better.
  const fresh: Request[] = [];
  const optional = new Set<string>();
  for (const req of requests) {
    const prev = cache.paths.get(req.key);
    if (
      prev == null ||
      prev.signature !== signatures.get(req.key) ||
      anyOverlap(taken, runsOf(prev.points, prev.width / 2))
    )
      fresh.push(req);
    else if (
      cache.owed.has(req.key) ||
      anyOverlap(freed, [bounds(prev.points, opts.margin)])
    ) {
      fresh.push(req);
      optional.add(req.key);
    } else keep(req, prev);
  }
  fresh.sort((a, b) => length(a) - length(b) || (a.key < b.key ? -1 : 1));
  // The budget spends each line's last search cost. A line it keeps goes down before
  // any line routes, so every routed line keeps clear of it.
  const owed = new Set<string>();
  const routed: Request[] = [];
  let spent = 0;
  for (const req of fresh) {
    const prev = cache.paths.get(req.key);
    const cost = prev?.steps ?? 0;
    if (prev != null && optional.has(req.key) && spent + cost > budget) {
      owed.add(req.key);
      keep(req, prev);
      continue;
    }
    spent += cost;
    routed.push(req);
  }
  const search = createSearch();
  for (const req of routed) {
    const s = req.source.position;
    const t = req.target.position;
    const region: rect.Rect = {
      left: Math.min(s.x, t.x) - PAD,
      right: Math.max(s.x, t.x) + PAD,
      top: Math.min(s.y, t.y) - PAD,
      bottom: Math.max(s.y, t.y) + PAD,
    };
    const before = search.steps;
    const points =
      routeOne(req, all, opts, region, placed, search) ??
      routeOne(req, all, opts, null, placed, search);
    if (points == null) continue;
    const width = req.width ?? DEFAULT_WIDTH;
    const steps = search.steps - before;
    out.set(req.key, points);
    paths.set(req.key, { signature: signatures.get(req.key)!, points, width, steps });
    placed.push({ points, width, owner: req.owner ?? req.key });
  }
  // A line that moved with its ends in place leaves its old place only now, so a kept
  // line beside that place might get better on the next pass.
  const left: rect.Rect[] = [];
  for (const req of routed) {
    const prev = cache.paths.get(req.key);
    const next = paths.get(req.key);
    if (prev == null || next == null || prev.signature !== next.signature) continue;
    if (changed(prev.points, next.points))
      left.push(...runsOf(prev.points, reach(prev.width)));
  }
  if (left.length > 0) {
    const moved = new Set(routed.map((r) => r.key));
    for (const [key, kept] of paths)
      if (!moved.has(key) && anyOverlap(left, [bounds(kept.points, opts.margin)]))
        owed.add(key);
  }
  cache.paths = paths;
  cache.rects = rects;
  cache.fixed = lines;
  cache.owed = owed;
  return out;
};
