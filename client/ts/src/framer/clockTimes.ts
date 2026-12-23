// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { MultiSeries, Series } from "@synnaxlabs/x";

import { ValidationError } from "@/errors";

// Time series of one scope and alignment multiple, sorted by alignment, with the first
// one added first where two start at one alignment. ends holds, for each, the highest
// end of it and the ones before it, where a search back can stop.
interface Sorted {
  times: Series[];
  starts: bigint[];
  ends: bigint[];
}

// The stamps that one time series holds of the samples searched, with the position of
// the first one.
interface Piece {
  start: number;
  time: Series;
}

const sort = (times: Series[]): Sorted => {
  const sorted = times.toSorted((a, b) => Number(a.alignment - b.alignment));
  let end = 0n;
  const ends = sorted.map((t) => {
    const own = t.alignment + BigInt(t.length) * t.alignmentMultiple;
    if (own > end) end = own;
    return end;
  });
  return { times: sorted, starts: sorted.map((t) => t.alignment), ends };
};

const group = (
  times: Iterable<Series>,
): Map<symbol | undefined, Map<bigint, Sorted>> => {
  const scopes = Map.groupBy(times, (t) => t.scope);
  return new Map(
    [...scopes].map(([scope, scoped]) => {
      const steps = Map.groupBy(scoped, (t) => t.alignmentMultiple);
      return [scope, new Map([...steps].map(([step, ts]) => [step, sort(ts)]))];
    }),
  );
};

// Returns how many of starts, in ascending order, are at or below at.
const countUpTo = (starts: bigint[], at: bigint): number => {
  let lo = 0;
  let hi = starts.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (starts[mid] <= at) lo = mid + 1;
    else hi = mid;
  }
  return lo;
};

// Returns the first time series that starts at an alignment and holds count stamps.
const startingAt = (
  { times, starts }: Sorted,
  at: bigint,
  count: number,
): Series | null => {
  for (let i = countUpTo(starts, at - 1n); starts[i] === at; i++)
    if (times[i].length === count) return times[i];
  return null;
};

// Returns the stamps that each time series holds of the count samples from at on.
const overlapping = (
  { times, starts, ends }: Sorted,
  at: bigint,
  count: number,
  step: bigint,
): Piece[] => {
  const pieces: Piece[] = [];
  const last = at + BigInt(Math.max(count - 1, 0)) * step;
  for (let i = countUpTo(starts, last) - 1; i >= 0 && ends[i] >= at; i--) {
    if ((at - starts[i]) % step !== 0n) continue;
    const offset = Number((at - starts[i]) / step);
    const from = Math.max(offset, 0);
    const to = Math.min(offset + count, times[i].length);
    if (to > from || (count === 0 && to === from))
      pieces.push({ start: from - offset, time: times[i].sub(from, to) });
  }
  return pieces;
};

/**
 * The time series of one clock, which must not grow once added. Finding the time of a
 * series takes a binary search.
 */
export class ClockTimes {
  private readonly times = new Set<Series>();
  // The series by scope and alignment multiple, or null until the first search after an
  // add.
  private sorted: ReturnType<typeof group> | null = null;

  /** Adds each time series that it does not hold. */
  add(times: Iterable<Series>): void {
    for (const t of times) this.times.add(t);
    this.sorted = null;
  }

  [Symbol.iterator](): Iterator<Series> {
    return this.times.values();
  }

  /**
   * @returns the stamps at the alignments of series, or null when the time series in
   * its scope do not hold every one. They can come from several time series: a read
   * that asks for an index gives its samples in the steps of the index, not in those of
   * the channels on it.
   * @throws {ValidationError} if two time series hold different stamps for a sample.
   */
  at(series: Series): Series | null {
    const { alignment, alignmentMultiple: step, length: count } = series;
    this.sorted ??= group(this.times);
    const sorted = this.sorted.get(series.scope)?.get(step);
    if (sorted == null) return null;
    const same = startingAt(sorted, alignment, count);
    if (same != null) return same;
    const pieces = overlapping(sorted, alignment, count, step);
    const whole = pieces.find(({ time }) => time.length === count)?.time ?? null;
    if (pieces.length < 2) return whole;
    const stamps = new BigInt64Array(count);
    const held = new Uint8Array(count);
    pieces.forEach(({ start, time }) => {
      const data = time.data as BigInt64Array;
      for (let i = 0; i < data.length; i++) {
        const at = start + i;
        if (held[at] === 1 && stamps[at] !== data[i])
          throw new ValidationError(
            "The frame holds two times for one sample, because it joins reads that " +
              "overlap. Take the time of each read from its own frame.",
          );
        stamps[at] = data[i];
        held[at] = 1;
      }
    });
    if (whole != null) return whole;
    if (held.includes(0)) return null;
    // The search goes from high to low.
    const { dataType, timeRange } = new MultiSeries(
      pieces.toReversed().map(({ time }) => time),
    );
    return new Series({
      data: stamps,
      dataType,
      timeRange,
      alignment,
      alignmentMultiple: step,
      clock: series.clock,
    });
  }
}
