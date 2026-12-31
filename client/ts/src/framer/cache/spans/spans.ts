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
  DataType,
  POINTS_PER_GROUP,
  Series,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";

import { block } from "@/framer/cache/block";

/** Samples of a channel with the stamp of each. */
export interface Timed {
  series: Series;
  time: Series;
}

// The samples that one source gave the spans, by the slot of each. A span with a count
// of zero has none. A sample that is not a number leaves no trace.
interface Tallies {
  counts: Uint32Array;
  // The sum of an average, the least of a min_max, or the first of a decimate.
  values: Float64Array;
  // The greatest of a min_max. Empty for the others.
  maxes: Float64Array;
  // The time just after the last sample.
  ends: BigInt64Array;
}

const createTallies = (slots: number, aggregation: Aggregation): Tallies => ({
  counts: new Uint32Array(slots),
  values: new Float64Array(slots),
  maxes: new Float64Array(aggregation === "min_max" ? slots : 0),
  ends: new BigInt64Array(slots),
});

// The narrowest span. An index of it is exact in a number for any stamp.
const MIN_WIDTH = TimeSpan.MICROSECOND.valueOf();

const maxOf = (a: bigint, b: bigint): bigint => (a > b ? a : b);
const minOf = (a: bigint, b: bigint): bigint => (a < b ? a : b);

export interface SpansProps {
  window: Window;
  count: number;
  aggregation: Aggregation;
}

/**
 * Reduces the samples of a window into spans of equal time, whose edges stay fixed
 * while the window moves. A dynamic window ends at its newest sample.
 */
export class Spans {
  /** The time that one span covers, in nanoseconds. */
  readonly width: bigint;
  // The spans in memory end at head, and each sits in the slot of its index modulo the
  // slots. head is null with no samples.
  private readonly slots: number;
  private head: number | null = null;
  // A span keeps the samples it read apart from the ones it streamed, since one sample
  // can arrive both ways.
  private readonly read: Tallies;
  private readonly streamed: Tallies;
  // The stamp of each point, by slot. It is fixed for a span, so a read only copies it.
  private readonly stamps: BigInt64Array;
  // The units of the samples so far.
  private readonly units: Pick<Series, "unit" | "unitKey">[] = [];
  // The position in units of the unit of each span, by slot. It keeps a read cheap.
  private readonly unitOf: Uint16Array;

  constructor(private readonly props: SpansProps) {
    const { window, count } = props;
    const time =
      window.variant === "dynamic"
        ? BigInt(window.timeSpan)
        : new TimeRange(window.timeRange).span.valueOf();
    const spans = BigInt(Math.max(1, Math.ceil(count / this.pointsPerSpan)));
    this.width = maxOf((time + spans - 1n) / spans, MIN_WIDTH);
    // The window can start and end inside a span.
    this.slots = Number(spans) + 1;
    this.read = createTallies(this.slots, props.aggregation);
    this.streamed = createTallies(this.slots, props.aggregation);
    this.stamps = new BigInt64Array(this.slots * this.pointsPerSpan);
    this.unitOf = new Uint16Array(this.slots);
  }

  /** The points that one span with samples gives. */
  get pointsPerSpan(): number {
    return POINTS_PER_GROUP[this.props.aggregation];
  }

  /** The time just after the newest sample, or null with no samples. */
  get end(): TimeStamp | null {
    if (this.head == null) return null;
    const slot = this.head % this.slots;
    return new TimeStamp(maxOf(this.read.ends[slot], this.streamed.ends[slot]));
  }

  /** @returns the range moved out to the edges of its spans, inside a static window. */
  align(tr: TimeRange): TimeRange {
    const { window } = this.props;
    let start = this.startOf(this.indexOf(tr.start.valueOf()));
    let end = this.startOf(this.indexOf(tr.end.valueOf() - 1n) + 1);
    if (window.variant === "static") {
      const bound = new TimeRange(window.timeRange);
      start = maxOf(start, bound.start.valueOf());
      end = minOf(end, bound.end.valueOf());
    }
    return new TimeRange(start, end);
  }

  /** @returns how many spans the range touches. */
  countIn(tr: TimeRange): number {
    return this.indexOf(tr.end.valueOf() - 1n) - this.indexOf(tr.start.valueOf()) + 1;
  }

  /** Adds streamed samples. */
  add(samples: Timed): void {
    this.fold(this.streamed, samples);
  }

  /**
   * Replaces what earlier reads gave the spans of an aligned range. A span that ends by
   * committed was read whole, so the read replaces its streamed samples too.
   */
  replace(tr: TimeRange, reads: Timed[], committed: TimeStamp): void {
    const from = this.indexOf(tr.start.valueOf());
    const to = this.indexOf(tr.end.valueOf() - 1n);
    if (this.head != null)
      for (let i = Math.max(from, this.tail); i <= Math.min(to, this.head); i++) {
        this.clear(this.read, i);
        if (this.startOf(i + 1) <= committed.valueOf()) this.clear(this.streamed, i);
      }
    // The head moves back to the newest span left, so older spans fit again.
    const { tail } = this;
    while (this.head != null && this.isEmpty(this.head))
      this.head = this.head > tail ? this.head - 1 : null;
    reads.forEach((r) => this.fold(this.read, r));
  }

  /**
   * @returns the points of the window in time order, as one series for each stretch of
   * one unit. A span that holds samples in two units gives the points of the newest.
   */
  points(): Timed[] {
    const { aggregation, window } = this.props;
    const { read, streamed, head, slots, pointsPerSpan: per } = this;
    const values = new Float64Array(slots * per);
    const stamps = new BigInt64Array(slots * per);
    const end = this.end?.valueOf() ?? 1n;
    let i = this.tail;
    if (window.variant === "dynamic")
      i = Math.max(i, this.indexOf(maxOf(end - BigInt(window.timeSpan), 0n)));
    let n = 0;
    // The unit and the first point of each stretch of one unit.
    const stretches: [unit: number, from: number][] = [];
    const { units, unitOf } = this;
    let current = -1;
    for (; head != null && i <= head; i++) {
      const slot = i % slots;
      const reads = read.counts[slot];
      const streams = streamed.counts[slot];
      if (reads === 0 && streams === 0) continue;
      if (unitOf[slot] !== current) {
        current = unitOf[slot];
        stretches.push([current, n]);
      }
      stamps[n] = this.stamps[slot * per];
      if (aggregation === "average") {
        const { values: sums } = reads >= streams ? read : streamed;
        values[n++] = sums[slot] / Math.max(reads, streams);
      } else if (aggregation === "decimate")
        values[n++] = (reads === 0 ? streamed : read).values[slot];
      else {
        const [least, greatest] = [n++, n++];
        stamps[greatest] = this.stamps[slot * per + 1];
        if (reads === 0 || streams === 0) {
          const side = reads === 0 ? streamed : read;
          values[least] = side.values[slot];
          values[greatest] = side.maxes[slot];
        } else {
          values[least] = Math.min(read.values[slot], streamed.values[slot]);
          values[greatest] = Math.max(read.maxes[slot], streamed.maxes[slot]);
        }
      }
    }
    // A point does not pass the newest sample, and stays inside a static window. Only
    // the spans at the ends can.
    for (let j = 0; j < Math.min(per, n); j++) {
      if (window.variant === "static") {
        const { start } = new TimeRange(window.timeRange);
        stamps[j] = maxOf(stamps[j], start.valueOf());
      }
      stamps[n - 1 - j] = minOf(stamps[n - 1 - j], end - 1n);
    }
    return stretches.map(([unit, from], at) => {
      const to = stretches.at(at + 1)?.[1] ?? n;
      const timeRange = new TimeRange(stamps[from], stamps[to - 1] + 1n);
      return {
        series: new Series({
          data: values.subarray(from, to),
          dataType: DataType.FLOAT64,
          timeRange,
          ...units[unit],
        }),
        time: new Series({
          data: stamps.subarray(from, to),
          dataType: DataType.TIMESTAMP,
          timeRange,
        }),
      };
    });
  }

  private indexOf(stamp: bigint): number {
    return Number(stamp / this.width);
  }

  private startOf(index: number): bigint {
    return BigInt(index) * this.width;
  }

  // The oldest span that the slots can hold.
  private get tail(): number {
    return Math.max(0, (this.head ?? 0) - this.slots + 1);
  }

  private isEmpty(index: number): boolean {
    const slot = index % this.slots;
    return this.read.counts[slot] === 0 && this.streamed.counts[slot] === 0;
  }

  private clear({ counts, ends }: Tallies, index: number): void {
    const slot = index % this.slots;
    counts[slot] = 0;
    ends[slot] = 0n;
  }

  // A pair sits evenly around the middle of its span, where a single point sits.
  private stamp(index: number): void {
    const start = this.startOf(index);
    const at = (index % this.slots) * this.pointsPerSpan;
    if (this.pointsPerSpan === 1) this.stamps[at] = start + this.width / 2n;
    else {
      this.stamps[at] = start + this.width / 4n;
      this.stamps[at + 1] = start + (3n * this.width) / 4n;
    }
  }

  // Moves the head up to a span, which drops the spans that lose their slots.
  private advance(index: number): void {
    if (this.head != null)
      for (let i = Math.max(this.head + 1, index - this.slots + 1); i <= index; i++) {
        this.clear(this.read, i);
        this.clear(this.streamed, i);
      }
    this.head = index;
  }

  // Gives a span the unit of its samples. A span holds one unit, so newer samples in
  // another one replace what it has, and older ones do not enter.
  private takesUnit(index: number, { unit, unitKey }: Series, end: bigint): boolean {
    const slot = index % this.slots;
    const { units, unitOf } = this;
    let at = units.findIndex((u) => u.unit === unit && u.unitKey === unitKey);
    if (at === -1) at = units.push({ unit, unitKey }) - 1;
    if (unitOf[slot] === at) return true;
    if (!this.isEmpty(index)) {
      if (end < maxOf(this.read.ends[slot], this.streamed.ends[slot])) return false;
      this.clear(this.read, index);
      this.clear(this.streamed, index);
    }
    unitOf[slot] = at;
    return true;
  }

  private fold(side: Tallies, { series, time }: Timed): void {
    const stamps = time.data as BigInt64Array;
    const offset = Number(series.sampleOffset);
    const weight = Number(series.alignmentMultiple);
    let from = 0;
    let end = series.length;
    if (this.props.window.variant === "static") {
      const bound = new TimeRange(this.props.window.timeRange);
      from = block.search(time, bound.start.valueOf());
      end = block.search(time, bound.end.valueOf(), from);
    }
    // The Core reduces a min_max group to a pair, which belongs to one span.
    if (this.props.aggregation === "min_max" && weight > 1) {
      for (let i = from - (from % 2); i + 1 < series.length && i < end; i += 2) {
        const middle = (stamps[i] + stamps[i + 1]) / 2n;
        const at = this.indexOf(middle);
        this.tally(at, side, series, i, i + 2, offset, 1, stamps[i + 1] + 1n);
      }
      return;
    }
    if (from >= end) return;
    // A live frame seldom crosses the edge of a span.
    const last = this.indexOf(stamps[end - 1]);
    while (from < end) {
      const at = this.indexOf(stamps[from]);
      const to =
        at === last
          ? end
          : Math.min(block.search(time, this.startOf(at + 1), from + 1), end);
      this.tally(at, side, series, from, to, offset, weight, stamps[to - 1] + 1n);
      from = to;
    }
  }

  // Adds the samples in [from, to) to one side of a span. Each stands for weight
  // samples of the channel.
  private tally(
    index: number,
    side: Tallies,
    series: Series,
    from: number,
    to: number,
    offset: number,
    weight: number,
    end: bigint,
  ): void {
    if (this.head != null && index < this.tail) return;
    const { aggregation } = this.props;
    const { data } = series;
    let added = 0;
    let sum = 0;
    let first = NaN;
    let min = Infinity;
    let max = -Infinity;
    for (let i = from; i < to; i++) {
      const v = Number(data[i]) + offset;
      if (Number.isNaN(v)) continue;
      if (added === 0) first = v;
      added += weight;
      sum += v * weight;
      if (v < min) min = v;
      if (v > max) max = v;
    }
    if (added === 0) return;
    if (this.head == null || index > this.head) this.advance(index);
    if (!this.takesUnit(index, series, end)) return;
    if (this.isEmpty(index)) this.stamp(index);
    const slot = index % this.slots;
    const { counts, values, maxes, ends } = side;
    const held = counts[slot] > 0;
    if (aggregation === "average") values[slot] = held ? values[slot] + sum : sum;
    else if (aggregation === "decimate") values[slot] = held ? values[slot] : first;
    else {
      values[slot] = held ? Math.min(values[slot], min) : min;
      maxes[slot] = held ? Math.max(maxes[slot], max) : max;
    }
    counts[slot] += added;
    ends[slot] = maxOf(ends[slot], end);
  }
}
