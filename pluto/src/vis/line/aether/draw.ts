// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type bounds,
  type MultiSeries,
  type scale,
  type Series,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type unit,
} from "@synnaxlabs/x";

import { convert } from "@/vis/line/aether/convert";
import { pair } from "@/vis/line/aether/pair";

export const DEFAULT_OVERLAP_THRESHOLD = TimeSpan.milliseconds(2);

export interface DrawOperation {
  x: Series;
  y: Series;
  xOffset: number;
  yOffset: number;
  count: number;
  /** The time span the op draws: where its x and y series overlap. */
  span: TimeRange;
  /** The clock of the op's y series. */
  clock: number;
  /** The stretch of the op's y series, or undefined when it is unknown. */
  stretch?: bigint;
  /** Turns the y samples into the unit of the axis. Absent draws them as recorded. */
  conversion?: unit.Conversion;
  /**
   * True for the op of a partial group, which a reducer builds again as samples
   * arrive. It holds 3 points at most, so it draws from the CPU and owns no GL buffer.
   */
  tail?: boolean;
}

/**
 * @param yStretches - the stretch of each series of ySeries, in its order, or
 * undefined when one is unknown.
 * @returns the ops that draw each pair of x and y series.
 */
export const buildDrawOperations = (
  xSeries: MultiSeries,
  ySeries: MultiSeries,
  overlapThreshold: TimeSpan,
  yStretches?: bigint[],
): DrawOperation[] => {
  const stretches = new Map<Series, bigint>();
  yStretches?.forEach((s, i) => stretches.set(ySeries.series[i], s));
  const ops: DrawOperation[] = [];
  pair.forEach(xSeries.series, ySeries.series, overlapThreshold, (x, y, start, end) => {
    const mult = x.alignmentMultiple;
    ops.push({
      x,
      y,
      xOffset: Number((start - x.alignment) / mult),
      yOffset: Number((start - y.alignment) / mult),
      count: Number((end - start) / mult),
      span: new TimeRange(
        TimeStamp.max(x.timeRange.start, y.timeRange.start),
        TimeStamp.min(x.timeRange.end, y.timeRange.end),
      ),
      clock: y.clock,
      stretch: stretches.get(y),
    });
  });
  return ops;
};

/**
 * @returns the [first, count] vertex ranges of op that hold only finite x and y
 * samples. A range with one vertex draws no segment, so it is left out.
 */
export const finiteRuns = (op: DrawOperation): Array<[number, number]> => {
  const total = op.count;
  const gaps = [
    ...nonFiniteVertices(op.x, op.xOffset, total),
    ...nonFiniteVertices(op.y, op.yOffset, total),
  ].sort((a, b) => a.lower - b.lower);
  const runs: Array<[number, number]> = [];
  let first = 0;
  for (const { lower, upper } of gaps) {
    if (lower - first > 1) runs.push([first, lower - first]);
    first = Math.max(first, upper);
  }
  if (total - first > 1) runs.push([first, total - first]);
  return runs;
};

const nonFiniteVertices = (
  series: Series,
  offset: number,
  total: number,
): bounds.Bounds[] => {
  const vertices: bounds.Bounds[] = [];
  for (const { lower, upper } of series.nonFiniteRanges) {
    const v = {
      lower: Math.max(0, lower - offset),
      upper: Math.min(total, upper - offset),
    };
    if (v.lower >= total) break;
    if (v.lower < v.upper) vertices.push(v);
  }
  return vertices;
};

/** @returns the y value of sample i of op, in the unit of the axis. */
export const valueAt = ({ y, yOffset, conversion }: DrawOperation, i: number): number =>
  convert.value(Number(y.at(yOffset + i, true)), conversion);

/** @returns true when b starts in time where a ends. */
export const touching = (a: DrawOperation, b: DrawOperation): boolean =>
  a.span.end.equals(b.span.start);

// Returns true when a line may join b to a, where b starts after a in time.
const joins = (a: DrawOperation, b: DrawOperation): boolean =>
  touching(a, b) ||
  (a.stretch != null &&
    a.clock === b.clock &&
    a.stretch === b.stretch &&
    a.span.end.beforeEq(b.span.start));

// Pushes the decimal x and y of the segment from sample i of a to sample j of b onto
// vertices, unless an end is not finite.
const pushSegment = (
  vertices: number[],
  s: scale.XY,
  a: DrawOperation,
  i: number,
  b: DrawOperation,
  j: number,
): void => {
  const segment = [
    s.x.pos(Number(a.x.at(a.xOffset + i, true))),
    s.y.pos(valueAt(a, i)),
    s.x.pos(Number(b.x.at(b.xOffset + j, true))),
    s.y.pos(valueAt(b, j)),
  ];
  if (segment.every(Number.isFinite)) vertices.push(...segment);
};

// finiteX returns the x of sample i of op, or NaN when its x or y is not finite.
const finiteX = (op: DrawOperation, i: number): number => {
  const x = Number(op.x.at(op.xOffset + i, true));
  const y = Number(op.y.at(op.yOffset + i, true));
  return Number.isFinite(y) ? x : NaN;
};

/**
 * @returns true when the line of ops has a stroke at target: a point at target, or a
 * segment between two points on each side of it. A gap between ops that
 * {@link bridgeVertices} does not join has no stroke.
 */
export const strokesAt = (ops: DrawOperation[], target: number): boolean => {
  for (const op of ops) {
    const j = pair.search(op.x, target) - op.xOffset;
    if (j < 0 || j >= op.count) continue;
    const x = finiteX(op, j);
    if (x === target || (j > 0 && x > target && finiteX(op, j - 1) <= target))
      return true;
  }
  const sorted = ops.toSorted((a, b) => TimeStamp.sort(a.span.start, b.span.start));
  for (let i = 1; i < sorted.length; i++) {
    const a = sorted[i - 1];
    const b = sorted[i];
    if (a.count === 0 || b.count === 0 || !joins(a, b)) continue;
    if (finiteX(a, a.count - 1) <= target && target <= finiteX(b, 0)) return true;
  }
  return false;
};

/**
 * @returns interleaved decimal x and y of the segments joining each op to the next in
 * time, then of each segment of each tail, leaving out any segment with a non-finite
 * end. Ops that touch always join. Ops of one clock and one known stretch also join
 * across a gap. Ops that overlap hold the same span twice, so a joining segment would
 * run back in time.
 */
export const bridgeVertices = (ops: DrawOperation[], s: scale.XY): Float32Array => {
  const vertices: number[] = [];
  const sorted = ops.toSorted((a, b) => TimeStamp.sort(a.span.start, b.span.start));
  for (let i = 1; i < sorted.length; i++) {
    const a = sorted[i - 1];
    const b = sorted[i];
    if (joins(a, b)) pushSegment(vertices, s, a, Math.max(a.count - 1, 0), b, 0);
  }
  for (const op of ops)
    if (op.tail === true)
      for (let i = 1; i < op.count; i++) pushSegment(vertices, s, op, i - 1, op, i);
  return new Float32Array(vertices);
};
