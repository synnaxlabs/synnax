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
  MultiSeries,
  Rate,
  Series,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { framer } from "@/framer";
import { block } from "@/framer/cache/block";
import { dynamic } from "@/framer/cache/dynamic";
import { grid } from "@/framer/cache/grid";
import { join } from "@/framer/cache/join";
import { latest as cacheLatest } from "@/framer/cache/latest";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { alignmentOf } from "@/framer/cache/testutil";
import { SyntheticCore } from "@/testutil";

const f32 = (data: number[], alignment: bigint): Series =>
  new Series({ data: new Float32Array(data), dataType: DataType.FLOAT32 }).reAlign(
    alignment,
  );

// The stretch of a writer that stores, and the stretch above it that a stream-only
// writer streams in after it.
const STORED = 2n << 32n;
const STREAM_ONLY = 3n << 32n;

describe("dynamic cache across stream-only handoffs", () => {
  it("should keep every sample when frames of two stretches interleave", () => {
    const cache = new dynamic.Dynamic({ dynamicBufferSize: 100 });
    const flushed: number[] = [];
    const write = (s: Series): void => {
      const res = cache.write(new MultiSeries([s]));
      flushed.push(...res.flushed.series.flatMap((f) => Array.from(f).map(Number)));
    };
    write(f32([1, 2, 3], STORED));
    write(f32([4, 5, 6], STREAM_ONLY));
    write(f32([7, 8, 9], STORED + 3n));
    write(f32([10, 11, 12], STREAM_ONLY + 3n));
    write(f32([13, 14, 15], STORED + 6n));
    const leading = Array.from(cache.leadingBuffer ?? []).map(Number);
    expect([...flushed, ...leading]).toEqual([
      1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15,
    ]);
  });
});

describe("latest cache across stream-only handoffs", () => {
  it("should keep every sample over turns of a stored and a stream-only writer", async () => {
    const start = TimeStamp.seconds(1_000_000);
    const core = new SyntheticCore({
      rate: Rate.hz(100),
      start,
      now: start.add(TimeSpan.minutes(10)),
    });
    const store = new cacheStore.Store({ now: core.now });
    const streamer = new cacheStreamer.Multiplexed({
      store,
      joins: new join.Joins(store),
      onWait: () => {},
      openStreamer: async (config) => core.openStreamer(config),
      removalDelay: TimeSpan.ZERO,
    });
    const key = core.data[0].key;
    const latest = new cacheLatest.Latest(
      {
        store,
        streamer,
        retrieveChannels: async (keys) => await core.retrieveChannels(keys),
        now: core.now,
        breaker: { baseInterval: TimeSpan.milliseconds(10), maxRetries: Infinity },
        readLatest: async (keys, count, tr) => {
          const frame = new framer.Frame();
          for (const k of keys)
            frame.push(k, ...core.readLatest([k], count, tr).get(k).series);
          return frame;
        },
      },
      key,
      undefined,
      100,
      () => {},
    );
    try {
      await expect
        .poll(() => latest.value().status.variant, { timeout: 5000 })
        .toBe("success");
      // The writer that stores streams in the stretch after the read, and the
      // stream-only writer in the stretch after that.
      const stored = block.domainOf(latest.value().series.series[0].alignment) + 1n;
      const streamOnly = stored + 1n;
      const from = core.now();
      const turns: Array<[bigint, number]> = [
        [stored, 0],
        [streamOnly, 0],
        [stored, 10],
        [streamOnly, 10],
        [stored, 20],
      ];
      const series = turns.map(
        ([domain, offset], i) =>
          new Series({
            data: new Float32Array(10).fill(i + 1),
            dataType: DataType.FLOAT32,
            timeRange: new TimeRange(
              from.add(TimeSpan.seconds(i)),
              from.add(TimeSpan.seconds(i + 1)),
            ),
            alignment: (domain << 32n) + BigInt(offset),
          }),
      );
      for (const s of series) core.stream(new framer.Frame(key, s));
      const tail = (): number[] =>
        Array.from(latest.value().series).map(Number).slice(-50);
      await expect
        .poll(tail, { timeout: 5000 })
        .toEqual([1, 2, 3, 4, 5].flatMap((v) => Array<number>(10).fill(v)));
    } finally {
      latest.close();
      await streamer.close();
    }
  });
});

describe("join across stream-only handoffs", () => {
  const INDEX = 1;
  const DATA = 2;
  const BLOCK = 100;
  const start = grid.tileRange({ level: block.RAW_LEVEL, tile: BLOCK }).start;
  const stamp = (seconds: number): bigint =>
    start.add(TimeSpan.seconds(seconds)).valueOf();
  const createIndex = (seconds: number[], alignment: bigint): Series =>
    new Series({
      data: new BigInt64Array(seconds.map(stamp)),
      dataType: DataType.TIMESTAMP,
      alignment,
      timeRange: new TimeRange(
        stamp(seconds[0]),
        stamp(seconds[seconds.length - 1]) + 1n,
      ),
      clock: INDEX,
    });
  const createData = (values: number[], alignment: bigint): Series =>
    new Series({ data: new Float32Array(values), alignment, clock: INDEX });

  it("should place every sample when frames of two stretches interleave", () => {
    const store = new cacheStore.Store({ dynamicBufferSize: 100 });
    const joins = new join.Joins(store);
    joins.join(DATA, INDEX);
    joins.landed(INDEX, joins.waiting(INDEX));
    const stored = alignmentOf(2, 0);
    const streamOnly = alignmentOf(3, 0);
    const turns: Array<[number[], bigint]> = [
      [[1, 2], stored],
      [[3, 4], streamOnly],
      [[5, 6], stored + 2n],
      [[7, 8], streamOnly + 2n],
      [[9, 10], stored + 4n],
    ];
    for (const [seconds, alignment] of turns) {
      const values = seconds.map((s) => s * 10);
      const stamps = createIndex(seconds, alignment);
      const data = createData(values, alignment);
      const waiting = joins.write(
        new Map([
          [INDEX, [stamps]],
          [DATA, [data]],
        ]),
        (s) => (s === data ? stamps : undefined),
      );
      expect(waiting.size).toBe(0);
    }
    const raw = store.raw(DATA, BLOCK);
    const leading = store.open(DATA)?.buffer?.leadingBuffer;
    const series = [...raw.fetched, ...(leading == null ? [] : [leading])];
    expect(series.flatMap((s) => Array.from(s).map(Number))).toEqual([
      10, 20, 30, 40, 50, 60, 70, 80, 90, 100,
    ]);
  });
});
