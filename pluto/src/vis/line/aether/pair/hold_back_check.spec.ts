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
const MS = 1_000_000n;
const RANGE = new TimeRange(
  TimeStamp.seconds(-1_000_000),
  TimeStamp.seconds(1_000_000),
);

// Returns a pseudo-random generator of numbers in [0, 1).
const random = (seed: number): (() => number) => {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
};

// The held x value of each y stamp by the rule of arc/go/join, which fills the hold
// limits from the samples before From: the last x value at or before the stamp, NaN
// before x's first sample, and NaN past 3 times the median of the last 16 intervals of
// x that end at the held sample, when at least 3 in 4 of them lie within a factor of 2
// of the median.
const reference = (xStamps: bigint[], xValues: number[], yStamps: bigint[]): number[] =>
  yStamps.map((s) => {
    let k = -1;
    for (let i = 0; i < xStamps.length && xStamps[i] <= s; i++) k = i;
    if (k < 0) return NaN;
    const spans: number[] = [];
    for (let j = Math.max(1, k - 15); j <= k; j++)
      spans.push(Number(xStamps[j] - xStamps[j - 1]));
    const n = spans.length;
    if (n === 0) return xValues[k];
    const sorted = spans.toSorted((a, b) => a - b);
    const lo = sorted[(n - 1) >> 1];
    const hi = sorted[n >> 1];
    const near = sorted.filter((v) => v <= lo + hi && lo + hi <= 4 * v).length;
    const limit = 4 * near >= 3 * n ? 3 * lo + Math.trunc((3 * (hi - lo)) / 2) : 0;
    return limit === 0 || Number(s - xStamps[k]) <= limit ? xValues[k] : NaN;
  });

// Returns one series of the values and one of their stamps, on the clock.
const channel = (
  values: number[],
  stamps: bigint[],
  clock: number,
  alignment: bigint,
): { data: MultiSeries; time: MultiSeries } => ({
  data: new MultiSeries([
    new Series({
      data: new Float64Array(values),
      dataType: DataType.FLOAT64,
      timeRange: RANGE,
      alignment,
      clock,
    }),
  ]),
  time: new MultiSeries([
    new Series({
      data: new BigInt64Array(stamps),
      dataType: DataType.TIMESTAMP,
      timeRange: RANGE,
      alignment,
      clock,
    }),
  ]),
});

// Returns the held x value of each y stamp from a new hold, given x's look-back, which
// ends at x's first sample.
const heldBack = (
  back: [number[], bigint[]],
  x: [number[], bigint[]],
  yStamps: bigint[],
): number[] => {
  const b = channel(...back, X_CLOCK, 1_000n);
  const xs = channel(...x, X_CLOCK, 5_000n);
  const ys = channel(
    yStamps.map(() => 0),
    yStamps,
    Y_CLOCK,
    0n,
  );
  const out = new pair.Hold().x(xs.data, xs.time, ys.data, ys.time, {
    data: b.data,
    time: b.time,
    end: new TimeStamp(x[1][0]),
  });
  return out.series
    .filter((s) => s.clock === Y_CLOCK)
    .toSorted((p, q) => Number(p.alignment - q.alignment))
    .flatMap((s) => Array.from({ length: s.length }, (_, i) => Number(s.at(i, true))));
};

describe("Hold with a look-back, against the rule of arc/go/join", () => {
  it("should count the look-back's intervals in the limit of x's second sample", () => {
    // x samples each second for 17 s before 0 s, then at 0 s and 0.1 s. The last 16
    // intervals that end at 0.1 s give a median of 1 s, so x holds 3 s past 0.1 s.
    const backStamps = Array.from(
      { length: 17 },
      (_, k) => BigInt(k - 17) * 1_000n * MS,
    );
    const back: [number[], bigint[]] = [backStamps.map((_, k) => k - 17), backStamps];
    const x: [number[], bigint[]] = [
      [100, 101],
      [0n, 100n * MS],
    ];
    const yStamps = [50n * MS, 1_100n * MS];
    expect(heldBack(back, x, yStamps)).toEqual(
      reference([...back[1], ...x[1]], [...back[0], ...x[0]], yStamps),
    );
  });

  it.each(Array.from({ length: 200 }, (_, s) => s))(
    "should give the held x value of each y stamp after random samples, seed %i",
    (seed) => {
      const r = random(seed);
      // x steps near a second, with bursts and gaps.
      const step = () => {
        const u = r();
        if (u < 0.15) return BigInt(Math.floor(50 + r() * 200)) * MS;
        if (u < 0.25) return BigInt(Math.floor(2_000 + r() * 6_000)) * MS;
        return BigInt(Math.floor(900 + r() * 200)) * MS;
      };
      const stamps: bigint[] = [];
      let t = -40_000n * MS;
      for (let i = 0; i < 17 + 30; i++) {
        t += step();
        stamps.push(t);
      }
      const values = stamps.map((_, i) => i);
      const back: [number[], bigint[]] = [values.slice(0, 17), stamps.slice(0, 17)];
      const x: [number[], bigint[]] = [values.slice(17), stamps.slice(17)];
      // y samples from the look-back's last stamp to past x's last.
      const yStamps: bigint[] = [];
      let y = stamps[16];
      while (y < stamps.at(-1)! + 5_000n * MS) {
        yStamps.push(y);
        y += BigInt(Math.floor(100 + r() * 400)) * MS;
      }
      expect(heldBack(back, x, yStamps)).toEqual(reference(stamps, values, yStamps));
    },
  );
});

// Returns the held x value of each y stamp from a new hold, given x's look-back read up
// to end.
const heldStale = (
  back: [number[], bigint[]],
  end: bigint,
  x: [number[], bigint[]],
  yStamps: bigint[],
): number[] => {
  const b = channel(...back, X_CLOCK, 1_000n);
  const xs = channel(...x, X_CLOCK, 5_000n);
  const ys = channel(
    yStamps.map(() => 0),
    yStamps,
    Y_CLOCK,
    0n,
  );
  const out = new pair.Hold().x(xs.data, xs.time, ys.data, ys.time, {
    data: b.data,
    time: b.time,
    end: new TimeStamp(end),
  });
  return out.series
    .filter((s) => s.clock === Y_CLOCK)
    .toSorted((p, q) => Number(p.alignment - q.alignment))
    .flatMap((s) => Array.from({ length: s.length }, (_, i) => Number(s.at(i, true))));
};

const S = 1_000n * MS;

describe("Hold with the look-back of a pan, before the new look-back lands", () => {
  it("should give no point in [old first, new first) on a move right", () => {
    // The look-back ends at 5 s, x's first sample before the move. x now starts at 8 s.
    const back: [number[], bigint[]] = [
      [0, 1, 2, 3, 4],
      [0n, S, 2n * S, 3n * S, 4n * S],
    ];
    const x: [number[], bigint[]] = [
      [80, 90],
      [8n * S, 9n * S],
    ];
    const ys = [3_500n * MS, 4_500n * MS, 5n * S, 7_900n * MS, 8n * S, 8_400n * MS];
    expect(heldStale(back, 5n * S, x, ys)).toEqual([3, 4, NaN, NaN, 80, 80]);
  });

  it("should trim the look-back at x's first sample on a move left", () => {
    // The look-back ends at 10 s, x's first sample before the move. x now starts at
    // 7.5 s, so the look-back's samples at 8 s and 9 s are x's own.
    const backStamps = Array.from({ length: 10 }, (_, k) => BigInt(k) * S);
    const back: [number[], bigint[]] = [backStamps.map((_, k) => k), backStamps];
    const x: [number[], bigint[]] = [
      [75, 85],
      [7_500n * MS, 8_500n * MS],
    ];
    const ys = [6_200n * MS, 7_200n * MS, 7_600n * MS, 8_000n * MS];
    const kept = backStamps.filter((s) => s < x[1][0]);
    expect(heldStale(back, 10n * S, x, ys)).toEqual(
      reference([...kept, ...x[1]], [...kept.map((_, k) => k), ...x[0]], ys),
    );
  });
});
