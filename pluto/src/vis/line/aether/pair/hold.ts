// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DataType,
  MultiSeries,
  type NumberArray,
  Series,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

import type { telem } from "@/telem/aether";
import { clocksMatch } from "@/vis/line/aether/pair/pair";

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
    let lo = 0;
    let hi = data.length;
    while (hi - lo > 1) {
      const mid = (lo + hi) >>> 1;
      if (data[mid] <= stamp) lo = mid;
      else hi = mid;
    }
    return new Cursor(times, s, lo);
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

  get size(): number {
    return this.n;
  }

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

// The samples of x's look-back, oldest first, as values relative to the GL offset, with
// the hold limit at each from the intervals up to it. edge is the limit at x's first
// sample, with the interval to it from the look-back's last.
interface Back {
  stamps: bigint[];
  values: number[];
  limits: number[];
  edge: number;
}

const backOf = (
  lookBack: telem.LookBack | undefined,
  first: bigint,
  offset: number,
): Back | null => {
  if (lookBack == null) return null;
  const back: Back = { stamps: [], values: [], limits: [], edge: 0 };
  const intervals = new Intervals();
  lookBack.data.series.forEach((s, i) => {
    const times = lookBack.time.series[i].data as BigInt64Array;
    const read = reader(s, offset);
    for (let j = 0; j < s.length; j++) {
      const prev = back.stamps.at(-1);
      if (prev != null) intervals.add(Number(times[j] - prev));
      back.stamps.push(times[j]);
      back.values.push(read(j));
      back.limits.push(intervals.limit());
    }
  });
  const last = back.stamps.at(-1);
  if (last == null) return null;
  intervals.add(Number(first - last));
  back.edge = intervals.limit();
  return back;
};

// Returns the held value of the look-back at stamp: its last sample at or before stamp,
// or NaN when there is none or the stamp is past that sample's limit.
const backAt = ({ stamps, values, limits }: Back, stamp: bigint): number => {
  let lo = 0;
  let hi = stamps.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (stamps[mid] <= stamp) lo = mid + 1;
    else hi = mid;
  }
  const k = lo - 1;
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

// The smallest capacity of a pending series.
const MIN_PENDING = 64;

// The fields of a held series other than its values.
interface Props {
  timeRange: TimeRange;
  alignment: bigint;
  alignmentMultiple: bigint;
  clock: number;
  sampleOffset: number;
}

// Returns s with values written at its end. s keeps its identity while it has room;
// else the values go to a new series of at least twice the size, which is acquired, and
// s is released.
const grow = (
  s: Series | null,
  values: Float64Array<ArrayBuffer>,
  capacity: number,
  props: Props,
): Series => {
  const length = (s?.length ?? 0) + values.length;
  if (s == null || length > s.capacity) {
    const grown = Series.alloc({
      capacity: Math.max(capacity, length, 2 * (s?.capacity ?? 0)),
      dataType: DataType.FLOAT64,
      ...props,
      // Held.fit sets the range of each series.
      timeRange: new TimeRange(props.timeRange),
    });
    grown.acquire();
    if (s != null) {
      grown.write(s);
      s.release();
    }
    s = grown;
  }
  s.write(new Series({ data: values, dataType: DataType.FLOAT64 }));
  return s;
};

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
  // The GL offset of the held values.
  private offset = 0;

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
      this.back = backOf(lookBack, firstOf(times), this.offset);
    }
    const finals = this.final?.length ?? 0;
    // The pending series keeps its samples while x got no sample.
    const keep = change === "none" && this.pending != null;
    const start = change === "none" ? this.length : finals;
    const values = compute(xs, times, stamps, start, n, this.offset, this.back);
    const split = keep ? 0 : firstAfter(stamps, start, n, boundary) - start;
    if (!keep) {
      this.pending?.release();
      this.pending = null;
    }
    const props: Omit<Props, "alignment"> = {
      timeRange: y.timeRange,
      alignmentMultiple: y.alignmentMultiple,
      clock: y.clock,
      sampleOffset: this.offset,
    };
    if (split > 0)
      this.final = grow(this.final, values.slice(0, split), y.capacity, {
        ...props,
        alignment: y.alignment,
      });
    if (split < values.length) {
      const alignment =
        y.alignment + BigInt(this.final?.length ?? 0) * y.alignmentMultiple;
      this.pending = grow(this.pending, values.slice(split), MIN_PENDING, {
        ...props,
        alignment,
      });
    }
    this.xs = xs.slice();
    this.lengths = xs.map((s) => s.length);
    this.length = n;
    this.fit(stamps);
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
): number => {
  let lo = start;
  let hi = end;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (stamps[mid] <= boundary) lo = mid + 1;
    else hi = mid;
  }
  return lo;
};

// Returns the GL offset of the series of x that holds for the stamp, or of x's first
// series with a sample when none does.
const offsetOf = (xs: Series[], xTimes: BigInt64Array[], stamp: bigint): number => {
  const cur = lastAtOrBefore(xTimes, stamp);
  return cur == null ? 0 : Number(xs[cur.series].glOffset);
};

const EMPTY: readonly Series[] = [];

/**
 * Hold pairs the samples of y with the samples of x by time when no series of x is on
 * the clock of a series of y. Each y sample takes x's last value at or before its
 * stamp, for at most x's hold limit: 3 times the median of x's last 16 intervals, as
 * the calculation join holds an input. With no steady rate, where fewer than 3 in 4 of
 * those intervals lie within a factor of 2 of their median, x holds with no limit. With
 * one sample of x at or before the y stamp, x holds with the limit of its look-back,
 * the samples before its first, or with no limit when it has none. A y sample before
 * x's first sample holds the look-back, at the look-back's own limit. A y sample with
 * no sample of x at or before it, or past the limit, takes NaN, so it draws no point.
 *
 * Hold keeps each series it builds, and each time series of y that stamps gives as x,
 * until its y series leaves the line's data, and owns their GPU buffers. Call release
 * when the line stops drawing.
 */
export class Hold {
  private helds = new Map<Series, Held>();
  // The time series of y that the last call to stamps gave as x.
  private stamped = EMPTY;

  /** True when the last call to x gave a held series. */
  get holding(): boolean {
    return this.helds.size > 0;
  }

  /**
   * @param x - the x series of the line.
   * @param xTime - the time of each series of x, or undefined when unknown.
   * @param y - the y series of the line.
   * @param yTime - the time of each series of y, or undefined when unknown.
   * @param lookBack - x's samples before its first sample. A y sample before x's first
   * sample holds them, and so does the limit of a y sample with one sample of x at or
   * before it.
   * @returns the x series that pair with the series of y by alignment: those of x on a
   * clock of y, and held series for each y series that no x series pairs with. It
   * returns x when every y series has a series of x to pair with, or a time is unknown.
   * @throws {Error} if a y series holds x, and x has a variable length data type.
   */
  x(
    x: MultiSeries,
    xTime: MultiSeries | undefined,
    y: MultiSeries,
    yTime: MultiSeries | undefined,
    lookBack?: telem.LookBack,
  ): MultiSeries {
    this.keep(EMPTY);
    const xs = x.series;
    const ys = y.series;
    let anyHolds = false;
    for (let i = 0; i < ys.length && !anyHolds; i++) anyHolds = holds(xs, ys[i]);
    if (anyHolds && xs.some((s) => s.dataType.isVariable))
      throw new Error("cannot hold x of a variable length data type");
    const boundary = xTime == null ? null : lastStamp(xTime.series);
    if (!anyHolds || xTime == null || yTime == null || boundary == null) {
      this.release();
      return x;
    }
    const helds = new Map<Series, Held>();
    const out = xs.filter((s) => ys.some((t) => clocksMatch(s, t)));
    ys.forEach((s, i) => {
      const time = yTime.series[i];
      if (!holds(xs, s) || s.length === 0) return;
      const held = this.helds.get(s) ?? new Held(s);
      held.update(xs, xTime.series, time.data as BigInt64Array, boundary, lookBack);
      helds.set(s, held);
      out.push(...held.series);
    });
    this.helds.forEach((h, s) => {
      if (helds.get(s) !== h) h.release();
    });
    this.helds = helds;
    return new MultiSeries(out);
  }

  /**
   * @param x - the x series of a line whose x is a time, so its value at a stamp is the
   * stamp.
   * @param y - the y series of the line.
   * @param yTime - the time of each series of y, or undefined when unknown.
   * @returns the x series that pair with the series of y by alignment: those of x on a
   * clock of y, and the time of each other y series. It returns x when every y series
   * has a series of x to pair with, or the time of y is unknown.
   */
  stamps(x: MultiSeries, y: MultiSeries, yTime: MultiSeries | undefined): MultiSeries {
    const xs = x.series;
    const ys = y.series;
    if (yTime == null || !ys.some((s) => holds(xs, s))) {
      this.release();
      return x;
    }
    this.releaseHelds();
    const out = xs.filter((s) => ys.some((t) => clocksMatch(s, t)));
    const times: Series[] = [];
    ys.forEach((s, i) => {
      if (holds(xs, s)) times.push(yTime.series[i]);
    });
    this.keep(times);
    out.push(...times);
    return new MultiSeries(out);
  }

  /** Releases every series that the hold built or kept. */
  release(): void {
    this.releaseHelds();
    this.keep(EMPTY);
  }

  private releaseHelds(): void {
    this.helds.forEach((h) => h.release());
    this.helds.clear();
  }

  // Acquires times, then releases the time series that stamps gave before.
  private keep(times: readonly Series[]): void {
    if (times === this.stamped) return;
    times.forEach((s) => s.acquire());
    this.stamped.forEach((s) => s.release());
    this.stamped = times;
  }
}

// Returns the held values of y's samples [start, end), relative to offset.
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
  const cur = lastAtOrBefore(xTimes, stamps[start]);
  if (cur == null) return data.fill(NaN);
  const intervals = new Intervals();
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
    // At x's first sample, the intervals of its look-back set the limit.
    const limit = intervals.size === 0 && back != null ? back.edge : intervals.limit();
    data[i - start] =
      limit === 0 || Number(stamp - curStamp) <= limit ? read(cur.sample) : NaN;
  }
  return data;
};
