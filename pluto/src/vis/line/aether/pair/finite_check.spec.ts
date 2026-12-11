// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, MultiSeries, Series, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { pair } from "@/vis/line/aether/pair";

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

// Returns a held x: finite samples that strictly ascend, with runs of NaN and ±Infinity
// between them, written relative to offset as the hold writes them.
const heldX = (r: () => number, alignment: bigint, offset: number): Series => {
  const n = 1 + Math.floor(r() * 40);
  const data = new Float64Array(n);
  let v = Math.floor(r() * 10);
  for (let i = 0; i < n; i++) {
    const u = r();
    if (u < 0.3) data[i] = NaN;
    else if (u < 0.35) data[i] = r() < 0.5 ? Infinity : -Infinity;
    else {
      v += 1 + Math.floor(r() * 5);
      data[i] = v - offset;
    }
  }
  return new Series({
    data,
    dataType: DataType.FLOAT64,
    timeRange: TimeStamp.seconds(0).range(TimeStamp.seconds(1_000)),
    alignment,
    sampleOffset: offset,
  });
};

const valueAt = (x: Series, i: number): number => Number(x.at(i, true));

describe("The finite search of a held x, against a linear scan", () => {
  it.each(Array.from({ length: 300 }, (_, s) => s))("should match, seed %i", (seed) => {
    const r = random(seed);
    const offset = r() < 0.5 ? 0 : 1_000;
    const x = heldX(r, 0n, offset);
    const values = Array.from({ length: x.length }, (_, i) => valueAt(x, i));
    for (let k = 0; k < 20; k++) {
      const target = offset + Math.floor(r() * 200) - 5 + (r() < 0.5 ? 0.5 : 0);
      let want = values.findIndex((v) => Number.isFinite(v) && v >= target);
      if (want === -1) want = x.length;
      expect(pair.search(x, target)).toBe(want);
      const i = Math.floor(r() * (x.length + 1));
      let before = -1;
      for (let j = i - 1; j >= 0; j--)
        if (Number.isFinite(values[j])) {
          before = j;
          break;
        }
      expect(pair.finiteBefore(x, i)).toBe(before);
    }
  });
});

describe("The window bounds of y by a held x, against a linear scan", () => {
  it.each(Array.from({ length: 300 }, (_, s) => s))("should match, seed %i", (seed) => {
    const r = random(seed);
    const offset = r() < 0.5 ? 0 : 1_000;
    const xAlign = BigInt(Math.floor(r() * 10));
    const x = heldX(r, xAlign, offset);
    const yAlign = BigInt(Math.floor(r() * 10));
    const yLen = 1 + Math.floor(r() * 40);
    const yData = Float32Array.from(
      { length: yLen },
      () => Math.floor(r() * 1_000) - 500,
    );
    const y = new Series({
      data: yData,
      dataType: DataType.FLOAT32,
      timeRange: TimeStamp.seconds(0).range(TimeStamp.seconds(1_000)),
      alignment: yAlign,
    });
    const lo = offset + Math.floor(r() * 150) - 5;
    const hi = lo + Math.floor(r() * 150);
    let lower = Infinity;
    let upper = -Infinity;
    for (let a = 0n; a < 60n; a++) {
      const xi = Number(a - xAlign);
      const yi = Number(a - yAlign);
      if (xi < 0 || xi >= x.length || yi < 0 || yi >= yLen) continue;
      const v = valueAt(x, xi);
      if (!Number.isFinite(v) || v < lo || v > hi) continue;
      lower = Math.min(lower, yData[yi]);
      upper = Math.max(upper, yData[yi]);
    }
    const fallback = { lower: -1234, upper: 1234 };
    const want = Number.isFinite(lower) ? { lower, upper } : fallback;
    expect(
      pair.windowBounds(
        new MultiSeries([x]),
        new MultiSeries([y]),
        { lower: lo, upper: hi },
        TimeSpan.ZERO,
        fallback,
      ),
    ).toEqual(want);
  });
});
