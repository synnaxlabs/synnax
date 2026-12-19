// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { MultiSeries, Series, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { lineTest } from "@/vis/line/aether/testutil";

const { PROPS, values, stamps, RANGE } = lineTest;
type Data = lineTest.Data;

// Returns a source of the values on the clock, stamped at the seconds.
const source = (data: number[], seconds: number[], clock: number) => {
  const s = values(data, clock);
  const src = telemTest.source<Data>([s.bounds, new MultiSeries([s])]);
  src.time = new MultiSeries([stamps(seconds, clock)]);
  return src;
};

// Returns a source of an index on the clock: its values are its stamps in seconds.
const index = (seconds: number[], clock: number) => {
  const time = new MultiSeries([stamps(seconds, clock)]);
  const src = telemTest.source<Data>([time.bounds, time]);
  src.time = time;
  src.stamps = true;
  return src;
};

// Mounts a line of x against y, each a source of values and their stamps in seconds,
// and returns the value found at the x target.
const find = (
  x: [number[], number[], number],
  y: [number[], number[], number],
  target: number,
): { x: number; y: number } => findIn(source(...x), source(...y), target);

// Mounts a line of the x source against the y source, and returns the value found at
// the x target.
const findIn = (
  x: telemTest.TestSource<Data>,
  y: telemTest.TestSource<Data>,
  target: number,
): { x: number; y: number } => {
  const { line: l } = lineTest.mount(x, y);
  lineTest.frame(l, PROPS);
  return l.findByXValue(PROPS, target).value;
};

describe("Line on two clocks", () => {
  describe("findByXValue", () => {
    it("should find a point after a gap past the hold limit of x", () => {
      // y at 6.5 s lies past the hold limit of x, so its held x is NaN.
      expect(
        find(
          [[10, 20, 30, 80, 90], [1, 2, 3, 8, 9], 1],
          [[1, 2, 3, 4, 5], [3, 5, 6.5, 8, 9], 2],
          80,
        ),
      ).toEqual({ x: 80, y: 4 });
    });

    it("should find a point after y samples before the first sample of x", () => {
      expect(find([[20], [2], 1], [[1, 2, 3], [1, 2, 3], 2], 20)).toEqual({
        x: 20,
        y: 2,
      });
    });

    it("should find a point after a gap past the hold limit of an index x", () => {
      const s = (t: number) => Number(TimeStamp.seconds(t).valueOf());
      expect(
        findIn(
          index([1, 2, 3, 8, 9], 1),
          source([1, 2, 3, 4, 5], [3, 5, 6.5, 8, 9], 2),
          s(8),
        ),
      ).toEqual({ x: s(8), y: 4 });
    });

    it("should find a point after y samples before an index x starts", () => {
      const s = (t: number) => Number(TimeStamp.seconds(t).valueOf());
      expect(findIn(index([2], 1), source([1, 2, 3], [1, 2, 3], 2), s(2))).toEqual({
        x: s(2),
        y: 2,
      });
    });

    // Returns a source of y with values at the seconds on clock 2, then values at the
    // seconds on clock 1 that start at alignment 20.
    const moved = (
      [values2, seconds2]: [number[], number[]],
      [values1, seconds1]: [number[], number[]],
    ) => {
      const at20 = (series: Series): Series =>
        new Series({
          data: series.data,
          dataType: series.dataType,
          timeRange: RANGE,
          clock: series.clock,
          alignment: 20n,
        });
      const v = new MultiSeries([values(values2, 2), at20(values(values1, 1))]);
      const y = telemTest.source<Data>([v.bounds, v]);
      y.time = new MultiSeries([stamps(seconds2, 2), at20(stamps(seconds1, 1))]);
      return y;
    };
    const s = (t: number) => Number(TimeStamp.seconds(t).valueOf());
    const steps = (count: number, step: number) =>
      Array.from({ length: count }, (_, i) => i * step);

    it("should find a y sample on a second clock where x covers its time", () => {
      // y moves from clock 2 to clock 1, the clock of x, and x covers both spans.
      const y = moved(
        [
          [100, 101, 102],
          [0, 1, 2],
        ],
        [
          [20, 21],
          [20, 21],
        ],
      );
      const x = index(steps(31, 1), 1);
      expect(findIn(x, y, s(1))).toEqual({ x: s(1), y: 101 });
      expect(findIn(x, y, s(21))).toEqual({ x: s(21), y: 21 });
    });

    it("should find a y sample on a second clock past a nearer x sample", () => {
      // x at 0.5 s holds no y of clock 1, so the held y at 1 s wins.
      const y = moved(
        [
          [100, 101, 102],
          [0, 1, 2],
        ],
        [
          [10, 10.5],
          [10, 10.5],
        ],
      );
      const x = index(steps(61, 0.5), 1);
      expect(findIn(x, y, s(0.3))).toEqual({ x: s(1), y: 101 });
    });

    it("should find a sparse y sample on a second clock", () => {
      const y = moved(
        [
          [100, 110],
          [0, 10],
        ],
        [
          [20, 21],
          [20, 21],
        ],
      );
      const x = index(steps(31, 1), 1);
      expect(findIn(x, y, s(5))).toEqual({ x: s(10), y: 110 });
    });

    it("should find the last y sample when x runs past y", () => {
      const y = moved(
        [
          [100, 101, 102],
          [0, 1, 2],
        ],
        [
          [20, 21],
          [20, 21],
        ],
      );
      const x = index(steps(31, 1), 1);
      expect(findIn(x, y, s(25))).toEqual({ x: s(21), y: 21 });
    });

    it("should find the same points on one clock", () => {
      expect(
        find([[30, 30, 80, 90], [3, 5, 8, 9], 1], [[1, 2, 4, 5], [3, 5, 8, 9], 1], 80),
      ).toEqual({ x: 80, y: 4 });
    });
  });
});
