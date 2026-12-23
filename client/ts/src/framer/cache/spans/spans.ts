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

// The samples that one source gave a span. A sample that is not a number leaves no
// trace. end is just after the stamp of the last sample.
interface Tally {
  count: number;
  sum: number;
  min: number;
  max: number;
  first: number;
  end: bigint;
}

// A span keeps the samples it read apart from the ones it streamed, since one sample
// can arrive both ways.
interface Span {
  read?: Tally;
  streamed?: Tally;
}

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
  private readonly spans = new Map<number, Span>();

  constructor(private readonly props: SpansProps) {
    const { window, count } = props;
    const time =
      window.variant === "dynamic"
        ? BigInt(window.timeSpan)
        : new TimeRange(window.timeRange).span.valueOf();
    const spans = BigInt(Math.max(1, Math.ceil(count / this.pointsPerSpan)));
    this.width = maxOf((time + spans - 1n) / spans, MIN_WIDTH);
  }

  /** The points that one span with samples gives. */
  get pointsPerSpan(): number {
    return this.props.aggregation === "min_max" ? 2 : 1;
  }

  /** The time just after the newest sample, or null with no samples. */
  get end(): TimeStamp | null {
    const newest = this.spans.get(Math.max(...this.spans.keys()));
    if (newest == null) return null;
    return new TimeStamp(maxOf(newest.read?.end ?? 0n, newest.streamed?.end ?? 0n));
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
    this.fold("streamed", samples);
    this.slide();
  }

  /**
   * Replaces what earlier reads gave the spans of an aligned range. A span that ends by
   * committed was read whole, so the read replaces its streamed samples too.
   */
  replace(tr: TimeRange, reads: Timed[], committed: TimeStamp): void {
    const from = this.indexOf(tr.start.valueOf());
    const to = this.indexOf(tr.end.valueOf() - 1n);
    for (const [i, span] of this.spans) {
      if (i < from || i > to) continue;
      span.read = undefined;
      if (this.startOf(i + 1) <= committed.valueOf()) span.streamed = undefined;
      if (span.streamed == null) this.spans.delete(i);
    }
    reads.forEach((r) => this.fold("read", r));
    this.slide();
  }

  /** @returns the points of the window in time order. */
  points(): Timed {
    const { aggregation, window } = this.props;
    const per = this.pointsPerSpan;
    const values = new Float64Array(this.spans.size * per);
    const stamps = new BigInt64Array(this.spans.size * per);
    const { width } = this;
    // A point stays inside the window and does not pass the newest sample.
    const newest = (this.end?.valueOf() ?? 1n) - 1n;
    const oldest =
      window.variant === "static"
        ? new TimeRange(window.timeRange).start.valueOf()
        : 0n;
    const clamp = (t: bigint): bigint => minOf(maxOf(t, oldest), newest);
    let n = 0;
    const last = Math.max(...this.spans.keys());
    for (let i = Math.min(...this.spans.keys()); i <= last; i++) {
      const span = this.spans.get(i);
      if (span == null) continue;
      const { read, streamed } = span;
      const start = this.startOf(i);
      if (aggregation === "min_max") {
        // The pair sits evenly around the middle, where the other aggregations draw.
        stamps[n] = clamp(start + width / 4n);
        values[n++] = Math.min(read?.min ?? Infinity, streamed?.min ?? Infinity);
        stamps[n] = clamp(start + (3n * width) / 4n);
        values[n++] = Math.max(read?.max ?? -Infinity, streamed?.max ?? -Infinity);
        continue;
      }
      stamps[n] = clamp(start + width / 2n);
      if (aggregation === "decimate") values[n++] = (read ?? streamed)!.first;
      else {
        const { sum, count } =
          (read?.count ?? 0) >= (streamed?.count ?? 0) ? read! : streamed!;
        values[n++] = sum / count;
      }
    }
    const timeRange =
      n === 0 ? TimeRange.ZERO : new TimeRange(stamps[0], stamps[n - 1] + 1n);
    return {
      series: new Series({ data: values, dataType: DataType.FLOAT64, timeRange }),
      time: new Series({ data: stamps, dataType: DataType.TIMESTAMP, timeRange }),
    };
  }

  private indexOf(stamp: bigint): number {
    return Number(stamp / this.width);
  }

  private startOf(index: number): bigint {
    return BigInt(index) * this.width;
  }

  // Drops the spans before a dynamic window.
  private slide(): void {
    const { window } = this.props;
    const { end } = this;
    if (window.variant !== "dynamic" || end == null) return;
    const start = this.indexOf(end.valueOf() - BigInt(window.timeSpan));
    for (const i of this.spans.keys()) if (i < start) this.spans.delete(i);
  }

  private fold(side: keyof Span, { series, time }: Timed): void {
    const { data } = series;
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
        this.tally(at, side, data, i, i + 2, offset, 1, stamps[i + 1] + 1n);
      }
      return;
    }
    while (from < end) {
      const at = this.indexOf(stamps[from]);
      const to = Math.min(block.search(time, this.startOf(at + 1), from + 1), end);
      this.tally(at, side, data, from, to, offset, weight, stamps[to - 1] + 1n);
      from = to;
    }
  }

  // Adds the samples in [from, to) to one side of a span. Each stands for weight
  // samples of the channel.
  private tally(
    index: number,
    side: keyof Span,
    data: Series["data"],
    from: number,
    to: number,
    offset: number,
    weight: number,
    end: bigint,
  ): void {
    let held = this.spans.get(index)?.[side];
    for (let i = from; i < to; i++) {
      const v = Number(data[i]) + offset;
      if (Number.isNaN(v)) continue;
      if (held == null) {
        held = { count: 0, sum: 0, min: v, max: v, first: v, end };
        const span = this.spans.get(index);
        if (span != null) span[side] = held;
        else this.spans.set(index, { [side]: held });
      }
      held.count += weight;
      held.sum += v * weight;
      if (v < held.min) held.min = v;
      if (v > held.max) held.max = v;
    }
    if (held != null && end > held.end) held.end = end;
  }
}
