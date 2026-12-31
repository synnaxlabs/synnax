// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Aggregation,
  bounds,
  map,
  math,
  type NumberArray,
  POINTS_PER_GROUP,
  Series,
  TimeRange,
} from "@synnaxlabs/x";

import { type DrawOperation, touching } from "@/vis/line/aether/draw";
import { grow, type Props } from "@/vis/line/aether/grow";
import { render } from "@/vis/render";

interface Points {
  xs: number[];
  ys: number[];
}

// The series a pair draws. Its span moves as a live series closes, so it never caches.
type Drawn = Omit<DrawOperation, "span" | "clock" | "stretch" | "conversion">;

const SAMPLE_INDEX_MASK = 0xffffffffn;

const isFullResolution = ({ x, y }: DrawOperation): boolean =>
  x.alignmentMultiple === 1n && y.alignmentMultiple === 1n;

const startOf = ({ x, xOffset }: DrawOperation): bigint =>
  x.alignment + BigInt(xOffset);

const endOf = (op: DrawOperation): bigint => startOf(op) + BigInt(op.count);

/** The span of x a line shows, and its width in pixels. */
export interface View {
  bounds: bounds.Bounds;
  width: number;
}

const xBounds = ({ x, xOffset, count }: DrawOperation): bounds.Bounds =>
  x.boundsFor(xOffset, xOffset + count);

/**
 * @returns the samples per group that reduces the full-resolution ops. It is the group
 * size of the reduced op with the largest alignment multiple, so the line draws at one
 * density, when the full-resolution samples are within two times the density of that
 * op's samples. A tile cut short can reduce at a smaller size. When previous, the size
 * the line last reduced with, is POINTS_PER_GROUP times a whole multiple of at least 2
 * that is within one of that op's, it stays at previous: tiles of one level differ by
 * one multiple when they hold one sample more or less. Otherwise, it is the samples of
 * the ops per pixel column of the view over groupsPerColumn, rounded down to a power of
 * two. Returns 1, meaning no reduction, when that is below 2 or a span is zero or not
 * finite. An op of one sample adds nothing to the density: it spans no time, and it
 * can lie far from the other samples.
 */
export const groupSize = (
  ops: DrawOperation[],
  view: View,
  groupsPerColumn: number,
  aggregation: Aggregation,
  previous: number,
): number => {
  let count = 0;
  let lower = Infinity;
  let upper = -Infinity;
  let reduced: DrawOperation | null = null;
  for (const op of ops) {
    if (!isFullResolution(op)) {
      if (reduced == null || op.x.alignmentMultiple > reduced.x.alignmentMultiple)
        reduced = op;
      continue;
    }
    if (op.count < 2) continue;
    count += op.count;
    const b = xBounds(op);
    lower = Math.min(lower, b.lower);
    upper = Math.max(upper, b.upper);
  }
  const density = count / (upper - lower);
  if (reduced != null) {
    const multiple = Number(reduced.x.alignmentMultiple);
    const reducedDensity = (reduced.count * multiple) / bounds.span(xBounds(reduced));
    const ratio = density / reducedDensity;
    if (ratio >= 1 / 2 && ratio <= 2) {
      const group = POINTS_PER_GROUP[aggregation];
      const held = previous / group;
      if (Number.isInteger(held) && held >= 2 && Math.abs(held - multiple) <= 1)
        return previous;
      return multiple * group;
    }
  }
  const samplesPerPixel = density * (bounds.span(view.bounds) / view.width);
  const size = 2 ** Math.floor(Math.log2(samplesPerPixel / groupsPerColumn));
  return Number.isFinite(size) && size >= 2 ? size : 1;
};

// A cut op starts and ends on a multiple of this many groups, so the pair that reduces
// it keeps its groups until the view crosses a multiple.
const CUT_GROUPS = 1024;

const cut = (op: DrawOperation, lo: number, hi: number): DrawOperation =>
  lo === 0 && hi === op.count
    ? op
    : { ...op, xOffset: op.xOffset + lo, yOffset: op.yOffset + lo, count: hi - lo };

// Returns the op index of the first sample whose x is at least value.
const indexOf = ({ x, xOffset, count }: DrawOperation, value: number): number =>
  bounds.clamp({ lower: 0, upper: count }, x.binarySearch(value) - xOffset);

const xAt = ({ x, xOffset }: DrawOperation, i: number): number =>
  Number(x.at(xOffset + i, true));

/**
 * @returns the ops cut to the samples that draw view at groupSize. A full-resolution op
 * keeps its samples in view, one more sample and a group past each side, widened to a
 * grid of 1024 groups. Of the ops wholly outside view, only the nearest on each side
 * stays, as its one sample next to view. Ops of reduced series stay the same. The x
 * samples of each op must ascend.
 */
export const inView = (
  ops: DrawOperation[],
  view: bounds.Bounds,
  groupSize: number,
): DrawOperation[] => {
  const grid = CUT_GROUPS * groupSize;
  let left = -1;
  let right = -1;
  const out = ops.map((op, i): DrawOperation | null => {
    if (!isFullResolution(op)) return op;
    const lo = indexOf(op, view.lower);
    const hi = indexOf(op, view.upper);
    if (lo === op.count) {
      if (left === -1 || xAt(op, op.count - 1) > xAt(ops[left], ops[left].count - 1))
        left = i;
      return null;
    }
    if (hi === 0) {
      if (right === -1 || xAt(op, 0) < xAt(ops[right], 0)) right = i;
      return null;
    }
    const s = Number(startOf(op) & SAMPLE_INDEX_MASK);
    const start = Math.floor((s + lo - 1 - groupSize) / grid) * grid - s;
    const end = Math.ceil((s + hi + 1 + groupSize) / grid) * grid - s;
    return cut(op, Math.max(start, 0), Math.min(end, op.count));
  });
  if (left !== -1) out[left] = cut(ops[left], ops[left].count - 1, ops[left].count);
  if (right !== -1) out[right] = cut(ops[right], 0, 1);
  return out.filter((op) => op != null);
};

// The x or y data of one op in a chain, and the shift that moves its values onto the
// GL offset of the chain's first op.
interface Axis {
  data: NumberArray;
  offset: number;
  shift: number;
}

// One op of a chain. A chain is an op followed by the ops whose samples continue it.
interface Link {
  x: Axis;
  y: Axis;
  count: number;
}

const axis = (
  glData: render.GLData,
  s: Series,
  offset: number,
  first: Series,
): Axis => ({
  data: glData.of(s),
  offset,
  shift: Number(math.sub(render.glOffset(s), render.glOffset(first))),
});

const link = (
  glData: render.GLData,
  op: DrawOperation,
  first: DrawOperation,
): Link => ({
  x: axis(glData, op.x, op.xOffset, first.x),
  y: axis(glData, op.y, op.yOffset, first.y),
  count: op.count,
});

// Returns the mean of chain samples [lo, hi) of a group of size samples on one axis, as
// the Core computes it. A float mean sums each sample over size, then scales a partial
// group by size over its count. An integer mean rounds down. It sums the quotients and
// remainders of the samples over the count apart, so no sum passes 2^53.
const mean = (
  chain: Link[],
  key: "x" | "y",
  lo: number,
  hi: number,
  size: number,
  float: boolean,
): number => {
  const n = hi - lo;
  let q = 0;
  let r = 0;
  let base = 0;
  for (const { [key]: a, count } of chain) {
    if (base >= hi) break;
    const to = a.offset + Math.min(hi - base, count);
    for (let i = a.offset + Math.max(lo - base, 0); i < to; i++) {
      const v = a.data[i] + a.shift;
      if (float) {
        q += v / size;
        continue;
      }
      const d = Math.floor(v / n);
      q += d;
      r += v - d * n;
      if (r >= n) {
        q++;
        r -= n;
      }
    }
    base += count;
  }
  return float && n !== size ? q * (size / n) : q;
};

// Returns the GL value of chain sample i on one axis, or undefined past the chain.
const sampleOf = (chain: Link[], key: "x" | "y", i: number): number | undefined => {
  let base = 0;
  for (const { [key]: a, count } of chain) {
    if (i < base + count) return a.data[a.offset + i - base] + a.shift;
    base += count;
  }
  return undefined;
};

// Returns true when chain samples [lo, hi) hold the same x and y values in a and b.
const sameSamples = (a: Link[], b: Link[], lo: number, hi: number): boolean => {
  for (let i = lo; i < hi; i++)
    if (
      !Object.is(sampleOf(a, "x", i), sampleOf(b, "x", i)) ||
      !Object.is(sampleOf(a, "y", i), sampleOf(b, "y", i))
    )
      return false;
  return true;
};

// The points that a complete series of a pair holds room for at least.
const MIN_CAPACITY = 64;

// The reduced x and y series of a pair.
interface Reduced {
  x: Series;
  y: Series;
}

const releaseReduced = (r: Reduced | null): void => {
  r?.x.release();
  r?.y.release();
};

// Returns true when an op of the chain past its first is not the op there in prev.
const replacedPast = (prev: DrawOperation[], chain: DrawOperation[]): boolean => {
  for (let i = 1; i < prev.length; i++)
    if (prev[i].x !== chain[i]?.x || prev[i].y !== chain[i]?.y) return true;
  return false;
};

// The reduced form of one full-resolution op. The op draws each group that starts in
// it, reading past its end into the ops that continue it. With no op before it, it also
// draws the group it starts inside. Complete groups reduce once and append to series
// that grow, so only new groups upload. A trailing partial group reduces again into a
// separate tail, which starts at the last complete point so the two draw as one line.
// When an op past the op is replaced with other samples where a complete group read
// them, the pair reduces again, and from then on completes only the groups inside its
// op.
class Pair {
  private readonly x: Series;
  private readonly y: Series;
  readonly start: bigint;
  // The op's first sample index within its group.
  private readonly first: number;
  // The op index where the first group the op draws starts. It is negative when that
  // group starts before the op.
  private origin: number;
  // The op index where the next group starts.
  private next: number;
  // The op index where the last complete group ends.
  private reach = 0;
  private complete: Reduced | null = null;
  // The props of a new series of the complete points of x and of y.
  private readonly xProps = (): Props => this.props(this.x, this.origin);
  private readonly yProps = (): Props => this.props(this.y, this.origin);
  // The last point of complete, as GL values.
  private last: { x: number; y: number } | null = null;
  private tail: Reduced | null = null;
  private count = 0;
  private available = 0;
  private drawn: Drawn[] | null = null;
  // The chain at the last update, and its links.
  private chain: DrawOperation[] = [];
  private links: Link[] = [];
  // Whether a group that reads past the op stays in the tail.
  private inside = false;

  constructor(
    op: DrawOperation,
    private readonly aggregation: Aggregation,
    private readonly groupSize: number,
    preceded: boolean,
    private readonly glData: render.GLData,
  ) {
    this.x = op.x;
    this.y = op.y;
    this.start = startOf(op);
    this.first = Number((this.start & SAMPLE_INDEX_MASK) % BigInt(groupSize));
    this.origin = this.originOf(preceded);
    this.next = this.origin;
  }

  /**
   * @param chain - The op, then the ops that continue it, up to groupSize samples past
   * its end where they exist.
   * @param preceded - Whether an op that the op continues ends where it starts.
   * @returns the complete groups, then the partial group, leaving out an empty one.
   */
  update(chain: DrawOperation[], preceded: boolean): Drawn[] {
    const { groupSize } = this;
    const { count } = chain[0];
    const origin = this.originOf(preceded);
    const groups = Math.ceil((count - origin) / groupSize);
    // Samples past the last group the op draws do not change its points.
    const end = groups > 0 ? origin + groups * groupSize : count;
    let available = 0;
    for (const op of chain) available += op.count;
    available = Math.min(available, end);
    const replaced = replacedPast(this.chain, chain);
    if (
      this.drawn != null &&
      !replaced &&
      origin === this.origin &&
      count === this.count &&
      available === this.available
    )
      return this.drawn;
    const links = chain.map((op) => link(this.glData, op, chain[0]));
    const stale =
      replaced &&
      this.reach > this.count &&
      available >= this.reach &&
      !sameSamples(this.links, links, this.count, this.reach);
    if (stale) this.inside = true;
    if (origin !== this.origin || available < this.reach || stale) this.reset(origin);
    this.chain = chain;
    this.links = links;
    const complete: Points = { xs: [], ys: [] };
    const bound = this.inside ? Math.min(available, count) : available;
    while (this.next < count && this.next + groupSize <= bound) {
      this.reduceGroup(links, Math.max(this.next, 0), this.next + groupSize, complete);
      this.next += groupSize;
      this.reach = this.next;
    }
    if (complete.xs.length > 0) {
      this.complete = {
        x: this.append(this.complete?.x, this.x, complete.xs, this.xProps),
        y: this.append(this.complete?.y, this.y, complete.ys, this.yProps),
      };
      const i = complete.xs.length - 1;
      this.last = { x: complete.xs[i], y: complete.ys[i] };
    }
    releaseReduced(this.tail);
    this.tail = null;
    if (this.next < count) {
      const partial: Points =
        this.last == null
          ? { xs: [], ys: [] }
          : { xs: [this.last.x], ys: [this.last.y] };
      this.reduceGroup(links, Math.max(this.next, 0), available, partial);
      this.tail = {
        x: this.series(this.x, partial.xs),
        y: this.series(this.y, partial.ys),
      };
    }
    this.count = count;
    this.available = available;
    this.drawn = [this.complete, this.tail]
      .filter((r) => r != null)
      .map((r) => {
        const { x, y } = r;
        return { x, y, xOffset: 0, yOffset: 0, count: x.length, tail: r === this.tail };
      });
    return this.drawn;
  }

  release(): void {
    releaseReduced(this.complete);
    releaseReduced(this.tail);
    this.complete = null;
    this.tail = null;
    this.drawn = null;
  }

  private originOf(preceded: boolean): number {
    const { first, groupSize } = this;
    return preceded ? (groupSize - first) % groupSize : -first;
  }

  private reset(origin: number): void {
    this.origin = origin;
    this.next = origin;
    this.reach = 0;
    releaseReduced(this.complete);
    this.complete = null;
    this.last = null;
  }

  // Appends the points the aggregation keeps from chain samples [lo, hi), where lo lies
  // in the first op. min_max and decimate pick sample indices from y and take x at the
  // same indices.
  private reduceGroup(chain: Link[], lo: number, hi: number, out: Points): void {
    switch (this.aggregation) {
      case "min_max": {
        let minK = 0;
        let maxK = 0;
        let minX = NaN;
        let minY = NaN;
        let maxX = NaN;
        let maxY = NaN;
        // True until the first sample that is not NaN.
        let empty = true;
        let k = 0;
        let base = 0;
        for (const { x, y, count } of chain) {
          if (base >= hi) break;
          const to = Math.min(hi - base, count);
          for (let i = Math.max(lo - base, 0); i < to; i++, k++) {
            const v = y.data[y.offset + i] + y.shift;
            if (empty) {
              if (k > 0 && Number.isNaN(v)) continue;
              empty = Number.isNaN(v);
              minK = maxK = k;
              minX = maxX = x.data[x.offset + i] + x.shift;
              minY = maxY = v;
            } else if (v < minY) {
              minK = k;
              minX = x.data[x.offset + i] + x.shift;
              minY = v;
            } else if (v > maxY) {
              maxK = k;
              maxX = x.data[x.offset + i] + x.shift;
              maxY = v;
            }
          }
          base += count;
        }
        if (minK <= maxK) {
          out.xs.push(minX, maxX);
          out.ys.push(minY, maxY);
        } else {
          out.xs.push(maxX, minX);
          out.ys.push(maxY, minY);
        }
        break;
      }
      case "average":
        out.xs.push(mean(chain, "x", lo, hi, this.groupSize, this.x.dataType.isFloat));
        out.ys.push(mean(chain, "y", lo, hi, this.groupSize, this.y.dataType.isFloat));
        break;
      case "decimate": {
        const { x, y } = chain[0];
        out.xs.push(x.data[x.offset + lo]);
        out.ys.push(y.data[y.offset + lo]);
        break;
      }
    }
  }

  // Appends values to the complete series s.
  private append(
    s: Series | undefined,
    source: Series,
    values: number[],
    props: () => Props,
  ): Series {
    const data = new Series({ data: values, dataType: render.glDataType(source) });
    return grow(s, data, MIN_CAPACITY, props);
  }

  private series(source: Series, values: number[]): Series {
    const at = this.last == null ? this.next : this.next - this.step;
    const s = new Series({ data: values, ...this.props(source, at) });
    s.acquire();
    return s;
  }

  // Returns the series props of reduced points of source whose first group starts at op
  // index at.
  private props(source: Series, at: number): Props {
    return {
      dataType: render.glDataType(source),
      timeRange: source.timeRange,
      sampleOffset: render.glOffset(source),
      alignment: this.start + BigInt(at),
      alignmentMultiple: BigInt(this.step),
      clock: source.clock,
    };
  }

  // The op samples between two reduced points.
  private get step(): number {
    const { aggregation, groupSize } = this;
    return aggregation === "min_max" ? groupSize / 2 : groupSize;
  }
}

// Returns true when b continues a: the two touch in time and hold one x and one y data
// type, so the ops of each pair of types reduce in those types. The samples of a group
// convert alike, because it reduces the recorded numbers.
const continues = (a: DrawOperation, b: DrawOperation): boolean =>
  touching(a, b) &&
  a.x.dataType.equals(b.x.dataType) &&
  a.y.dataType.equals(b.y.dataType) &&
  a.conversion === b.conversion;

// Returns the op, then the ops that continue it, until they hold groupSize samples past
// its end. The chain stops at the first op that does not continue the one before it,
// since block alignment goes on across a restart and a type change.
const chainOf = (
  op: DrawOperation,
  after: Map<bigint, DrawOperation>,
  groupSize: number,
): DrawOperation[] => {
  const chain = [op];
  let samples = op.count;
  let last = op;
  let next = after.get(endOf(last));
  while (next != null && continues(last, next) && samples < op.count + groupSize) {
    chain.push(next);
    samples += next.count;
    last = next;
    next = after.get(endOf(last));
  }
  return chain;
};

/**
 * Reduces the full-resolution ops of a line with the rules of the Core's reduced reads.
 * Groups of groupSize samples sit at sample index multiples of groupSize within each
 * alignment domain. The x and y series of an op reduce as a pair: min_max keeps the
 * samples where y is lowest and highest in a group, in time order, decimate keeps the
 * first sample of a group, and average keeps the mean of x and the mean of y. min_max
 * skips NaN, unless a group holds nothing else. A group only partly inside the ops
 * reduces the samples it holds.
 *
 * Ops that continue one another in alignment, touch in time, and hold one x and one y
 * data type reduce as one contiguous range of alignments. The op a group starts in
 * draws it, and the first op of such a range also draws the group it starts inside. An
 * op that draws no group gives its span to the op before it, so the two ops around it
 * still touch.
 *
 * A reduced pair starts at the alignment of its first group and steps groupSize / 2 per
 * point for min_max, or groupSize otherwise. It holds the GL data type, and keeps the
 * time range and GL offset, of its source series. Pairs are cached until they leave the
 * ops, their op starts elsewhere, or the aggregation or group size changes.
 */
export class Reducer {
  private readonly glData: render.GLData;
  private aggregation?: Aggregation;
  private groupSize = 1;
  private readonly pairs = new Map<Series, Map<Series, Pair>>();

  /** @param glData - Converts each series to the GL data that its pairs reduce. */
  constructor(glData: render.GLData) {
    this.glData = glData;
  }

  /**
   * @param groupSize - The samples per group. It must be even for min_max. An average
   * of an integer series rounds down, as the Core does.
   * @returns the ops with each full-resolution op replaced by the op of its complete
   * groups, then the op of its partial group marked as a tail, or left out when it
   * draws no group. Ops of reduced series stay the same, and so does every op when
   * groupSize is below 2. The pairs of ops not in the list are released.
   */
  reduce(
    ops: DrawOperation[],
    aggregation: Aggregation,
    groupSize: number,
  ): DrawOperation[] {
    if (aggregation !== this.aggregation || groupSize !== this.groupSize) {
      this.release();
      this.aggregation = aggregation;
      this.groupSize = groupSize;
    }
    if (groupSize < 2) return ops;
    const after = new Map<bigint, DrawOperation>();
    const before = new Map<bigint, DrawOperation>();
    for (const op of ops) {
      if (!isFullResolution(op)) continue;
      if (!after.has(startOf(op))) after.set(startOf(op), op);
      before.set(endOf(op), op);
    }
    const drawn = new Set<Pair>();
    const out: DrawOperation[] = [];
    for (const op of ops) {
      if (!isFullResolution(op)) {
        out.push(op);
        continue;
      }
      const prev = before.get(startOf(op));
      const preceded = prev != null && continues(prev, op);
      const byY = map.getOrInsert(this.pairs, op.x, () => new Map());
      let pair = byY.get(op.y);
      // An op cut to the view starts elsewhere when the view crosses the cut grid.
      if (pair?.start !== startOf(op)) {
        pair?.release();
        pair = new Pair(op, aggregation, groupSize, preceded, this.glData);
        byY.set(op.y, pair);
      }
      drawn.add(pair);
      const reduced = pair.update(chainOf(op, after, groupSize), preceded);
      const last = out.at(-1);
      const { span, clock, stretch, conversion } = op;
      if (reduced.length > 0)
        reduced.forEach((r) => out.push({ ...r, span, clock, stretch, conversion }));
      else if (last != null && touching(last, op))
        out[out.length - 1] = {
          ...last,
          span: new TimeRange(last.span.start, op.span.end),
        };
    }
    for (const [x, byY] of this.pairs) {
      for (const [y, pair] of byY)
        if (!drawn.has(pair)) {
          pair.release();
          byY.delete(y);
        }
      if (byY.size === 0) this.pairs.delete(x);
    }
    return out;
  }

  /** Releases every reduced series, GPU buffers included. */
  release(): void {
    this.pairs.forEach((byY) => byY.forEach((pair) => pair.release()));
    this.pairs.clear();
  }
}
