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
  scale,
  Series,
  TimeRange,
  TimeStamp,
  unit,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { line } from "@/vis/line/aether";
import { reduce } from "@/vis/line/aether/reduce";
import { render } from "@/vis/render";

const alignment = (domain: number, sample: number): bigint =>
  (BigInt(domain) << 32n) | BigInt(sample);

const f32 = (...values: number[]): number[] => values.map(Math.fround);

const F32_MAX = 3.4028234663852886e38;

const ramp = (length: number, a: bigint = 0n): Series =>
  new Series({
    data: new Float32Array(Array.from({ length }, (_, i) => i)),
    alignment: a,
  });

const op = (x: Series, y: Series): line.DrawOperation => {
  const xOffset = Number(y.alignment > x.alignment ? y.alignment - x.alignment : 0n);
  const yOffset = Number(x.alignment > y.alignment ? x.alignment - y.alignment : 0n);
  return {
    x,
    y,
    xOffset,
    yOffset,
    count: Math.min(x.length - xOffset, y.length - yOffset),
    span: x.timeRange,
    clock: y.clock,
  };
};

const spanned = (
  o: line.DrawOperation,
  start: number,
  end: number,
): line.DrawOperation => ({
  ...o,
  span: new TimeRange(TimeStamp.seconds(start), TimeStamp.seconds(end)),
});

// Returns the ops one op reduces to: its complete groups, then its partial group.
const reduceOne = (o: line.DrawOperation, aggregation: Aggregation, size: number) =>
  new reduce.Reducer(new render.GLData()).reduce([o], aggregation, size);

// Returns the x or y points of ops in order, once each. A tail repeats the last point
// of the op before it.
const values = (ops: line.DrawOperation[], key: "x" | "y"): number[] =>
  ops.flatMap((o, i) => {
    const points = Array.from(o[key], Number);
    const prev = ops[i - 1];
    const repeats =
      prev != null &&
      o.x.alignment === prev.x.alignmentBounds.upper - prev.x.alignmentMultiple &&
      o.x.at(0) === prev.x.at(-1) &&
      o.y.at(0) === prev.y.at(-1);
    return repeats ? points.slice(1) : points;
  });

describe("groupSize", () => {
  const N = 8000;
  const VIEW = { bounds: { lower: 0, upper: N - 1 }, width: 800 };
  const dense = op(ramp(N), ramp(N));
  const size = (
    ops: line.DrawOperation[],
    view = VIEW,
    groupsPerColumn = 1 / 2,
    previous = 1,
  ): number => reduce.groupSize(ops, view, groupsPerColumn, "min_max", previous);

  it("should hold a pixel of samples per group, rounded down to a power of two", () => {
    expect(size([dense])).toBe(16);
    expect(size([dense], VIEW, 1)).toBe(8);
    expect(size([dense], VIEW, 1 / 4)).toBe(32);
  });

  it("should keep the group size across a small zoom", () => {
    const view = { ...VIEW, bounds: { lower: 0, upper: 7000 } };
    expect(size([dense], view)).toBe(16);
  });

  it("should measure the x span across every op", () => {
    const later = new Series({
      data: new Float32Array(Array.from({ length: N / 2 }, (_, i) => N / 2 + i)),
      alignment: BigInt(N / 2),
    });
    const halves = [
      op(ramp(N / 2), ramp(N / 2)),
      op(later, ramp(N / 2, BigInt(N / 2))),
    ];
    expect(size(halves)).toBe(16);
  });

  it("should measure no density from an op of one sample far from the others", () => {
    const lone = (x: number, a: bigint): line.DrawOperation =>
      op(
        new Series({ data: new Float32Array([x]), alignment: a }),
        new Series({ data: new Float32Array([0]), alignment: a }),
      );
    const near = [lone(-10 * N, BigInt(2 * N)), dense, lone(11 * N, BigInt(3 * N))];
    expect(size(near)).toBe(16);
  });

  describe("with ops of reduced series", () => {
    // density is how many times denser the samples of the op are than those of dense.
    const reduced = (multiple: bigint, density = 1): line.DrawOperation => {
      const x = new Series({
        data: new Float32Array(
          Array.from({ length: N }, (_, i) => (i * Number(multiple)) / density),
        ),
        alignmentMultiple: multiple,
      });
      const y = new Series({ data: new Float32Array(N), alignmentMultiple: multiple });
      return op(x, y);
    };

    it("should take the largest group size of the reduced ops", () => {
      expect(size([reduced(300n), dense, reduced(100n)])).toBe(600);
      const cut = spanned(reduced(299n), 1, 2);
      expect(size([spanned(reduced(300n), 0, 1), cut, dense])).toBe(600);
    });

    it("should take one point per group for an aggregation other than min_max", () => {
      expect(reduce.groupSize([reduced(300n), dense], VIEW, 1 / 2, "average", 1)).toBe(
        300,
      );
    });

    it("should keep the previous size within one group of the largest", () => {
      expect(size([reduced(300n), dense], VIEW, 1 / 2, 602)).toBe(602);
      expect(size([reduced(300n), dense], VIEW, 1 / 2, 598)).toBe(598);
      expect(size([reduced(300n), dense], VIEW, 1 / 2, 604)).toBe(600);
      expect(
        reduce.groupSize([reduced(300n), dense], VIEW, 1 / 2, "average", 301),
      ).toBe(301);
      expect(
        reduce.groupSize([reduced(300n), dense], VIEW, 1 / 2, "average", 302),
      ).toBe(300);
    });

    it("should not keep a previous size that no tile of the aggregation has", () => {
      expect(size([reduced(150n), dense], VIEW, 1 / 2, 301)).toBe(300);
      expect(size([reduced(2n), dense], VIEW, 1 / 2, 2)).toBe(4);
      expect(reduce.groupSize([reduced(2n), dense], VIEW, 1 / 2, "average", 1)).toBe(2);
    });

    it("should take the size from the view for samples over two times sparser", () => {
      expect(size([reduced(300n, 4), dense])).toBe(16);
      expect(size([reduced(300n, 1.9), dense])).toBe(600);
    });

    it("should take the size from the view for samples over two times denser", () => {
      expect(size([reduced(300n, 1 / 4), dense])).toBe(16);
      expect(size([reduced(300n, 1 / 1.9), dense])).toBe(600);
    });
  });

  it("should return 1 when a group would hold under two samples", () => {
    const view = { ...VIEW, bounds: { lower: 0, upper: 100 } };
    expect(size([dense], view)).toBe(1);
  });

  it("should return 1 when a span is zero", () => {
    const flat = new Series(new Float32Array([5, 5, 5, 5]));
    expect(size([op(flat, flat)])).toBe(1);
    expect(size([dense], { ...VIEW, width: 0 })).toBe(1);
    expect(size([])).toBe(1);
  });
});

describe("inView", () => {
  const N = 10_000;
  const VIEW = { lower: 5000, upper: 5100 };
  const offsets = (o: line.DrawOperation) => [o.xOffset, o.yOffset, o.count];

  it("should cut an op to its samples in view, widened to the cut grid", () => {
    expect(reduce.inView([op(ramp(N), ramp(N))], VIEW, 1).map(offsets)).toEqual([
      [4096, 4096, 1024],
    ]);
    expect(reduce.inView([op(ramp(N), ramp(N))], VIEW, 2).map(offsets)).toEqual([
      [4096, 4096, 2048],
    ]);
  });

  it("should move the y offset with the x offset", () => {
    const o = op(ramp(N), ramp(N - 10, 10n));
    expect(reduce.inView([o], VIEW, 1).map(offsets)).toEqual([[4096, 4086, 1024]]);
  });

  it("should keep a sample past each side of the view", () => {
    const view = { lower: 4097, upper: 5119 };
    expect(reduce.inView([op(ramp(N), ramp(N))], view, 1).map(offsets)).toEqual([
      [3072, 3072, 3072],
    ]);
  });

  it("should leave an op that the cut grid holds whole unchanged", () => {
    const o = op(ramp(N), ramp(N));
    expect(reduce.inView([o], { lower: 0, upper: N }, 1)[0]).toBe(o);
  });

  it("should keep only the sample next to the view of the nearest op outside", () => {
    const at = (domain: number) => {
      const x = new Series({
        data: new Float32Array(
          Array.from({ length: 100 }, (_, i) => domain * 1000 + i),
        ),
        alignment: alignment(domain, 0),
      });
      return op(x, ramp(100, alignment(domain, 0)));
    };
    const ops = [at(0), at(1), at(2), at(3)];
    const cut = reduce.inView(ops, { lower: 1500, upper: 1600 }, 1);
    expect(cut.map((o) => [o.x, ...offsets(o)])).toEqual([
      [ops[1].x, 99, 99, 1],
      [ops[2].x, 0, 0, 1],
    ]);
  });

  it("should leave ops of reduced series unchanged", () => {
    const reduced = new Series({
      data: new Float32Array(Array.from({ length: N }, (_, i) => i)),
      alignmentMultiple: 2n,
    });
    const o = op(reduced, reduced);
    expect(reduce.inView([o], VIEW, 1)[0]).toBe(o);
  });
});

// The expected y values below are the output of telem.Series.Reduce in x/go on the same
// input. Each x holds its sample index, so x shows the indices the pair kept.
describe("reduce.Reducer", () => {
  describe("min_max", () => {
    it("should keep the y extremes of each group and x at their indices", () => {
      const tr = new TimeRange(TimeStamp.seconds(10), TimeStamp.seconds(20));
      const x = ramp(8, alignment(2, 0));
      const y = new Series({
        data: new Float32Array([3, 1, 4, 1, 5, 9, 2, 6]),
        alignment: alignment(2, 0),
        timeRange: tr,
      });
      const r = reduceOne(op(x, y), "min_max", 4);
      expect(values(r, "y")).toEqual([1, 4, 9, 2]);
      expect(values(r, "x")).toEqual([1, 2, 5, 6]);
      expect(r[0].y.alignment).toBe(alignment(2, 0));
      expect(r[0].x.alignment).toBe(alignment(2, 0));
      expect(r[0].y.alignmentMultiple).toBe(2n);
      expect(r[0].x.alignmentMultiple).toBe(2n);
      expect(r[0].y.timeRange).toBe(tr);
      expect(r).toMatchObject([{ xOffset: 0, yOffset: 0, count: 4 }]);
    });

    it("should repeat the sample of a group with one sample present", () => {
      const y = new Series({ data: new Uint8Array([7, 8, 9]), alignment: 3n });
      const r = reduceOne(op(ramp(3, 3n), y), "min_max", 2);
      expect(values(r, "y")).toEqual([7, 7, 8, 9]);
      expect(values(r, "x")).toEqual([0, 0, 1, 2]);
      expect(r[0].y.alignment).toBe(2n);
      expect(r[0].y.alignmentMultiple).toBe(1n);
    });

    it.each([
      { name: "NaN at the start", y: [NaN, 5, 1, 3], points: [5, 1], at: [1, 2] },
      { name: "NaN in the middle", y: [2, NaN, NaN, 4], points: [2, 4], at: [0, 3] },
      { name: "NaN at the end", y: [5, 1, 3, NaN], points: [5, 1], at: [0, 1] },
      {
        name: "one sample among NaN",
        y: [NaN, NaN, 7, NaN],
        points: [7, 7],
        at: [2, 2],
      },
      { name: "only NaN", y: [NaN, NaN, NaN, NaN], points: [NaN, NaN], at: [0, 0] },
      { name: "one sample", y: [7], points: [7, 7], at: [0, 0] },
      { name: "one sample, a NaN", y: [NaN], points: [NaN, NaN], at: [0, 0] },
    ])("should keep the extremes of a group with $name", ({ y, points, at }) => {
      const r = reduceOne(
        op(ramp(y.length), new Series(new Float32Array(y))),
        "min_max",
        4,
      );
      expect(values(r, "y")).toEqual(points);
      expect(values(r, "x")).toEqual(at);
    });

    it("should take x through the offset of the op", () => {
      const y = new Series({ data: new Float32Array([5, 1, 4, 2]), alignment: 3n });
      const r = reduceOne(op(ramp(10), y), "min_max", 4);
      expect(values(r, "y")).toEqual([5, 5, 1, 4]);
      expect(values(r, "x")).toEqual([3, 3, 4, 5]);
      expect(r[0].x.alignment).toBe(0n);
    });
  });

  describe("average", () => {
    it("should keep the mean of x and the mean of y in each group", () => {
      const y = new Series(new Float32Array([1, 2, 3, 4, 5, 6]));
      const r = reduceOne(op(ramp(6), y), "average", 2);
      expect(values(r, "y")).toEqual([1.5, 3.5, 5.5]);
      expect(values(r, "x")).toEqual([0.5, 2.5, 4.5]);
      expect(r[0].y.alignmentMultiple).toBe(2n);
    });

    it("should round a float32 mean to float32 once", () => {
      const y = new Series(new Float32Array([0.1, 0.1, 1]));
      const r = reduceOne(op(ramp(3), y), "average", 4);
      expect(values(r, "y")).toEqual(f32(0.4));
      expect(values(r, "x")).toEqual([1]);
    });

    it.each([
      ["float32 past its range", new Float32Array([-F32_MAX, F32_MAX]), 0],
      [
        "float32 with a mean offset past its range",
        new Float32Array([-F32_MAX, F32_MAX, F32_MAX]),
        Math.fround(F32_MAX / 3),
      ],
      [
        "float64 past its range",
        new Float64Array([-Number.MAX_VALUE, Number.MAX_VALUE]),
        0,
      ],
      ["int8 past its range", new Int8Array([-100, 100]), 0],
      ["int8 with a mean offset past its range", new Int8Array([-128, 127, 127]), 42],
      ["int8 with a negative fraction", new Int8Array([-1, -2]), -2],
      ["int32 past its range", new Int32Array([-(2 ** 31), 2 ** 31 - 1]), -1],
    ])("should average a group of %s as the Core does", (_, data, mean) => {
      const y = new Series(data);
      expect(values(reduceOne(op(ramp(data.length), y), "average", 4), "y")).toEqual([
        mean,
      ]);
    });

    it("should round down the average of integer series", () => {
      const x = new Series({
        data: new BigInt64Array([0n, 1n, 2n, 3n]),
        dataType: DataType.TIMESTAMP,
      });
      const y = new Series(new Int16Array([0, 1, 0, 1]));
      const r = reduceOne(op(x, y), "average", 4);
      expect(Array.from(new render.GLData().of(r[0].x))).toEqual([1]);
      expect(values(r, "y")).toEqual([0]);
    });

    it("should scale the mean of a partial group to its count", () => {
      const y = new Series(new Float64Array([0.1, 0.2, 2.3]));
      const r = reduceOne(op(ramp(3), y), "average", 4);
      expect(values(r, "y")).toEqual(f32(0.8666666666666665));
    });

    it("should average an integer group whose sum passes 2^53", () => {
      const n = 2 ** 22;
      const data = new Uint32Array(n)
        .fill(2 ** 32 - 3, 0, 3 * 2 ** 20)
        .fill(1, 3 * 2 ** 20);
      const r = reduceOne(op(ramp(n), new Series(data)), "average", n);
      expect(values(r, "y")).toEqual(f32(3221225470));
    });

    it("should propagate a NaN in a group", () => {
      const y = new Series(new Float32Array([NaN, 1, 2, 3, 4, NaN, 6, 7]));
      expect(values(reduceOne(op(ramp(8), y), "average", 4), "y")).toEqual([NaN, NaN]);
    });
  });

  describe("decimate", () => {
    it("should keep the first sample of each group", () => {
      const y = new Series({
        data: new Uint8Array([1, 2, 3, 4, 5, 6]),
        alignment: 1n,
      });
      const r = reduceOne(op(ramp(6, 1n), y), "decimate", 2);
      expect(values(r, "y")).toEqual([1, 2, 4, 6]);
      expect(values(r, "x")).toEqual([0, 1, 3, 5]);
      expect(r[0].y.alignment).toBe(0n);
      expect(r[0].y.alignmentMultiple).toBe(2n);
    });
  });

  describe("partial groups", () => {
    const x = ramp(7, alignment(5, 1));
    const y = new Series({
      data: new Float32Array([0.1, 0.2, 0.7, 1e7, 1e7 + 1, 3.3, -2.5]),
      alignment: alignment(5, 1),
    });

    it("should reduce the samples present in a partial first and last group", () => {
      const minMax = reduceOne(op(x, y), "min_max", 4);
      expect(values(minMax, "y")).toEqual(f32(0.1, 0.7, 1.0000001e7, -2.5));
      expect(values(minMax, "x")).toEqual([0, 2, 4, 6]);
      const average = reduceOne(op(x, y), "average", 4);
      expect(values(average, "y")).toEqual(f32(0.33333334, 5.0000005e6));
      expect(values(average, "x")).toEqual([1, 4.5]);
      const decimate = reduceOne(op(x, y), "decimate", 4);
      expect(values(decimate, "y")).toEqual(f32(0.1, 1e7));
      expect(values(decimate, "x")).toEqual([0, 3]);
    });

    it("should start at the first group of the domain", () => {
      expect(reduceOne(op(x, y), "min_max", 4)[0].y.alignment).toBe(alignment(5, 0));
      expect(reduceOne(op(x, y), "min_max", 4)[0].x.alignmentMultiple).toBe(2n);
      expect(reduceOne(op(x, y), "average", 4)[0].x.alignmentMultiple).toBe(4n);
      expect(reduceOne(op(x, y), "decimate", 4)[0].y.alignmentMultiple).toBe(4n);
    });
  });

  it("should reduce a uint8 y as uint8", () => {
    const x = ramp(7, alignment(1, 6));
    const y = new Series({
      data: new Uint8Array([5, 2, 2, 9, 9, 1, 7]),
      alignment: alignment(1, 6),
    });
    const minMax = reduceOne(op(x, y), "min_max", 4);
    expect(minMax[0].y.dataType.equals(DataType.UINT8)).toBe(true);
    expect(minMax[0].x.dataType.equals(DataType.FLOAT32)).toBe(true);
    expect(values(minMax, "y")).toEqual([5, 2, 9, 1, 7, 7]);
    expect(values(minMax, "x")).toEqual([0, 1, 3, 5, 6, 6]);
    expect(minMax[0].y.alignment).toBe(alignment(1, 4));
    const average = reduceOne(op(x, y), "average", 4);
    expect(values(average, "y")).toEqual([3, 5, 7]);
    expect(values(average, "x")).toEqual([0.5, 3.5, 6]);
    const decimate = reduceOne(op(x, y), "decimate", 4);
    expect(values(decimate, "y")).toEqual([5, 2, 7]);
    expect(values(decimate, "x")).toEqual([0, 2, 6]);
  });

  it("should keep the time range and sample offset of each series", () => {
    const xRange = new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(2));
    const x = new Series({
      data: new Float32Array([0, 1, 2, 3]),
      sampleOffset: 100n,
      timeRange: xRange,
    });
    const y = new Series({ data: new Float32Array([4, 5, 6, 7]), sampleOffset: 5 });
    const r = reduceOne(op(x, y), "min_max", 2);
    expect(r[0].x.sampleOffset).toBe(100n);
    expect(r[0].y.sampleOffset).toBe(5);
    expect(r[0].x.timeRange).toBe(xRange);
  });

  it("should reduce a bigint series to float32 off its first sample", () => {
    const first = TimeStamp.seconds(1_750_000_000).valueOf();
    const x = new Series({
      data: new BigInt64Array([first, first + 10n, first + 20n, first + 30n]),
      dataType: DataType.TIMESTAMP,
    });
    const y = new Series(new Float64Array([1, 5, 2, 0]));
    const r = reduceOne(op(x, y), "min_max", 4);
    expect(r[0].x.dataType).toEqual(DataType.FLOAT32);
    expect(r[0].y.dataType).toEqual(DataType.FLOAT32);
    expect(Array.from(r[0].x)).toEqual([first + 10n, first + 30n]);
    expect(values(r, "y")).toEqual([5, 0]);
  });

  it("should return ops of reduced series unchanged", () => {
    const reduced = new Series({
      data: new Float32Array([1, 2, 3, 4]),
      alignmentMultiple: 2n,
    });
    const o = op(reduced, reduced);
    expect(reduceOne(o, "min_max", 4)[0]).toBe(o);
  });

  it("should return every op unchanged when a group holds under two samples", () => {
    const o = op(ramp(8), ramp(8));
    expect(reduceOne(o, "min_max", 1)[0]).toBe(o);
  });

  it("should start a partial group's tail at the last complete point", () => {
    const o = spanned(op(ramp(6), ramp(6)), 0, 6);
    const [complete, tail] = reduceOne(o, "min_max", 4);
    expect(Array.from(complete.y)).toEqual([0, 3]);
    expect(Array.from(tail.y)).toEqual([3, 4, 5]);
    expect(tail.y.alignment).toBe(2n);
    expect([complete.span, tail.span]).toEqual([o.span, o.span]);
  });

  it("should mark only the op of a partial group as a tail", () => {
    const [complete, tail] = reduceOne(op(ramp(6), ramp(6)), "min_max", 4);
    expect([complete.tail, tail.tail]).toEqual([false, true]);
    const [whole] = reduceOne(op(ramp(8), ramp(8)), "min_max", 4);
    expect(whole.tail).toBe(false);
  });

  it("should bridge from the tail of an op to the op after it", () => {
    const o = spanned(op(ramp(6), ramp(6)), 0, 6);
    const next = spanned(op(ramp(2, alignment(1, 0)), ramp(2, alignment(1, 0))), 6, 8);
    const ops = new reduce.Reducer(new render.GLData()).reduce([o, next], "min_max", 4);
    // The segments of the tails of o and of next follow the bridge.
    expect(Array.from(line.bridgeVertices(ops, scale.XY.IDENTITY))).toEqual([
      5, 5, 0, 0, 3, 3, 4, 4, 4, 4, 5, 5, 0, 0, 1, 1,
    ]);
  });

  it("should keep the clock and stretch of each op it reduces", () => {
    const o = { ...spanned(op(ramp(6), ramp(6)), 0, 6), clock: 3, stretch: 5n };
    const reduced = new reduce.Reducer(new render.GLData()).reduce([o], "min_max", 4);
    expect(reduced.length).toBeGreaterThan(0);
    reduced.forEach((r) => expect([r.clock, r.stretch]).toEqual([3, 5n]));
  });

  describe("contiguous ops", () => {
    const XS = Array.from({ length: 20 }, (_, i) => i);
    const YS = XS.map((i) => (i * 7) % 11);

    // Returns the ops of XS and YS cut into series at the given sample indices. Each
    // series past the first holds its values off the given sample offsets.
    const cut = (at: number[], xOffset = 0, yOffset = 0): line.DrawOperation[] => {
      const ends = [...at, XS.length];
      return ends.map((end, i) => {
        const start = i === 0 ? 0 : ends[i - 1];
        const series = (values: number[], offset: number): Series => {
          const sampleOffset = i === 0 ? 0 : offset;
          return new Series({
            data: new Float32Array(
              values.slice(start, end).map((v) => v - sampleOffset),
            ),
            alignment: BigInt(start),
            sampleOffset,
          });
        };
        return op(series(XS, xOffset), series(YS, yOffset));
      });
    };
    const whole = (aggregation: Aggregation): line.DrawOperation[] =>
      reduceOne(cut([])[0], aggregation, 8);

    it.each<Aggregation>(["min_max", "average", "decimate"])(
      "should reduce %s groups across ops as one run of samples",
      (aggregation) => {
        const parts = new reduce.Reducer(new render.GLData()).reduce(
          cut([10]),
          aggregation,
          8,
        );
        const w = whole(aggregation);
        expect(values(parts, "y")).toEqual(values(w, "y"));
        expect(values(parts, "x")).toEqual(values(w, "x"));
        expect(parts.map((o) => o.y.alignment)).toEqual([0n, 16n]);
      },
    );

    it("should keep the extremes of a group whose first op holds only NaN", () => {
      const empty = op(ramp(2), new Series(new Float32Array([NaN, NaN])));
      const samples = op(
        new Series({ data: new Float32Array([2, 3]), alignment: 2n }),
        new Series({ data: new Float32Array([5, 1]), alignment: 2n }),
      );
      const r = new reduce.Reducer(new render.GLData()).reduce(
        [empty, samples],
        "min_max",
        4,
      );
      expect(values(r, "y")).toEqual([5, 1]);
      expect(values(r, "x")).toEqual([2, 3]);
    });

    it.each<Aggregation>(["min_max", "average", "decimate"])(
      "should reduce %s ops in two units apart, each with its conversion",
      (aggregation) => {
        const [a, b] = cut([10]);
        const conversion = unit.Conversion.between("psi", "bar");
        const psi: line.DrawOperation = {
          ...a,
          y: new Series({
            data: new Float32Array(YS.slice(0, 10)),
            alignment: 0n,
            unit: "psi",
          }),
          conversion,
        };
        const parts = new reduce.Reducer(new render.GLData()).reduce(
          [psi, b],
          aggregation,
          8,
        );
        const runs = [
          ...new reduce.Reducer(new render.GLData()).reduce([psi], aggregation, 8),
          ...new reduce.Reducer(new render.GLData()).reduce([b], aggregation, 8),
        ];
        expect(values(parts, "y")).toEqual(values(runs, "y"));
        expect(parts.map((o) => o.conversion)).toEqual(runs.map((o) => o.conversion));
        expect(parts[0].conversion).toBe(conversion);
        expect(parts.at(-1)?.conversion).toBeUndefined();
      },
    );

    it.each<Aggregation>(["min_max", "average", "decimate"])(
      "should reduce %s ops of two y data types apart",
      (aggregation) => {
        const [a, b] = cut([10]);
        const u8 = op(
          a.x,
          new Series({
            data: new Uint8Array(YS.slice(0, 10)),
            dataType: DataType.UINT8,
            alignment: 0n,
          }),
        );
        const parts = new reduce.Reducer(new render.GLData()).reduce(
          [u8, b],
          aggregation,
          8,
        );
        const runs = [
          ...new reduce.Reducer(new render.GLData()).reduce([u8], aggregation, 8),
          ...new reduce.Reducer(new render.GLData()).reduce([b], aggregation, 8),
        ];
        expect(values(parts, "y")).toEqual(values(runs, "y"));
        expect(values(parts, "x")).toEqual(values(runs, "x"));
        expect(parts.map((o) => o.y.dataType)).toEqual(runs.map((o) => o.y.dataType));
        expect(parts[0].y.dataType).toEqual(DataType.UINT8);
      },
    );

    it("should average float x samples that follow integer x samples unrounded", () => {
      const [a, b] = cut([10]);
      const i32 = op(
        new Series({
          data: new Int32Array(XS.slice(0, 10)),
          dataType: DataType.INT32,
          alignment: 0n,
        }),
        a.y,
      );
      const half = op(
        new Series({
          data: new Float32Array(XS.slice(10).map((v) => v + 0.5)),
          alignment: 10n,
        }),
        b.y,
      );
      const parts = new reduce.Reducer(new render.GLData()).reduce(
        [i32, half],
        "average",
        8,
      );
      const runs = [
        ...new reduce.Reducer(new render.GLData()).reduce([i32], "average", 8),
        ...new reduce.Reducer(new render.GLData()).reduce([half], "average", 8),
      ];
      // Either the x type change splits the run, as a y type change does, or the
      // group across it averages 8, 9, 10.5, ..., 15.5 to 11.875.
      expect([values(runs, "x"), [3, 11.875, 18]]).toContainEqual(values(parts, "x"));
    });

    it("should reduce a group that spans three or more ops", () => {
      const parts = new reduce.Reducer(new render.GLData()).reduce(
        cut([3, 6, 9, 12, 15, 18]),
        "min_max",
        8,
      );
      expect(values(parts, "y")).toEqual(values(whole("min_max"), "y"));
      expect(parts.map((o) => o.y.alignment)).toEqual([0n, 8n, 16n]);
    });

    it.each<Aggregation>(["min_max", "average"])(
      "should move %s values onto the sample offsets of the op a group starts in",
      (aggregation) => {
        const parts = new reduce.Reducer(new render.GLData()).reduce(
          cut([6], 100, 50),
          aggregation,
          8,
        );
        expect(values(parts, "y")).toEqual(values(whole(aggregation), "y"));
        expect(values(parts, "x")).toEqual(values(whole(aggregation), "x"));
      },
    );

    it("should draw the group an op starts inside once the op before it leaves", () => {
      const [a, b] = cut([10]);
      const reducer = new reduce.Reducer(new render.GLData());
      reducer.reduce([a, b], "min_max", 8);
      const r = reducer.reduce([b], "min_max", 8);
      const alone = reduceOne(b, "min_max", 8);
      expect(values(r, "y")).toEqual(values(alone, "y"));
      expect(r[0].y.alignment).toBe(8n);
    });

    it("should reduce a group again when the op that continues it leaves", () => {
      const [a, b] = cut([10]);
      const reducer = new reduce.Reducer(new render.GLData());
      reducer.reduce([a, b], "min_max", 8);
      const r = reducer.reduce([a], "min_max", 8);
      expect(values(r, "y")).toEqual(values(reduceOne(a, "min_max", 8), "y"));
    });

    it("should leave out an op that draws no group", () => {
      const ops = new reduce.Reducer(new render.GLData()).reduce(
        cut([3, 6]).slice(0, 2),
        "min_max",
        8,
      );
      expect(ops).toHaveLength(1);
    });

    it("should give the span of an op that draws no group to the op before it", () => {
      const [a, b, c] = cut([3, 6]);
      const [first, last] = new reduce.Reducer(new render.GLData()).reduce(
        [spanned(a, 0, 3), spanned(b, 3, 6), spanned(c, 6, 20)],
        "min_max",
        8,
      );
      expect(first.span.end).toEqual(last.span.start);
    });

    it("should leave the span of an op it passes through unchanged", () => {
      const [a, b, c] = cut([3, 6]);
      const reduced = new Series({
        data: new Float32Array(2),
        alignment: 0n,
        alignmentMultiple: 8n,
      });
      const passed = spanned(op(reduced, reduced), 0, 3);
      new reduce.Reducer(new render.GLData()).reduce(
        [spanned(a, 0, 3), passed, spanned(b, 3, 6), spanned(c, 6, 20)],
        "min_max",
        8,
      );
      expect(passed.span.end).toEqual(TimeStamp.seconds(3));
    });

    it.each<Aggregation>(["min_max", "average", "decimate"])(
      "should keep %s groups apart across ops with time between them",
      (aggregation) => {
        const [a, b] = cut([10]);
        const before = spanned(a, 0, 10);
        const after = spanned(b, 20, 30);
        const parts = new reduce.Reducer(new render.GLData()).reduce(
          [before, after],
          aggregation,
          8,
        );
        const alone = [before, after].flatMap((o) =>
          values(reduceOne(o, aggregation, 8), "y"),
        );
        expect(values(parts, "y")).toEqual(alone);
      },
    );

    it("should keep a group complete once the ops after it hold its samples", () => {
      const [a] = cut([6]);
      const createGrowing = (): Series =>
        Series.alloc({ capacity: 64, dataType: DataType.FLOAT32, alignment: 6n });
      const x = createGrowing();
      const y = createGrowing();
      const write = (...indices: number[]): void => {
        x.write(new Series(new Float32Array(indices.map((i) => XS[i]))));
        y.write(new Series(new Float32Array(indices.map((i) => YS[i]))));
      };
      const reducer = new reduce.Reducer(new render.GLData());
      write(6);
      const partial = reducer.reduce([a, op(x, y)], "min_max", 8)[0];
      write(7, 8);
      const complete = reducer.reduce([a, op(x, y)], "min_max", 8)[0];
      expect(complete).not.toBe(partial);
      expect(Array.from(complete.y)).toEqual(values(whole("min_max"), "y").slice(0, 2));
      write(9);
      expect(reducer.reduce([a, op(x, y)], "min_max", 8)[0].y).toBe(complete.y);
    });
  });

  describe("replaced ops", () => {
    it("should reduce a group again when the op it reads into is replaced", () => {
      const XS = Array.from({ length: 20 }, (_, i) => i);
      const YS = XS.map((i) => (i * 7) % 11);
      const series = (values: number[], start: number): Series =>
        new Series({ data: new Float32Array(values), alignment: BigInt(start) });
      const a = op(series(XS.slice(0, 6), 0), series(YS.slice(0, 6), 0));
      const b = op(series(XS.slice(6), 6), series(YS.slice(6), 6));
      const changed = YS.slice(6).map((v, i) => (i < 2 ? v + 100 : v));
      const replaced = op(series(XS.slice(6), 6), series(changed, 6));
      const reducer = new reduce.Reducer(new render.GLData());
      reducer.reduce([a, b], "min_max", 8);
      const r = reducer.reduce([a, replaced], "min_max", 8);
      const fresh = new reduce.Reducer(new render.GLData()).reduce(
        [a, replaced],
        "min_max",
        8,
      );
      expect(values(r, "y")).toEqual(values(fresh, "y"));
      expect(values(r, "y")[1]).toEqual(109);
    });

    it.each(["x", "y"] as const)(
      "should reduce a group again when only the %s of the op it reads into is replaced",
      (axis) => {
        const XS = Array.from({ length: 20 }, (_, i) => i);
        const YS = XS.map((i) => (i * 7) % 11);
        const series = (values: number[], start: number): Series =>
          new Series({ data: new Float32Array(values), alignment: BigInt(start) });
        const changed = (values: number[]): Series =>
          series(
            values.slice(6).map((v, i) => (i < 2 ? v + 100 : v)),
            6,
          );
        const a = op(series(XS.slice(0, 6), 0), series(YS.slice(0, 6), 0));
        const b = op(series(XS.slice(6), 6), series(YS.slice(6), 6));
        const replaced = axis === "x" ? op(changed(XS), b.y) : op(b.x, changed(YS));
        const reducer = new reduce.Reducer(new render.GLData());
        const first = values(reducer.reduce([a, b], "average", 8), axis);
        const r = values(reducer.reduce([a, replaced], "average", 8), axis);
        const fresh = new reduce.Reducer(new render.GLData()).reduce(
          [a, replaced],
          "average",
          8,
        );
        expect(r).toEqual(values(fresh, axis));
        expect(r).not.toEqual(first);
      },
    );

    it("should keep its groups when the op it reads into is replaced with equal samples", () => {
      const XS = Array.from({ length: 20 }, (_, i) => i);
      const YS = XS.map((i) => (i * 7) % 11);
      const series = (values: number[], start: number): Series =>
        new Series({ data: new Float32Array(values), alignment: BigInt(start) });
      const a = op(series(XS.slice(0, 6), 0), series(YS.slice(0, 6), 0));
      const b = op(series(XS.slice(6), 6), series(YS.slice(6), 6));
      const compacted = op(series(XS.slice(6), 6), series(YS.slice(6), 6));
      const reducer = new reduce.Reducer(new render.GLData());
      const first = reducer.reduce([a, b], "min_max", 8);
      const second = reducer.reduce([a, compacted], "min_max", 8);
      expect(second[0].y).toBe(first[0].y);
      expect(second).toHaveLength(first.length);
    });

    it("should keep its groups once an op past it changed the samples a group read", () => {
      const XS = Array.from({ length: 20 }, (_, i) => i);
      const YS = XS.map((i) => (i * 7) % 11);
      const series = (values: number[], start: number): Series =>
        new Series({ data: new Float32Array(values), alignment: BigInt(start) });
      const a = op(series(XS.slice(0, 14), 0), series(YS.slice(0, 14), 0));
      const past = (shift: number): line.DrawOperation =>
        op(
          series(XS.slice(14), 14),
          series(
            YS.slice(14).map((v) => v + shift),
            14,
          ),
        );
      const reducer = new reduce.Reducer(new render.GLData());
      reducer.reduce([a, past(0)], "min_max", 8);
      const second = reducer.reduce([a, past(100)], "min_max", 8);
      const third = reducer.reduce([a, past(200)], "min_max", 8);
      expect(third[0].y).toBe(second[0].y);
      const fresh = new reduce.Reducer(new render.GLData()).reduce(
        [a, past(200)],
        "min_max",
        8,
      );
      expect(values(third, "y")).toEqual(values(fresh, "y"));
    });

    // A seeded mulberry32 generator, so each random case reproduces from its seed.
    const random = (seed: number) => (): number => {
      seed = (seed + 0x6d2b79f5) | 0;
      let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
      t ^= t + Math.imul(t ^ (t >>> 7), 61 | t);
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };

    const AGGREGATIONS: Aggregation[] = ["min_max", "average", "decimate"];

    it.each(Array.from({ length: 150 }, (_, i) => i + 1))(
      "should match a new reducer as the op past an op grows and is replaced, seed %i",
      (seed) => {
        const rand = random(seed);
        const aggregation = AGGREGATIONS[seed % AGGREGATIONS.length];
        const groupSize = 2 ** (1 + Math.floor(rand() * 3));
        const alloc = (alignment: number): Series =>
          Series.alloc({
            capacity: 512,
            dataType: DataType.FLOAT32,
            alignment: BigInt(alignment),
          });
        const point = (): number => Math.round(rand() * 100);
        // The op that only grows, and the op past it whose samples may change, as a
        // final and a pending held series are.
        const a = { x: alloc(0), y: alloc(0) };
        let b = { x: alloc(0), y: alloc(0), xs: [] as number[], ys: [] as number[] };
        const write = (s: Series, v: number[]): void => {
          s.write(new Series(new Float32Array(v)));
        };
        const replace = (xs: number[], ys: number[]): void => {
          const at = a.x.length;
          b = { x: alloc(at), y: alloc(at), xs, ys };
          write(b.x, xs);
          write(b.y, ys);
        };
        const reducer = new reduce.Reducer(new render.GLData());
        for (let step = 0; step < 30; step++) {
          const roll = rand();
          const n = 1 + Math.floor(rand() * 5);
          const xs = Array.from({ length: n }, point);
          const ys = Array.from({ length: n }, point);
          if (roll < 0.4) {
            write(b.x, xs);
            write(b.y, ys);
            b.xs.push(...xs);
            b.ys.push(...ys);
          } else {
            // Moves some pending samples to the final op with new values, and builds
            // the rest again with new values.
            const moved = Math.min(b.xs.length, Math.floor(rand() * (b.xs.length + 1)));
            write(a.x, [...xs, ...b.xs.slice(0, moved).map((v) => v + 1)]);
            write(a.y, [...ys, ...b.ys.slice(0, moved).map((v) => v + 1)]);
            replace(
              b.xs.slice(moved).map((v) => v + 2),
              b.ys.slice(moved).map((v) => v + 2),
            );
          }
          // A draw op always holds a sample.
          const ops = [a, b].filter((o) => o.x.length > 0).map((o) => op(o.x, o.y));
          const kept = reducer.reduce(ops, aggregation, groupSize);
          const fresh = new reduce.Reducer(new render.GLData()).reduce(
            ops,
            aggregation,
            groupSize,
          );
          expect(values(kept, "x")).toEqual(values(fresh, "x"));
          expect(values(kept, "y")).toEqual(values(fresh, "y"));
        }
      },
    );
  });

  describe("growth", () => {
    const createGrowing = (): Series =>
      Series.alloc({ capacity: 64, dataType: DataType.FLOAT32 });
    const write = (s: Series, ...values: number[]): void => {
      s.write(new Series(new Float32Array(values)));
    };

    it("should append the groups completed since the last call", () => {
      const x = createGrowing();
      const y = createGrowing();
      write(x, 0, 1, 2, 3, 4, 5);
      write(y, 3, 1, 4, 1, 5, 9);
      const reducer = new reduce.Reducer(new render.GLData());
      const first = reducer.reduce([op(x, y)], "min_max", 4);
      expect(values(first, "y")).toEqual([1, 4, 5, 9]);
      // A complete group reduced again would pick up the change.
      (y.data as Float32Array)[0] = -100;
      write(x, 6, 7, 8, 9);
      write(y, 2, 6, 0, 8);
      const second = reducer.reduce([op(x, y)], "min_max", 4);
      expect(values(second, "y")).toEqual([1, 4, 9, 2, 0, 8]);
      expect(values(second, "x")).toEqual([1, 2, 5, 6, 8, 9]);
      expect(second[0].y).toBe(first[0].y);
      expect(first[1].y.refCount).toBe(0);
      expect(second[1].y.refCount).toBe(1);
    });

    it("should move its complete groups to a series with more room when full", () => {
      const source = op(ramp(256), ramp(256));
      const counted = (count: number): line.DrawOperation => ({ ...source, count });
      const reducer = new reduce.Reducer(new render.GLData());
      const first = reducer.reduce([counted(128)], "average", 2);
      const second = reducer.reduce([counted(130)], "average", 2);
      expect(values(second, "y")).toEqual(
        values(reduceOne(counted(130), "average", 2), "y"),
      );
      expect(second[0].y).not.toBe(first[0].y);
      expect(first[0].y.refCount).toBe(0);
    });

    it("should return the same op while the count holds", () => {
      const x = createGrowing();
      const y = createGrowing();
      write(x, 0, 1, 2);
      write(y, 0, 1, 2);
      const reducer = new reduce.Reducer(new render.GLData());
      const first = reducer.reduce([op(x, y)], "min_max", 4)[0];
      expect(reducer.reduce([op(x, y)], "min_max", 4)[0].y).toBe(first.y);
    });
  });

  describe("cut ops", () => {
    const cutAt = (
      o: line.DrawOperation,
      lo: number,
      count: number,
    ): line.DrawOperation => ({
      ...o,
      xOffset: o.xOffset + lo,
      yOffset: o.yOffset + lo,
      count,
    });

    it("should reduce only the samples of a cut op", () => {
      const r = reduceOne(cutAt(op(ramp(64), ramp(64)), 32, 8), "min_max", 4);
      expect(values(r, "y")).toEqual([32, 35, 36, 39]);
      expect(r[0].y.alignment).toBe(32n);
    });

    it("should keep its groups while a cut op keeps its start", () => {
      const o = op(ramp(64), ramp(64));
      const reducer = new reduce.Reducer(new render.GLData());
      const first = reducer.reduce([cutAt(o, 32, 8)], "min_max", 4)[0];
      const second = reducer.reduce([cutAt(o, 32, 8)], "min_max", 4)[0];
      expect(second.y).toBe(first.y);
    });

    it("should draw as a new reducer once a pan cuts off the op it reads into", () => {
      const a = op(ramp(11), ramp(11));
      const b = op(ramp(4, 11n), ramp(4, 11n));
      const reducer = new reduce.Reducer(new render.GLData());
      reducer.reduce([a, b], "min_max", 2);
      reducer.reduce([cutAt(a, 0, 6)], "min_max", 2);
      const home = reducer.reduce([a, b], "min_max", 2);
      const fresh = new reduce.Reducer(new render.GLData()).reduce(
        [a, b],
        "min_max",
        2,
      );
      expect(home.map((o) => o.count)).toEqual(fresh.map((o) => o.count));
      expect(values(home, "y")).toEqual(values(fresh, "y"));
    });

    it("should reduce from the new start of a cut op that moves", () => {
      const o = op(ramp(64), ramp(64));
      const reducer = new reduce.Reducer(new render.GLData());
      const first = reducer.reduce([cutAt(o, 32, 8)], "min_max", 4)[0];
      const moved = reducer.reduce([cutAt(o, 40, 8)], "min_max", 4)[0];
      expect(Array.from(moved.y)).toEqual([40, 43, 44, 47]);
      expect(first.y.refCount).toBe(0);
    });
  });

  describe("release", () => {
    const refCounts = (o: line.DrawOperation): number[] => [o.x.refCount, o.y.refCount];

    it("should release the pairs of ops that leave the list", () => {
      const a = op(ramp(8), ramp(8));
      const b = op(ramp(8, 8n), ramp(8, 8n));
      const reducer = new reduce.Reducer(new render.GLData());
      const [ra, rb] = reducer.reduce([a, b], "min_max", 4);
      expect(reducer.reduce([b], "min_max", 4)[0].y).toBe(rb.y);
      expect(refCounts(ra)).toEqual([0, 0]);
      expect(refCounts(rb)).toEqual([1, 1]);
    });

    it("should release every pair when the group size changes", () => {
      const o = op(ramp(16), ramp(16));
      const reducer = new reduce.Reducer(new render.GLData());
      const four = reducer.reduce([o], "min_max", 4)[0];
      const eight = reducer.reduce([o], "min_max", 8)[0];
      expect(refCounts(four)).toEqual([0, 0]);
      expect(refCounts(eight)).toEqual([1, 1]);
      expect(reducer.reduce([o], "min_max", 1)[0]).toBe(o);
      expect(refCounts(eight)).toEqual([0, 0]);
    });

    it("should release every pair when the aggregation changes", () => {
      const o = op(ramp(16), ramp(16));
      const reducer = new reduce.Reducer(new render.GLData());
      const minMax = reducer.reduce([o], "min_max", 4)[0];
      reducer.reduce([o], "decimate", 4);
      expect(refCounts(minMax)).toEqual([0, 0]);
    });

    it("should release every pair on release", () => {
      const reducer = new reduce.Reducer(new render.GLData());
      const r = reducer.reduce([op(ramp(8), ramp(8))], "min_max", 4)[0];
      reducer.release();
      expect(refCounts(r)).toEqual([0, 0]);
    });
  });
  it.each<Aggregation>(["min_max", "average"])(
    "should keep the clock of the source series under %s",
    (aggregation) => {
      const x = new Series({ data: new Float32Array([0, 1, 2, 3]), clock: 5 });
      const y = new Series({ data: new Float32Array([3, 1, 4, 1]), clock: 5 });
      const [r] = reduceOne(op(x, y), aggregation, 2);
      expect(r.x.clock).toBe(5);
      expect(r.y.clock).toBe(5);
    },
  );
});
