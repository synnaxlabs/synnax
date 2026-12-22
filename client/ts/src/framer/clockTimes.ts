// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { MultiSeries, Series } from "@synnaxlabs/x";

// Time series of one alignment multiple, sorted by alignment. ends holds, for each, the
// highest end of it and the ones before it, where a search back can stop.
interface Sorted {
  times: Series[];
  starts: bigint[];
  ends: bigint[];
}

const sort = (times: Series[]): Sorted => {
  // The search goes from high to low, so of the series that start at one alignment, the
  // first one added must come last.
  const sorted = times.toReversed().sort((a, b) => Number(a.alignment - b.alignment));
  let end = 0n;
  const ends = sorted.map((t) => {
    const own = t.alignment + BigInt(t.length) * t.alignmentMultiple;
    if (own > end) end = own;
    return end;
  });
  return { times: sorted, starts: sorted.map((t) => t.alignment), ends };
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

/**
 * The time series of one clock, which must not grow once added. Finding the time of a
 * series takes a binary search.
 */
export class ClockTimes {
  private readonly times = new Set<Series>();
  // The series by alignment multiple, or null until the first search after an add.
  private sorted: Map<bigint, Sorted> | null = null;

  /** Adds each time series that it does not hold. */
  add(times: Iterable<Series>): void {
    for (const t of times) this.times.add(t);
    this.sorted = null;
  }

  [Symbol.iterator](): Iterator<Series> {
    return this.times.values();
  }

  /**
   * @returns the stamps at the alignments of series, or null when one is missing. They
   * can come from several time series: a read that asks for an index gives its samples in
   * the steps of the index, not in those of the channels on it.
   */
  at(series: Series): Series | null {
    const step = series.alignmentMultiple;
    this.sorted ??= new Map(
      [...Map.groupBy(this.times, (t) => t.alignmentMultiple)].map(([m, times]) => [
        m,
        sort(times),
      ]),
    );
    const sorted = this.sorted.get(step);
    if (sorted == null) return null;
    const pieces: Series[] = [];
    let at = series.alignment;
    let left = series.length;
    do {
      const piece = longest(sorted, at, left, step);
      if (piece == null || (piece.length === 0 && left > 0)) return null;
      pieces.push(piece);
      at += BigInt(piece.length) * step;
      left -= piece.length;
    } while (left > 0);
    if (pieces.length === 1) return pieces[0];
    const { data, dataType, timeRange } = new MultiSeries(pieces);
    return new Series({
      data,
      dataType,
      timeRange,
      alignment: series.alignment,
      alignmentMultiple: step,
      clock: series.clock,
    });
  }
}

// Returns the most stamps from at on, up to count, that one of the time series holds.
const longest = (
  { times, starts, ends }: Sorted,
  at: bigint,
  count: number,
  step: bigint,
): Series | null => {
  let held: Series | null = null;
  let from = 0;
  let taken = -1;
  for (let i = countUpTo(starts, at) - 1; i >= 0 && ends[i] >= at; i--) {
    const start = at - starts[i];
    if (start % step !== 0n) continue;
    const offset = Number(start / step);
    const n = Math.min(count, times[i].length - offset);
    if (n <= taken) continue;
    [held, from, taken] = [times[i], offset, n];
    if (taken === count) break;
  }
  return held?.sub(from, from + taken) ?? null;
};
