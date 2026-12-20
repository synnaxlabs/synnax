// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Series, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { block as cacheBlock } from "@/framer/cache/block";
import { reader as cacheReader } from "@/framer/cache/reader";
import { store as cacheStore } from "@/framer/cache/store";
import { addTime } from "@/framer/testutil";

const seconds = (s: number): TimeStamp => TimeStamp.seconds(s);

// Returns index samples at the given seconds, spanning the first to just past the last.
const stampsAt = (alignment: bigint, clock: number, ...at: number[]): Series =>
  new Series({
    data: new BigInt64Array(at.map((s) => seconds(s).valueOf())),
    dataType: DataType.TIMESTAMP,
    alignment,
    timeRange: new TimeRange(seconds(at[0]), seconds(at[at.length - 1]).add(1n)),
    clock,
  });

const valuesAt = (
  alignment: bigint,
  clock: number,
  values: number[],
  timeRange: TimeRange,
): Series =>
  new Series({ data: new Float32Array(values), alignment, timeRange, clock });

const valuesOf = (series: readonly Series[] | undefined): number[] =>
  (series ?? []).flatMap((s) => Array.from(s).map(Number));

describe("Check: cache blocks on more than one clock", () => {
  it("should put each series of a read in the raw block of its own run", () => {
    const core = 5n << 32n;
    const parts = cacheBlock.split(
      [
        valuesAt(core, 1, [1, 2, 3], new TimeRange(seconds(1), seconds(3).add(1n))),
        valuesAt(core, 1, [7, 8, 9], new TimeRange(seconds(70), seconds(72).add(1n))),
      ],
      [stampsAt(core, 1, 1, 2, 3), stampsAt(core, 1, 70, 71, 72)],
    );
    expect(valuesOf(parts.get(0)?.series)).toEqual([1, 2, 3]);
    expect(valuesOf(parts.get(1)?.series)).toEqual([7, 8, 9]);
  });

  it("should keep one clock's series when the floor of another clock passes", () => {
    const now = (): TimeStamp => seconds(1000);
    const old = 1;
    const current = 2;
    const data = 3;
    const store = new cacheStore.Store({ liveSamples: 8, now });
    // The data channel's block holds a sample on the clock it had before, and knows
    // the clock it has now.
    const block = new cacheBlock.Raw(data, 0, now);
    block.fill(
      [
        valuesAt(
          cacheBlock.alignmentOf(0, 0),
          old,
          [1],
          new TimeRange(seconds(1), seconds(1).add(1n)),
        ),
      ],
      seconds(5),
      [old, current],
    );
    store.set(cacheBlock.rawKey(data, 0), block);
    // The current clock streams one sample per run until its floor moves twice.
    const stamps = store.raw(current, 0);
    for (let i = 0; i < 16; i++)
      store.append(
        stamps,
        stampsAt(cacheBlock.alignmentOf(0, i), current, 10 + i),
        true,
      );
    expect(store.floor(current)?.kept).toBeDefined();
    expect(valuesOf(block.fetchedOf(old))).toEqual([1]);
  });

  it("should keep the Core alignment of a later series on its own clock", async () => {
    const old = 1;
    const current = 2;
    const data = 3;
    // The Core holds one sample per series, at Core alignment base + n, and returns
    // only the samples written before now.
    const sample = (
      clock: number,
      base: bigint,
      n: number,
      at: number,
      value?: number,
    ): Series =>
      value == null
        ? stampsAt(base + BigInt(n), clock, at)
        : valuesAt(
            base + BigInt(n),
            clock,
            [value],
            new TimeRange(seconds(at), seconds(at).add(1n)),
          );
    const oldCore = 9n << 32n;
    const currentCore = 4n << 32n;
    // old has a stamp at 20 s for another channel on it, so the sample of data at 35 s
    // has Core alignment 4 on old, not its position 3 in data.
    const core = new Map<number, Series[]>([
      [old, [1, 2, 3, 20, 35].map((at, n) => sample(old, oldCore, n, at))],
      [current, [1, 2].map((at, n) => sample(current, currentCore, n, at))],
      [
        data,
        [
          sample(old, oldCore, 0, 1, 1),
          sample(old, oldCore, 1, 2, 2),
          sample(old, oldCore, 2, 3, 3),
          sample(old, oldCore, 4, 35, 4),
        ],
      ],
    ]);
    let now = seconds(30);
    const store = new cacheStore.Store({ now: () => now });
    const payloads = [
      { key: old, name: "old_clock", dataType: "timestamp", isIndex: true },
      { key: current, name: "current_clock", dataType: "timestamp", isIndex: true },
      { key: data, name: "data", dataType: "float32", index: current },
    ].map((p) => channel.payloadZ.parse({ leaseholder: 1, ...p }));
    const reader = new cacheReader.Reader({
      store,
      now: () => now,
      batchDebounce: TimeSpan.milliseconds(1),
      retrieveChannels: async (lookups) =>
        payloads.filter((p) => lookups.includes(p.key)),
      readRemote: async (tr, keys) => {
        const read = (k: number): Series[] =>
          (core.get(k) ?? []).filter(
            (s) => tr.contains(s.timeRange.start) && s.timeRange.start.before(now),
          );
        const frame = new framer.Frame(new Map(keys.map((k) => [k, read(k)])));
        // The Core brings the stamps of the clock of each series it returns.
        const clocks = new Set(frame.series.map((s) => s.clock));
        clocks.forEach((c) => read(c).forEach((s) => addTime(frame, s)));
        return frame;
      },
    });
    // A read must bring the clock of each series it returns, so each read also reads
    // the old clock. Both blocks start at the same time, so they share one Core read.
    const fill = async (tr: TimeRange): Promise<void> => {
      await Promise.all([reader.fill(tr, data), reader.fill(tr, old)]);
    };
    await fill(new TimeRange(seconds(0), seconds(5)));
    // The second read starts at the coverage end of the first, at 29 s.
    now = seconds(60);
    await fill(new TimeRange(seconds(0), seconds(40)));
    const block = store.findRaw(data, 0);
    expect(valuesOf(block?.fetchedOf(old))).toEqual([1, 2, 3, 4]);
    expect(block?.fetchedOf(old).at(-1)?.alignment).toBe(oldCore + 4n);
  });
});
