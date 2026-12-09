// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, MultiSeries, Series, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { pair } from "@/vis/line/aether/pair";

const X_CLOCK = 1;
const Y_CLOCK = 2;

const RANGE = new TimeRange(TimeStamp.seconds(0), TimeStamp.seconds(10_000));

const stamps = (seconds: number[], clock: number): Series =>
  new Series({
    data: new BigInt64Array(seconds.map((s) => TimeStamp.seconds(s).valueOf())),
    dataType: DataType.TIMESTAMP,
    timeRange: RANGE,
    clock,
  });

const values = (data: number[], clock: number, alignment = 0n): Series =>
  new Series({
    data: new Float64Array(data),
    dataType: DataType.FLOAT64,
    timeRange: RANGE,
    alignment,
    clock,
  });

// A channel's series: the values of each series, and the stamp in seconds of each
// value.
type Channel = Array<[number[], number[]]>;

const multi = (ch: Channel, clock: number) => ({
  series: new MultiSeries(ch.map(([v]) => values(v, clock))),
  time: new MultiSeries(ch.map(([, t]) => stamps(t, clock))),
});

// Returns the values of the held series in out, in alignment order.
const heldValues = (out: MultiSeries): number[] =>
  out.series
    .filter((s) => s.clock === Y_CLOCK)
    .toSorted((a, b) => Number(a.alignment - b.alignment))
    .flatMap((s) => Array.from({ length: s.length }, (_, i) => Number(s.at(i, true))));

// Returns the held x value of each y stamp, from a new hold.
const held = (x: Channel, ySeconds: number[]): number[] => {
  const xs = multi(x, X_CLOCK);
  const ys = multi([[ySeconds.map(() => 0), ySeconds]], Y_CLOCK);
  const out = new pair.Hold().x(xs.series, xs.time, ys.series, ys.time);
  return heldValues(out);
};

// Returns the held x value of each y stamp, from a new hold given x's look-back.
const heldBack = (x: Channel, back: Channel, ySeconds: number[]): number[] => {
  const xs = multi(x, X_CLOCK);
  const ys = multi([[ySeconds.map(() => 0), ySeconds]], Y_CLOCK);
  const lookBack = multi(back, X_CLOCK);
  const out = new pair.Hold().x(xs.series, xs.time, ys.series, ys.time, {
    data: lookBack.series,
    time: lookBack.time,
  });
  return heldValues(out);
};

// Returns n stamps in seconds that start at 0 and step by the intervals in turn.
const steps = (intervals: number[]): number[] =>
  intervals.reduce<number[]>((s, iv) => [...s, s[s.length - 1] + iv], [0]);

describe("Hold", () => {
  describe("x", () => {
    it("should hold the last value of x at or before each stamp", () => {
      expect(
        held(
          [
            [
              [10, 20],
              [1, 2],
            ],
          ],
          [1, 1.5, 2, 2.5],
        ),
      ).toEqual([10, 10, 20, 20]);
    });

    it("should give no point before x has a sample", () => {
      expect(held([[[20], [2]]], [1, 2])).toEqual([NaN, 20]);
    });

    it("should hold across the series of x", () => {
      expect(
        held(
          [
            [
              [1, 2, 3],
              [1, 2, 3],
            ],
            [
              [4, 5],
              [4, 5],
            ],
          ],
          [3.5, 4, 5.5],
        ),
      ).toEqual([3, 4, 5]);
    });

    it("should hold samples of x that start after the first y stamp", () => {
      expect(
        held(
          [
            [
              [7, 8],
              [2, 3],
            ],
          ],
          [1, 2, 3, 4],
        ),
      ).toEqual([NaN, 7, 8, 8]);
    });

    it("should take the value of a bigint x relative to its own first sample", () => {
      const x = new Series({
        data: new BigInt64Array([TimeStamp.seconds(1000).valueOf()]),
        dataType: DataType.TIMESTAMP,
        timeRange: RANGE,
        clock: X_CLOCK,
      });
      const ys = multi([[[0], [5]]], Y_CLOCK);
      const out = new pair.Hold().x(
        new MultiSeries([x]),
        new MultiSeries([stamps([1], X_CLOCK)]),
        ys.series,
        ys.time,
      );
      expect(Number(out.series[0].at(0, true))).toEqual(
        Number(TimeStamp.seconds(1000).valueOf()),
      );
    });

    describe("Hold limit", () => {
      it("should give no point past 3 median intervals, and hold again after", () => {
        // The interval is 1 s, so the limit is 3 s: 3 holds 3, 5 holds 3 for 2 s, 6.5
        // holds 3 for 3.5 s and gives no point, and 8 has its own sample.
        expect(
          held(
            [
              [
                [1, 2, 3, 80],
                [1, 2, 3, 8],
              ],
            ],
            [3, 5, 6.5, 8],
          ),
        ).toEqual([3, 3, NaN, 80]);
      });

      it("should hold x with one sample with no limit", () => {
        expect(held([[[10], [1]]], [1, 1000])).toEqual([10, 10]);
      });

      it("should take the median of the last 16 intervals", () => {
        // 16 intervals of 1 s, then 2 of 2 s: the median of the last 16 is still 1 s,
        // so a stamp 4 s after the last sample gives no point.
        const t = [...steps(Array(16).fill(1)), 18, 20];
        expect(held([[t.map(() => 0), t]], [20, 24])).toEqual([0, NaN]);
      });

      it("should take the median of no more than the last 16 intervals", () => {
        // The last 16 intervals are 8 of 1 s and 8 of 3 s, so the limit is 6 s. One
        // interval more or less would leave x with no steady rate.
        const t = steps([...Array(12).fill(1), ...Array(8).fill(3)]);
        expect(held([[t.map(() => 1), t]], [42, 43])).toEqual([1, NaN]);
      });

      it("should average the two middle intervals of an even count", () => {
        // Intervals of 1 s and 3 s: the median is 2 s, so the limit is 6 s.
        expect(
          held(
            [
              [
                [0, 0, 0],
                [0, 1, 4],
              ],
            ],
            [10, 10.5],
          ),
        ).toEqual([0, NaN]);
      });

      it("should hold an unsteady x with no limit", () => {
        // Half the intervals lie past a factor of 2 of their median.
        const t = steps([1, 10, 1, 10]);
        expect(held([[t.map(() => 5), t]], [1000])).toEqual([5]);
      });

      it.each([
        ["twice the median", [2, 2, 2, 2, 2, 4, 4, 4]],
        ["half the median", [1, 1, 1, 2, 2, 2, 2, 2]],
      ])("should count an interval at %s as near it", (_, intervals) => {
        // Steady, so 10 s past the last sample is past the limit of 6 s.
        const t = steps(intervals);
        expect(held([[t.map(() => 1), t]], [t[t.length - 1] + 10])).toEqual([NaN]);
      });

      it.each([
        ["under half the median", [1, 1, 1, 4, 4, 4, 4, 4]],
        ["over twice the median", [1, 1, 1, 1, 1, 3, 3, 3]],
      ])("should not count an interval %s as near it", (_, intervals) => {
        // 3 in 8 intervals are not near, so x has no steady rate and no limit.
        const t = steps(intervals);
        expect(held([[t.map(() => 1), t]], [1000])).toEqual([1]);
      });
    });

    it("should return x when every y series has a series of x on its clock", () => {
      const xs = multi([[[1], [1]]], X_CLOCK);
      const ys = multi([[[1], [1]]], X_CLOCK);
      expect(new pair.Hold().x(xs.series, xs.time, ys.series, ys.time)).toBe(xs.series);
    });

    it("should return x for a y series with no clock", () => {
      const xs = multi([[[1], [1]]], X_CLOCK);
      const ys = multi([[[1], [1]]], 0);
      expect(new pair.Hold().x(xs.series, xs.time, ys.series, ys.time)).toBe(xs.series);
    });

    it("should return x while the time of x or y is unknown", () => {
      const xs = multi([[[1], [1]]], X_CLOCK);
      const ys = multi([[[1], [1]]], Y_CLOCK);
      const hold = new pair.Hold();
      expect(hold.x(xs.series, undefined, ys.series, ys.time)).toBe(xs.series);
      expect(hold.x(xs.series, xs.time, ys.series, undefined)).toBe(xs.series);
    });

    it("should split the held samples of y at the last stamp of x", () => {
      const xs = multi([[[1], [1]]], X_CLOCK);
      const y = values([0, 0, 0], Y_CLOCK, 42n);
      const out = new pair.Hold().x(
        xs.series,
        xs.time,
        new MultiSeries([y]),
        new MultiSeries([stamps([1, 2, 3], Y_CLOCK)]),
      );
      const [final, pending] = out.series;
      expect(out.series).toHaveLength(2);
      expect([final.alignment, final.length, final.clock]).toEqual([42n, 1, Y_CLOCK]);
      expect([pending.alignment, pending.length, pending.clock]).toEqual([
        43n,
        2,
        Y_CLOCK,
      ]);
      expect(final.timeRange.start).toEqual(y.timeRange.start);
      expect(final.timeRange.end).toEqual(TimeStamp.seconds(2));
      expect(pending.timeRange.start).toEqual(TimeStamp.seconds(2));
      expect(pending.timeRange.end).toEqual(y.timeRange.end);
    });

    it("should give one held series the time range of y when x holds every sample", () => {
      const xs = multi([[[1], [3]]], X_CLOCK);
      const y = values([0, 0, 0], Y_CLOCK);
      const out = new pair.Hold().x(
        xs.series,
        xs.time,
        new MultiSeries([y]),
        new MultiSeries([stamps([1, 2, 3], Y_CLOCK)]),
      );
      expect(out.series).toHaveLength(1);
      expect(out.series[0].timeRange.equals(y.timeRange)).toBe(true);
    });

    it("should keep the x series on the clock of another y series", () => {
      const xs = multi([[[1], [1]]], X_CLOCK);
      const onX = values([0], X_CLOCK);
      const onY = values([0], Y_CLOCK);
      const out = new pair.Hold().x(
        xs.series,
        xs.time,
        new MultiSeries([onX, onY]),
        new MultiSeries([stamps([1], X_CLOCK), stamps([1], Y_CLOCK)]),
      );
      expect(out.series).toHaveLength(2);
      expect(out.series[0]).toBe(xs.series.series[0]);
      expect(out.series[1].clock).toEqual(Y_CLOCK);
    });

    it("should throw for an x of a variable length data type that y holds", () => {
      const x = new Series({
        data: ["a"],
        dataType: DataType.STRING,
        timeRange: RANGE,
        clock: X_CLOCK,
      });
      const ys = multi([[[0], [1]]], Y_CLOCK);
      expect(() =>
        new pair.Hold().x(
          new MultiSeries([x]),
          new MultiSeries([stamps([1], X_CLOCK)]),
          ys.series,
          ys.time,
        ),
      ).toThrow("cannot hold x of a variable length data type");
    });
  });

  describe("look-back", () => {
    const BACK: Channel = [
      [
        [1, 2, 3],
        [1, 2, 3],
      ],
    ];

    it("should hold the look-back for the y samples before x's first sample", () => {
      expect(heldBack([[[10], [4]]], BACK, [0.5, 3.5, 4])).toEqual([NaN, 3, 10]);
    });

    it("should give no point past the limit of the look-back's last sample", () => {
      expect(heldBack([[[10], [20]]], BACK, [5.9, 6.1, 20])).toEqual([3, NaN, 10]);
    });

    it("should limit a lone sample of x by the look-back's intervals", () => {
      expect(heldBack([[[10], [4]]], BACK, [4, 7, 7.1])).toEqual([10, 10, NaN]);
    });

    it("should take the interval to x's first sample into its limit", () => {
      const back: Channel = [
        [
          [1, 2, 3],
          [0, 0.1, 0.2],
        ],
      ];
      expect(heldBack([[[10], [2]]], back, [2, 10])).toEqual([10, 10]);
    });

    it("should hold a look-back of one sample with no limit", () => {
      expect(heldBack([[[10], [100]]], [[[3], [3]]], [50, 100, 391, 392])).toEqual([
        3,
        10,
        10,
        NaN,
      ]);
    });

    it("should build its held series again when the look-back arrives", () => {
      const xs = multi([[[10], [4]]], X_CLOCK);
      const ys = multi(
        [
          [
            [0, 0],
            [3.5, 4],
          ],
        ],
        Y_CLOCK,
      );
      const back = multi(BACK, X_CLOCK);
      const hold = new pair.Hold();
      expect(heldValues(hold.x(xs.series, xs.time, ys.series, ys.time))).toEqual([
        NaN,
        10,
      ]);
      const out = hold.x(xs.series, xs.time, ys.series, ys.time, {
        data: back.series,
        time: back.time,
      });
      expect(heldValues(out)).toEqual([3, 10]);
    });
  });

  describe("incremental build", () => {
    // A channel whose series grow in place, as the series of the live cache do.
    interface Live {
      series: Series[];
      times: Series[];
    }

    const alloc = (clock: number, dataType: DataType): Series =>
      Series.alloc({ capacity: 256, dataType, timeRange: RANGE, clock });

    const live = (clock: number): Live => ({
      series: [alloc(clock, DataType.FLOAT64)],
      times: [alloc(clock, DataType.TIMESTAMP)],
    });

    // Writes samples at the stamps to the last series of the channel.
    const push = (ch: Live, data: number[], seconds: number[]): void => {
      ch.series.at(-1)?.write(new Series(new Float64Array(data)));
      ch.times.at(-1)?.write(
        new Series({
          data: new BigInt64Array(seconds.map((s) => TimeStamp.seconds(s).valueOf())),
          dataType: DataType.TIMESTAMP,
        }),
      );
    };

    const run = (hold: pair.Hold, x: Live, y: Live): MultiSeries =>
      hold.x(
        new MultiSeries(x.series),
        new MultiSeries(x.times),
        new MultiSeries(y.series),
        new MultiSeries(y.times),
      );

    // Returns the held values of a hold that kept its state, and of a new hold.
    const both = (hold: pair.Hold, x: Live, y: Live): [number[], number[]] => [
      heldValues(run(hold, x, y)),
      heldValues(run(new pair.Hold(), x, y)),
    ];

    it("should keep the held series while x and y get no sample", () => {
      const x = live(X_CLOCK);
      const y = live(Y_CLOCK);
      push(x, [10], [1]);
      push(y, [0, 0], [1, 2]);
      const hold = new pair.Hold();
      const first = run(hold, x, y).series;
      expect(run(hold, x, y).series).toEqual(first);
    });

    it("should grow the final series in place as y gets samples x holds", () => {
      const x = live(X_CLOCK);
      const y = live(Y_CLOCK);
      push(x, [10, 20, 30], [1, 2, 3]);
      push(y, [0], [1]);
      const hold = new pair.Hold();
      const [final] = run(hold, x, y).series;
      push(y, [0, 0], [2, 3]);
      const out = run(hold, x, y);
      expect(out.series).toEqual([final]);
      expect(heldValues(out)).toEqual([10, 20, 30]);
    });

    it("should grow the pending series in place while x gets no sample", () => {
      const x = live(X_CLOCK);
      const y = live(Y_CLOCK);
      push(x, [10], [1]);
      push(y, [0], [2]);
      const hold = new pair.Hold();
      const [pending] = run(hold, x, y).series;
      push(y, [0], [3]);
      const out = run(hold, x, y);
      expect(out.series).toEqual([pending]);
      expect(heldValues(out)).toEqual([10, 10]);
    });

    it("should keep the final series and build the pending series again when x gets a sample", () => {
      const x = live(X_CLOCK);
      const y = live(Y_CLOCK);
      push(x, [10], [1]);
      push(y, [0, 0, 0], [1, 2, 3]);
      const hold = new pair.Hold();
      const [final, pending] = run(hold, x, y).series;
      push(x, [20], [2]);
      const out = run(hold, x, y);
      expect(out.series[0]).toBe(final);
      expect(out.series[1]).not.toBe(pending);
      expect(heldValues(out)).toEqual([10, 20, 20]);
      expect(pending.refCount).toEqual(0);
    });

    it("should equal a full build when x gets a late sample before its last stamp", () => {
      const x = live(X_CLOCK);
      x.series.unshift(values([10], X_CLOCK));
      x.times.unshift(stamps([1], X_CLOCK));
      push(x, [30], [3]);
      const y = live(Y_CLOCK);
      push(y, [0, 0, 0, 0], [1, 2, 3, 4]);
      const hold = new pair.Hold();
      expect(heldValues(run(hold, x, y))).toEqual([10, 10, 30, 30]);
      x.series.splice(1, 0, values([20], X_CLOCK));
      x.times.splice(1, 0, stamps([2], X_CLOCK));
      const [kept, full] = both(hold, x, y);
      expect(kept).toEqual(full);
      expect(kept).toEqual([10, 20, 30, 30]);
    });

    it("should equal a full build when x gets a sample that ends a hold limit gap", () => {
      const x = live(X_CLOCK);
      const y = live(Y_CLOCK);
      push(x, [1, 2, 3], [1, 2, 3]);
      push(y, [0, 0, 0], [3, 5, 6.5]);
      const hold = new pair.Hold();
      expect(heldValues(run(hold, x, y))).toEqual([3, 3, NaN]);
      push(x, [80], [6]);
      const [kept, full] = both(hold, x, y);
      expect(kept).toEqual(full);
      expect(kept).toEqual([3, 3, 80]);
    });

    it("should build again when an earlier series of x changes", () => {
      const x = live(X_CLOCK);
      const y = live(Y_CLOCK);
      x.series.unshift(values([5], X_CLOCK));
      x.times.unshift(stamps([0.5], X_CLOCK));
      push(x, [10], [1]);
      push(y, [0, 0], [0.75, 1]);
      const hold = new pair.Hold();
      const [final] = run(hold, x, y).series;
      x.series[0] = values([7], X_CLOCK);
      const out = run(hold, x, y);
      expect(out.series[0]).not.toBe(final);
      expect(heldValues(out)).toEqual([7, 10]);
      expect(final.refCount).toEqual(0);
    });

    // A seeded mulberry32 generator, so each random case reproduces from its seed.
    const random = (seed: number) => (): number => {
      seed = (seed + 0x6d2b79f5) | 0;
      let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
      t ^= t + Math.imul(t ^ (t >>> 7), 61 | t);
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };

    it.each(Array.from({ length: 200 }, (_, i) => i + 1))(
      "should equal a full build after random samples of x and y, seed %i",
      (seed) => {
        const rand = random(seed);
        const x = live(X_CLOCK);
        const y = live(Y_CLOCK);
        const hold = new pair.Hold();
        const stamp = { x: 0, y: 0 };
        // Steps of x stay near 1 s, so its rate is steady or near it.
        const step = (ch: "x" | "y"): number =>
          (stamp[ch] += ch === "x" ? 0.5 + rand() * (rand() < 0.1 ? 8 : 1) : rand());
        for (let i = 0; i < 40; i++) {
          const ch = rand() < 0.5 ? x : y;
          const key = ch === x ? "x" : "y";
          const n = Math.floor(rand() * 4);
          const seconds = Array.from({ length: n }, () => step(key));
          push(
            ch,
            seconds.map(() => Math.round(rand() * 100)),
            seconds,
          );
          if (rand() < 0.1) {
            ch.series.push(alloc(ch === x ? X_CLOCK : Y_CLOCK, DataType.FLOAT64));
            ch.times.push(alloc(ch === x ? X_CLOCK : Y_CLOCK, DataType.TIMESTAMP));
          }
          if (x.times.every((t) => t.length === 0)) continue;
          const [kept, full] = both(hold, x, y);
          expect(kept).toEqual(full);
        }
      },
    );

    it("should release each held series that leaves the data, and on release", () => {
      const x = live(X_CLOCK);
      push(x, [10], [1]);
      const a = live(Y_CLOCK);
      push(a, [0, 0], [1, 2]);
      const b = live(Y_CLOCK);
      push(b, [0, 0], [1, 2]);
      const hold = new pair.Hold();
      const first = run(hold, x, a).series;
      expect(first.map((s) => s.refCount)).toEqual([1, 1]);
      const second = run(hold, x, b).series;
      expect(first.map((s) => s.refCount)).toEqual([0, 0]);
      hold.release();
      expect(second.map((s) => s.refCount)).toEqual([0, 0]);
    });
  });

  describe("stamps", () => {
    const X = new MultiSeries([stamps([1, 2], X_CLOCK)]);

    it("should give each y series on another clock its own time", () => {
      const ys = multi(
        [
          [
            [0, 0, 0],
            [0.5, 1, 1.5],
          ],
        ],
        Y_CLOCK,
      );
      const out = new pair.Hold().stamps(X, ys.series, ys.time);
      expect(out.series).toHaveLength(1);
      expect(out.series[0]).toBe(ys.time.series[0]);
    });

    it("should keep the x series on the clock of another y series", () => {
      const y = new MultiSeries([values([0], X_CLOCK), values([0], Y_CLOCK)]);
      const yTime = new MultiSeries([stamps([1], X_CLOCK), stamps([1], Y_CLOCK)]);
      const out = new pair.Hold().stamps(X, y, yTime);
      expect(out.series).toHaveLength(2);
      expect(out.series[0]).toBe(X.series[0]);
      expect(out.series[1]).toBe(yTime.series[1]);
    });

    it("should return x when every y series is on a clock of x", () => {
      const ys = multi([[[0], [1]]], X_CLOCK);
      expect(new pair.Hold().stamps(X, ys.series, ys.time)).toBe(X);
    });

    it("should return x while the time of y is unknown", () => {
      const ys = multi([[[0], [1]]], Y_CLOCK);
      expect(new pair.Hold().stamps(X, ys.series, undefined)).toBe(X);
    });

    it("should keep each time it gives until it leaves y, and on release", () => {
      const a = multi([[[0], [1]]], Y_CLOCK);
      const b = multi([[[0], [2]]], Y_CLOCK);
      const hold = new pair.Hold();
      hold.stamps(X, a.series, a.time);
      expect(a.time.series[0].refCount).toEqual(1);
      hold.stamps(X, b.series, b.time);
      expect(a.time.series[0].refCount).toEqual(0);
      expect(b.time.series[0].refCount).toEqual(1);
      hold.release();
      expect(b.time.series[0].refCount).toEqual(0);
    });

    it("should release the series that x built when x becomes a time", () => {
      const xs = multi([[[10], [1]]], X_CLOCK);
      const ys = multi([[[0], [1]]], Y_CLOCK);
      const hold = new pair.Hold();
      const built = hold.x(xs.series, xs.time, ys.series, ys.time).series;
      expect(built.map((s) => s.refCount)).toEqual([1]);
      hold.stamps(xs.time, ys.series, ys.time);
      expect(built.map((s) => s.refCount)).toEqual([0]);
      expect(ys.time.series[0].refCount).toEqual(1);
      hold.x(xs.series, xs.time, ys.series, ys.time);
      expect(ys.time.series[0].refCount).toEqual(0);
    });
  });
});
