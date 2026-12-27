// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import {
  DataType,
  MultiSeries,
  Rate,
  Series,
  Size,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { block as cacheBlock } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { reader as cacheReader } from "@/framer/cache/reader";
import { store as cacheStore } from "@/framer/cache/store";
import { addTime } from "@/framer/testutil";
import { NotFoundError, UnexpectedError } from "@/index";
import { createTestClient, newStoredChannel, SyntheticCore } from "@/testutil";

const blockRange = (tile: number): TimeRange =>
  grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile });

// Returns the Core's alignment of the sample, counted from START.
const coreAlignment = (sample: number): bigint => (1n << 32n) | BigInt(sample);

// Returns the count of samples the block holds.
const heldIn = (block: cacheBlock.Raw | undefined): number =>
  (block?.seriesIn(TimeRange.MAX) ?? []).reduce((n, s) => n + s.length, 0);

// Every Core below samples at 1 Hz from the start of raw block 100.
const START = blockRange(100).start;

// The channels of every Core below: its index, and two on it.
const CORE = new SyntheticCore({
  rate: Rate.hz(1),
  start: START,
  now: START,
  channels: 2,
});
const INDEX = CORE.index.key;
const [A, B] = CORE.data.map(({ key }) => key);

const at = (seconds: number): TimeStamp => START.add(TimeSpan.seconds(seconds));

interface Fetch {
  tr: TimeRange;
  keys: channel.Key[];
}

interface Setup {
  core: SyntheticCore;
  reader: cacheReader.Reader;
  store: cacheStore.Store;
  fetches: Fetch[];
  /** Fills the channel's blocks over tr, and returns their samples that overlap it. */
  read: (tr: TimeRange, ch: channel.Key) => Promise<MultiSeries>;
}

const readBlocks = async (
  reader: cacheReader.Reader,
  store: cacheStore.Store,
  tr: TimeRange,
  ch: channel.Key,
): Promise<MultiSeries> => {
  await reader.fill(tr, ch);
  return new MultiSeries(
    grid
      .tiles(tr, cacheBlock.RAW_LEVEL)
      .flatMap((i) => store.findRaw(ch, i)?.seriesIn(tr) ?? []),
  );
};

interface SetupProps extends Partial<cacheReader.Props> {
  /** Seconds after START on the Core's clock. */
  elapsed?: number;
  /** Runs before each fetch is answered. A rejection fails the fetch. */
  before?: (fetch: Fetch) => Promise<void>;
  /** Changes each frame the Core answers with. */
  answer?: (frame: framer.Frame) => framer.Frame;
  /** Runs before each channel retrieval is answered. */
  beforeRetrieve?: () => Promise<void>;
  /** The stale threshold of the store, on the Core's clock. */
  staleThreshold?: TimeSpan;
}

// Returns a reader over a Core with the INDEX channel and the data channels A and B
// on it, recording every fetch the reader makes.
const createReader = ({
  elapsed = 300,
  before,
  answer = (frame) => frame,
  beforeRetrieve,
  staleThreshold,
  ...props
}: SetupProps = {}): Setup => {
  const core = new SyntheticCore({
    rate: Rate.hz(1),
    start: START,
    now: at(elapsed),
    channels: 2,
  });
  const fetches: Fetch[] = [];
  const store = props.store ?? new cacheStore.Store({ staleThreshold, now: core.now });
  const reader = new cacheReader.Reader({
    readRemote: async (tr, keys) => {
      const fetch = { tr, keys };
      fetches.push(fetch);
      await before?.(fetch);
      return answer(await core.readTimed(tr, keys));
    },
    retrieveChannels: async (keys) => {
      await beforeRetrieve?.();
      return await core.retrieveChannels(keys);
    },
    now: core.now,
    ...props,
    store,
  });
  const read = async (tr: TimeRange, ch: channel.Key) =>
    await readBlocks(reader, store, tr, ch);
  return { core, reader, store, fetches, read };
};

// Returns a gate that holds every fetch until it opens.
const createGate = () => {
  const { promise, resolve } = Promise.withResolvers<void>();
  return { wait: async () => await promise, open: () => resolve() };
};

const timestamps = (res: MultiSeries): bigint[] => Array.from(res) as bigint[];

const expectedTimestamps = (from: number, to: number): bigint[] =>
  Array.from({ length: to - from }, (_, i) => at(from + i).valueOf());

describe("Reader", () => {
  describe("fetching", () => {
    it("should fetch the whole block a read needs", async () => {
      const { fetches, read } = createReader();
      const res = await read(new TimeRange(at(10), at(20)), A);
      expect(fetches).toEqual([{ tr: blockRange(100), keys: [A] }]);
      expect(res.length).toBe(66);
    });

    it("should serve a covered read from the cache", async () => {
      const { fetches, read } = createReader();
      const tr = new TimeRange(at(10), at(20));
      const first = await read(tr, A);
      const second = await read(tr, A);
      expect(fetches).toHaveLength(1);
      expect(second.series).toEqual(first.series);
    });

    it("should fetch the blocks a read spans in one Core read", async () => {
      const { fetches, read } = createReader();
      const res = await read(new TimeRange(at(60), at(70)), INDEX);
      expect(fetches.map(({ tr }) => tr)).toEqual([
        new TimeRange(blockRange(100).start, blockRange(101).end),
      ]);
      expect(timestamps(res)).toEqual(expectedTimestamps(0, 132));
      expect(res.series.map((s) => s.alignment)).toEqual([
        coreAlignment(0),
        coreAlignment(66),
      ]);
    });

    it("should fetch the blocks on each side of a covered block apart", async () => {
      const { fetches, read } = createReader();
      await read(new TimeRange(at(70), at(80)), A);
      const res = await read(new TimeRange(at(10), at(140)), A);
      expect(fetches.map(({ tr }) => tr)).toEqual([
        blockRange(101),
        blockRange(100),
        blockRange(102),
      ]);
      expect(res.length).toBe(197);
    });

    it("should share one Core read among channels reading one block", async () => {
      const { fetches, read } = createReader();
      const tr = new TimeRange(at(10), at(20));
      await Promise.all([read(tr, A), read(tr, B)]);
      expect(fetches).toHaveLength(1);
      expect(new Set(fetches[0].keys)).toEqual(new Set([A, B]));
    });

    it("should cover a block the Core answers with no data", async () => {
      const { fetches, read } = createReader();
      const tr = new TimeRange(at(-30), at(-20));
      expect(await read(tr, A)).toHaveLength(0);
      expect(await read(tr, A)).toHaveLength(0);
      expect(fetches).toHaveLength(1);
    });

    it("should refetch the tail of a block too recent to commit on the Core's clock", async () => {
      const { core, fetches, read } = createReader({ elapsed: 30 });
      await read(new TimeRange(at(0), at(30)), INDEX);
      core.advance(TimeSpan.seconds(10));
      const res = await read(new TimeRange(at(0), at(40)), INDEX);
      expect(fetches.map(({ tr }) => tr)).toEqual([
        blockRange(100),
        new TimeRange(at(29), blockRange(100).end),
      ]);
      expect(timestamps(res)).toEqual(expectedTimestamps(0, 40));
    });

    it("should refetch a block once its fetched samples expire", async () => {
      const { core, fetches, read } = createReader({
        staleThreshold: TimeSpan.minutes(1),
      });
      const tr = new TimeRange(at(10), at(20));
      await read(tr, A);
      await read(tr, A);
      expect(fetches).toHaveLength(1);
      core.advance(TimeSpan.minutes(1));
      expect(await read(tr, A)).toHaveLength(66);
      expect(fetches).toHaveLength(2);
    });
  });

  describe("catch-up", () => {
    it("should cover a channel up to its own newest sample", async () => {
      const { reader, store } = createReader({
        elapsed: 20,
        // The Core committed the index two samples past its data channel.
        answer: (frame) =>
          new framer.Frame(
            frame.map((k, s) => [k, k === A ? s.slice(0, s.length - 2) : s]),
          ),
      });
      await Promise.all([reader.catchUp(INDEX, 100), reader.catchUp(A, 100)]);
      expect(heldIn(store.raw(INDEX, 100))).toBe(20);
      expect(heldIn(store.raw(A, 100))).toBe(18);
      expect(store.raw(A, 100).coveredEnd).toEqual(at(17).add(1));
    });

    // A frame pairs a series with its time by clock and alignment, so one frame cannot
    // hold a repeated number. The block specs cover one.
    it.each([["steps down", 8n << 32n]])(
      "should cover a channel to its newest sample when its Core number %s",
      async (_, shift) => {
        // The Core answers each series in two halves. The second starts again at the
        // series' number, and the first moves up by the shift, so the number steps
        // down as after a backfill.
        const renumber = (s: Series, from: number, to: number, alignment: bigint) =>
          new Series({
            data: s.data.slice(from, to),
            dataType: s.dataType,
            timeRange: s.timeRange,
            alignment,
            clock: s.clock,
          });
        const { reader, store } = createReader({
          elapsed: 20,
          answer: (frame) => {
            const out = new framer.Frame();
            frame.forEach((k, s) => {
              const half = Math.floor(s.length / 2);
              const time = frame.time(s);
              out.push(k, renumber(s, 0, half, s.alignment + shift));
              out.push(k, renumber(s, half, s.length, s.alignment));
              addTime(out, renumber(time, 0, half, time.alignment + shift));
              addTime(out, renumber(time, half, time.length, time.alignment));
            });
            return out;
          },
        });
        await reader.catchUp(A, 100);
        const block = store.raw(A, 100);
        expect(heldIn(block)).toBe(20);
        expect(block.coveredEnd).toEqual(at(19).add(1));
        expect(block.fetched.map((s) => s.length)).toEqual([10, 10]);
      },
    );
  });

  describe("clocks", () => {
    it("should keep the Core alignment of a later series on its own clock", async () => {
      const [old, current, data] = [1, 2, 3];
      const oldCore = 9n << 32n;
      const series = (clock: number, alignment: bigint, s: number, value?: number) =>
        new Series({
          data:
            value == null
              ? new BigInt64Array([at(s).valueOf()])
              : new Float32Array([value]),
          dataType: value == null ? DataType.TIMESTAMP : DataType.FLOAT32,
          alignment,
          timeRange: at(s).spanRange(TimeSpan.NANOSECOND),
          clock,
        });
      // The Core holds one sample per series. The old clock has a stamp at 20 s for
      // another channel, so the sample of data at 35 s has Core alignment 4 on it, not
      // its position 3 in data.
      const stored = new Map<channel.Key, Series[]>([
        [old, [1, 2, 3, 20, 35].map((t, n) => series(old, oldCore + BigInt(n), t))],
        [current, [1, 2].map((t, n) => series(current, (4n << 32n) + BigInt(n), t))],
        [
          data,
          [
            [0, 1, 1],
            [1, 2, 2],
            [2, 3, 3],
            [4, 35, 4],
          ].map(([n, t, value]) => series(old, oldCore + BigInt(n), t, value)),
        ],
      ]);
      let now = at(30);
      const store = new cacheStore.Store({ now: () => now });
      const { reader } = createReader({
        store,
        now: () => now,
        retrieveChannels: async (keys) =>
          [
            { key: old, name: "old_clock", dataType: "timestamp" },
            { key: current, name: "current_clock", dataType: "timestamp" },
            { key: data, name: "data", dataType: "float32" },
          ]
            .filter(({ key }) => keys.includes(key))
            .map((p) => channel.payloadZ.parse({ leaseholder: 1, ...p })),
        // The Core returns only the samples written before now, and the stamps of the
        // clock of each series it returns.
        readRemote: async (tr, keys) => {
          const read = (key: channel.Key): Series[] =>
            (stored.get(key) ?? []).filter(
              ({ timeRange: { start } }) => tr.contains(start) && start.before(now),
            );
          const frame = new framer.Frame(new Map(keys.map((k) => [k, read(k)])));
          new Set(frame.series.map(({ clock }) => clock)).forEach((c) =>
            read(c).forEach((stamps) => addTime(frame, stamps)),
          );
          return frame;
        },
      });
      // A read must bring the clock of each series it returns, so each read also reads
      // the old clock. Both blocks start at the same time, so they share one Core read.
      const fill = async (end: number): Promise<void> => {
        const tr = at(0).range(at(end));
        await Promise.all([reader.fill(tr, data), reader.fill(tr, old)]);
      };
      await fill(5);
      // The second read starts at the coverage end of the first, at 24.5 s.
      now = at(60);
      await fill(40);
      const held = store.findRaw(data, 100)?.fetchedOf(old) ?? [];
      expect(held.flatMap((s) => Array.from(s))).toEqual([1, 2, 3, 4]);
      expect(held.at(-1)?.alignment).toBe(oldCore + 4n);
    });

    it("should fail a read of a series with no time for its clock", async () => {
      const { store, fetches, read } = createReader({
        elapsed: 30,
        answer: (frame) =>
          new framer.Frame(
            frame.map((k, s) => [
              k,
              k === A
                ? new Series({
                    data: s.data,
                    dataType: s.dataType,
                    timeRange: s.timeRange,
                    alignment: s.alignment,
                    clock: 99,
                  })
                : s,
            ]),
          ),
      });
      await expect(read(new TimeRange(at(0), at(10)), A)).rejects.toThrow(
        new UnexpectedError(
          `channel data_0 (${A}) has samples on clock 99, but the read brought no time ` +
            "for that clock",
        ),
      );
      expect(fetches).toHaveLength(1);
      expect(store.raw(A, 100).fetched).toEqual([]);
    });

    it("should keep a paused channel's alignments when its neighbor on the clock is read", async () => {
      const { core, read } = createReader({ elapsed: 20 });
      core.pause([A], TimeSpan.seconds(10));
      core.advance(TimeSpan.seconds(10));
      const tr = new TimeRange(at(0), at(40));
      const bounds = (res: MultiSeries) => res.series.map((s) => s.alignmentBounds);
      const paused = bounds(await read(tr, A));
      expect(paused).toEqual([
        { lower: coreAlignment(0), upper: coreAlignment(20) },
        { lower: coreAlignment(30), upper: coreAlignment(40) },
      ]);
      expect(bounds(await read(tr, B))).toEqual([
        { lower: coreAlignment(0), upper: coreAlignment(40) },
      ]);
      expect(bounds(await read(tr, A))).toEqual(paused);
    });

    it("should keep one copy of the stamps of a clock two channels read", async () => {
      const { store, fetches, read } = createReader();
      const tr = new TimeRange(at(10), at(20));
      await read(tr, A);
      const { bytes } = store.raw(INDEX, 100);
      await read(tr, B);
      expect(fetches.map((f) => f.keys)).toEqual([[A], [B]]);
      expect(store.raw(INDEX, 100).bytes).toBe(bytes);
      const [data] = store.raw(B, 100).fetched;
      const stamps = new MultiSeries([store.raw(INDEX, 100).stampsOf(data)!]);
      expect(timestamps(stamps)).toEqual(expectedTimestamps(0, 66));
    });

    it("should keep the stamps of a clock read with its own channel once", async () => {
      const tr = new TimeRange(at(10), at(20));
      const alone = createReader();
      await alone.read(tr, INDEX);
      const { fetches, store, read } = createReader();
      await Promise.all([read(tr, A), read(tr, INDEX)]);
      expect(fetches.map((f) => f.keys)).toEqual([[A, INDEX]]);
      expect(store.raw(INDEX, 100).bytes).toBe(alone.store.raw(INDEX, 100).bytes);
    });
  });

  describe("back-fill", () => {
    it.each([TimeSpan.minutes(10), TimeSpan.days(1)])(
      "should back-fill %s in one Core read split at block edges",
      async (span) => {
        const { core, fetches, read } = createReader({ elapsed: span.seconds });
        const res = await read(new TimeRange(at(0), core.now()), A);
        expect(fetches).toHaveLength(1);
        expect(res.length).toBe(span.seconds);
        res.series.forEach((s, i) => {
          const tile = cacheBlock.rawTile(s.timeRange.start);
          const block = blockRange(tile);
          expect(s.alignment).toBe(
            i === 0 ? coreAlignment(0) : res.series[i - 1].alignmentBounds.upper,
          );
          expect(s.timeRange.end.beforeEq(block.end)).toBe(true);
        });
      },
    );
  });

  describe("catch-up", () => {
    it("should fill only the blocks that hold samples from a block long before now", async () => {
      const now = at(300).add(TimeSpan.days(7));
      const { reader, store, fetches, read } = createReader({ now: () => now });
      await reader.catchUp(A, 100);
      const held = (ch: channel.Key) =>
        grid
          .tiles(new TimeRange(START, now), cacheBlock.RAW_LEVEL)
          .filter((i) => store.findRaw(ch, i) != null);
      expect(held(A)).toEqual([100, 101, 102, 103, 104]);
      expect(held(INDEX)).toEqual([100, 101, 102, 103, 104]);
      expect(await read(new TimeRange(START, at(299)), A)).toHaveLength(300);
      expect(fetches.map(({ tr }) => tr)).toEqual([
        new TimeRange(START, TimeStamp.MAX),
      ]);
    });

    it("should merge into a later block that a read filled first", async () => {
      const { core, reader, store, read } = createReader({ elapsed: 100 });
      await read(new TimeRange(at(70), at(80)), INDEX);
      core.advance(TimeSpan.seconds(200));
      await reader.catchUp(INDEX, 100);
      const range = blockRange(101);
      const expected = expectedTimestamps(0, 300).filter(
        (t) => t >= range.start.valueOf() && t < range.end.valueOf(),
      );
      const block = store.findRaw(INDEX, 101);
      expect(timestamps(new MultiSeries([...(block?.fetched ?? [])]))).toEqual(
        expected,
      );
      expect(heldIn(block)).toBe(expected.length);
      expect(block?.coveredEnd).toEqual(range.end);
    });

    it("should keep the coverage of a later block that a newer read filled", async () => {
      const gate = createGate();
      let reads = 0;
      const setup = createReader({
        elapsed: 100,
        batchDebounce: TimeSpan.milliseconds(10),
        // The first read answers with the samples of when it ran, after the gate opens.
        readRemote: async (tr, keys) => {
          const frame = await setup.core.readTimed(tr, keys);
          if (reads++ === 0) await gate.wait();
          return frame;
        },
      });
      const { core, reader, store, read } = setup;
      const caught = reader.catchUp(INDEX, 100);
      await expect.poll(() => reads).toBe(1);
      core.advance(TimeSpan.seconds(20));
      await read(new TimeRange(at(70), at(80)), INDEX);
      const block = store.raw(INDEX, 101);
      const newer = [block.coveredEnd, heldIn(block), block.sealed];
      gate.open();
      await caught;
      expect([block.coveredEnd, heldIn(block), block.sealed]).toEqual(newer);
    });
  });

  describe("budget", () => {
    it("should keep every block it fills past the budget while they are pinned", async () => {
      const { store, read } = createReader({
        store: new cacheStore.Store({ budget: Size.bytes(1) }),
      });
      const tr = new TimeRange(at(60), at(70));
      // Points pins the blocks of its raw range before it fills them.
      grid.tiles(tr, cacheBlock.RAW_LEVEL).forEach((i) => store.raw(INDEX, i).pins++);
      const res = await read(tr, INDEX);
      expect(timestamps(res)).toEqual(expectedTimestamps(0, 132));
    });

    it("should keep the stamps of each pinned block it fills past the budget", async () => {
      const { store, read } = createReader({
        store: new cacheStore.Store({ budget: Size.bytes(1) }),
      });
      const tr = new TimeRange(at(60), at(70));
      const tiles = grid.tiles(tr, cacheBlock.RAW_LEVEL);
      tiles.forEach((i) => store.raw(A, i).pins++);
      await read(tr, A);
      tiles.forEach((i) => {
        const [data] = store.findRaw(A, i)?.fetched ?? [];
        expect(data).toBeDefined();
        expect(store.findRaw(INDEX, i)?.stampsOf(data)).toBeDefined();
      });
    });

    it("should evict the blocks of a back-fill past the budget once it lands", async () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1) });
      const { core, reader } = createReader({ elapsed: 600, store });
      await reader.fill(new TimeRange(at(0), core.now()), A);
      const cached = [INDEX, A]
        .flatMap((ch) =>
          Array.from({ length: 12 }, (_, i) => store.findRaw(ch, 100 + i)),
        )
        .filter((b) => b != null);
      expect(cached).toHaveLength(0);
    });
  });

  describe("data type", () => {
    // Converts the series of channel 2 to float64 once the returned flag is set.
    const createConversion = () => {
      const state = { converted: false };
      const answer = (frame: framer.Frame): framer.Frame =>
        frame.map((k, s) => [
          k,
          state.converted && k === A ? s.convert(DataType.FLOAT64) : s,
        ]);
      return { state, answer };
    };

    it("should keep both types when a fetch changes the data type", async () => {
      const { state, answer } = createConversion();
      const { core, fetches, read } = createReader({ elapsed: 30, answer });
      await read(new TimeRange(at(0), at(30)), A);
      state.converted = true;
      core.advance(TimeSpan.seconds(10));
      const res = await read(new TimeRange(at(0), at(40)), A);
      expect(fetches.map(({ tr }) => tr)).toEqual([
        blockRange(100),
        new TimeRange(at(29), blockRange(100).end),
      ]);
      expect(res.series.map((s) => [s.dataType, s.alignment, s.length])).toEqual([
        [DataType.FLOAT32, coreAlignment(0), 30],
        [DataType.FLOAT64, coreAlignment(30), 10],
      ]);
    });

    it("should keep cached blocks when a fetch changes the data type", async () => {
      const { state, answer } = createConversion();
      const { reader, store, fetches, read } = createReader({ answer });
      await read(new TimeRange(at(0), at(30)), A);
      const kept = store.findRaw(A, 100);
      state.converted = true;
      const tr = new TimeRange(at(0), at(100));
      await reader.fill(tr, A);
      expect(store.findRaw(A, 100)).toBe(kept);
      const res = await read(tr, A);
      expect(fetches.map(({ tr }) => tr)).toEqual([blockRange(100), blockRange(101)]);
      expect(res.series.map((s) => s.dataType)).toEqual([
        DataType.FLOAT32,
        DataType.FLOAT64,
      ]);
      expect(res.length).toBe(132);
    });
  });

  describe("batching", () => {
    it("should fire a batch even while reads keep arriving", async () => {
      const { fetches, read } = createReader({
        batchDebounce: TimeSpan.milliseconds(30),
      });
      const pending = [read(new TimeRange(at(0), at(1)), A)];
      for (let i = 1; i <= 5; i++) {
        await sleep.sleep(TimeSpan.milliseconds(10));
        pending.push(read(new TimeRange(at(i * 70), at(i * 70 + 1)), A));
      }
      // A timer reset by each read would still be waiting for 30ms of silence.
      expect(fetches.length).toBeGreaterThan(0);
      await Promise.all(pending);
    });

    it("should join a read to the fetch pending for its block", async () => {
      const gate = createGate();
      const { fetches, read } = createReader({
        batchDebounce: TimeSpan.milliseconds(10),
        before: gate.wait,
      });
      const tr = new TimeRange(at(10), at(20));
      const first = read(tr, A);
      await expect.poll(() => fetches.length).toBe(1);
      const second = read(tr, A);
      await sleep.sleep(TimeSpan.milliseconds(30));
      gate.open();
      expect((await first).series).toEqual((await second).series);
      expect(fetches).toHaveLength(1);
    });

    it("should skip a block that a fetch covered while the request waited", async () => {
      const gate = createGate();
      const { reader, fetches, read } = createReader({
        batchDebounce: TimeSpan.milliseconds(20),
        before: gate.wait,
      });
      const caught = reader.catchUp(A, 100);
      await expect.poll(() => fetches.length).toBe(1);
      // The catch-up fills block 101 but holds no request for it, so the read of block
      // 101 queues a fetch of its own.
      const later = read(new TimeRange(at(70), at(80)), A);
      gate.open();
      (await caught)();
      expect(await later).toHaveLength(66);
      expect(fetches).toHaveLength(1);
    });
  });

  describe("alignment", () => {
    it("should give fetched series the Core's alignment", async () => {
      const { read } = createReader();
      const tr = new TimeRange(at(70), at(80));
      const [index, data] = await Promise.all([read(tr, INDEX), read(tr, A)]);
      expect(index.series.map((s) => s.alignment)).toEqual([coreAlignment(66)]);
      expect(data.series.map((s) => s.alignment)).toEqual([coreAlignment(66)]);
      expect(timestamps(index)[0]).toEqual(at(66).valueOf());
    });

    it("should keep the Core's alignments in a tail fetch", async () => {
      const { core, read } = createReader({ elapsed: 30 });
      const first = await read(new TimeRange(at(0), at(30)), INDEX);
      core.advance(TimeSpan.seconds(10));
      const res = await read(new TimeRange(at(0), at(40)), INDEX);
      expect(res.series.map((s) => s.alignment)).toEqual([
        coreAlignment(0),
        coreAlignment(30),
      ]);
      expect(res.series[0]).toBe(first.series[0]);
    });

    it("should align a channel's tail with the samples of its clock", async () => {
      const { core, read } = createReader({ elapsed: 30 });
      await read(new TimeRange(at(0), at(30)), A);
      core.advance(TimeSpan.seconds(10));
      const tr = new TimeRange(at(0), at(40));
      const data = await read(tr, A);
      const index = await read(tr, INDEX);
      expect(data.series.map((s) => s.alignmentBounds)).toEqual([
        { lower: coreAlignment(0), upper: coreAlignment(30) },
        { lower: coreAlignment(30), upper: coreAlignment(40) },
      ]);
      expect(index.series.map((s) => s.alignmentBounds)).toEqual([
        { lower: coreAlignment(0), upper: coreAlignment(40) },
      ]);
    });
  });

  describe("failures", () => {
    const failBlock = (index: number) => async (fetch: Fetch) => {
      if (fetch.tr.start.equals(blockRange(index).start))
        throw new Error("read exploded");
    };

    it("should fail only the reads whose fetch failed", async () => {
      const { reader } = createReader({ before: failBlock(101) });
      const [ok, bad] = await Promise.allSettled([
        reader.fill(new TimeRange(at(10), at(20)), A),
        reader.fill(new TimeRange(at(70), at(80)), B),
      ]);
      expect(ok.status).toBe("fulfilled");
      expect(bad).toEqual({ status: "rejected", reason: new Error("read exploded") });
    });

    it("should reject a read after its last fetch lands when one fails", async () => {
      const gate = createGate();
      let gated = false;
      const { reader } = createReader({
        before: async (fetch) => {
          if (!gated) return;
          await failBlock(102)(fetch);
          await gate.wait();
        },
      });
      // A covered block 101 splits the read into two fetches.
      await reader.fill(new TimeRange(at(70), at(80)), A);
      gated = true;
      let settled = false;
      const read = reader.fill(new TimeRange(at(10), at(140)), A).finally(() => {
        settled = true;
      });
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(settled).toBe(false);
      gate.open();
      await expect(read).rejects.toThrow("read exploded");
    });

    it("should read each channel alone when a read of several fails", async () => {
      const { read, fetches } = createReader({
        before: async ({ keys }) => {
          if (keys.includes(B)) throw new Error("read exploded");
        },
      });
      const tr = new TimeRange(at(10), at(20));
      const [ok, bad] = await Promise.allSettled([read(tr, A), read(tr, B)]);
      expect(ok.status).toBe("fulfilled");
      expect(bad).toEqual({ status: "rejected", reason: new Error("read exploded") });
      expect(fetches.map(({ keys }) => [...keys].sort())).toEqual([
        [A, B],
        ...[[A], [B]].map((keys) => expect.arrayContaining(keys)),
      ]);
    });

    it("should fail every channel of a read that could not reach the Core", async () => {
      const { read, fetches } = createReader({
        before: async () => {
          throw new Unreachable({ message: "Core is down" });
        },
      });
      const tr = new TimeRange(at(10), at(20));
      const results = await Promise.allSettled([read(tr, A), read(tr, B)]);
      const reason = new Unreachable({ message: "Core is down" });
      expect(results).toEqual([
        { status: "rejected", reason },
        { status: "rejected", reason },
      ]);
      expect(fetches).toHaveLength(1);
    });

    it("should refetch a block whose fetch failed", async () => {
      const { reader, fetches } = createReader({ before: failBlock(100) });
      const tr = new TimeRange(at(10), at(20));
      await expect(reader.fill(tr, A)).rejects.toThrow("read exploded");
      await expect(reader.fill(tr, A)).rejects.toThrow("read exploded");
      expect(fetches).toHaveLength(2);
    });

    it("should reject a read of a channel that does not exist", async () => {
      const { reader, fetches } = createReader();
      const read = reader.fill(new TimeRange(at(10), at(20)), 99);
      await expect(read).rejects.toThrow(NotFoundError);
      await expect(read).rejects.toThrow("channel 99 not found");
      expect(fetches).toHaveLength(0);
    });
  });

  describe("hung fetch", () => {
    const hang = (index: number) => async (fetch: Fetch) => {
      if (fetch.tr.start.equals(blockRange(index).start))
        await new Promise<never>(() => {});
    };

    it("should reject a hung read with Unreachable after the fetch timeout", async () => {
      const { reader } = createReader({
        batchDebounce: TimeSpan.milliseconds(10),
        fetchTimeout: TimeSpan.milliseconds(50),
        before: hang(100),
      });
      const hung = reader.fill(new TimeRange(at(10), at(20)), A);
      await expect(hung).rejects.toSatisfy((e) => Unreachable.matches(e));
      await expect(hung).rejects.toThrow(
        `block read for ${blockRange(100).toString()} timed out after 50ms`,
      );
    });

    it("should reject a read whose channel retrieve hangs", async () => {
      const { reader, fetches } = createReader({
        batchDebounce: TimeSpan.milliseconds(10),
        fetchTimeout: TimeSpan.milliseconds(50),
        beforeRetrieve: async () => await new Promise<never>(() => {}),
      });
      const hung = reader.fill(new TimeRange(at(10), at(20)), A);
      await expect(hung).rejects.toSatisfy((e) => Unreachable.matches(e));
      await expect(hung).rejects.toThrow(
        `retrieve of channels ${A} timed out after 50ms`,
      );
      expect(fetches).toHaveLength(0);
    });

    it("should change no block with a fetch that lands after its timeout", async () => {
      const gate = createGate();
      const { reader, store } = createReader({
        batchDebounce: TimeSpan.milliseconds(10),
        fetchTimeout: TimeSpan.milliseconds(50),
        before: gate.wait,
      });
      const late = reader.fill(new TimeRange(at(10), at(20)), A);
      await expect(late).rejects.toSatisfy((e) => Unreachable.matches(e));
      gate.open();
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(store.raw(A, 100).coveredEnd).toEqual(blockRange(100).start);
    });

    it("should serve other blocks while a fetch hangs", async () => {
      const { reader, read } = createReader({
        batchDebounce: TimeSpan.milliseconds(10),
        fetchTimeout: TimeSpan.seconds(5),
        before: hang(100),
      });
      const hung = reader.fill(new TimeRange(at(10), at(20)), A);
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(await read(new TimeRange(at(70), at(80)), B)).toHaveLength(66);
      await reader.close();
      await expect(hung).rejects.toThrow(UnexpectedError);
      await expect(hung).rejects.toThrow("telemetry reader is closed");
    });
  });

  describe("close", () => {
    it("should reject pending reads", async () => {
      const { reader } = createReader({ batchDebounce: TimeSpan.seconds(10) });
      const pending = reader.fill(new TimeRange(at(10), at(20)), A);
      await sleep.sleep(TimeSpan.milliseconds(5));
      await reader.close();
      await expect(pending).rejects.toThrow(UnexpectedError);
      await expect(pending).rejects.toThrow("telemetry reader is closed");
    });

    it("should reject reads issued after close", async () => {
      const { reader } = createReader();
      await reader.close();
      await expect(reader.fill(new TimeRange(at(10), at(20)), A)).rejects.toThrow(
        "telemetry reader is closed",
      );
    });

    it("should make no Core read for a fetch that waits on its channels at close", async () => {
      const gate = createGate();
      let retrieving = false;
      const { reader, fetches } = createReader({
        batchDebounce: TimeSpan.milliseconds(10),
        beforeRetrieve: async () => {
          retrieving = true;
          await gate.wait();
        },
      });
      const read = reader.fill(new TimeRange(at(10), at(20)), A);
      await expect.poll(() => retrieving).toBe(true);
      await reader.close();
      gate.open();
      await expect(read).rejects.toThrow("telemetry reader is closed");
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(fetches).toHaveLength(0);
    });

    it("should discard a fetch that lands after close", async () => {
      const gate = createGate();
      const { reader, store, fetches } = createReader({
        batchDebounce: TimeSpan.milliseconds(10),
        before: gate.wait,
      });
      const hung = reader.fill(new TimeRange(at(10), at(20)), A);
      await expect.poll(() => fetches.length).toBe(1);
      await reader.close();
      await expect(hung).rejects.toThrow(UnexpectedError);
      await expect(hung).rejects.toThrow("telemetry reader is closed");
      gate.open();
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(store.raw(A, 100).covers(blockRange(100))).toBe(false);
    });
  });

  describe("Core", () => {
    it("should cover a span the Core answers with no data after one fetch", async () => {
      const client = createTestClient();
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const start = TimeStamp.now().sub(TimeSpan.minutes(5));
      await client.write(start, { time: [start], [data.key]: [1] });
      const fetched: framer.Frame[] = [];
      const store = new cacheStore.Store();
      const reader = new cacheReader.Reader({
        readRemote: async (tr, keys) => {
          const frame = await client.read(tr, keys);
          fetched.push(frame);
          return frame;
        },
        retrieveChannels: async (keys) =>
          (await client.channels.retrieve(keys as channel.Key[])).map((c) => c.payload),
        store,
      });
      const empty = blockRange(cacheBlock.rawTile(start) - 3);
      const tr = new TimeRange(empty.start, empty.start.add(TimeSpan.seconds(10)));
      expect(await readBlocks(reader, store, tr, data.key)).toHaveLength(0);
      expect(await readBlocks(reader, store, tr, data.key)).toHaveLength(0);
      expect(fetched).toHaveLength(1);
    });

    it("should seal only the blocks that the channel's samples pass", async () => {
      const client = createTestClient();
      const data = await newStoredChannel(client, DataType.FLOAT32);
      const first = cacheBlock.rawTile(TimeStamp.now().sub(TimeSpan.minutes(10)));
      // One sample per second from 5 seconds into the first block to inside the third.
      const times = Array.from({ length: 146 }, (_, i) =>
        blockRange(first).start.add(TimeSpan.seconds(5 + i)),
      );
      await client.write(times[0], {
        time: times,
        [data.key]: times.map((_, i) => i),
      });
      const store = new cacheStore.Store();
      const reader = new cacheReader.Reader({
        readRemote: async (tr, keys) => await client.read(tr, keys),
        retrieveChannels: async (keys) =>
          (await client.channels.retrieve(keys as channel.Key[])).map((c) => c.payload),
        store,
      });
      await reader.fill(blockRange(first), data.key);
      await reader.fill(blockRange(first + 2), data.key);
      expect(store.findRaw(data.key, first)?.sealed).toBe(true);
      expect(store.findRaw(data.key, first + 2)?.sealed).toBe(false);
    });
  });
});
