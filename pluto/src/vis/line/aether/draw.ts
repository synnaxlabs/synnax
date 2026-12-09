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
  type xy,
} from "@synnaxlabs/x";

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
  /**
   * True when the op goes on from the last sample of the op before it in time, as the
   * tail of a reduced op does. The two hold the same span, so only this joins them.
   */
  continues?: boolean;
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

/** The ops of a line in time order, and whether the line joins each op to the next. */
export interface Chain {
  ops: DrawOperation[];
  /** joined[i] is true when the line joins ops[i] to ops[i + 1]. */
  joined: boolean[];
}

/**
 * @returns ops in time order, and whether the line joins each op to the next. Ops that
 * touch always join, as does an op to the op it continues. Ops of one clock and one
 * known stretch also join across a gap. Other ops that overlap hold the same span
 * twice, so a joining segment would run back in time. Ops do not join when the last
 * sample of the first or the first sample of the second is not finite.
 */
export const chain = (ops: DrawOperation[]): Chain => {
  const sorted = ops.toSorted((a, b) => TimeStamp.sort(a.span.start, b.span.start));
  const finite = (op: DrawOperation, i: number): boolean =>
    Number.isFinite(Number(op.x.at(op.xOffset + i, true))) &&
    Number.isFinite(Number(op.y.at(op.yOffset + i, true)));
  const joined = sorted.map((a, i) => {
    const b = sorted[i + 1];
    return (
      b != null &&
      (b.continues === true || joins(a, b)) &&
      finite(a, Math.max(a.count - 1, 0)) &&
      finite(b, 0)
    );
  });
  return { ops: sorted, joined };
};

/** Places a sample of data, as a scale does. */
export type Place = Pick<scale.XY, "pos">;

// Returns the place of sample i of op.
const placeOf = (op: DrawOperation, i: number, place: Place): xy.XY =>
  place.pos({
    x: Number(op.x.at(op.xOffset + i, true)),
    y: Number(op.y.at(op.yOffset + i, true)),
  });

/** The count of float32 values of each capsule that {@link capsules} returns. */
export const CAPSULE_VALUES = 4;

/**
 * @returns the segments of a chain that the draw of a run does not hold, as the x and y
 * of the start and of the end of each, from place: the first and the last segment of
 * each finite run, every segment of a run of three samples, and the segment that joins
 * each op to the next.
 */
export const capsules = ({ ops, joined }: Chain, place: Place): Float32Array => {
  const values: number[] = [];
  const push = (a: DrawOperation, i: number, b: DrawOperation, j: number): void => {
    const start = placeOf(a, i, place);
    const end = placeOf(b, j, place);
    values.push(start.x, start.y, end.x, end.y);
  };
  ops.forEach((op, i) => {
    for (const [first, count] of finiteRuns(op)) {
      const last = first + count - 2;
      push(op, first, op, first + 1);
      if (last > first) push(op, last, op, last + 1);
    }
    if (joined[i]) push(op, Math.max(op.count - 1, 0), ops[i + 1], 0);
  });
  return new Float32Array(values);
};
