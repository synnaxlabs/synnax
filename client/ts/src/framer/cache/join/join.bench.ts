// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Series, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { test, vi } from "vitest";

import type { channel } from "@/channel";
import { block } from "@/framer/cache/block";
import { join } from "@/framer/cache/join";
import { store as cacheStore } from "@/framer/cache/store";

// Ten channels stream on one clock that is not a member of the join.
const CLOCK = 1;
const KEYS: channel.Key[] = Array.from({ length: 10 }, (_, i) => i + 2);
const FRAMES = 3000;
const SAMPLES = 10;
const START = TimeStamp.seconds(1_750_000_000);
const PERIOD = TimeSpan.milliseconds(1);

interface Frame {
  series: Map<channel.Key, Series[]>;
  time: Series;
}

const createFrames = (): Frame[] =>
  Array.from({ length: FRAMES }, (_, f) => {
    const first = f * SAMPLES;
    const stamps = new BigInt64Array(SAMPLES);
    for (let i = 0; i < SAMPLES; i++)
      stamps[i] = START.add(PERIOD.mult(first + i)).valueOf();
    const timeRange = new TimeRange(stamps[0], stamps[SAMPLES - 1] + 1n);
    const alignment = (1n << 32n) | BigInt(first);
    const time = new Series({
      data: stamps,
      dataType: DataType.TIMESTAMP,
      timeRange,
      alignment,
      clock: CLOCK,
    });
    const series = new Map(
      KEYS.map((k) => [
        k,
        [
          new Series({
            data: new Float32Array(SAMPLES),
            timeRange,
            alignment,
            clock: CLOCK,
          }),
        ],
      ]),
    );
    return { series, time };
  });

// Writes every frame into joined members, as the stream does. Each frame gives each
// channel its own copy of the clock's stamps, as Frame.time does.
const ingest = (frames: Frame[]): cacheStore.Store => {
  const store = new cacheStore.Store();
  const joins = new join.Joins(store);
  KEYS.forEach((k) => joins.join(k, CLOCK));
  joins.landed(CLOCK, joins.waiting(CLOCK));
  for (const { series, time } of frames)
    joins.write(series, () => time.sub(0, time.length));
  return store;
};

let _sink = 0;

// Finds the stamps of each streamed series in the clock's blocks.
const lookup = (store: cacheStore.Store, frames: Frame[]): void => {
  for (const { series } of frames)
    for (const [s] of series.values()) {
      const tile = block.rawTile(s.timeRange.start);
      _sink += store.raw(CLOCK, tile).stampsOf(s)?.length ?? 0;
    }
};

const BENCH_OPTS = { warmupIterations: 1, iterations: 5, time: 0 };

test("join", async ({ bench }) => {
  // The store and the join read block and grid helpers through namespace getters,
  // which only the module runner adds. Both sides of a comparison pay them.
  const warn = console.warn;
  vi.spyOn(console, "warn").mockImplementation((...args: unknown[]) => {
    if (!String(args[0]).includes("Benchmark Warning")) warn(...args);
  });
  const frames = createFrames();
  const ingested = ingest(frames);
  await bench.compare(
    bench("write 3000fr x 10ch x 10smp on one clock", () => {
      ingest(frames).close();
    }),
    bench("find stamps of 3000fr x 10ch x 10smp", () => lookup(ingested, frames)),
    BENCH_OPTS,
  );
});
