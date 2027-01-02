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
  math,
  Series,
  Size,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { block as cacheBlock } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { store as cacheStore } from "@/framer/cache/store";
import { alignmentOf } from "@/framer/cache/testutil";
import { UnexpectedError } from "@/index";
import { ManualClock } from "@/testutil";

// Blocks this large make the fixed overhead of each block too small to change how many
// fit in a budget.
const BYTES = 1e4;

interface TestBlock extends cacheBlock.Block {
  bytes: number;
  held: boolean;
}

const createBlock = (overrides: Partial<TestBlock> = {}): TestBlock => ({
  channel: 1,
  range: TimeRange.ZERO,
  pins: 0,
  fetchedAt: TimeStamp.now(),
  bytes: BYTES,
  held: false,
  sealed: false,
  ...overrides,
});

const BLOCK = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile: 100 });

// Returns a series of BYTES bytes for blocks to share.
const createShared = (): Series => new Series({ data: new Uint8Array(BYTES) });

// Returns a piece of float32 values at the block offset of raw block tile, stamped one
// second apart from the start of the block.
const createPiece = (
  offset: number,
  values: number[],
  clock = 0,
  tile = 100,
): Series => {
  const { start } = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile });
  return new Series({
    data: new Float32Array(values),
    alignment: alignmentOf(tile, offset),
    timeRange: new TimeRange(
      start.add(TimeSpan.seconds(offset)),
      start.add(TimeSpan.seconds(offset + values.length)),
    ),
    clock,
  });
};

// Returns the stamps of the clock at the block offset of raw block 100, one second
// apart from the start of the block.
const createStampsOf = (clock: number, offset: number, count: number): Series => {
  const seconds = Array.from({ length: count }, (_, i) => offset + i);
  return new Series({
    data: new BigInt64Array(
      seconds.map((s) => BLOCK.start.add(TimeSpan.seconds(s)).valueOf()),
    ),
    dataType: DataType.TIMESTAMP,
    alignment: alignmentOf(100, offset),
    timeRange: new TimeRange(
      BLOCK.start.add(TimeSpan.seconds(offset)),
      BLOCK.start.add(TimeSpan.seconds(offset + count)),
    ),
    clock,
  });
};

describe("Store", () => {
  it("should return the block set under a key", () => {
    const store = new cacheStore.Store();
    const block = createBlock();
    store.set("a", block);
    expect(store.get("a")).toBe(block);
    expect(store.get("b")).toBeUndefined();
  });

  it("should replace the block set under a key", () => {
    const store = new cacheStore.Store();
    const next = createBlock();
    store.set("a", createBlock());
    store.set("a", next);
    expect(store.get("a")).toBe(next);
  });

  it("should remove a deleted block", () => {
    const store = new cacheStore.Store();
    store.set("a", createBlock());
    store.delete("a");
    expect(store.get("a")).toBeUndefined();
  });

  describe("budget", () => {
    it("should evict the least recently used block past the budget", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(2.5 * BYTES) });
      const [a, c] = [createBlock(), createBlock()];
      store.set("a", a);
      store.set("b", createBlock());
      store.get("a");
      store.set("c", c);
      expect(store.get("a")).toBe(a);
      expect(store.get("b")).toBeUndefined();
      expect(store.get("c")).toBe(c);
    });

    it("should count a buffer that blocks share once", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(2.5 * BYTES) });
      const shared = createShared();
      const keys = ["a", "b", "c"];
      keys.forEach((k, i) =>
        store.set(k, createBlock({ bytes: 0, shared: [shared.sub(i, BYTES)] })),
      );
      store.set("d", createBlock());
      [...keys, "d"].forEach((k) => expect(store.get(k)).toBeDefined());
    });

    it("should count a shared buffer until no block holds it", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(2.5 * BYTES) });
      const shared = createShared();
      store.set("a", createBlock({ bytes: 0, shared: [shared] }));
      store.set("b", createBlock({ bytes: 0, shared: [shared] }));
      store.delete("a");
      store.set("c", createBlock());
      store.set("d", createBlock());
      expect(store.get("b")).toBeUndefined();
      expect(store.get("c")).toBeDefined();
      expect(store.get("d")).toBeDefined();
    });

    it("should free a shared buffer after its holder is replaced and deleted", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(2.5 * BYTES) });
      const shared = createShared();
      store.set("a", createBlock({ bytes: 0, shared: [shared] }));
      store.set("a", createBlock({ bytes: 0, shared: [shared] }));
      store.delete("a");
      store.set("b", createBlock());
      store.set("c", createBlock());
      expect(store.get("b")).toBeDefined();
    });

    it("should never evict the block it sets", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1) });
      const block = createBlock();
      store.set("a", block);
      expect(store.get("a")).toBe(block);
    });

    it("should keep a held block past the budget", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1.5 * BYTES) });
      store.set("a", createBlock({ held: true }));
      store.set("b", createBlock());
      store.set("c", createBlock());
      expect(store.get("a")).toBeDefined();
      expect(store.get("b")).toBeUndefined();
    });

    it("should keep the stamp block of a held block on its clock past the budget", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1) });
      const fill = (ch: channel.Key, clock: number): cacheBlock.Raw => {
        const block = store.raw(ch, 100);
        block.fill([createPiece(0, [1, 2], clock)], BLOCK.end);
        store.set(cacheBlock.rawKey(ch, 100), block);
        return block;
      };
      const held = store.raw(1, 100);
      held.pins++;
      fill(1, 9);
      fill(8, 8);
      const stamps = fill(9, 9);
      store.set("a", createBlock());
      expect(store.get(cacheBlock.rawKey(1, 100))).toBe(held);
      expect(store.get(cacheBlock.rawKey(9, 100))).toBe(stamps);
      expect(store.get(cacheBlock.rawKey(8, 100))).toBeUndefined();
    });

    it("should drop a data block whose stamp block it evicts", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1.5 * BYTES) });
      const data = store.raw(8, 100);
      data.fill([createPiece(0, [1, 2], 9)], BLOCK.end);
      store.set(cacheBlock.rawKey(8, 100), data);
      const stamps = store.raw(9, 100);
      stamps.fill([createStampsOf(9, 0, 2)], BLOCK.end);
      store.set(cacheBlock.rawKey(9, 100), stamps);
      store.set("a", createBlock());
      expect(store.get(cacheBlock.rawKey(8, 100))).toBe(data);
      store.set("b", createBlock());
      expect(store.get(cacheBlock.rawKey(9, 100))).toBeUndefined();
      expect(store.get(cacheBlock.rawKey(8, 100))).toBeUndefined();
    });

    it("should keep the stamp block of the block it sets", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1) });
      const stamps = store.raw(9, 100);
      stamps.fill([createStampsOf(9, 0, 2)], BLOCK.end);
      store.set(cacheBlock.rawKey(9, 100), stamps);
      const data = new cacheBlock.Raw(8, 100);
      data.fill([createPiece(0, [1, 2], 9)], BLOCK.end);
      store.set(cacheBlock.rawKey(8, 100), data);
      expect(store.get(cacheBlock.rawKey(8, 100))).toBe(data);
      expect(store.get(cacheBlock.rawKey(9, 100))).toBe(stamps);
    });

    it("should evict a block past the budget once its fetch settles", async () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1) });
      const block = store.raw(1, 100);
      const { promise: settled, resolve: settle } = Promise.withResolvers<void>();
      const fetch = store.hold(block, settled);
      store.raw(1, 101);
      expect(store.findRaw(1, 100)).toBe(block);
      settle();
      await fetch;
      expect(block.pending).toBeNull();
      expect(store.findRaw(1, 100)).toBeUndefined();
    });

    it("should make a held block it skips the most recently used", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(2.5 * BYTES) });
      const held = createBlock({ held: true });
      store.set("a", held);
      store.set("b", createBlock());
      store.set("c", createBlock());
      held.held = false;
      store.set("d", createBlock());
      expect(store.get("a")).toBe(held);
      expect(store.get("c")).toBeUndefined();
    });

    it("should count a block's new size when it is set again", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(2.5 * BYTES) });
      const grown = createBlock();
      store.set("a", grown);
      store.set("b", createBlock());
      grown.bytes = 2 * BYTES;
      store.set("a", grown);
      expect(store.get("a")).toBe(grown);
      expect(store.get("b")).toBeUndefined();
    });

    it("should free the bytes of a deleted block", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(2.5 * BYTES) });
      store.set("a", createBlock());
      store.set("b", createBlock());
      store.delete("a");
      store.set("c", createBlock());
      expect(store.get("b")).toBeDefined();
      expect(store.get("c")).toBeDefined();
    });

    it("should count a fixed overhead for a block with no samples", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1000) });
      const keys = Array.from({ length: 10 }, (_, i) => `${i}`);
      keys.forEach((key) => store.set(key, createBlock({ bytes: 0 })));
      expect(keys.filter((key) => store.get(key) != null).length).toBeLessThan(10);
    });
  });

  describe("expired", () => {
    it("should report a block fetched the stale threshold ago or earlier", () => {
      const clock = new ManualClock();
      const store = new cacheStore.Store({
        staleThreshold: TimeSpan.milliseconds(20),
        now: clock.now,
      });
      const block = createBlock({ fetchedAt: clock.now() });
      clock.advance(TimeSpan.milliseconds(19));
      expect(store.expired(block)).toBe(false);
      clock.advance(TimeSpan.milliseconds(1));
      expect(store.expired(block)).toBe(true);
    });

    it("should never expire a held block", () => {
      const clock = new ManualClock();
      const store = new cacheStore.Store({ now: clock.now });
      const block = createBlock({ fetchedAt: clock.now(), held: true });
      clock.advance(TimeSpan.hours(1));
      expect(store.expired(block)).toBe(false);
    });

    const createSignaled = (virtual = false) => {
      const clock = new ManualClock();
      const store = new cacheStore.Store({ now: clock.now, node: () => 1 });
      store.setChannel(
        new channel.Channel({
          key: 1,
          handle: "data",
          dataType: "float32",
          leaseholder: 1,
          virtual,
        }).payload,
      );
      store.setSignalKey(99);
      store.setAcked(new Set([99]));
      return { clock, store };
    };

    it("should keep only a sealed block valid while history signals stream", () => {
      const { clock, store } = createSignaled();
      const sealed = createBlock({ fetchedAt: clock.now(), sealed: true });
      const unsealed = createBlock({ fetchedAt: clock.now() });
      clock.advance(TimeSpan.hours(1));
      expect(store.expired(sealed)).toBe(false);
      expect(store.expired(unsealed)).toBe(true);
    });

    it("should expire a sealed block of a channel stored on another node", () => {
      const clock = new ManualClock();
      // History signals name only the channels stored on the node the client reaches.
      const store = new cacheStore.Store({ now: clock.now, node: () => 1 });
      store.setChannel(
        new channel.Channel({
          key: 1,
          handle: "data",
          dataType: "float32",
          leaseholder: 2,
        }).payload,
      );
      store.setSignalKey(99);
      store.setAcked(new Set([99]));
      const sealed = createBlock({ fetchedAt: clock.now(), sealed: true });
      clock.advance(TimeSpan.hours(1));
      expect(store.expired(sealed)).toBe(true);
    });

    it("should expire a sealed block of a virtual channel", () => {
      const { clock, store } = createSignaled(true);
      const sealed = createBlock({ fetchedAt: clock.now(), sealed: true });
      clock.advance(TimeSpan.hours(1));
      expect(store.expired(sealed)).toBe(true);
    });

    it("should keep a sealed block valid only to the threshold after a restart", () => {
      const { clock, store } = createSignaled();
      const sealed = createBlock({ fetchedAt: clock.now(), sealed: true });
      clock.advance(TimeSpan.minutes(1));
      store.restartSignals();
      expect(store.expired(sealed)).toBe(false);
      clock.advance(TimeSpan.hours(1));
      expect(store.expired(sealed)).toBe(true);
    });

    it("should default the stale threshold to ten minutes", () => {
      const clock = new ManualClock();
      const store = new cacheStore.Store({ now: clock.now });
      const block = createBlock({ fetchedAt: clock.now() });
      clock.advance(TimeSpan.minutes(9));
      expect(store.expired(block)).toBe(false);
      clock.advance(TimeSpan.minutes(1));
      expect(store.expired(block)).toBe(true);
    });
  });

  describe("late samples", () => {
    const { start, end } = BLOCK;

    it("should keep the newest end of the tiles read, up to now", () => {
      const store = new cacheStore.Store({ now: () => end });
      expect(store.tiledTo(1)).toEqual(TimeStamp.MIN);
      store.setTiled(1, end);
      store.setTiled(1, start);
      store.setTiled(1, end.add(TimeSpan.seconds(1)));
      expect(store.tiledTo(1)).toEqual(end);
      expect(store.tiledTo(2)).toEqual(TimeStamp.MIN);
    });

    it("should drop only the open tiles of the channel in the span", () => {
      const store = new cacheStore.Store();
      const next = new TimeRange(end, end.add(TimeSpan.minutes(1)));
      store.set("late", createBlock({ range: BLOCK }));
      store.set("sealed", createBlock({ range: BLOCK, sealed: true }));
      store.set("after", createBlock({ range: next }));
      store.set("other", createBlock({ range: BLOCK, channel: 2 }));
      const raw = store.raw(1, 100);
      store.outdate(1, new TimeRange(start, start.add(TimeSpan.seconds(1))));
      expect(store.get("late")).toBeUndefined();
      for (const key of ["sealed", "after", "other"])
        expect(store.get(key)).toBeDefined();
      expect(store.findRaw(1, 100)).toBe(raw);
    });
  });

  describe("data types", () => {
    const createFilled = (store: cacheStore.Store) => {
      const block = store.raw(1, 100);
      const f64 = new Series({
        data: new Float64Array([3, 4]),
        alignment: alignmentOf(100, 2),
        timeRange: new TimeRange(
          BLOCK.start.add(TimeSpan.seconds(2)),
          BLOCK.start.add(TimeSpan.seconds(4)),
        ),
      });
      block.fill([createPiece(0, [1, 2]), f64], BLOCK.start.add(TimeSpan.seconds(4)));
      store.set(cacheBlock.rawKey(1, 100), block);
      return block;
    };

    it("should hold the series of two data types in one block", () => {
      const store = new cacheStore.Store();
      const block = createFilled(store);
      expect(block.seriesIn(TimeRange.MAX).map((s) => s.dataType)).toEqual([
        DataType.FLOAT32,
        DataType.FLOAT64,
      ]);
    });

    it("should evict a block of two data types whole", () => {
      const store = new cacheStore.Store({ budget: Size.bytes(1.5 * BYTES) });
      const tr = new TimeRange(BLOCK.start, BLOCK.start.add(TimeSpan.seconds(4)));
      expect(createFilled(store).covers(tr)).toBe(true);
      store.set("a", createBlock());
      store.set("b", createBlock());
      expect(store.findRaw(1, 100)).toBeUndefined();
      const block = store.raw(1, 100);
      expect(block.covers(tr)).toBe(false);
      expect(block.fetched).toEqual([]);
    });

    it("should keep the open block when the stream changes its data type", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const block = store.raw(1, 100);
      store.append(block, createPiece(0, [1]));
      const f64 = new Series({
        data: new Float64Array([2]),
        alignment: alignmentOf(100, 1),
        timeRange: new TimeRange(
          BLOCK.start.add(TimeSpan.seconds(1)),
          BLOCK.start.add(TimeSpan.seconds(2)),
        ),
      });
      store.append(block, f64);
      expect(store.open(1)).toBe(block);
      expect(block.seriesIn(TimeRange.MAX).map((s) => [s.dataType, s.at(0)])).toEqual([
        [DataType.FLOAT32, 1],
        [DataType.FLOAT64, 2],
      ]);
    });
  });

  describe("clock", () => {
    const DATA = new channel.Channel({
      key: 1,
      handle: "data",
      dataType: DataType.FLOAT32,
    }).payload;

    it("should return the clock of the channel's series, once it has one", () => {
      const store = new cacheStore.Store();
      store.setChannel(DATA);
      expect(store.clock(1)).toBeUndefined();
      const block = store.raw(1, 100);
      block.fill([createPiece(0, [1, 2], 9)], BLOCK.end);
      store.set(cacheBlock.rawKey(1, 100), block);
      expect(store.clock(1)).toBe(9);
    });

    it("should return the clock of the samples the stream writes", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      store.setChannel(DATA);
      store.append(store.raw(1, 100), createPiece(0, [1], 9));
      expect(store.clock(1)).toBe(9);
    });
  });

  describe("the newest streamed series", () => {
    const createPayload = (props: { virtual?: boolean; calculated?: boolean }) =>
      new channel.Channel({
        key: 1,
        name: "data",
        dataType: DataType.FLOAT32,
        ...props,
      }).payload;

    it.each([
      ["a channel that only streams", { virtual: true }, 1],
      ["a stored channel", {}, undefined],
      ["a calculated channel", { virtual: true, calculated: true }, undefined],
    ])("should keep it only for a live channel: %s", (_, props, value) => {
      const known = new cacheStore.Store();
      known.setChannel(createPayload(props));
      known.recordStreamed(1, createPiece(0, [1]));
      expect(known.newestStreamed(1)?.at(0)).toBe(value);

      const found = new cacheStore.Store();
      found.recordStreamed(1, createPiece(0, [1]));
      found.setChannel(createPayload(props));
      expect(found.newestStreamed(1)?.at(0)).toBe(value);
    });

    it("should keep the newest one when an older one comes last", () => {
      const store = new cacheStore.Store();
      store.recordStreamed(1, createPiece(10, [2]));
      store.recordStreamed(1, createPiece(0, [1]));
      expect(store.newestStreamed(1)?.at(0)).toBe(2);
    });
  });

  describe("raw", () => {
    it("should cache an empty raw block on first access", () => {
      const store = new cacheStore.Store();
      const block = store.raw(1, 100);
      expect(block.range).toEqual(BLOCK);
      expect(block.fetched).toEqual([]);
      expect(store.get(cacheBlock.rawKey(1, 100))).toBe(block);
      expect(store.raw(1, 100)).toBe(block);
    });

    it("should throw when the block under a raw key is not a raw block", () => {
      const store = new cacheStore.Store();
      store.set(cacheBlock.rawKey(1, 100), createBlock());
      expect(() => store.raw(1, 100)).toThrow(UnexpectedError);
      expect(() => store.raw(1, 100)).toThrow("block 1/raw/100 is not a raw block");
    });

    it("should return an expired block without its fetched samples", () => {
      const clock = new ManualClock();
      const store = new cacheStore.Store({
        staleThreshold: TimeSpan.milliseconds(20),
        now: clock.now,
      });
      const block = store.raw(1, 100);
      block.fill(
        [new Series({ data: new Float32Array([1]), timeRange: BLOCK })],
        BLOCK.end,
      );
      expect(store.raw(1, 100).fetched).toHaveLength(1);
      clock.advance(TimeSpan.milliseconds(20));
      expect(store.raw(1, 100)).toBe(block);
      expect(block.fetched).toEqual([]);
      expect(block.coveredEnd).toEqual(BLOCK.start);
    });

    it("should keep the stamps of a stale clock block that the stream adds to", () => {
      const clock = new ManualClock();
      const store = new cacheStore.Store({
        staleThreshold: TimeSpan.milliseconds(20),
        now: clock.now,
      });
      store.raw(9, 100).fill([createStampsOf(9, 0, 2)], BLOCK.end);
      clock.advance(TimeSpan.milliseconds(20));
      store.addStamps(9, createStampsOf(9, 5, 1));
      const stamps = store.findRaw(9, 100)?.stampsOf(createPiece(0, [1, 2], 9));
      expect(Array.from(stamps ?? [])).toEqual(
        [0, 1].map((s) => BLOCK.start.add(TimeSpan.seconds(s)).valueOf()),
      );
    });

    it("should keep the fetched samples of a pinned block past the stale threshold", () => {
      const clock = new ManualClock();
      const store = new cacheStore.Store({
        staleThreshold: TimeSpan.milliseconds(20),
        now: clock.now,
      });
      const series = new Series({ data: new Float32Array([1]), timeRange: BLOCK });
      store.raw(1, 100).fill([series], BLOCK.end);
      store.raw(1, 100).pins++;
      clock.advance(TimeSpan.milliseconds(20));
      expect(store.raw(1, 100).fetched).toEqual([series]);
      store.raw(1, 100).pins--;
      expect(store.raw(1, 100).fetched).toEqual([]);
    });
  });

  describe("append", () => {
    it("should start a new series at a piece of another number", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const block = store.raw(1, 100);
      store.append(block, createPiece(0, [1, 2]));
      const { timeRange } = createPiece(2, [3]);
      store.append(
        block,
        new Series({
          data: new Float32Array([3]),
          alignment: alignmentOf(101, 0),
          timeRange,
        }),
      );
      expect(block.fetched.map((s) => Array.from(s))).toEqual([[1, 2]]);
      expect(Array.from(block.buffer?.leadingBuffer ?? [])).toEqual([3]);
      expect(block.buffer?.leadingBuffer?.alignment).toBe(alignmentOf(101, 0));
    });

    it("should keep pieces of one number in one series", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const block = store.raw(1, 100);
      store.append(block, createPiece(0, [1, 2]));
      store.append(block, createPiece(2, [3]));
      expect(block.fetched).toHaveLength(0);
      expect(Array.from(block.buffer?.leadingBuffer ?? [])).toEqual([1, 2, 3]);
    });

    it("should join the block and cover it to the end of the piece", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const block = store.raw(1, 100);
      store.append(block, createPiece(0, [1, 2]));
      store.append(block, createPiece(2, [3]));
      expect(store.open(1)).toBe(block);
      expect(block.joined).toBe(true);
      expect(block.coveredEnd).toEqual(BLOCK.start.add(TimeSpan.seconds(3)));
      expect(block.sealed).toBe(true);
      expect(Array.from(block.buffer?.leadingBuffer ?? [])).toEqual([1, 2, 3]);
    });

    it("should seal the open block complete when a piece goes past it", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const first = store.raw(1, 100);
      store.append(first, createPiece(0, [1, 2]));
      const next = store.raw(1, 101);
      store.append(
        next,
        new Series({
          ...createPiece(0, [3]),
          alignment: alignmentOf(101, 0),
        }),
      );
      expect(store.open(1)).toBe(next);
      expect(first.joined).toBe(false);
      expect(first.coveredEnd).toEqual(BLOCK.end);
      expect(Array.from(first.fetched[0])).toEqual([1, 2]);
    });

    describe("a channel on another clock", () => {
      // Appends a piece of channel 2 on the clock of channel 1 to raw block 100, then
      // one to block 101, which seals block 100.
      const sealPast = (store: cacheStore.Store): cacheBlock.Raw => {
        const first = store.raw(2, 100);
        store.append(first, createPiece(0, [1, 2], 1));
        store.append(store.raw(2, 101), createPiece(0, [3], 1, 101));
        return first;
      };

      it("should seal the block complete once the stream moves past it", () => {
        const store = new cacheStore.Store({ dynamicBufferSize: 100 });
        const first = sealPast(store);
        expect(first.coveredEnd).toEqual(BLOCK.end);
        expect(first.fetched.map((s) => s.clock)).toEqual([1]);
      });
    });

    describe("runs", () => {
      // Returns a piece at the block offset, stamped with the seconds from the start of
      // raw block 100.
      const createAt = (offset: number, seconds: number, values: number[]): Series =>
        new Series({
          data: new Float32Array(values),
          alignment: alignmentOf(100, offset),
          timeRange: new TimeRange(
            BLOCK.start.add(TimeSpan.seconds(seconds)),
            BLOCK.start.add(TimeSpan.seconds(seconds + values.length)),
          ),
        });

      it("should keep a new run apart from the series before it", () => {
        const store = new cacheStore.Store({ dynamicBufferSize: 100 });
        const block = store.raw(1, 100);
        store.append(block, createAt(0, 0, [1, 2]));
        const moved = store.epoch(1);
        store.append(block, createAt(2, 10, [3]), true);
        expect(store.epoch(1)).toBeGreaterThan(moved);
        expect(block.fetched[0].timeRange).toEqual(
          BLOCK.start.range(BLOCK.start.add(TimeSpan.seconds(2))),
        );
        expect(block.buffer?.leadingBuffer?.timeRange.start).toEqual(
          BLOCK.start.add(TimeSpan.seconds(10)),
        );
        expect(block.buffer?.leadingBuffer?.alignment).toBe(alignmentOf(100, 2));
      });

      it("should hold a small buffer for a run of one sample", () => {
        const store = new cacheStore.Store({ dynamicBufferSize: TimeSpan.seconds(60) });
        const block = store.raw(1, 100);
        Array.from({ length: 10 }, (_, i) => i).forEach((i) =>
          store.append(block, createAt(i, i, [i]), true),
        );
        expect(block.bytes).toBe(10 * 100 * DataType.FLOAT32.density.valueOf());
      });

      it("should keep a streamed piece's start past a read's series", () => {
        const store = new cacheStore.Store({ dynamicBufferSize: 100 });
        const block = store.raw(1, 100);
        block.fill([createAt(0, 0, [1, 2])], BLOCK.start.add(TimeSpan.seconds(2)));
        store.append(block, createAt(2, 3, [3]));
        expect(block.buffer?.leadingBuffer?.timeRange.start).toEqual(
          BLOCK.start.add(TimeSpan.seconds(3)),
        );
        expect(block.fetched[0].timeRange.end).toEqual(
          BLOCK.start.add(TimeSpan.seconds(2)),
        );
      });

      it("should keep a new run's start past a read's series", () => {
        const store = new cacheStore.Store({ dynamicBufferSize: 100 });
        const block = store.raw(1, 100);
        block.fill([createAt(0, 0, [1, 2])], BLOCK.start.add(TimeSpan.seconds(2)));
        store.append(block, createAt(2, 3, [3]), true);
        expect(block.buffer?.leadingBuffer?.timeRange.start).toEqual(
          BLOCK.start.add(TimeSpan.seconds(3)),
        );
      });

      it("should keep each series' span to its own stamps across a pause at a block edge", () => {
        const store = new cacheStore.Store({ dynamicBufferSize: 100 });
        const first = store.raw(1, 100);
        store.append(first, createPiece(0, [1, 2]));
        // The channel pauses across the edge, and its alignments go on in one number.
        const next = store.raw(1, 101);
        const start = next.range.start.add(TimeSpan.seconds(5));
        store.append(
          next,
          new Series({
            data: new Float32Array([3]),
            alignment: alignmentOf(100, 2),
            timeRange: start.range(start.add(TimeSpan.seconds(1))),
          }),
        );
        expect(first.fetched[0].timeRange.end).toEqual(
          BLOCK.start.add(TimeSpan.seconds(2)),
        );
        expect(next.buffer?.leadingBuffer?.timeRange.start).toEqual(start);
        expect(next.buffer?.leadingBuffer?.alignment).toBe(alignmentOf(100, 2));
      });

      it("should keep a new run apart across a block edge", () => {
        const store = new cacheStore.Store({ dynamicBufferSize: 100 });
        const first = store.raw(1, 100);
        store.append(first, createPiece(0, [1, 2]));
        const next = store.raw(1, 101);
        const start = next.range.start.add(TimeSpan.seconds(1));
        store.append(
          next,
          new Series({
            data: new Float32Array([3]),
            alignment: alignmentOf(101, 0),
            timeRange: start.range(start.add(TimeSpan.seconds(1))),
          }),
          true,
        );
        expect(first.fetched[0].timeRange.end).toEqual(
          BLOCK.start.add(TimeSpan.seconds(2)),
        );
        expect(next.buffer?.leadingBuffer?.timeRange.start).toEqual(start);
      });
    });

    it("should move the epoch when a block's series change, not when they grow", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const block = store.raw(1, 100);
      const opened = store.epoch(1);
      store.append(block, createPiece(0, [1, 2]));
      const grown = store.epoch(1);
      expect(grown).toBeGreaterThan(opened);
      store.append(block, createPiece(2, [3]));
      expect(store.epoch(1)).toBe(grown);
      store.flush(1);
      expect(store.epoch(1)).toBeGreaterThan(grown);
      expect(store.epoch(2)).toBe(0);
    });

    it("should seal the open block incomplete on a flush", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const block = store.raw(1, 100);
      store.append(block, createPiece(0, [1, 2]));
      store.flush(1);
      expect(store.open(1)).toBeNull();
      expect(block.joined).toBe(false);
      expect(block.coveredEnd).toEqual(BLOCK.start.add(TimeSpan.seconds(2)));
      expect(block.fetched.flatMap((s) => Array.from(s))).toEqual([1, 2]);
    });

    it("should do nothing on a flush of a channel with no open block", () => {
      const store = new cacheStore.Store();
      store.flush(1);
      expect(store.open(1)).toBeNull();
    });

    it("should never evict an open block", () => {
      const store = new cacheStore.Store({
        budget: Size.bytes(1),
        dynamicBufferSize: 100,
      });
      store.append(store.raw(1, 100), createPiece(0, [1]));
      store.set("a", createBlock());
      store.set("b", createBlock());
      expect(store.get(cacheBlock.rawKey(1, 100))).toBeDefined();
      expect(store.get("a")).toBeUndefined();
    });
  });

  it("should seal a passed data block as complete when its clock's stamps cover part of its tile", () => {
    const now = (): TimeStamp => BLOCK.end.add(TimeSpan.minutes(10));
    const [index, data] = [1, 2];
    const store = new cacheStore.Store({ now });
    // The stamps end short of the tile's end.
    const stamps = new cacheBlock.Raw(index, 100, now);
    const covered = BLOCK.start.add(TimeSpan.seconds(30));
    stamps.fill([createStampsOf(index, 10, 10)], covered, [index]);
    store.set(cacheBlock.rawKey(index, 100), stamps);
    // The channel streams a sample into tile 100, then moves on to tile 101. That seals
    // tile 100 as passed.
    const first = store.raw(data, 100);
    store.append(first, createPiece(10, [1], index), true);
    store.append(store.raw(data, 101), createPiece(10, [2], index, 101), true);
    expect(first.joined).toBe(false);
    // Each sample keeps its Core alignment, so the seal needs no stamp of the clock.
    expect(first.covers(first.range)).toBe(true);
    expect(first.fetchedOf(index).map((s) => s.alignment)).toEqual([
      alignmentOf(100, 10),
    ]);
    // A read fetches the rest of the stamps.
    expect(stamps.covers(stamps.range)).toBe(false);
  });

  it("should keep one clock's series when the floor of another clock passes", () => {
    const now = (): TimeStamp => BLOCK.end.add(TimeSpan.minutes(10));
    const [old, current, data] = [1, 2, 3];
    const store = new cacheStore.Store({ liveSamples: 8, now });
    // The channel's block holds a sample on the clock it had before, and knows the
    // clock it has now.
    const block = new cacheBlock.Raw(data, 100, now);
    const covered = BLOCK.start.add(TimeSpan.seconds(5));
    block.fill([createPiece(1, [1], old)], covered, [old, current]);
    store.set(cacheBlock.rawKey(data, 100), block);
    // The current clock streams one sample per run until its floor moves twice.
    const stamps = store.raw(current, 100);
    for (let i = 0; i < 16; i++)
      store.append(stamps, createStampsOf(current, 10 + i, 1), true);
    expect(store.floor(current)?.kept).toBeDefined();
    expect(block.fetchedOf(old).flatMap((s) => Array.from(s))).toEqual([1]);
  });

  describe("calculations", () => {
    // The index of the calculation's primary input, which clocks the calculation.
    const index = new channel.Channel({
      key: channel.MIN_KEY + 1,
      handle: "time",
      dataType: DataType.TIMESTAMP,
    }).payload;
    const calc = new channel.Channel({
      key: channel.MIN_KEY + 2,
      handle: "calc",
      dataType: DataType.FLOAT32,
      virtual: true,
      calculated: true,
    }).payload;

    // Returns a piece of the channel at the block offset of raw block tile, with a
    // sample at each stamp: the stamps for the index, and values for the calculation.
    const createAt = (
      key: channel.Key,
      tile: number,
      offset: number,
      stamps: TimeStamp[],
      values: number[],
    ): Series =>
      new Series({
        data:
          key === index.key
            ? new BigInt64Array(stamps.map((s) => s.valueOf()))
            : new Float32Array(values),
        dataType: key === index.key ? DataType.TIMESTAMP : DataType.FLOAT32,
        alignment: alignmentOf(tile, offset),
        timeRange: new TimeRange(
          stamps[0],
          stamps.at(-1)!.add(TimeSpan.nanoseconds(1)),
        ),
        clock: index.key,
      });

    // Returns the stamps of seconds from the start of raw block tile.
    const secondsOf = (tile: number, seconds: number[]): TimeStamp[] => {
      const { start } = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile });
      return seconds.map((s) => start.add(TimeSpan.seconds(s)));
    };

    // Streams a sample at each of seconds into raw block tile of each of keys, from the
    // block offset.
    const stream = (
      store: cacheStore.Store,
      tile: number,
      offset: number,
      seconds: number[],
      keys: channel.Key[] = [index.key, calc.key],
    ): void =>
      keys.forEach((k) =>
        store.append(
          store.raw(k, tile),
          createAt(k, tile, offset, secondsOf(tile, seconds), seconds),
        ),
      );

    const createStore = (props: cacheStore.Props = {}): cacheStore.Store => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100, ...props });
      store.setChannel(index);
      store.setChannel(calc);
      return store;
    };

    const held = (store: cacheStore.Store, key: channel.Key): number =>
      math.sum(store.raw(key, 100).fetched.map((s) => s.length));

    // Fills raw block 100 of each key with the history of one sample at each of
    // seconds, as a read does.
    const refill = (store: cacheStore.Store, seconds: number[]): void =>
      [index.key, calc.key].forEach((k) => {
        const block = store.raw(k, 100);
        block.fill([createAt(k, 100, 0, secondsOf(100, seconds), seconds)], BLOCK.end);
        store.set(cacheBlock.rawKey(k, 100), block);
      });

    it("should key a calculation by the clock of its series", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      store.setChannel(calc);
      store.setChannel(index);
      stream(store, 100, 0, [1, 2]);
      stream(store, 101, 0, [1]);
      store.yieldToHistory(calc.key, 100);
      for (const key of [index.key, calc.key]) expect(held(store, key)).toBe(0);
    });

    it("should keep a calculation's blocks that the stream left until they yield", () => {
      const store = createStore();
      stream(store, 100, 0, [1, 2]);
      stream(store, 101, 0, [1]);
      for (const key of [index.key, calc.key]) {
        expect(store.raw(key, 100).covers(BLOCK)).toBe(true);
        expect(held(store, key)).toBe(2);
      }
    });

    it("should give both blocks of a calculation to history when one yields", () => {
      const store = createStore();
      stream(store, 100, 0, [1, 2]);
      stream(store, 101, 0, [1]);
      store.yieldToHistory(calc.key, 100);
      for (const key of [index.key, calc.key]) {
        const block = store.raw(key, 100);
        expect(block.covers(BLOCK)).toBe(false);
        expect(block.coveredEnd).toEqual(BLOCK.start);
        expect(held(store, key)).toBe(0);
        expect(store.raw(key, 101).joined).toBe(true);
      }
    });

    it("should keep the block of a stored channel on the clock of a calculation", () => {
      const store = createStore();
      const data = new channel.Channel({
        key: channel.MIN_KEY + 900,
        handle: "data",
        dataType: DataType.FLOAT32,
      });
      store.setChannel(data);
      const keys = [index.key, calc.key, data.key];
      stream(store, 100, 0, [1, 2], keys);
      stream(store, 101, 0, [1], keys);
      store.yieldToHistory(calc.key, 100);
      expect(held(store, calc.key)).toBe(0);
      expect(held(store, data.key)).toBe(2);
      expect(store.raw(data.key, 100).covers(BLOCK)).toBe(true);
    });

    it("should keep a calculation's left blocks until the commit point passes them", () => {
      const clock = new ManualClock(BLOCK.end.add(TimeSpan.seconds(5)));
      const store = createStore({ now: clock.now });
      stream(store, 100, 0, [1, 2]);
      stream(store, 101, 0, [0.25]);
      store.yieldToHistory(calc.key, 100);
      for (const key of [index.key, calc.key]) expect(held(store, key)).toBe(2);
      clock.advance(store.commitMargin(calc.key));
      store.yieldToHistory(calc.key, 100);
      for (const key of [index.key, calc.key]) expect(held(store, key)).toBe(0);
    });

    it("should give back a calculation's block whose stamps it does not hold", () => {
      const store = createStore({ now: () => BLOCK.end });
      const block = store.raw(calc.key, 100);
      block.fill(
        [createAt(calc.key, 100, 0, secondsOf(100, [1, 63]), [1, 63])],
        BLOCK.end,
      );
      store.set(cacheBlock.rawKey(calc.key, 100), block);
      store.settle(calc.key);
      expect(store.raw(calc.key, 100).coveredEnd).toEqual(BLOCK.start);
      expect(held(store, calc.key)).toBe(0);
    });

    it("should give only a calculated channel the long commit margin", () => {
      const store = createStore();
      const data = new channel.Channel({
        key: channel.MIN_KEY + 900,
        handle: "data",
        dataType: DataType.FLOAT32,
      });
      store.setChannel(data);
      for (const key of [index.key, data.key])
        expect(store.commitMargin(key)).toEqual(TimeSpan.seconds(1));
      // The last key is the clock of a calculation.
      for (const key of [calc.key, calc.key - channel.MIN_KEY])
        expect(store.commitMargin(key)).toEqual(TimeSpan.seconds(5.5));
    });

    it("should give a calculation's blocks to history after the stream stops", () => {
      const store = createStore();
      stream(store, 100, 0, [1, 2]);
      store.flush(index.key);
      store.flush(calc.key);
      store.yieldToHistory(index.key, 100);
      for (const key of [index.key, calc.key]) {
        expect(store.raw(key, 100).coveredEnd).toEqual(BLOCK.start);
        expect(held(store, key)).toBe(0);
      }
    });

    it("should keep both blocks while the stream still writes one of them", () => {
      const store = createStore();
      stream(store, 100, 0, [1, 2]);
      stream(store, 101, 0, [1], [index.key]);
      store.yieldToHistory(index.key, 100);
      expect(store.raw(calc.key, 100).joined).toBe(true);
      expect(held(store, index.key)).toBe(2);
    });

    it("should keep the streamed samples of a calculation with no history", () => {
      const store = createStore();
      store.setHistoryless(index.key, true);
      store.setHistoryless(calc.key, true);
      stream(store, 100, 0, [1, 2]);
      stream(store, 101, 0, [1]);
      store.yieldToHistory(calc.key, 100);
      for (const key of [index.key, calc.key]) {
        expect(store.raw(key, 100).coveredEnd).toEqual(BLOCK.end);
        expect(held(store, key)).toBe(2);
      }
    });

    describe("beside a calculation with no history", () => {
      const historyless = new channel.Channel({
        key: calc.key + 50,
        handle: "historyless",
        dataType: DataType.FLOAT32,
        virtual: true,
        calculated: true,
      });
      const keys = [index.key, calc.key, historyless.key];

      const createBeside = (): cacheStore.Store => {
        const store = createStore();
        store.setChannel(historyless);
        store.setHistoryless(historyless.key, true);
        stream(store, 100, 0, [1, 2], keys);
        return store;
      };

      it("should give only the blocks that have a history to it", () => {
        const store = createBeside();
        stream(store, 101, 0, [1], keys);
        store.yieldToHistory(calc.key, 100);
        for (const key of [index.key, calc.key]) expect(held(store, key)).toBe(0);
        expect(held(store, historyless.key)).toBe(2);
        expect(store.raw(historyless.key, 100).coveredEnd).toEqual(BLOCK.end);
      });

      it("should keep the stamps of the samples that stay", () => {
        const store = createBeside();
        stream(store, 101, 0, [1], keys);
        store.yieldToHistory(calc.key, 100);
        const [samples] = store.raw(historyless.key, 100).fetched;
        const stamps = store.raw(index.key, 100).stampsOf(samples);
        expect(Array.from(stamps!)).toEqual(
          secondsOf(100, [1, 2]).map((t) => t.valueOf()),
        );
      });

      it("should keep each block while the stream still writes one of them", () => {
        const store = createBeside();
        stream(store, 101, 0, [1], [index.key, calc.key]);
        store.yieldToHistory(calc.key, 100);
        expect(store.raw(historyless.key, 100).joined).toBe(true);
        for (const key of [index.key, calc.key]) expect(held(store, key)).toBe(2);
      });
    });

    it("should keep the stamps of a calculation with no history on its own clock", () => {
      const store = createStore();
      const clock = calc.key - channel.MIN_KEY;
      store.setHistoryless(calc.key, true);
      const own = (key: channel.Key, tile: number, seconds: number[]): void => {
        const stamps = secondsOf(tile, seconds);
        const series = new Series({
          data:
            key === clock
              ? new BigInt64Array(stamps.map((s) => s.valueOf()))
              : new Float32Array(seconds),
          dataType: key === clock ? DataType.TIMESTAMP : DataType.FLOAT32,
          alignment: alignmentOf(tile, 0),
          timeRange: new TimeRange(
            stamps[0],
            stamps.at(-1)!.add(TimeSpan.nanoseconds(1)),
          ),
          clock,
        });
        store.append(store.raw(key, tile), series);
      };
      for (const key of [clock, calc.key]) own(key, 100, [1, 2]);
      for (const key of [clock, calc.key]) own(key, 101, [1]);
      store.yieldToHistory(calc.key, 100);
      for (const key of [clock, calc.key]) expect(held(store, key)).toBe(2);
    });

    it("should keep the history that replaced a calculation's blocks", () => {
      const store = createStore();
      stream(store, 100, 0, [1, 2]);
      stream(store, 101, 0, [1]);
      store.yieldToHistory(calc.key, 100);
      refill(store, [1, 1.5, 2]);
      store.yieldToHistory(calc.key, 100);
      for (const key of [index.key, calc.key]) {
        expect(store.raw(key, 100).coveredEnd).toEqual(BLOCK.end);
        expect(held(store, key)).toBe(3);
      }
    });
  });

  describe("live samples", () => {
    const index = new channel.Channel({
      key: 1,
      handle: "time",
      dataType: DataType.TIMESTAMP,
    }).payload;
    const data = new channel.Channel({
      key: 2,
      handle: "data",
      dataType: DataType.FLOAT32,
    }).payload;

    // Streams the count samples into raw block 100 of the channels with the keys, in
    // pieces of four samples one millisecond apart.
    const stream = (
      store: cacheStore.Store,
      count: number,
      keys: channel.Key[] = [index.key, data.key],
    ): void => {
      for (let offset = 0; offset < count; offset += 4) {
        const start = BLOCK.start.add(TimeSpan.milliseconds(offset));
        const piece = new Series({
          clock: index.key,
          data: new Float32Array(4),
          alignment: alignmentOf(100, offset),
          timeRange: start.range(start.add(TimeSpan.milliseconds(4))),
        });
        for (const key of keys) store.append(store.raw(key, 100), piece);
      }
    };

    const held = (store: cacheStore.Store, key: channel.Key): number =>
      math.sum(
        store
          .raw(key, 100)
          .seriesIn(TimeRange.MAX)
          .map((s) => s.length),
      );

    const createStore = (
      now: TimeStamp,
      channels: channel.Payload[] = [index, data],
    ): cacheStore.Store => {
      const store = new cacheStore.Store({
        liveSamples: 64,
        dynamicBufferSize: 8,
        now: () => now,
      });
      for (const ch of channels) store.setChannel(ch);
      return store;
    };

    it("should keep the held samples of a streamed index and its data bounded", () => {
      const store = createStore(BLOCK.end);
      stream(store, 10_000);
      expect(held(store, index.key)).toBeLessThanOrEqual(64);
      expect(held(store, data.key)).toBeLessThanOrEqual(64);
      expect(store.floor(index.key)).toBeDefined();
    });

    it("should start the samples of the index and its data at one floor", () => {
      const store = createStore(BLOCK.end);
      stream(store, 10_000);
      const floor = store.floor(index.key);
      expect(floor?.kept).toBeDefined();
      for (const key of [index.key, data.key]) {
        const block = store.raw(key, 100);
        expect(block.coveredStart).toEqual(floor?.kept);
        const starts = block.seriesIn(TimeRange.MAX).map((s) => s.timeRange.start);
        expect(starts[0]).toEqual(floor?.kept);
        expect(starts).toContainEqual(floor?.start);
      }
    });

    it("should apply the floor to a data channel read after the index trims", () => {
      const store = createStore(BLOCK.end, [index]);
      stream(store, 10_000, [index.key]);
      const floor = store.floor(index.key);
      store.setChannel(data);
      const block = store.raw(data.key, 100);
      const end = BLOCK.start.add(TimeSpan.milliseconds(10_000));
      block.fill(
        [
          new Series({
            clock: index.key,
            data: new Float32Array(10_000),
            alignment: alignmentOf(100, 0),
            timeRange: BLOCK.start.range(end),
          }),
        ],
        end,
        [index.key],
      );
      store.set(cacheBlock.rawKey(data.key, 100), block);
      const starts = block.seriesIn(TimeRange.MAX).map((s) => s.timeRange.start);
      expect(starts[0]).toEqual(floor?.kept);
      expect(starts).toContainEqual(floor?.start);
      expect(held(store, data.key)).toBeLessThanOrEqual(64);
    });

    it("should apply the floor of a clock to the series of that clock only", () => {
      const store = createStore(BLOCK.end, [index]);
      stream(store, 10_000, [index.key]);
      const floor = store.floor(index.key);
      store.setChannel(data);
      const block = store.raw(data.key, 100);
      const end = BLOCK.start.add(TimeSpan.milliseconds(10_000));
      const other = new Series({
        clock: 9,
        data: new Float32Array(10_000),
        alignment: alignmentOf(100, 0),
        timeRange: BLOCK.start.range(end),
      });
      block.fill(
        [
          new Series({
            clock: index.key,
            data: new Float32Array(10_000),
            alignment: alignmentOf(100, 0),
            timeRange: BLOCK.start.range(end),
          }),
          other,
        ],
        end,
        [index.key, 9],
      );
      store.set(cacheBlock.rawKey(data.key, 100), block);
      expect(block.fetchedOf(index.key)[0].timeRange.start).toEqual(floor?.kept);
      expect(block.fetchedOf(9)).toEqual([other]);
    });

    it("should not cover a span before the samples it keeps", () => {
      const store = createStore(BLOCK.end);
      stream(store, 10_000);
      const block = store.raw(data.key, 100);
      expect(block.covers(new TimeRange(block.coveredStart, TimeStamp.MAX))).toBe(true);
      expect(block.covers(BLOCK)).toBe(false);
    });

    it("should keep the stamps that the stream adds to a clock's block from its floor", () => {
      const store = createStore(BLOCK.end);
      let first: Series | undefined;
      for (let offset = 0; offset < 10_000; offset += 4) {
        const start = BLOCK.start.add(TimeSpan.milliseconds(offset));
        const range = start.range(start.add(TimeSpan.milliseconds(4)));
        const alignment = alignmentOf(100, offset);
        const piece = new Series({
          clock: index.key,
          data: new Float32Array(4),
          alignment,
          timeRange: range,
        });
        first ??= piece;
        store.append(store.raw(data.key, 100), piece);
        store.addStamps(
          index.key,
          new Series({
            data: new BigInt64Array(4).map((_, i) =>
              start.add(TimeSpan.milliseconds(i)).valueOf(),
            ),
            dataType: DataType.TIMESTAMP,
            alignment,
            timeRange: range,
            clock: index.key,
          }),
        );
      }
      const stamps = store.raw(index.key, 100);
      expect(stamps.stampsOf(first!)).toBeUndefined();
      expect(stamps.bytes).toBeLessThanOrEqual(64 * 8);
    });

    // backfill appends count index samples at the next alignment after the stream,
    // stamped from the start of the block, earlier than the floor.
    const backfill = (store: cacheStore.Store, count: number): void => {
      const start = BLOCK.start.add(TimeSpan.milliseconds(1));
      const piece = new Series({
        clock: index.key,
        data: new Float32Array(count),
        alignment: alignmentOf(100, 10_000),
        timeRange: start.range(start.add(TimeSpan.milliseconds(count))),
      });
      store.append(store.raw(index.key, 100), piece, true);
    };

    it("should not move the floor back in time for backfilled samples", () => {
      const store = createStore(BLOCK.end);
      stream(store, 10_000);
      const floor = store.floor(index.key);
      backfill(store, 40);
      expect(store.floor(index.key)).toEqual(floor);
    });

    it("should move the floor forward for samples that come after a backfill", () => {
      const store = createStore(BLOCK.end);
      stream(store, 10_000);
      const floor = store.floor(index.key);
      backfill(store, 40);
      for (let offset = 0; offset < 400; offset += 4) {
        const start = BLOCK.start.add(TimeSpan.milliseconds(10_000 + offset));
        store.append(
          store.raw(index.key, 100),
          new Series({
            clock: index.key,
            data: new Float32Array(4),
            alignment: alignmentOf(100, 10_040 + offset),
            timeRange: start.range(start.add(TimeSpan.milliseconds(4))),
          }),
          offset === 0,
        );
      }
      expect(store.floor(index.key)?.start.after(floor?.start ?? TimeStamp.MAX)).toBe(
        true,
      );
    });

    it("should move the floor forward for a stream after a write in a newer number", () => {
      const store = createStore(BLOCK.end);
      stream(store, 10_000);
      const floor = store.floor(index.key);
      const at = BLOCK.start.add(TimeSpan.milliseconds(1));
      store.append(
        store.raw(index.key, 100),
        new Series({
          clock: index.key,
          data: new Float32Array(4),
          alignment: alignmentOf(101, 0),
          timeRange: at.range(at.add(TimeSpan.milliseconds(4))),
        }),
        true,
      );
      for (let offset = 0; offset < 400; offset += 4) {
        const start = BLOCK.start.add(TimeSpan.milliseconds(10_000 + offset));
        store.append(
          store.raw(index.key, 100),
          new Series({
            clock: index.key,
            data: new Float32Array(4),
            alignment: alignmentOf(100, 10_000 + offset),
            timeRange: start.range(start.add(TimeSpan.milliseconds(4))),
          }),
          offset === 0,
        );
      }
      expect(store.floor(index.key)?.start.after(floor?.start ?? TimeStamp.MAX)).toBe(
        true,
      );
    });

    describe("missed", () => {
      // Streams the count index samples into raw block 100, one millisecond apart, and
      // the same count of data samples when data is set. Closes the blocks of the keys
      // in closed.
      const streamTimes = (
        store: cacheStore.Store,
        count: number,
        { data: withData = false, closed = [index.key, data.key] } = {},
      ): void => {
        for (let offset = 0; offset < count; offset += 4) {
          const start = BLOCK.start.add(TimeSpan.milliseconds(offset));
          const times = Array.from({ length: 4 }, (_, i) =>
            start.add(TimeSpan.milliseconds(i)).valueOf(),
          );
          const alignment = alignmentOf(100, offset);
          const timeRange = start.range(start.add(TimeSpan.milliseconds(4)));
          store.append(
            store.raw(index.key, 100),
            new Series({
              clock: index.key,
              data: new BigInt64Array(times),
              dataType: DataType.TIMESTAMP,
              alignment,
              timeRange,
            }),
          );
          if (withData)
            store.append(
              store.raw(data.key, 100),
              new Series({
                data: new Float32Array(4),
                alignment,
                timeRange,
                clock: index.key,
              }),
            );
        }
        closed.forEach((key) => store.flush(key));
      };

      const msAt = (ms: number): TimeStamp =>
        BLOCK.start.add(TimeSpan.milliseconds(ms));

      it("should keep the floor and the samples between it and the span", () => {
        const store = createStore(BLOCK.end);
        streamTimes(store, 10_000);
        const floor = store.floor(index.key);
        expect(floor?.kept).toBeDefined();
        store.invalidate(index.key, new TimeRange(msAt(9_990), msAt(9_995)), true);
        expect(store.floor(index.key)).toEqual(floor);
        const block = store.raw(index.key, 100);
        expect(block.coveredStart).toEqual(floor?.kept);
        expect(block.coveredEnd).toEqual(msAt(9_990));
        const series = block.seriesIn(TimeRange.MAX);
        expect(series[0].timeRange.start).toEqual(floor?.kept);
        const last = series[series.length - 1];
        expect(last.alignmentBounds.upper).toBe(alignmentOf(100, 9_990));
        expect(BigInt(last.data[last.length - 1])).toBe(msAt(9_989).valueOf());
      });

      it("should drop the block when the span starts before the floor", () => {
        const store = createStore(BLOCK.end);
        streamTimes(store, 10_000);
        const kept = store.floor(index.key)?.kept ?? TimeStamp.MAX;
        store.invalidate(index.key, new TimeRange(kept, msAt(10_000)), true);
        const block = store.raw(index.key, 100);
        expect(block.fetched).toEqual([]);
        expect(block.coveredEnd).toEqual(BLOCK.start);
      });

      it("should drop the block when the span starts before the floor's start", () => {
        const store = createStore(BLOCK.end);
        streamTimes(store, 10_000);
        const floor = store.floor(index.key);
        const kept = floor?.kept ?? TimeStamp.MAX;
        const start = floor?.start ?? TimeStamp.MIN;
        expect(kept.before(start.sub(1))).toBe(true);
        store.invalidate(index.key, new TimeRange(start.sub(1), msAt(10_000)), true);
        expect(store.raw(index.key, 100).coveredEnd).toEqual(BLOCK.start);
      });

      it("should cut a data block by the index samples of the open index", () => {
        const store = new cacheStore.Store({
          dynamicBufferSize: 8,
          now: () => BLOCK.end,
        });
        store.setChannel(index);
        store.setChannel(data);
        streamTimes(store, 1000, { data: true, closed: [data.key] });
        expect(store.open(index.key)).not.toBeNull();
        store.invalidate(data.key, new TimeRange(msAt(500), msAt(600)), true);
        const block = store.raw(data.key, 100);
        expect(block.coveredEnd).toEqual(msAt(500));
        const series = block.seriesIn(TimeRange.MAX);
        expect(series[series.length - 1].alignmentBounds.upper).toBe(
          alignmentOf(100, 500),
        );
      });

      it("should cut each clock of a data block at its own stamps", () => {
        const store = new cacheStore.Store({ now: () => BLOCK.end });
        const end = msAt(1000);
        // Fills the clock's stamp block with count stamps, step milliseconds apart, and
        // returns as many data samples on the clock.
        const createOn = (clock: number, count: number, step: number): Series => {
          const stamps = Array.from({ length: count }, (_, i) => msAt(i * step));
          store.raw(clock, 100).fill(
            [
              new Series({
                clock,
                data: new BigInt64Array(stamps.map((t) => t.valueOf())),
                dataType: DataType.TIMESTAMP,
                alignment: alignmentOf(100, 0),
                timeRange: BLOCK.start.range(end),
              }),
            ],
            end,
          );
          return new Series({
            clock,
            data: new Float32Array(count),
            alignment: alignmentOf(100, 0),
            timeRange: BLOCK.start.range(end),
          });
        };
        const block = store.raw(data.key, 100);
        block.fill([createOn(index.key, 1000, 1), createOn(9, 500, 2)], end);
        store.invalidate(data.key, new TimeRange(msAt(500), msAt(600)), true);
        expect(block.coveredEnd).toEqual(msAt(500));
        expect(block.fetchedOf(index.key).at(-1)?.alignmentBounds.upper).toBe(
          alignmentOf(100, 500),
        );
        expect(block.fetchedOf(9).at(-1)?.alignmentBounds.upper).toBe(
          alignmentOf(100, 250),
        );
      });

      it("should drop a data block with no index block to count from", () => {
        const store = new cacheStore.Store({
          dynamicBufferSize: 8,
          now: () => BLOCK.end,
        });
        store.setChannel(index);
        store.setChannel(data);
        streamTimes(store, 1000, { data: true });
        store.delete(cacheBlock.rawKey(index.key, 100));
        store.invalidate(data.key, new TimeRange(msAt(500), msAt(600)), true);
        expect(store.raw(data.key, 100).coveredEnd).toEqual(BLOCK.start);
      });

      it("should drop the block on a change to history", () => {
        const store = createStore(BLOCK.end);
        streamTimes(store, 1000);
        store.invalidate(index.key, new TimeRange(msAt(500), msAt(600)));
        expect(store.raw(index.key, 100).coveredEnd).toEqual(BLOCK.start);
      });
    });

    it("should keep every sample after the commit point", () => {
      const store = createStore(BLOCK.start.add(TimeSpan.milliseconds(1000)));
      stream(store, 1000);
      expect(store.floor(index.key)?.start ?? BLOCK.start).toEqual(BLOCK.start);
      expect(held(store, data.key)).toBe(1000);
    });
  });

  it("should drop every block and buffer when it closes", () => {
    const store = new cacheStore.Store({ dynamicBufferSize: 100 });
    store.set("a", createBlock({ held: true }));
    store.append(store.raw(1, 100), createPiece(0, [1]));
    store.close();
    expect(store.get("a")).toBeUndefined();
    expect(store.get(cacheBlock.rawKey(1, 100))).toBeUndefined();
    expect(store.open(1)).toBeNull();
  });
});
