// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  bounds,
  type CrudeTimeRange,
  DataType,
  MultiSeries,
  scale,
  Series,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { line } from "@/vis/line/aether";

describe("buildDrawOperations", () => {
  interface SpecEntry {
    timeRange: CrudeTimeRange;
    alignmentBounds: bounds.Bounds<bigint>;
    alignmentMultiple: bigint;
  }

  interface SpecExpected {
    xSeries: number;
    ySeries: number;
    xOffset: number;
    yOffset: number;
    count: number;
  }

  interface Spec {
    name: string;
    x: SpecEntry[];
    y: SpecEntry[];
    expected: SpecExpected[];
  }

  const buildSeriesFromEntries = (entries: SpecEntry[]): MultiSeries =>
    new MultiSeries(
      entries.map(
        ({ alignmentBounds, timeRange, alignmentMultiple }) =>
          new Series({
            data: new Float32Array(Number(bounds.span(alignmentBounds))),
            dataType: DataType.FLOAT32,
            timeRange: new TimeRange(timeRange.start, timeRange.end),
            alignment: alignmentBounds.lower,
            alignmentMultiple,
          }),
      ),
    );

  const CLEARLY_DISTINCT: Spec = {
    name: "clearly distinct",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 100n },
        alignmentMultiple: 1n,
      },
      {
        timeRange: { start: 100, end: 200 },
        alignmentBounds: { lower: 100n, upper: 200n },
        alignmentMultiple: 1n,
      },
    ],
    y: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 100n },
        alignmentMultiple: 1n,
      },
      {
        timeRange: { start: 100, end: 200 },
        alignmentBounds: { lower: 100n, upper: 200n },
        alignmentMultiple: 1n,
      },
    ],
    expected: [
      { xSeries: 0, ySeries: 0, xOffset: 0, yOffset: 0, count: 100 },
      { xSeries: 1, ySeries: 1, xOffset: 0, yOffset: 0, count: 100 },
    ],
  };

  const COMPLETE_OVERLAP_ON_X: Spec = {
    name: "complete overlap on x",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 100n },
        alignmentMultiple: 1n,
      },
    ],
    y: [
      {
        timeRange: { start: 0, end: 50 },
        alignmentBounds: { lower: 0n, upper: 50n },
        alignmentMultiple: 1n,
      },
      {
        timeRange: { start: 50, end: 100 },
        alignmentBounds: { lower: 50n, upper: 100n },
        alignmentMultiple: 1n,
      },
    ],
    expected: [
      { ySeries: 0, xSeries: 0, xOffset: 0, yOffset: 0, count: 50 },
      { ySeries: 1, xSeries: 0, xOffset: 50, yOffset: 0, count: 50 },
    ],
  };

  const PARTIAL_OVERLAP_ON_Y_AFTER: Spec = {
    name: "partial overlap on x",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 100n },
        alignmentMultiple: 1n,
      },
    ],
    y: [
      {
        timeRange: { start: 50, end: 150 },
        alignmentBounds: { lower: 50n, upper: 150n },
        alignmentMultiple: 1n,
      },
    ],
    expected: [{ xSeries: 0, ySeries: 0, xOffset: 50, yOffset: 0, count: 50 }],
  };

  const Y_COMPLETELY_CONTAINS_X: Spec = {
    name: "y completely contains x",
    x: [
      {
        timeRange: { start: 50, end: 100 },
        alignmentBounds: { lower: 50n, upper: 100n },
        alignmentMultiple: 1n,
      },
    ],
    y: [
      {
        timeRange: { start: 0, end: 200 },
        alignmentBounds: { lower: 0n, upper: 200n },
        alignmentMultiple: 1n,
      },
    ],
    expected: [{ xSeries: 0, ySeries: 0, xOffset: 0, yOffset: 50, count: 50 }],
  };

  const X_COMPLETELY_CONTAINS_Y: Spec = {
    name: "x completely contains y",
    x: [
      {
        timeRange: { start: 0, end: 200 },
        alignmentBounds: { lower: 0n, upper: 200n },
        alignmentMultiple: 1n,
      },
    ],
    y: [
      {
        timeRange: { start: 50, end: 100 },
        alignmentBounds: { lower: 50n, upper: 100n },
        alignmentMultiple: 1n,
      },
    ],
    expected: [{ xSeries: 0, ySeries: 0, xOffset: 50, yOffset: 0, count: 50 }],
  };

  const MULTIPLE_PARTIAL_OVERLAPS: Spec = {
    name: "multiple partial overlaps",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 100n },
        alignmentMultiple: 1n,
      },
      {
        timeRange: { start: 100, end: 150 },
        alignmentBounds: { lower: 100n, upper: 150n },
        alignmentMultiple: 1n,
      },
    ],
    y: [
      {
        timeRange: { start: 25, end: 75 },
        alignmentBounds: { lower: 25n, upper: 75n },
        alignmentMultiple: 1n,
      },
      {
        timeRange: { start: 75, end: 125 },
        alignmentBounds: { lower: 75n, upper: 125n },
        alignmentMultiple: 1n,
      },
      {
        timeRange: { start: 125, end: 175 },
        alignmentBounds: { lower: 125n, upper: 175n },
        alignmentMultiple: 1n,
      },
    ],
    expected: [
      { xSeries: 0, ySeries: 0, xOffset: 25, yOffset: 0, count: 50 },
      { xSeries: 0, ySeries: 1, xOffset: 75, yOffset: 0, count: 25 },
      { xSeries: 1, ySeries: 1, xOffset: 0, yOffset: 25, count: 25 },
      { xSeries: 1, ySeries: 2, xOffset: 25, yOffset: 0, count: 25 },
    ],
  };

  const ALIGN_OVERLAP_TIME_RANGE_NO_OVERLAP: Spec = {
    name: "align overlap time range no overlap",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 100n },
        alignmentMultiple: 1n,
      },
    ],
    y: [
      {
        timeRange: { start: 100, end: 150 },
        alignmentBounds: { lower: 50n, upper: 150n },
        alignmentMultiple: 1n,
      },
    ],
    expected: [],
  };

  const ALIGN_MULTIPLE_GREATER__THAN_1_PERFECT_ALIGNMENT: Spec = {
    name: "positive align multiple",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 60n },
        alignmentMultiple: 3n,
      },
    ],
    y: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 60n },
        alignmentMultiple: 3n,
      },
    ],
    expected: [{ xSeries: 0, ySeries: 0, xOffset: 0, yOffset: 0, count: 60 }],
  };

  const ALIGNMENT_MULTIPLE_4_MISALIGNMENT: Spec = {
    name: "align multiple 4 misalignment",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 20n, upper: 80n },
        alignmentMultiple: 4n,
      },
    ],
    y: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 80n },
        alignmentMultiple: 4n,
      },
    ],
    expected: [{ xSeries: 0, ySeries: 0, xOffset: 0, yOffset: 5, count: 60 }],
  };

  const ALIGN_MULTIPLE_LESS_THAN_1_MISALIGNMENT_BAD_INTERVAL: Spec = {
    name: "align multiple less than 1 misalignment bad interval",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 13n, upper: 80n },
        alignmentMultiple: 7n,
      },
    ],
    y: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 80n },
        alignmentMultiple: 7n,
      },
    ],
    expected: [
      {
        xSeries: 0,
        ySeries: 0,
        xOffset: 0,
        yOffset: 1,
        count: 67,
      },
    ],
  };

  const DIFFERENT_ALIGNMENT_MULTIPLES: Spec = {
    name: "different alignment multiples",
    x: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 64n },
        alignmentMultiple: 8n,
      },
    ],
    y: [
      {
        timeRange: { start: 0, end: 100 },
        alignmentBounds: { lower: 0n, upper: 8n },
        alignmentMultiple: 64n,
      },
    ],
    expected: [],
  };

  const REGRESSION_1: Spec = {
    name: "no alignment no overlap",
    x: [
      {
        timeRange: {
          start: 1756835746434000000n,
          end: 1756835776214375534n,
        },
        alignmentBounds: {
          lower: 81604381164n,
          upper: 81604381314n,
        },
        alignmentMultiple: 3n,
      },
    ],
    y: [
      {
        timeRange: {
          start: 1756835767973000000n,
          end: 1756835797172750864n,
        },
        alignmentBounds: {
          lower: 81604381272n,
          upper: 81604381419n,
        },
        alignmentMultiple: 3n,
      },
    ],
    expected: [{ count: 114, xSeries: 0, ySeries: 0, xOffset: 36, yOffset: 0 }],
  };

  const SPECS: Spec[] = [
    CLEARLY_DISTINCT,
    COMPLETE_OVERLAP_ON_X,
    PARTIAL_OVERLAP_ON_Y_AFTER,
    Y_COMPLETELY_CONTAINS_X,
    X_COMPLETELY_CONTAINS_Y,
    MULTIPLE_PARTIAL_OVERLAPS,
    ALIGN_OVERLAP_TIME_RANGE_NO_OVERLAP,
    ALIGN_MULTIPLE_GREATER__THAN_1_PERFECT_ALIGNMENT,
    ALIGNMENT_MULTIPLE_4_MISALIGNMENT,
    ALIGN_MULTIPLE_LESS_THAN_1_MISALIGNMENT_BAD_INTERVAL,
    DIFFERENT_ALIGNMENT_MULTIPLES,
    REGRESSION_1,
  ];

  SPECS.forEach(({ name, x, y, expected }) => {
    it(`spec ${name}`, () => {
      const xSeries = buildSeriesFromEntries(x);
      const ySeries = buildSeriesFromEntries(y);
      const drawOperations = line.buildDrawOperations(xSeries, ySeries, TimeSpan.ZERO);
      expect(drawOperations.length).toBe(expected.length);
      drawOperations.forEach((drawOperation: line.DrawOperation, i: number) => {
        expect(drawOperation.x).toBe(xSeries.series[expected[i].xSeries]);
        expect(drawOperation.y).toBe(ySeries.series[expected[i].ySeries]);
        expect(drawOperation.xOffset).toBe(expected[i].xOffset);
        expect(drawOperation.yOffset).toBe(expected[i].yOffset);
        expect(drawOperation.count).toBe(expected[i].count);
      });
    });
  });

  it("should give each op the clock and stretch of its y series", () => {
    const series = (alignment: bigint, clock: number): Series =>
      new Series({ data: new Float32Array([1, 2]), alignment, clock });
    const x = new MultiSeries([series(0n, 4), series(10n, 4)]);
    const y = new MultiSeries([series(0n, 4), series(10n, 4)]);
    const ops = line.buildDrawOperations(x, y, TimeSpan.ZERO, [7n, 8n]);
    expect(ops.map(({ clock, stretch }) => [clock, stretch])).toEqual([
      [4, 7n],
      [4, 8n],
    ]);
    expect(line.buildDrawOperations(x, y, TimeSpan.ZERO)[0].stretch).toBeUndefined();
  });
});

interface Segment {
  before?: number[];
  start: number[];
  end: number[];
  after?: number[];
}

describe("chain", () => {
  const op = (x: Series, y: Series, count: number, offset = 0): line.DrawOperation => ({
    x,
    y,
    xOffset: offset,
    yOffset: offset,
    count,
    span: new TimeRange(
      TimeStamp.max(x.timeRange.start, y.timeRange.start),
      TimeStamp.min(x.timeRange.end, y.timeRange.end),
    ),
    clock: y.clock,
  });
  const f32 = (...data: number[]): Series => new Series(new Float32Array(data));
  const shifted = (sampleOffset: bigint, ...data: number[]): Series =>
    new Series({ data: new Float32Array(data), sampleOffset });
  // Returns each edge segment of ops, with the samples the line goes on to around it.
  const segments = (ops: line.DrawOperation[], s = scale.XY.IDENTITY): Segment[] => {
    const v = Array.from(line.edgeSegments(line.chain(ops), s));
    const out: Segment[] = [];
    for (let i = 0; i < v.length; i += line.EDGE_SEGMENT_VALUES) {
      const [bx, by, sx, sy, ex, ey, ax, ay, joinedBefore, joinedAfter] = v.slice(
        i,
        i + line.EDGE_SEGMENT_VALUES,
      );
      out.push({
        ...(joinedBefore === 1 ? { before: [bx, by] } : {}),
        start: [sx, sy],
        end: [ex, ey],
        ...(joinedAfter === 1 ? { after: [ax, ay] } : {}),
      });
    }
    return out;
  };
  // Returns the start and end of each segment that joins one op to the next: the
  // segments that no op draws alone.
  const vertices = (ops: line.DrawOperation[], s = scale.XY.IDENTITY): number[] => {
    const ends = ({ start, end }: Segment): number[] => [...start, ...end];
    const key = (g: Segment): string => ends(g).join();
    const alone = new Set(ops.flatMap((o) => segments([o], s).map(key)));
    return segments(ops, s)
      .filter((g) => !alone.has(key(g)))
      .flatMap(ends);
  };

  it("should return no vertices for a single op", () => {
    expect(vertices([op(f32(0, 1), f32(2, 3), 2)])).toEqual([]);
  });

  it("should join the last vertex of an op to the first vertex of the next", () => {
    const a = op(f32(0, 1), f32(2, 3), 2);
    const b = op(f32(5, 6), f32(7, 4), 2);
    expect(vertices([a, b])).toEqual([1, 3, 5, 7]);
  });

  it("should apply the x sample offset of each op", () => {
    const a = op(shifted(100n, 0, 1, 2), f32(7, 8, 9), 3);
    const b = op(shifted(110n, 5, 6), f32(3, 4), 2);
    expect(vertices([a, b])).toEqual([102, 9, 115, 3]);
  });

  it("should apply the y sample offset of each op", () => {
    const a = op(f32(0, 1), shifted(50n, 0, 4), 2);
    const b = op(f32(2, 3), shifted(60n, 0, 1), 2);
    expect(vertices([a, b])).toEqual([1, 54, 2, 60]);
  });

  it("should bridge through an op with one sample", () => {
    const a = op(f32(0, 1), f32(2, 3), 2);
    const lone = op(f32(5), f32(7), 1);
    const c = op(f32(8, 9), f32(4, 6), 2);
    expect(vertices([a, lone, c])).toEqual([1, 3, 5, 7, 5, 7, 8, 4]);
  });

  it("should chain bridges through many consecutive ops with one sample each", () => {
    const ys = [2, 9, 4, 7, 1, 8];
    const ops = ys.map((y, x) => op(f32(x), f32(y), 1));
    const expected = ys.slice(1).flatMap((y, i) => [i, ys[i], i + 1, y]);
    expect(vertices(ops)).toEqual(expected);
  });

  it("should respect the op offsets and a uint8 y", () => {
    const a = op(f32(0, 1, 2, 3), new Series(new Uint8Array([0, 1, 1, 0])), 2, 1);
    const b = op(f32(4, 5, 6), new Series(new Uint8Array([1, 0, 0])), 2, 1);
    expect(vertices([a, b])).toEqual([2, 1, 5, 0]);
  });

  it("should leave out a bridge with a non-finite end", () => {
    const a = op(f32(0, 1), f32(2, NaN), 2);
    const b = op(f32(5, 6), f32(7, 4), 2);
    const c = op(f32(8), f32(Infinity), 1);
    const d = op(f32(9, 10), f32(3, 2), 2);
    expect(vertices([a, b, c, d])).toEqual([]);
    expect(vertices([b, d])).toEqual([6, 4, 9, 3]);
  });

  describe("time order", () => {
    const timed = (start: number, end: number, ...data: number[]): Series =>
      new Series({
        data: new Float32Array(data),
        timeRange: new TimeRange(TimeStamp.seconds(start), TimeStamp.seconds(end)),
      });

    it("should join ops in time order whatever their array order", () => {
      const a = op(timed(0, 10, 0, 1), timed(0, 10, 2, 3), 2);
      const b = op(timed(10, 20, 5, 6), timed(10, 20, 7, 4), 2);
      expect(vertices([b, a])).toEqual([1, 3, 5, 7]);
    });

    // A reduced op and its tail hold the same span.
    it("should join an op to the op that continues it in the same span", () => {
      const a = op(timed(0, 10, 0, 1), timed(0, 10, 2, 3), 2);
      const b = op(timed(0, 10, 5, 6), timed(0, 10, 7, 4), 2);
      expect(vertices([a, b])).toEqual([]);
      expect(vertices([a, { ...b, continues: true }])).toEqual([1, 3, 5, 7]);
    });

    it("should not join two ops with time between them", () => {
      const a = op(timed(0, 10, 0, 1), timed(0, 10, 2, 3), 2);
      const b = op(timed(11, 20, 5, 6), timed(11, 20, 7, 4), 2);
      expect(vertices([a, b])).toEqual([]);
    });

    it("should join only the ops that touch", () => {
      const a = op(timed(0, 10, 0, 1), timed(0, 10, 2, 3), 2);
      const b = op(timed(10, 20, 5, 6), timed(10, 20, 7, 4), 2);
      const c = op(timed(30, 40, 8, 9), timed(30, 40, 1, 6), 2);
      expect(vertices([a, b, c])).toEqual([1, 3, 5, 7]);
    });

    it("should not join two ops that hold overlapping spans", () => {
      const whole = op(timed(0, 100, 0, 50, 99), timed(0, 100, 1, 2, 3), 3);
      const copy = op(timed(48, 100, 48, 99), timed(48, 100, 5, 6), 2);
      expect(vertices([whole, copy])).toEqual([]);
    });

    describe("stretches", () => {
      const of = (
        start: number,
        end: number,
        stretch: bigint,
        clock = 1,
      ): line.DrawOperation => ({
        ...op(timed(start, end, start, end), timed(start, end, 1, 2), 2),
        clock,
        stretch,
      });

      it("should join ops of one clock and stretch with time between them", () => {
        expect(vertices([of(0, 10, 1n), of(30, 40, 1n)])).toEqual([10, 2, 30, 1]);
      });

      it("should join ops of two stretches when they touch", () => {
        expect(vertices([of(0, 10, 1n), of(10, 20, 2n)])).toEqual([10, 2, 10, 1]);
      });

      it("should not join ops of two stretches across a gap", () => {
        expect(vertices([of(0, 10, 1n), of(30, 40, 2n)])).toEqual([]);
      });

      it("should not join ops of two clocks", () => {
        expect(vertices([of(0, 10, 1n, 1), of(30, 40, 1n, 2)])).toEqual([]);
      });

      it("should not join ops of one stretch that overlap", () => {
        expect(vertices([of(0, 20, 1n), of(10, 30, 1n)])).toEqual([]);
      });

      it("should join an op of an unknown stretch only where it touches", () => {
        const unknown = op(timed(10, 20, 10, 20), timed(10, 20, 1, 2), 2);
        expect(vertices([of(0, 10, 1n), unknown])).toEqual([10, 2, 10, 1]);
        expect(vertices([of(0, 5, 1n), unknown])).toEqual([]);
      });
    });

    it("should join an x series split across two y series", () => {
      const x = timed(0, 20, 0, 1, 2, 3);
      const first = op(x, timed(0, 10, 4, 5), 2);
      const second: line.DrawOperation = {
        ...op(x, timed(10, 20, 6, 7), 2),
        xOffset: 2,
      };
      expect(vertices([second, first])).toEqual([1, 5, 2, 6]);
    });
  });

  it("should map each vertex through the scale", () => {
    const s = new scale.XY(
      scale.Transform.scale<number>(100, 200).scale(1),
      scale.Transform.scale<number>(0, 10).scale(1),
    );
    const a = op(f32(100, 150), f32(0, 5), 2);
    const b = op(f32(175), f32(10), 1);
    const v = vertices([a, b], s);
    [0.5, 0.5, 0.75, 1].forEach((e, i) => expect(v[i]).toBeCloseTo(e));
  });

  it("should keep a vertex in view precise when the next op is far away", () => {
    const start = 1_760_000_000_000_000_000n;
    const day = 86_400_000_000_000n;
    const a = op(shifted(start, 0, 1e6, 2e6), f32(1, 2, 3), 3);
    const b = op(shifted(start + day, 0), f32(7), 1);
    const view = 100e6;
    const lower = Number(start) + 2e6 - view / 2;
    const s = new scale.XY(scale.Transform.scale<number>(lower, lower + view).scale(1));
    const [x] = vertices([a, b], s);
    expect(x).toBeCloseTo(0.5, 5);
  });

  it("should join no two ops whose join would end at a non-finite sample", () => {
    const a = op(f32(0, 1), f32(2, NaN), 2);
    const b = op(f32(5, 6), f32(7, 4), 2);
    expect(line.chain([a, b]).joined).toEqual([false, false]);
    expect(line.chain([b, a]).joined).toEqual([true, false]);
  });

  describe("edge segments", () => {
    const xs = (count: number): Series =>
      f32(...Array.from({ length: count }, (_, i) => i));

    it("should give a run of two samples one segment that goes on to nothing", () => {
      expect(segments([op(f32(0, 1), f32(2, 3), 2)])).toEqual([
        { start: [0, 2], end: [1, 3] },
      ]);
    });

    it("should repeat the end beside a sample the line does not go on to", () => {
      const v = line.edgeSegments(
        line.chain([op(f32(0, 1), f32(2, 3), 2)]),
        scale.XY.IDENTITY,
      );
      expect(Array.from(v)).toEqual([0, 2, 0, 2, 1, 3, 1, 3, 0, 0]);
    });

    it("should give a run of three samples two segments that go on to each other", () => {
      expect(segments([op(xs(3), f32(5, 6, 7), 3)])).toEqual([
        { start: [0, 5], end: [1, 6], after: [2, 7] },
        { before: [0, 5], start: [1, 6], end: [2, 7] },
      ]);
    });

    it("should give only the first and last segment of a longer run", () => {
      expect(segments([op(xs(6), f32(5, 6, 7, 8, 9, 4), 6)])).toEqual([
        { start: [0, 5], end: [1, 6], after: [2, 7] },
        { before: [3, 8], start: [4, 9], end: [5, 4] },
      ]);
    });

    it("should not go on across a non-finite sample", () => {
      expect(segments([op(xs(6), f32(5, 6, NaN, 8, 9, 4), 6)])).toEqual([
        { start: [0, 5], end: [1, 6] },
        { start: [3, 8], end: [4, 9], after: [5, 4] },
        { before: [3, 8], start: [4, 9], end: [5, 4] },
      ]);
    });

    it("should go on from each end of a joining segment into both ops", () => {
      const a = op(xs(3), f32(5, 6, 7), 3);
      const b = op(f32(3, 4, 5), f32(8, 9, 4), 3);
      expect(segments([a, b])).toEqual([
        { start: [0, 5], end: [1, 6], after: [2, 7] },
        { before: [0, 5], start: [1, 6], end: [2, 7], after: [3, 8] },
        { before: [1, 6], start: [2, 7], end: [3, 8], after: [4, 9] },
        { before: [2, 7], start: [3, 8], end: [4, 9], after: [5, 4] },
        { before: [3, 8], start: [4, 9], end: [5, 4] },
      ]);
    });

    it("should go on through an op with one sample", () => {
      const a = op(f32(0, 1), f32(2, 3), 2);
      const lone = op(f32(5), f32(7), 1);
      const c = op(f32(8, 9), f32(4, 6), 2);
      expect(segments([a, lone, c])).toEqual([
        { start: [0, 2], end: [1, 3], after: [5, 7] },
        { before: [0, 2], start: [1, 3], end: [5, 7], after: [8, 4] },
        { before: [1, 3], start: [5, 7], end: [8, 4], after: [9, 6] },
        { before: [5, 7], start: [8, 4], end: [9, 6] },
      ]);
    });
  });
});
