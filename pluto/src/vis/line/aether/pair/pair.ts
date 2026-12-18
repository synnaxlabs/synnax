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
  bounds,
  type MultiSeries,
  type Series,
  type TimeSpan,
} from "@synnaxlabs/x";

// Dynamic buffering can lead to very slight, unintended overlaps, so time ranges only
// pair when they overlap by a threshold. A range inside the other, or equal to it,
// always pairs, as series from one write can span less than the threshold, and a held
// series is inside its y series.
const timesOverlap = (x: Series, y: Series, overlapThreshold: TimeSpan): boolean =>
  y.timeRange.contains(x.timeRange) ||
  x.timeRange.contains(y.timeRange) ||
  x.timeRange.overlapsWith(y.timeRange, overlapThreshold);

// Alignments of two clocks have no shared meaning. Clock 0 is no clock, as from a Core
// with no clock keys, so its alignments pair with those of every clock.
export const clocksMatch = (x: Series, y: Series): boolean =>
  x.clock === y.clock || x.clock === 0 || y.clock === 0;

// Returns the series in alignment order, copying them only when they are out of order.
const byAlignment = (series: Series[]): Series[] => {
  for (let i = 1; i < series.length; i++)
    if (series[i].alignment < series[i - 1].alignment)
      return series.toSorted((a, b) =>
        a.alignment < b.alignment ? -1 : a.alignment > b.alignment ? 1 : 0,
      );
  return series;
};

/**
 * Calls f with each x and y series that pair, along with the alignments [start, end)
 * they share. Series pair when they are on one clock or either has no clock, share
 * alignments, step through them equally, and their time ranges overlap by
 * overlapThreshold, or one lies within the other.
 *
 * Pairs come in alignment order: x by x, then y by y, when no list holds two series
 * that overlap in alignment. The cost is linear in the series and the pairs.
 */
export const forEach = (
  xs: Series[],
  ys: Series[],
  overlapThreshold: TimeSpan,
  f: (x: Series, y: Series, start: bigint, end: bigint) => void,
): void => {
  const pair = (x: Series, y: Series): void => {
    const start = x.alignment > y.alignment ? x.alignment : y.alignment;
    const xUpper = x.alignmentBounds.upper;
    const yUpper = y.alignmentBounds.upper;
    const end = xUpper < yUpper ? xUpper : yUpper;
    if (
      end > start &&
      clocksMatch(x, y) &&
      x.alignmentMultiple === y.alignmentMultiple &&
      timesOverlap(x, y, overlapThreshold)
    )
      f(x, y, start, end);
  };
  xs = byAlignment(xs);
  ys = byAlignment(ys);
  let i = 0;
  let j = 0;
  // A forward scan: the series that starts first pairs with each series of the other
  // list that starts before it ends, so overlaps inside a list still pair.
  while (i < xs.length && j < ys.length)
    if (xs[i].alignment <= ys[j].alignment) {
      const x = xs[i++];
      const { upper } = x.alignmentBounds;
      for (let k = j; k < ys.length && ys[k].alignment < upper; k++) pair(x, ys[k]);
    } else {
      const y = ys[j++];
      const { upper } = y.alignmentBounds;
      for (let k = i; k < xs.length && xs[k].alignment < upper; k++) pair(xs[k], y);
    }
};

// Returns the first index at or after i outside every range of gaps.
const skipGaps = (gaps: readonly Readonly<bounds.Bounds>[], i: number): number => {
  const g = array.partitionPoint(gaps.length, (k) => gaps[k].upper > i);
  return g < gaps.length && gaps[g].lower <= i ? gaps[g].upper : i;
};

/**
 * @param gaps - x.nonFiniteRanges, which a caller that searches x more than once reads
 * once, as each read allocates.
 * @returns the index of the first finite sample of x at or above value, or the length
 * of x when there is none. The finite samples of x must ascend. A line draws no point
 * at a non-finite x, such as a held x of NaN, so the search passes over them.
 */
export const search = (
  x: Series,
  value: number,
  gaps: readonly Readonly<bounds.Bounds>[] = x.nonFiniteRanges,
): number => (gaps.length === 0 ? x.binarySearch(value) : searchGaps(x, gaps, value));

// The closure is in its own function, so a search of a finite x makes no context.
const searchGaps = (
  x: Series,
  gaps: readonly Readonly<bounds.Bounds>[],
  value: number,
): number => {
  const i = array.partitionPoint(x.length, (j) => {
    const f = skipGaps(gaps, j);
    return f === x.length || !(Number(x.at(f, true)) < value);
  });
  return skipGaps(gaps, i);
};

/**
 * @param gaps - x.nonFiniteRanges, as in {@link search}.
 * @returns the index of the first finite sample of x at or after i, or the length of x
 * if there is none.
 */
export const finiteFrom = (
  x: Series,
  i: number,
  gaps: readonly Readonly<bounds.Bounds>[] = x.nonFiniteRanges,
): number => Math.min(skipGaps(gaps, i), x.length);

/**
 * @param gaps - x.nonFiniteRanges, as in {@link search}.
 * @returns the index of the last finite sample of x before i, or -1 if there is none.
 */
export const finiteBefore = (
  x: Series,
  i: number,
  gaps: readonly Readonly<bounds.Bounds>[] = x.nonFiniteRanges,
): number => {
  const g = array.partitionPoint(gaps.length, (k) => gaps[k].upper >= i);
  return g < gaps.length && gaps[g].lower < i ? gaps[g].lower - 1 : i - 1;
};

/**
 * @returns the y index range [lo, hi) of the shared alignments [start, end) whose x
 * value falls inside the window, or null when there is none.
 */
const clip = (
  x: Series,
  gaps: readonly Readonly<bounds.Bounds>[],
  y: Series,
  xWindow: bounds.Bounds,
  start: bigint,
  end: bigint,
): [number, number] | null => {
  if (y.dataType.isVariable) return null;
  const mult = x.alignmentMultiple;
  const xLo = search(x, xWindow.lower, gaps);
  let xHi = search(x, xWindow.upper, gaps);
  if (xHi < x.length && Number(x.at(xHi, true)) === xWindow.upper) xHi++;
  const winStart = x.alignment + BigInt(xLo) * mult;
  const winEnd = x.alignment + BigInt(xHi) * mult;
  const s = winStart > start ? winStart : start;
  const e = winEnd < end ? winEnd : end;
  if (e <= s) return null;
  return [Number((s - y.alignment) / mult), Number((e - y.alignment) / mult)];
};

/**
 * @param xData - the x (timestamp) series.
 * @param yData - the y series, paired with x by {@link forEach}.
 * @param xWindow - the x range to bound over.
 * @param overlapThreshold - minimum time range overlap for an x/y pair to count.
 * @param fallback - returned when no paired sample falls inside the window.
 * @returns the bounds of y samples whose paired x value falls inside the window.
 */
export const windowBounds = (
  xData: MultiSeries,
  yData: MultiSeries,
  xWindow: bounds.Bounds,
  overlapThreshold: TimeSpan,
  fallback: bounds.Bounds,
): bounds.Bounds => {
  const result = { lower: Infinity, upper: -Infinity };
  forEach(xData.series, yData.series, overlapThreshold, (x, y, start, end) => {
    const gaps = x.nonFiniteRanges;
    const range = clip(x, gaps, y, xWindow, start, end);
    if (range == null) return;
    // A y sample with a non-finite x draws no point.
    let from = range[0];
    if (gaps.length > 0) {
      const offset = Number((x.alignment - y.alignment) / x.alignmentMultiple);
      for (let g = 0; g < gaps.length; g++) {
        const lower = gaps[g].lower + offset;
        const upper = gaps[g].upper + offset;
        if (lower >= range[1]) break;
        if (upper <= from) continue;
        extend(result, y, from, lower);
        from = upper;
      }
    }
    extend(result, y, from, range[1]);
  });
  return bounds.isFinite(result) ? result : fallback;
};

// Widens b to the bounds of y's samples [from, to).
const extend = (b: bounds.Bounds, y: Series, from: number, to: number): void => {
  if (to <= from) return;
  const { lower, upper } = y.boundsFor(from, to);
  if (lower < b.lower) b.lower = lower;
  if (upper > b.upper) b.upper = upper;
};
