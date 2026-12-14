// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  array,
  type bounds,
  DataType,
  MultiSeries,
  type NumberArray,
  Series,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

import type { telem } from "@/telem/aether";
import { grow } from "@/vis/line/aether/grow";
import { clocksMatch } from "@/vis/line/aether/pair/pair";
import { render } from "@/vis/render";

// The number of x's last intervals that set its hold limit.
const LAST_INTERVALS = 16;

/** The count of x's samples before its first sample that a hold reads as look-back. */
export const LOOK_BACK = LAST_INTERVALS + 1;

// Cursor walks the samples of x in time order, across the stamps of its series. A
// sample index of -1 is before the first sample of the series.
class Cursor {
  constructor(
    private readonly times: BigInt64Array[],
    public series: number,
    public sample: number,
  ) {}

  static copy(c: Cursor): Cursor {
    return new Cursor(c.times, c.series, c.sample);
  }

  get valid(): boolean {
    return this.sample >= 0;
  }

  get stamp(): bigint {
    return this.times[this.series][this.sample];
  }

  // Returns the stamp of the next sample, or undefined at the last.
  nextStamp(): bigint | undefined {
    const { times, series, sample } = this;
    if (sample + 1 < times[series].length) return times[series][sample + 1];
    for (let s = series + 1; s < times.length; s++)
      if (times[s].length > 0) return times[s][0];
    return undefined;
  }

  // Moves to the next sample and returns true, or returns false at the last.
  next(): boolean {
    const { times } = this;
    if (this.sample + 1 < times[this.series].length) {
      this.sample++;
      return true;
    }
    for (let s = this.series + 1; s < times.length; s++)
      if (times[s].length > 0) {
        this.series = s;
        this.sample = 0;
        return true;
      }
    return false;
  }

  // Moves to the sample before and returns true, or returns false at the first.
  prev(): boolean {
    if (this.sample > 0) {
      this.sample--;
      return true;
    }
    for (let s = this.series - 1; s >= 0; s--)
      if (this.times[s].length > 0) {
        this.series = s;
        this.sample = this.times[s].length - 1;
        return true;
      }
    return false;
  }
}

// Returns a cursor at x's last sample at or before stamp, a cursor before x's first
// sample when there is none, or null when x has no samples.
const lastAtOrBefore = (times: BigInt64Array[], stamp: bigint): Cursor | null => {
  let first = -1;
  for (let s = times.length - 1; s >= 0; s--) {
    const data = times[s];
    if (data.length === 0) continue;
    first = s;
    if (data[0] > stamp) continue;
    const sample = array.partitionPoint(data.length, (i) => data[i] > stamp) - 1;
    return new Cursor(times, s, sample);
  }
  return first === -1 ? null : new Cursor(times, first, -1);
};

// Returns the stamp of x's last sample, or null when x has no samples.
const lastStamp = (times: Series[]): bigint | null => {
  for (let s = times.length - 1; s >= 0; s--) {
    const t = times[s];
    if (t.length > 0) return (t.data as BigInt64Array)[t.length - 1];
  }
  return null;
};

// Returns the stamp of x's first sample. x has a sample.
const firstOf = (times: BigInt64Array[]): bigint => times.find((t) => t.length > 0)![0];

// Returns true when x's first series with a sample is at full resolution.
const firstAtFullResolution = (xs: Series[], times: BigInt64Array[]): boolean =>
  xs[times.findIndex((t) => t.length > 0)].alignmentMultiple === 1n;

// Returns a reader of the samples of x as numbers relative to offset.
const reader = (x: Series, offset: number): ((i: number) => number) => {
  if (x.dataType.usesBigInt) {
    const data = x.data as BigInt64Array | BigUint64Array;
    const base = BigInt(Math.round(offset)) - BigInt(x.sampleOffset);
    return (i) => Number(data[i] - base);
  }
  const data = x.data as NumberArray;
  const base = Number(x.sampleOffset) - offset;
  return (i) => data[i] + base;
};

// Intervals holds x's last intervals in a ring and in a sorted copy, so a new interval
// costs O(LAST_INTERVALS) and the limit needs no sort.
class Intervals {
  private readonly ring = new Float64Array(LAST_INTERVALS);
  private readonly sorted = new Float64Array(LAST_INTERVALS);
  private n = 0;
  private next = 0;
  private limitSpan = 0;
  private fresh = true;

  add(span: number): void {
    const { sorted } = this;
    if (this.n === LAST_INTERVALS) {
      for (let i = sorted.indexOf(this.ring[this.next]); i < this.n - 1; i++)
        sorted[i] = sorted[i + 1];
      this.n--;
    }
    this.ring[this.next] = span;
    this.next = (this.next + 1) % LAST_INTERVALS;
    let i = this.n;
    for (; i > 0 && sorted[i - 1] > span; i--) sorted[i] = sorted[i - 1];
    sorted[i] = span;
    this.n++;
    this.fresh = false;
  }

  // Returns 3 times the median of the intervals as arc/go/join computes it, or 0 for no
  // limit: no interval, or no steady rate.
  limit(): number {
    if (this.fresh) return this.limitSpan;
    this.fresh = true;
    const { n, sorted } = this;
    this.limitSpan = 0;
    if (n === 0) return 0;
    const lo = sorted[(n - 1) >> 1];
    const hi = sorted[n >> 1];
    const twiceMedian = lo + hi;
    let near = 0;
    for (let i = 0; i < n; i++)
      if (sorted[i] <= twiceMedian && twiceMedian <= 4 * sorted[i]) near++;
    if (4 * near >= 3 * n) this.limitSpan = 3 * lo + Math.trunc((3 * (hi - lo)) / 2);
    return this.limitSpan;
  }
}

// The samples of x's look-back before x's first sample, oldest first, as values
// relative to the GL offset, with the hold limit at each from the intervals up to it.
// spans holds the intervals of the look-back, then the interval from its last sample to
// the earlier of end and x's first sample.
interface Back {
  stamps: bigint[];
  values: number[];
  limits: number[];
  spans: number[];
  end: bigint;
}

const backOf = (
  lookBack: telem.LookBack | undefined,
  first: bigint,
  offset: number,
): Back | null => {
  if (lookBack == null) return null;
  const end = lookBack.end.valueOf();
  const back: Back = { stamps: [], values: [], limits: [], spans: [], end };
  const intervals = new Intervals();
  lookBack.data.series.forEach((s, i) => {
    const times = lookBack.time.series[i].data as BigInt64Array;
    const read = reader(s, offset);
    // A look-back read before x's first sample moved left can hold samples that x now
    // holds itself.
    for (let j = 0; j < s.length && times[j] < first; j++) {
      const prev = back.stamps.at(-1);
      if (prev != null) {
        const span = Number(times[j] - prev);
        intervals.add(span);
        back.spans.push(span);
      }
      back.stamps.push(times[j]);
      back.values.push(read(j));
      back.limits.push(intervals.limit());
    }
  });
  const last = back.stamps.at(-1);
  if (last == null) return null;
  back.spans.push(Number((first < end ? first : end) - last));
  return back;
};

// Returns the held value of the look-back at stamp: its last sample at or before stamp,
// or NaN when there is none, the stamp is at or past the look-back's end, or past that
// sample's limit.
const backAt = ({ stamps, values, limits, end }: Back, stamp: bigint): number => {
  if (stamp >= end) return NaN;
  const k = array.partitionPoint(stamps.length, (i) => stamps[i] > stamp) - 1;
  if (k < 0) return NaN;
  const limit = limits[k];
  return limit === 0 || Number(stamp - stamps[k]) <= limit ? values[k] : NaN;
};

// Returns true when y takes held samples of x: y has a clock, and no series of x pairs
// with it.
const holds = (xs: Series[], y: Series): boolean => {
  if (y.clock === 0) return false;
  for (let i = 0; i < xs.length; i++) if (clocksMatch(xs[i], y)) return false;
  return true;
};

// Returns true when a series of y holds x.
const holdsAny = (xs: Series[], ys: Series[]): boolean => {
  for (let i = 0; i < ys.length; i++) if (holds(xs, ys[i])) return true;
  return false;
};

// Returns the series of x on the clock of a series of y.
const onClocks = (xs: Series[], ys: Series[]): Series[] =>
  xs.filter((s) => ys.some((t) => clocksMatch(s, t)));

const variable = (s: Series): boolean => s.dataType.isVariable;

const releaseHeld = (h: Held): void => h.release();

// The smallest capacity of a pending series.
const MIN_PENDING = 64;

const float64 = (data: Float64Array<ArrayBuffer>): Series =>
  new Series({ data, dataType: DataType.FLOAT64 });

// How x changed since a held series was built.
type Change = "none" | "appended" | "changed";

// Held holds the samples of x for one y series. The held values of the y samples at or
// before x's last stamp cannot change, so they go to the final series, which only
// grows. The values after it change when x gets a sample at or before their stamps, so
// they go to the pending series, which grows while x gets none, and is built again when
// x gets one. A new sample of x then costs the pending samples, not all of y.
class Held {
  private final: Series | null = null;
  private pending: Series | null = null;
  // The series of x at the build, and their lengths.
  private xs: Series[] = [];
  private lengths: number[] = [];
  // The length of y at the build.
  private length = 0;
  // The look-back at the build, and its samples before x's first held sample.
  private lookBack: telem.LookBack | undefined = undefined;
  private back: Back | null = null;
  // The stamp of x's first sample at the build.
  private first = 0n;
  // The GL offset of the held values.
  private offset = 0;
  // The smallest and largest look-back values that y's samples hold, relative to the
  // offset, or Infinity and -Infinity when none do.
  private backLower = Infinity;
  private backUpper = -Infinity;

  constructor(private readonly y: Series) {}

  /** @returns the final series, then the pending series, leaving out an empty one. */
  get series(): Series[] {
    const out: Series[] = [];
    if (this.final != null) out.push(this.final);
    if (this.pending != null) out.push(this.pending);
    return out;
  }

  /**
   * Holds the samples of x for the samples of y that came since the last update, and
   * for the pending samples when x got a sample.
   * @param stamps - the stamp of each sample of y.
   * @param boundary - the stamp of x's last sample.
   * @param lookBack - x's samples before its first sample, if any.
   */
  update(
    xs: Series[],
    xTimes: Series[],
    stamps: BigInt64Array,
    boundary: bigint,
    lookBack: telem.LookBack | undefined,
  ): void {
    const { y } = this;
    const n = y.length;
    const change =
      this.length === 0 || n < this.length || lookBack !== this.lookBack
        ? "changed"
        : this.change(xs);
    if (change === "none" && n === this.length) {
      this.fit(stamps);
      return;
    }
    const times = xTimes.map((t) => t.data as BigInt64Array);
    if (change === "changed") {
      this.release();
      this.offset = offsetOf(xs, times, stamps[0]);
      this.lookBack = lookBack;
      this.first = firstOf(times);
      this.back = backOf(lookBack, this.first, this.offset);
      this.backLower = Infinity;
      this.backUpper = -Infinity;
    }
    const finals = this.final?.length ?? 0;
    // The pending series stays intact while x got no sample.
    const intact = change === "none" && this.pending != null;
    const start = change === "none" ? this.length : finals;
    const values = compute(xs, times, stamps, start, n, this.offset, this.back);
    // Only the y samples before x's first sample hold the look-back.
    for (let i = start; this.back != null && i < n && stamps[i] < this.first; i++) {
      const v = values[i - start];
      // x's own bounds leave non-finite samples out, as Series.min and max do.
      if (!Number.isFinite(v)) continue;
      if (v < this.backLower) this.backLower = v;
      if (v > this.backUpper) this.backUpper = v;
    }
    const split = intact ? 0 : firstAfter(stamps, start, n, boundary) - start;
    if (!intact) {
      this.pending?.release();
      this.pending = null;
    }
    const props = {
      dataType: DataType.FLOAT64,
      alignmentMultiple: y.alignmentMultiple,
      clock: y.clock,
      sampleOffset: this.offset,
    };
    // fit sets the time range of each held series, so each gets its own.
    if (split > 0)
      this.final = grow(
        this.final,
        float64(values.slice(0, split)),
        y.capacity,
        () => ({
          ...props,
          timeRange: new TimeRange(y.timeRange),
          alignment: y.alignment,
        }),
      );
    if (split < values.length) {
      const alignment =
        y.alignment + BigInt(this.final?.length ?? 0) * y.alignmentMultiple;
      this.pending = grow(
        this.pending,
        float64(values.slice(split)),
        MIN_PENDING,
        () => ({
          ...props,
          timeRange: new TimeRange(y.timeRange),
          alignment,
        }),
      );
    }
    this.xs = xs.slice();
    this.lengths = xs.map((s) => s.length);
    this.length = n;
    this.fit(stamps);
  }

  /**
   * @param b - the bounds of x's samples.
   * @returns b widened to the look-back values that y's samples hold.
   */
  widen(b: bounds.Bounds): bounds.Bounds {
    const lower = Math.min(b.lower, this.backLower + this.offset);
    const upper = Math.max(b.upper, this.backUpper + this.offset);
    return lower === b.lower && upper === b.upper ? b : { lower, upper };
  }

  // Sets the time ranges of the held series to the time of the y samples they hold, so
  // the final series ends where the pending series starts, and the line joins them.
  private fit(stamps: BigInt64Array): void {
    const { start, end } = this.y.timeRange;
    if (this.pending == null) {
      if (this.final != null) {
        this.final.timeRange.start = start;
        this.final.timeRange.end = end;
      }
      return;
    }
    const split = new TimeStamp(stamps[this.final?.length ?? 0]);
    if (this.final != null) {
      this.final.timeRange.start = start;
      this.final.timeRange.end = split;
    }
    this.pending.timeRange.start = split;
    this.pending.timeRange.end = end;
  }

  /** Releases the held series. */
  release(): void {
    this.final?.release();
    this.pending?.release();
    this.final = null;
    this.pending = null;
    this.length = 0;
  }

  // Returns "appended" when x only got samples after its series at the build, "none"
  // when it got no sample, else "changed". The series of x are in time order, so a
  // sample after them has a stamp after x's last stamp at the build.
  private change(xs: Series[]): Change {
    const last = this.xs.length - 1;
    if (xs.length < this.xs.length) return "changed";
    for (let i = 0; i < last; i++)
      if (xs[i] !== this.xs[i] || xs[i].length !== this.lengths[i]) return "changed";
    if (xs[last] !== this.xs[last] || xs[last].length < this.lengths[last])
      return "changed";
    if (xs[last].length > this.lengths[last]) return "appended";
    for (let i = last + 1; i < xs.length; i++) if (xs[i].length > 0) return "appended";
    return "none";
  }
}

// Returns the index of y's first sample in [start, end) whose stamp is after boundary,
// or end when there is none.
const firstAfter = (
  stamps: BigInt64Array,
  start: number,
  end: number,
  boundary: bigint,
): number =>
  start + array.partitionPoint(end - start, (i) => stamps[start + i] > boundary);

// Returns the GL offset of the series of x that holds for the stamp, or of x's first
// series with a sample when none does. x has a sample.
const offsetOf = (xs: Series[], xTimes: BigInt64Array[], stamp: bigint): number =>
  Number(render.glOffset(xs[lastAtOrBefore(xTimes, stamp)!.series]));

/**
 * Hold pairs the samples of y with the samples of x by time when no series of x is on
 * the clock of a series of y. Each y sample takes x's last value at or before its
 * stamp, for at most x's hold limit: 3 times the median of x's last 16 intervals, as
 * the calculation join holds an input. Those intervals count x's look-back, the samples
 * before its first, when x's first series with a sample is at full resolution, as the
 * look-back is. With no interval, or no steady rate, where fewer than 3 in 4 of the
 * intervals lie within a factor of 2 of their median, x holds with no limit. A y sample
 * before x's first sample and before the look-back's end holds the look-back, at the
 * look-back's own limit. A y sample with no sample of x at or before it, or past the
 * limit, takes NaN, so it draws no point.
 *
 * Hold keeps each series it builds until its y series leaves the line's data, and owns
 * their GPU buffers. Call release when the line stops drawing.
 */
export class Hold {
  private helds = new Map<Series, Held>();
  private last: Call | null = null;
  private yHolds = false;

  /**
   * True when a series of y in the last call to x holds x: it has a clock that no
   * series of x is on. The clocks decide it, so it stays true while a time is unknown.
   */
  get holding(): boolean {
    return this.yHolds;
  }

  /**
   * @param x - the x series of the line.
   * @param xTime - the time of each series of x, or undefined when unknown.
   * @param y - the y series of the line.
   * @param yTime - the time of each series of y, or undefined when unknown.
   * @param lookBack - x's samples before its first sample. A y sample before x's first
   * sample and the look-back's end holds them. Their intervals count in x's hold limit
   * when x's first series with a sample is at full resolution.
   * @returns the x series that pair with the series of y by alignment: those of x on a
   * clock of y, and held series for each y series that no x series pairs with. It
   * returns x when every y series has a series of x to pair with, or a time is unknown.
   * It returns its last result again for the same series, with no sample added and no
   * time range moved.
   * @throws {Error} if a y series holds x, and x has a variable length data type.
   */
  x(
    x: MultiSeries,
    xTime: MultiSeries | undefined,
    y: MultiSeries,
    yTime: MultiSeries | undefined,
    lookBack?: telem.LookBack,
  ): MultiSeries {
    // This method has no closure, so a call that holds nothing allocates no context.
    const { last } = this;
    if (last?.same(x, xTime, y, yTime, lookBack) === true) return last.out;
    const xs = x.series;
    const ys = y.series;
    const anyHolds = holdsAny(xs, ys);
    if (anyHolds && xs.some(variable))
      throw new Error("cannot hold x of a variable length data type");
    const boundary = anyHolds && xTime != null ? lastStamp(xTime.series) : null;
    if (boundary == null || xTime == null || yTime == null) {
      this.release();
      this.yHolds = anyHolds;
      return x;
    }
    this.yHolds = true;
    const helds = new Map<Series, Held>();
    const out = onClocks(xs, ys);
    for (let i = 0; i < ys.length; i++) {
      const s = ys[i];
      if (!holds(xs, s) || s.length === 0) continue;
      const held = this.helds.get(s) ?? new Held(s);
      const time = yTime.series[i].data as BigInt64Array;
      held.update(xs, xTime.series, time, boundary, lookBack);
      helds.set(s, held);
      out.push(...held.series);
    }
    for (const [s, h] of this.helds) if (helds.get(s) !== h) h.release();
    this.helds = helds;
    const result = new MultiSeries(out);
    this.last = new Call(x, xTime, y, yTime, lookBack, result);
    return result;
  }

  /**
   * @param b - the bounds of x's samples.
   * @returns b widened to the look-back values that the last call to x held. A y sample
   * before x's first sample can hold one outside b.
   */
  widen(b: bounds.Bounds): bounds.Bounds {
    let out = b;
    for (const h of this.helds.values()) out = h.widen(out);
    return out;
  }

  /** Releases every series that the hold built. */
  release(): void {
    this.last = null;
    this.yHolds = false;
    // Map.clear allocates a new table, even for an empty map.
    if (this.helds.size === 0) return;
    this.helds.forEach(releaseHeld);
    this.helds.clear();
  }
}

// Call is a call to Hold.x that held, and its result. It keeps the length of each
// series and the time range of each series of y, as a series grows and the cache moves
// the end of its range in place.
class Call {
  private readonly lengths: number[];
  private readonly ranges: TimeStamp[];

  constructor(
    private readonly x: MultiSeries,
    private readonly xTime: MultiSeries,
    private readonly y: MultiSeries,
    private readonly yTime: MultiSeries,
    private readonly lookBack: telem.LookBack | undefined,
    readonly out: MultiSeries,
  ) {
    this.lengths = [...x.series, ...y.series].map((s) => s.length);
    this.ranges = y.series.flatMap(({ timeRange }) => [timeRange.start, timeRange.end]);
  }

  // Returns true when the call gets the same series, with no sample added and no time
  // range moved, so it gives the same result.
  same(
    x: MultiSeries,
    xTime: MultiSeries | undefined,
    y: MultiSeries,
    yTime: MultiSeries | undefined,
    lookBack: telem.LookBack | undefined,
  ): boolean {
    if (
      x !== this.x ||
      xTime !== this.xTime ||
      y !== this.y ||
      yTime !== this.yTime ||
      lookBack !== this.lookBack
    )
      return false;
    const { lengths, ranges } = this;
    const xs = x.series;
    const ys = y.series;
    if (lengths.length !== xs.length + ys.length) return false;
    for (let i = 0; i < xs.length; i++) if (xs[i].length !== lengths[i]) return false;
    for (let i = 0; i < ys.length; i++) {
      const { length, timeRange } = ys[i];
      if (
        length !== lengths[xs.length + i] ||
        timeRange.start !== ranges[2 * i] ||
        timeRange.end !== ranges[2 * i + 1]
      )
        return false;
    }
    return true;
  }
}

/**
 * @param x - the x series of a line whose x is a time, so its value at a stamp is the
 * stamp.
 * @param y - the y series of the line.
 * @param yTime - the time of each series of y, or undefined when unknown.
 * @returns the x series that pair with the series of y by alignment: those of x on a
 * clock of y, and the time of each other y series, which stays the source's to hold. It
 * returns x when every y series has a series of x to pair with, or the time of y is
 * unknown.
 */
export const stamps = (
  x: MultiSeries,
  y: MultiSeries,
  yTime: MultiSeries | undefined,
): MultiSeries => {
  const xs = x.series;
  const ys = y.series;
  if (yTime == null || !holdsAny(xs, ys)) return x;
  const out = onClocks(xs, ys);
  for (let i = 0; i < ys.length; i++) if (holds(xs, ys[i])) out.push(yTime.series[i]);
  return new MultiSeries(out);
};

// Returns the held values of y's samples [start, end), relative to offset. x has a
// sample.
const compute = (
  xs: Series[],
  xTimes: BigInt64Array[],
  stamps: BigInt64Array,
  start: number,
  end: number,
  offset: number,
  back: Back | null,
): Float64Array<ArrayBuffer> => {
  const data = new Float64Array(end - start);
  const cur = lastAtOrBefore(xTimes, stamps[start])!;
  // As the join does, the limit counts the intervals of the look-back, then of x. The
  // look-back is at full resolution, so a reduced x counts only its own.
  const intervals = new Intervals();
  if (back != null && firstAtFullResolution(xs, xTimes))
    for (const span of back.spans) intervals.add(span);
  let curStamp = 0n;
  if (cur.valid) {
    const p = Cursor.copy(cur);
    for (let k = 0; k < LAST_INTERVALS && p.prev(); k++);
    let prevStamp = p.stamp;
    while (p.series !== cur.series || p.sample !== cur.sample) {
      p.next();
      const s = p.stamp;
      intervals.add(Number(s - prevStamp));
      prevStamp = s;
    }
    curStamp = cur.stamp;
  }
  let read = reader(xs[cur.series], offset);
  for (let i = start; i < end; i++) {
    const stamp = stamps[i];
    for (let next = cur.nextStamp(); next !== undefined && next <= stamp;) {
      const prevSeries = cur.series;
      const wasValid = cur.valid;
      cur.next();
      if (wasValid) intervals.add(Number(next - curStamp));
      if (cur.series !== prevSeries) read = reader(xs[cur.series], offset);
      curStamp = next;
      next = cur.nextStamp();
    }
    if (!cur.valid) {
      data[i - start] = back == null ? NaN : backAt(back, stamp);
      continue;
    }
    const limit = intervals.limit();
    data[i - start] =
      limit === 0 || Number(stamp - curStamp) <= limit ? read(cur.sample) : NaN;
  }
  return data;
};
