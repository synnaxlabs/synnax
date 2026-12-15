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

const stamps = (seconds: number[], clock: number, alignmentMultiple = 1n): Series =>
  new Series({
    data: new BigInt64Array(seconds.map((s) => TimeStamp.seconds(s).valueOf())),
    dataType: DataType.TIMESTAMP,
    timeRange: RANGE,
    alignmentMultiple,
    clock,
  });

const values = (
  data: number[],
  clock: number,
  alignment = 0n,
  alignmentMultiple = 1n,
): Series =>
  new Series({
    data: new Float64Array(data),
    dataType: DataType.FLOAT64,
    timeRange: RANGE,
    alignment,
    alignmentMultiple,
    clock,
  });

// A channel's series: the values of each series, the stamp in seconds of each value,
// and the alignment multiple of the series: more than 1 for a reduced read, and 1 when
// left out.
type Channel = Array<[number[], number[], bigint?]>;

const multi = (ch: Channel, clock: number) => ({
  series: new MultiSeries(ch.map(([v, , m]) => values(v, clock, 0n, m))),
  time: new MultiSeries(ch.map(([, t, m]) => stamps(t, clock, m))),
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

// Returns the held x value of each y stamp, from a new hold given x's look-back, which
// ends at endSeconds.
const heldBack = (
  x: Channel,
  back: Channel,
  ySeconds: number[],
  endSeconds = x[0][1][0],
): number[] => {
  const xs = multi(x, X_CLOCK);
  const ys = multi([[ySeconds.map(() => 0), ySeconds]], Y_CLOCK);
  const lookBack = multi(back, X_CLOCK);
  const out = new pair.Hold().x(xs.series, xs.time, ys.series, ys.time, {
    data: lookBack.series,
    time: lookBack.time,
    end: TimeStamp.seconds(endSeconds),
  });
  return heldValues(out);
};

describe("Hold", () => {
  describe("x", () => {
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

    it("should take the intervals of earlier series at the first sample of a series", () => {
      // The intervals are 1 s, so 8 is past the limit of 3 s after 4.
      expect(
        held(
          [
            [
              [1, 2, 3],
              [1, 2, 3],
            ],
            [[4], [4]],
          ],
          [4, 8],
        ),
      ).toEqual([4, NaN]);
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
      expect(heldBack([[[10], [4]]], BACK, [0.5, 2, 3.5, 4])).toEqual([NaN, 2, 3, 10]);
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

    // A look-back of 17 samples, and x's first two samples 1 s after them.
    it.each([
      ["longer", 1, 0.1, 21.1, 101],
      ["shorter", 0.1, 1, 23.5, NaN],
    ])(
      "should count the look-back's intervals in a %s limit past x's first sample",
      (_, backStep, xStep, ySeconds, want) => {
        const back: Channel = [
          [
            Array.from({ length: 17 }, (_, i) => i),
            Array.from({ length: 17 }, (_, i) => 20 - backStep * (17 - i)),
          ],
        ];
        const x: Channel = [
          [
            [100, 101],
            [20, 20 + xStep],
          ],
        ];
        expect(heldBack(x, back, [ySeconds])).toEqual([want]);
      },
    );

    // A look-back of 17 samples 1 ms apart, then x's samples 1.8 s apart. Only x's
    // first series with a sample sets whether the look-back's intervals count.
    it.each<[string, Channel, number]>([
      [
        "at full resolution from the look-back's intervals",
        [
          [
            [100, 101, 102],
            [20, 21.8, 23.6],
          ],
        ],
        NaN,
      ],
      [
        "that is reduced from its own intervals",
        [[[100, 101, 102], [20, 21.8, 23.6], 1800n]],
        101,
      ],
      [
        "whose first series is reduced from its own intervals",
        [
          [[100, 101], [20, 21.8], 1800n],
          [[102], [23.6]],
        ],
        101,
      ],
      [
        "whose first series is at full resolution from the look-back's intervals",
        [
          [[100], [20]],
          [[101, 102], [21.8, 23.6], 1800n],
        ],
        NaN,
      ],
      [
        "whose first series with a sample is reduced from its own intervals",
        [
          [[], []],
          [[100, 101, 102], [20, 21.8, 23.6], 1800n],
        ],
        101,
      ],
    ])("should take the limit of an x %s", (_, x, want) => {
      const back: Channel = [
        [
          Array.from({ length: 17 }, (_, i) => i),
          Array.from({ length: 17 }, (_, i) => 20 - 0.001 * (17 - i)),
        ],
      ];
      expect(heldBack(x, back, [22.8], 20)).toEqual([want]);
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
        end: TimeStamp.seconds(4),
      });
      expect(heldValues(out)).toEqual([3, 10]);
    });

    it("should give no point at or past the end of a look-back before x's first sample", () => {
      const x: Channel = [
        [
          [50, 60, 70],
          [5, 6, 7],
        ],
      ];
      expect(heldBack(x, BACK, [3.5, 4.5, 5.5], 4)).toEqual([3, NaN, 50]);
    });

    it("should take the interval to the look-back's end when x's first sample is after it", () => {
      // The intervals to the end are 1 s, so x's first sample holds for 3 s.
      const x: Channel = [
        [
          [50, 60],
          [10, 100],
        ],
      ];
      expect(heldBack(x, BACK, [12, 14], 4)).toEqual([50, NaN]);
    });

    it("should take the interval to x's first sample when the look-back ends after it", () => {
      // The intervals to x's first sample are 1, 1, 3, and 1 s, so it holds for 3 s.
      const x: Channel = [
        [
          [1, 2],
          [6, 100],
        ],
      ];
      const back: Channel = [
        [
          [10, 11, 12, 13],
          [0, 1, 2, 5],
        ],
      ];
      expect(heldBack(x, back, [8, 10], 15)).toEqual([1, NaN]);
    });

    it("should leave out the look-back's samples at or after x's first sample", () => {
      const x: Channel = [
        [
          [1, 2],
          [1.5, 100],
        ],
      ];
      const back: Channel = [
        [
          [10, 11, 12, 13, 14, 15, 16, 17],
          [-2, -1, 0, 1, 1.6, 1.7, 1.8, 1.9],
        ],
      ];
      expect(heldBack(x, back, [0.5, 4, 6], 2)).toEqual([12, 1, NaN]);
    });
  });

  describe("incremental build", () => {
    // A channel whose series grow in place, as the series of the live cache do.
    interface Live {
      series: Series[];
      times: Series[];
    }

    const alloc = (clock: number, dataType: DataType): Series =>
      Series.alloc({ capacity: 256, dataType, timeRange: new TimeRange(RANGE), clock });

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

    // Returns the series of x and y and their time, for calls that get the same
    // objects.
    const same = (x: Live, y: Live): Parameters<pair.Hold["x"]> => [
      new MultiSeries(x.series),
      new MultiSeries(x.times),
      new MultiSeries(y.series),
      new MultiSeries(y.times),
    ];

    it("should hold the samples that y gets in place for the same series", () => {
      const x = live(X_CLOCK);
      const y = live(Y_CLOCK);
      push(x, [10], [1]);
      push(y, [0, 0], [1, 2]);
      const args = same(x, y);
      const hold = new pair.Hold();
      const first = hold.x(...args);
      push(y, [0], [3]);
      const out = hold.x(...args);
      expect(out).not.toBe(first);
      expect(heldValues(out)).toEqual([10, 10, 10]);
    });

    it("should hold the samples that x gets in place for the same series", () => {
      const x = live(X_CLOCK);
      const y = live(Y_CLOCK);
      push(x, [10], [1]);
      push(y, [0, 0], [1, 2]);
      const args = same(x, y);
      const hold = new pair.Hold();
      hold.x(...args);
      push(x, [20], [2]);
      expect(heldValues(hold.x(...args))).toEqual([10, 20]);
    });

    it.each([
      ["start", 0, 0.5],
      ["end", 1, 50],
    ] as const)(
      "should fit the held series to a %s of y's time range that moves in place",
      (bound, series, seconds) => {
        const x = live(X_CLOCK);
        const y = live(Y_CLOCK);
        push(x, [10], [1]);
        push(y, [0, 0], [1, 2]);
        const args = same(x, y);
        const hold = new pair.Hold();
        hold.x(...args);
        const moved = TimeStamp.seconds(seconds);
        y.series[0].timeRange[bound] = moved;
        expect(hold.x(...args).series[series].timeRange[bound]).toEqual(moved);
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

  describe("a repeated call", () => {
    const xs = multi([[[10], [1]]], X_CLOCK);
    const ys = multi(
      [
        [
          [0, 0],
          [1, 2],
        ],
      ],
      Y_CLOCK,
    );
    const ARGS: Parameters<pair.Hold["x"]> = [xs.series, xs.time, ys.series, ys.time];

    it("should return its last result for the same series", () => {
      const hold = new pair.Hold();
      const first = hold.x(...ARGS);
      expect(hold.x(...ARGS)).toBe(first);
    });

    it.each([
      ["x", 0, multi([[[20], [1]]], X_CLOCK).series, [20, 20]],
      [
        "y",
        2,
        multi(
          [
            [
              [0, 0],
              [1, 2],
            ],
          ],
          Y_CLOCK,
        ).series,
        [10, 10],
      ],
    ] as const)("should hold again for another %s", (_, i, other, want) => {
      const hold = new pair.Hold();
      const first = hold.x(...ARGS);
      const out = hold.x(...(ARGS.with(i, other) as Parameters<pair.Hold["x"]>));
      expect(out).not.toBe(first);
      expect(heldValues(out)).toEqual(want);
    });

    it("should hold again after a release", () => {
      const hold = new pair.Hold();
      const first = hold.x(...ARGS);
      hold.release();
      const out = hold.x(...ARGS);
      expect(out).not.toBe(first);
      expect(heldValues(out)).toEqual([10, 10]);
    });

    it("should hold again for another look-back", () => {
      const early = multi(
        [
          [
            [0, 0],
            [0.75, 2],
          ],
        ],
        Y_CLOCK,
      );
      const back = multi([[[5], [0.5]]], X_CLOCK);
      const hold = new pair.Hold();
      const args = [xs.series, xs.time, early.series, early.time] as const;
      expect(heldValues(hold.x(...args))).toEqual([NaN, 10]);
      const out = hold.x(...args, {
        data: back.series,
        time: back.time,
        end: TimeStamp.seconds(1),
      });
      expect(heldValues(out)).toEqual([5, 10]);
    });

    it.each([
      ["x", 1],
      ["y", 3],
    ] as const)("should return x when the time of %s becomes unknown", (_, i) => {
      const hold = new pair.Hold();
      hold.x(...ARGS);
      const out = hold.x(...(ARGS.with(i, undefined) as Parameters<pair.Hold["x"]>));
      expect(out).toBe(xs.series);
    });
  });

  describe("holding", () => {
    const xs = multi([[[10], [1]]], X_CLOCK);
    const ys = multi(
      [
        [
          [0, 0],
          [1, 2],
        ],
      ],
      Y_CLOCK,
    );
    const ARGS: Parameters<pair.Hold["x"]> = [xs.series, xs.time, ys.series, ys.time];

    it("should hold for a y on a clock that no series of x is on", () => {
      const hold = new pair.Hold();
      hold.x(...ARGS);
      expect(hold.holding).toBe(true);
    });

    it.each([
      ["x", 1],
      ["y", 3],
    ] as const)(
      "should hold on a first call while the time of %s is unknown",
      (_, i) => {
        const hold = new pair.Hold();
        hold.x(...(ARGS.with(i, undefined) as Parameters<pair.Hold["x"]>));
        expect(hold.holding).toBe(true);
      },
    );

    it("should hold while x has no sample", () => {
      const empty = multi([[[], []]], X_CLOCK);
      const hold = new pair.Hold();
      hold.x(empty.series, empty.time, ys.series, ys.time);
      expect(hold.holding).toBe(true);
    });

    it.each([
      ["on the clock of x", X_CLOCK],
      ["with no clock", 0],
    ] as const)("should stop holding for a y %s", (_, clock) => {
      const y = multi(
        [
          [
            [0, 0],
            [1, 2],
          ],
        ],
        clock,
      );
      const hold = new pair.Hold();
      hold.x(...ARGS);
      hold.x(xs.series, xs.time, y.series, y.time);
      expect(hold.holding).toBe(false);
    });

    it("should stop holding on release", () => {
      const hold = new pair.Hold();
      hold.x(...ARGS);
      hold.release();
      expect(hold.holding).toBe(false);
    });
  });
});

describe("stamps", () => {
  const X = new MultiSeries([stamps([1, 2], X_CLOCK)]);

  it("should give each y series on another clock its own time, and acquire none", () => {
    const ys = multi(
      [
        [
          [0, 0, 0],
          [0.5, 1, 1.5],
        ],
      ],
      Y_CLOCK,
    );
    const out = pair.stamps(X, ys.series, ys.time);
    expect(out.series).toHaveLength(1);
    expect(out.series[0]).toBe(ys.time.series[0]);
    expect(out.series[0].refCount).toBe(0);
  });

  it("should keep the x series on the clock of another y series", () => {
    const y = new MultiSeries([values([0], X_CLOCK), values([0], Y_CLOCK)]);
    const yTime = new MultiSeries([stamps([1], X_CLOCK), stamps([1], Y_CLOCK)]);
    const out = pair.stamps(X, y, yTime);
    expect(out.series).toHaveLength(2);
    expect(out.series[0]).toBe(X.series[0]);
    expect(out.series[1]).toBe(yTime.series[1]);
  });

  it("should return x when every y series is on a clock of x", () => {
    const ys = multi([[[0], [1]]], X_CLOCK);
    expect(pair.stamps(X, ys.series, ys.time)).toBe(X);
  });

  it("should return x while the time of y is unknown", () => {
    const ys = multi([[[0], [1]]], Y_CLOCK);
    expect(pair.stamps(X, ys.series, undefined)).toBe(X);
  });
});
