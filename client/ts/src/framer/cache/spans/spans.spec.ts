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
  dynamicWindow,
  Series,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { spans as cacheSpans } from "@/framer/cache/spans";

const START = TimeStamp.seconds(1_000);

// Returns the values, stamped at seconds after START.
const at = (
  seconds: number[],
  values: number[],
  props: { unit?: string; unitKey?: number } = {},
): cacheSpans.Timed => ({
  series: new Series({ data: new Float32Array(values), ...props }),
  time: new Series({
    data: new BigInt64Array(
      seconds.map((s) => START.add(TimeSpan.seconds(s)).valueOf()),
    ),
    dataType: DataType.TIMESTAMP,
  }),
});

const range = (from: number, to: number): TimeRange =>
  new TimeRange(START.add(TimeSpan.seconds(from)), START.add(TimeSpan.seconds(to)));

const valuesOf = (spans: cacheSpans.Spans): number[] =>
  spans.points().flatMap(({ series }) => Array.from(series.data as Float64Array));

const secondsOf = (spans: cacheSpans.Spans): number[] =>
  spans
    .points()
    .flatMap(({ time }) =>
      Array.from(time.data as BigInt64Array, (t) => Number(t - START.valueOf()) / 1e9),
    );

// Ten spans of 1 s that end at the newest sample.
const create = (props: Partial<cacheSpans.SpansProps> = {}): cacheSpans.Spans =>
  new cacheSpans.Spans({
    window: dynamicWindow(TimeSpan.seconds(10)),
    count: 10,
    aggregation: "average",
    ...props,
  });

const minMax = (): cacheSpans.Spans => create({ aggregation: "min_max", count: 20 });

describe("Spans", () => {
  describe("aggregations", () => {
    const samples = at([0, 0.25, 0.5, 1.5], [4, 1, 7, 3]);

    it("should give the average of each span at its middle", () => {
      const spans = create();
      spans.add(samples);
      expect(valuesOf(spans)).toEqual([4, 3]);
      expect(secondsOf(spans)).toEqual([0.5, 1.5]);
    });

    it("should give the smallest and largest sample of each span", () => {
      const spans = minMax();
      spans.add(samples);
      expect(valuesOf(spans)).toEqual([1, 7, 3, 3]);
      expect(secondsOf(spans)).toEqual([0.25, 0.75, 1.25, 1.5]);
    });

    it("should give the first sample of each span under decimate", () => {
      const spans = create({ aggregation: "decimate" });
      spans.add(samples);
      expect(valuesOf(spans)).toEqual([4, 3]);
    });

    it("should leave out samples that are not numbers", () => {
      const spans = minMax();
      spans.add(at([0, 0.5, 1.5], [NaN, 2, NaN]));
      expect(valuesOf(spans)).toEqual([2, 2]);
    });

    it("should read 64-bit integers and a sample offset", () => {
      const spans = create();
      const { time } = at([0, 0.5], [0, 0]);
      const data = new BigInt64Array([5n, 7n]);
      spans.add({ series: new Series({ data, sampleOffset: 10n }), time });
      expect(valuesOf(spans)).toEqual([16]);
    });
  });

  describe("window", () => {
    it("should drop the spans that a newer sample pushes out", () => {
      const spans = create();
      spans.add(at([0, 5, 12], [1, 2, 3]));
      expect(valuesOf(spans)).toEqual([2, 3]);
    });

    it("should keep the edges of its spans while the window moves", () => {
      const spans = create();
      spans.add(at([3.2, 3.9], [1, 3]));
      const before = secondsOf(spans)[0];
      spans.add(at([9.7], [5]));
      expect(before).toBe(3.5);
      expect(secondsOf(spans)[0]).toBe(3.5);
    });

    it("should leave out the samples outside a static window", () => {
      const spans = create({ window: staticWindow(range(2, 12)) });
      spans.add(at([1, 2, 11, 12], [1, 2, 3, 4]));
      expect(valuesOf(spans)).toEqual([2, 3]);
      expect(spans.end).toEqual(START.add(TimeSpan.seconds(11)).add(1));
    });

    it.each(["average", "min_max", "decimate"] as const)(
      "should match a reduction of the samples in its window as it moves: %s",
      (aggregation) => {
        const spans = create({
          aggregation,
          count: aggregation === "min_max" ? 20 : 10,
        });
        const seconds = Array.from({ length: 400 }, (_, i) => i * 0.13);
        const values = seconds.map((_, i) => (i * 37) % 101);
        for (let i = 0; i < seconds.length; i += 7)
          spans.add(at(seconds.slice(i, i + 7), values.slice(i, i + 7)));
        const first = Math.floor(seconds[seconds.length - 1] - 10);
        const expected: number[] = [];
        for (let s = first; s <= seconds[seconds.length - 1]; s++) {
          const held = values.filter((_, i) => Math.floor(seconds[i]) === s);
          if (aggregation === "min_max")
            expected.push(Math.min(...held), Math.max(...held));
          else if (aggregation === "decimate") expected.push(held[0]);
          else expected.push(held.reduce((a, b) => a + b) / held.length);
        }
        const actual = valuesOf(spans);
        expect(actual).toHaveLength(expected.length);
        actual.forEach((v, i) => expect(v).toBeCloseTo(expected[i]));
      },
    );

    it("should hold nothing old after a sample far ahead", () => {
      const spans = create();
      spans.add(at([0, 1, 2, 3], [1, 2, 3, 4]));
      spans.add(at([500], [9]));
      expect(valuesOf(spans)).toEqual([9]);
    });

    it("should take older samples once its newest ones leave", () => {
      const spans = create();
      spans.add(at([10, 20], [1, 2]));
      spans.replace(range(15, 21), [], TimeStamp.MAX);
      expect(spans.end).toEqual(START.add(TimeSpan.seconds(10)).add(1));
      spans.replace(range(0, 5), [at([2], [7])], TimeStamp.MAX);
      expect(valuesOf(spans)).toEqual([7, 1]);
    });

    it("should take older samples after all of its samples leave", () => {
      const spans = create();
      const year = 365 * 24 * 3600;
      spans.add(at([year], [1]));
      spans.replace(range(year - 10, year + 1), [], TimeStamp.MAX);
      expect(spans.end).toBeNull();
      spans.replace(range(0, 10), [at([1], [2])], TimeStamp.MAX);
      expect(valuesOf(spans)).toEqual([2]);
    });
  });

  describe("units", () => {
    const PSI = { unit: "psi", unitKey: 1 };
    const BAR = { unit: "bar", unitKey: 2 };

    const unitsOf = (spans: cacheSpans.Spans): [string, number, number[]][] =>
      spans
        .points()
        .map(({ series: s }) => [
          s.unit,
          s.unitKey,
          Array.from(s.data as Float64Array),
        ]);

    it("should give one series for each stretch of one unit, in time order", () => {
      const spans = create();
      spans.add(at([0.5, 1.5], [10, 20], PSI));
      spans.add(at([2.5, 3.5], [1, 2], BAR));
      spans.add(at([4.5], [30], PSI));
      expect(unitsOf(spans)).toEqual([
        ["psi", 1, [10, 20]],
        ["bar", 2, [1, 2]],
        ["psi", 1, [30]],
      ]);
      expect(secondsOf(spans)).toEqual([0.5, 1.5, 2.5, 3.5, 4.5]);
    });

    it("should part two units with one text, whose keys differ", () => {
      const spans = create();
      spans.add(at([0.5], [10], PSI));
      spans.add(at([1.5], [20], { ...PSI, unitKey: 3 }));
      expect(unitsOf(spans).map(([, key]) => key)).toEqual([1, 3]);
    });

    it("should give a span that holds two units the samples of the newest", () => {
      const spans = create();
      spans.add(at([0.2, 0.4], [10, 20], PSI));
      spans.add(at([0.6, 0.8], [1, 3], BAR));
      expect(unitsOf(spans)).toEqual([["bar", 2, [2]]]);
      // An older read in the first unit does not come back.
      spans.replace(range(0, 1), [at([0.2, 0.4], [10, 20], PSI)], START);
      expect(unitsOf(spans)).toEqual([["bar", 2, [2]]]);
    });

    it("should take a span back in the unit of a read that replaces it", () => {
      const spans = create();
      spans.add(at([0.5, 1.5], [10, 20], PSI));
      const committed = START.add(TimeSpan.seconds(2));
      spans.replace(range(0, 2), [at([0.5, 1.5], [1, 2], BAR)], committed);
      expect(unitsOf(spans)).toEqual([["bar", 2, [1, 2]]]);
    });

    it("should part the pairs of a min_max", () => {
      const spans = minMax();
      spans.add(at([0.2, 0.4], [10, 20], PSI));
      spans.add(at([1.2, 1.4], [1, 2], BAR));
      expect(unitsOf(spans)).toEqual([
        ["psi", 1, [10, 20]],
        ["bar", 2, [1, 2]],
      ]);
    });
  });

  describe("reads", () => {
    it("should not bias the average with a sample that came both ways", () => {
      const spans = create();
      spans.add(at([0.5], [10]));
      const all = at([0, 0.25, 0.5], [1, 1, 10]);
      spans.replace(range(0, 1), [all], START);
      expect(valuesOf(spans)).toEqual([4]);
    });

    it("should keep the streamed samples of a span that can still commit", () => {
      const spans = minMax();
      spans.add(at([0.5], [10]));
      spans.replace(range(0, 1), [at([0], [1])], START);
      expect(valuesOf(spans)).toEqual([1, 10]);
    });

    it("should drop an extreme that a committed read no longer holds", () => {
      const spans = minMax();
      spans.add(at([0.5, 1.5], [10, 3]));
      spans.replace(range(0, 1), [at([0], [1])], range(0, 1).end);
      expect(valuesOf(spans)).toEqual([1, 1, 3, 3]);
    });

    it("should weigh a reduced sample by the samples it stands for", () => {
      const spans = create();
      const reduced = at([0.2], [2]);
      reduced.series = new Series({
        data: new Float32Array([2]),
        alignmentMultiple: 9n,
      });
      spans.replace(range(0, 1), [reduced, at([0.9], [12])], START);
      expect(valuesOf(spans)).toEqual([3]);
    });

    it("should put both samples of a reduced pair in one span", () => {
      const spans = minMax();
      const { time } = at([0.8, 1.1], [0, 0]);
      const series = new Series({
        data: new Float32Array([-5, 5]),
        alignmentMultiple: 50n,
      });
      spans.replace(range(0, 2), [{ series, time }], START);
      expect(valuesOf(spans)).toEqual([-5, 5]);
    });
  });
});
