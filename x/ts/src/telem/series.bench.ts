// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { test } from "vitest";

import { DataType, Series } from "@/telem";

// Streaming caches append small series into a large allocated buffer at high rates,
// then read the partial view back on every render.
test("write", async ({ bench }) => {
  // Wire-decoded series are ArrayBuffer-backed, matching the streaming path.
  const source = new Series({
    data: new Float32Array(10).buffer,
    dataType: DataType.FLOAT32,
  });
  let target = Series.alloc({ capacity: 1_000_000, dataType: DataType.FLOAT32 });
  await bench("10smp into allocated buffer", () => {
    if (target.write(source) === 0)
      target = Series.alloc({ capacity: 1_000_000, dataType: DataType.FLOAT32 });
  }).run();
});

// Rolling plots query y bounds over a moving sub-range every frame. The block summaries
// should keep the warm query cost flat as the series grows, while a naive scan grows
// linearly with the window.
test("boundsFor", async ({ bench }) => {
  const makeSeries = (samples: number): Series => {
    const data = new Float32Array(samples);
    for (let i = 0; i < data.length; i++) data[i] = Math.sin(i);
    return new Series({ data, dataType: DataType.FLOAT32 });
  };
  const sink = { bounds: 0 };
  const small = makeSeries(10_000);
  const large = makeSeries(1_500_000);
  // Warm the block summaries so the benchmarks measure steady-state queries.
  small.boundsFor(1, 10_000);
  large.boundsFor(1, 1_500_000);
  const raw = large.data as Float32Array;

  await bench.compare(
    bench("warm sub-range query 10k", () => {
      sink.bounds += small.boundsFor(1, 9_999).lower;
    }),
    bench("warm sub-range query 1.5m", () => {
      sink.bounds += large.boundsFor(1, 1_499_999).lower;
    }),
    bench("naive full scan 1.5m", () => {
      let min = Infinity;
      let max = -Infinity;
      for (let i = 1; i < 1_499_999; i++) {
        const v = raw[i]!;
        if (v < min) min = v;
        if (v > max) max = v;
      }
      sink.bounds += min + max;
    }),
  );
});

test("data access", async ({ bench }) => {
  const partial = Series.alloc({ capacity: 1000, dataType: DataType.FLOAT32 });
  partial.write(new Series({ data: new Float32Array(500) }));
  const full = new Series({
    data: new Float32Array(1000).buffer,
    dataType: DataType.FLOAT32,
  });
  // Accumulating keeps the read observable, so the optimizer cannot drop the access
  // the benchmark is timing.
  const sink = { full: 0, partial: 0 };

  await bench.compare(
    bench("partial buffer", () => {
      sink.partial += partial.data.length;
    }),
    bench("full buffer", () => {
      sink.full += full.data.length;
    }),
  );
});

// The first pass over new data computes the bounds, the non-finite ranges, and the
// boundsFor block summaries. Later frames read the caches.
test("first pass over 1M samples", async ({ bench }) => {
  const finite = new Float32Array(1_000_000);
  for (let i = 0; i < finite.length; i++) finite[i] = Math.sin(i);
  // 5000 NaN bursts of 50 samples each.
  const bursts = finite.map((v, i) => (i % 200 >= 150 ? NaN : v));
  const sink = { value: 0 };
  const firstPass = (data: Float32Array<ArrayBuffer>): void => {
    const series = new Series({ data, dataType: DataType.FLOAT32 });
    sink.value += series.bounds.upper;
    sink.value += series.nonFiniteRanges.length;
    sink.value += series.boundsFor(1, data.length - 1).upper;
  };
  await bench.compare(
    bench("all finite", () => firstPass(finite)),
    bench("NaN bursts", () => firstPass(bursts)),
  );
});

// Logs read each string sample by index. A read should cost the same at any series
// length, so a full pass stays linear.
test("string sample read", async ({ bench }) => {
  const makeSeries = (samples: number): Series =>
    new Series(Array.from({ length: samples }, (_, i) => `log line number ${i}`));
  const small = makeSeries(100);
  const large = makeSeries(40_000);
  const sink = { length: 0 };
  let i = 0;
  await bench.compare(
    bench("one sample of 100", () => {
      sink.length += small.asString(i++ % 100, true).length;
    }),
    bench("one sample of 40k", () => {
      sink.length += large.asString(i++ % 40_000, true).length;
    }),
  );
});

// Each data type takes its own branch of at and of the iterator, so a change to one
// branch should not slow the others.
test("sample read by data type", async ({ bench }) => {
  const LENGTH = 1000;
  const indexes = Array.from({ length: LENGTH }, (_, i) => i);
  const series = {
    float32: new Series(new Float32Array(indexes)),
    int64: new Series(new BigInt64Array(indexes.map(BigInt))),
    string: new Series(indexes.map((i) => `log line number ${i}`)),
  };
  const sink: { value: unknown } = { value: null };
  for (const [name, s] of Object.entries(series))
    await bench.compare(
      bench(`${name} at`, () => {
        for (let i = 0; i < LENGTH; i++) sink.value = s.at(i, true);
      }),
      bench(`${name} iterate`, () => {
        for (const v of s) sink.value = v;
      }),
    );
});
