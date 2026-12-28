// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Series, TimeRange, TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { block } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { join } from "@/framer/cache/join";
import { reader as cacheReader } from "@/framer/cache/reader";
import { store as cacheStore } from "@/framer/cache/store";

// INDEX is an index channel, and its own clock. DATA streams on its clock.
const INDEX = channel.MIN_KEY + 1;
const DATA = channel.MIN_KEY + 2;
const BLOCK = 100;
const RANGE = grid.tileRange({ level: block.RAW_LEVEL, tile: BLOCK });

const at = (seconds: number): TimeStamp => RANGE.start.add(TimeSpan.seconds(seconds));

// Returns the Core alignment of the sample at the index, in number 1.
const coreAlignment = (index: number): bigint => (1n << 32n) | BigInt(index);

const spanOf = (seconds: number[]): TimeRange =>
  new TimeRange(at(seconds[0]), at(seconds[seconds.length - 1]).add(1));

// Returns the stamps of the clock at the seconds.
const createStamps = (seconds: number[], alignment: bigint, clock = INDEX): Series =>
  new Series({
    data: new BigInt64Array(seconds.map((s) => at(s).valueOf())),
    dataType: DataType.TIMESTAMP,
    alignment,
    timeRange: spanOf(seconds),
    clock,
  });

const createData = (values: number[], alignment: bigint, clock = INDEX): Series =>
  new Series({ data: new Float32Array(values), alignment, clock });

// A streamed series of a channel, with the stamps the frame carries for it.
type Entry = [channel.Key, Series, Series?];

// Writes the entries as one streamed frame.
const write = (joins: join.Joins, ...entries: Entry[]): Set<number> => {
  const frame = new Map<channel.Key, Series[]>();
  const times = new Map<Series, Series>();
  entries.forEach(([k, s, t]) => {
    frame.set(k, [...(frame.get(k) ?? []), s]);
    if (t != null) times.set(s, t);
  });
  return joins.write(frame, (s) => times.get(s));
};

// Returns an entry of DATA at the seconds, with its stamps.
const dataAt = (seconds: number[], from: number, clock = INDEX): Entry => [
  DATA,
  createData(
    seconds.map((s) => s * 10),
    coreAlignment(from),
    clock,
  ),
  createStamps(seconds, coreAlignment(from), clock),
];

const createJoins = (now?: () => TimeStamp) => {
  const store = new cacheStore.Store({ dynamicBufferSize: 100, now });
  const joins = new join.Joins(store);
  joins.join(DATA, INDEX);
  return { store, joins };
};

// Lands an empty catch-up read of DATA and writes the samples at seconds 1 and 2.
const createJoined = () => {
  const { store, joins } = createJoins();
  joins.landed(INDEX, joins.waiting(INDEX));
  write(joins, dataAt([1, 2], 0));
  return { store, joins };
};

const keysOf = (joins: join.Joins): channel.Key[] =>
  joins.waiting(INDEX).map((w) => w.key);

const leadingOf = (store: cacheStore.Store, ch: channel.Key): Series | null =>
  store.open(ch)?.buffer?.leadingBuffer ?? null;

const streamed = (store: cacheStore.Store, ch: channel.Key): number[] =>
  Array.from(leadingOf(store, ch) ?? []).map(Number);

// Fills the block of DATA with a read of its samples at the seconds, and the block of
// its clock with their stamps.
const fillRead = (store: cacheStore.Store, seconds: number[], end = seconds): void => {
  const covered = spanOf(end).end;
  store.raw(DATA, BLOCK).fill(
    [
      createData(
        seconds.map((s) => s * 10),
        coreAlignment(0),
      ),
    ],
    covered,
    [INDEX],
  );
  store.set(block.rawKey(DATA, BLOCK), store.raw(DATA, BLOCK));
  store.addStamps(INDEX, createStamps(seconds, coreAlignment(0)));
};

// Holds the block of DATA, as a window that draws it does.
const hold = (store: cacheStore.Store): void =>
  store.repin(new Set(), new Set([store.raw(DATA, BLOCK)]));

describe("Joins", () => {
  describe("landed", () => {
    it("should hold the series of a waiting member until its join lands", () => {
      const { store, joins } = createJoins();
      expect(write(joins, dataAt([1, 2, 3], 0)).size).toBe(0);
      expect(leadingOf(store, DATA)).toBeNull();
      expect(keysOf(joins)).toEqual([DATA]);
      expect(joins.landed(INDEX, joins.waiting(INDEX)).size).toBe(0);
      expect(keysOf(joins)).toEqual([]);
      expect(joins.joined(DATA)).toBe(true);
      expect(streamed(store, DATA)).toEqual([10, 20, 30]);
      expect(leadingOf(store, DATA)?.alignment).toBe(coreAlignment(0));
      expect(store.raw(DATA, BLOCK).coveredEnd).toEqual(at(3).add(1));
    });

    it("should join a member without the channel of its clock", () => {
      const { joins } = createJoins();
      joins.landed(INDEX, joins.waiting(INDEX));
      expect(joins.joined(DATA)).toBe(true);
      expect(joins.has(INDEX)).toBe(false);
    });

    it("should keep a member waiting that waited again since its read began", () => {
      const { joins } = createJoins();
      const waits = joins.waiting(INDEX);
      joins.flush(DATA);
      joins.landed(INDEX, waits);
      expect(joins.joined(DATA)).toBe(false);
      expect(keysOf(joins)).toEqual([DATA]);
    });

    it("should keep a member waiting that joined again since its read began", () => {
      const { joins } = createJoins();
      const waits = joins.waiting(INDEX);
      joins.leave(DATA, INDEX);
      joins.join(DATA, INDEX);
      joins.landed(INDEX, waits);
      expect(joins.joined(DATA)).toBe(false);
      expect(keysOf(joins)).toEqual([DATA]);
    });

    it("should place only the streamed samples that the read does not hold", () => {
      const { store, joins } = createJoins();
      fillRead(store, [0, 1, 2, 3]);
      write(joins, dataAt([2, 3, 4, 5], 2));
      expect(joins.landed(INDEX, joins.waiting(INDEX)).size).toBe(0);
      expect(streamed(store, DATA)).toEqual([40, 50]);
      expect(leadingOf(store, DATA)?.alignment).toBe(coreAlignment(4));
      expect(joins.bounced(DATA)).toBe(false);
    });

    it("should start the span of placed samples at the first one the read lacks", () => {
      const { store, joins } = createJoins();
      fillRead(store, [0, 1, 2, 3]);
      write(joins, dataAt([2, 3, 4, 5], 2));
      joins.landed(INDEX, joins.waiting(INDEX));
      expect(leadingOf(store, DATA)?.timeRange.start).toEqual(at(4));
    });

    it("should place streamed samples that a read's coverage claimed", () => {
      const { store, joins } = createJoins();
      // A read claims coverage past its newest sample when a writer lags.
      fillRead(store, [0, 1, 2, 3], [10]);
      write(joins, dataAt([3, 4, 5], 3));
      joins.landed(INDEX, joins.waiting(INDEX));
      expect(streamed(store, DATA)).toEqual([40, 50]);
      expect(leadingOf(store, DATA)?.alignment).toBe(coreAlignment(4));
    });

    it("should open the newest block of the read, and seal it once the stream moves past", () => {
      const { store, joins } = createJoins();
      fillRead(store, [0, 1, 2, 3]);
      joins.landed(INDEX, joins.waiting(INDEX));
      const filled = store.raw(DATA, BLOCK);
      expect(store.open(DATA)).toBe(filled);
      const next = RANGE.end.add(TimeSpan.seconds(1));
      write(joins, [
        DATA,
        createData([99], coreAlignment(4)),
        new Series({
          data: new BigInt64Array([next.valueOf()]),
          dataType: DataType.TIMESTAMP,
          alignment: coreAlignment(4),
          clock: INDEX,
        }),
      ]);
      expect(filled.coveredEnd).toEqual(RANGE.end);
      expect(store.open(DATA)).toBe(store.raw(DATA, BLOCK + 1));
    });

    it("should open a newer block whose held samples the read holds, and seal the older one", () => {
      const { store, joins } = createJoins();
      // A read covered the block before the stream sent anything.
      store.raw(DATA, BLOCK).fill([], RANGE.end, [INDEX]);
      store.set(block.rawKey(DATA, BLOCK), store.raw(DATA, BLOCK));
      write(joins, dataAt([1, 2], 0));
      write(joins, dataAt([70, 71], 2));
      // The catch-up read ran after the second series, so it holds those samples.
      const next = store.raw(DATA, BLOCK + 1);
      next.fill([createData([700, 710], coreAlignment(2))], at(72), [INDEX]);
      store.set(block.rawKey(DATA, BLOCK + 1), next);
      store.addStamps(INDEX, createStamps([70, 71], coreAlignment(2)));
      joins.landed(INDEX, joins.waiting(INDEX));
      const first = store.raw(DATA, BLOCK);
      expect(first.joined).toBe(false);
      expect(first.coveredEnd).toEqual(RANGE.end);
      expect(store.open(DATA)).toBe(next);
    });

    it("should mark a member historyless when its join lands with no history", () => {
      const { store, joins } = createJoins();
      joins.landed(INDEX, joins.waiting(INDEX), true);
      expect(store.isHistoryless(DATA)).toBe(true);
    });
  });

  describe("write", () => {
    it("should leave the series of a channel outside every join out of the store", () => {
      const { store, joins } = createJoined();
      const other = 3;
      const [, series, time] = dataAt([3], 2);
      expect(write(joins, [other, series, time]).size).toBe(0);
      expect(store.open(other)).toBeNull();
      expect(store.findRaw(other, BLOCK)).toBeUndefined();
    });

    it("should place samples at their Core alignment, and their stamps in their clock's block", () => {
      const { store, joins } = createJoined();
      write(joins, dataAt([3, 4], 2));
      const live = leadingOf(store, DATA)!;
      expect(Array.from(live)).toEqual([10, 20, 30, 40]);
      expect(live.alignment).toBe(coreAlignment(0));
      const stamps = store.raw(INDEX, BLOCK).stampsOf(live);
      expect(Array.from(stamps ?? [])).toEqual(
        [1, 2, 3, 4].map((s) => at(s).valueOf()),
      );
    });

    it("should send a member back to wait for a series the stream sent with no stamps", () => {
      const { store, joins } = createJoined();
      // Another writer wrote the clock, so the frame holds no stamps for second 3.
      expect(write(joins, [DATA, createData([30], coreAlignment(2))])).toEqual(
        new Set([INDEX]),
      );
      write(joins, dataAt([4], 3));
      expect(keysOf(joins)).toEqual([DATA]);
      const b = store.raw(DATA, BLOCK);
      expect(b.covers(new TimeRange(at(3), at(4)))).toBe(false);
      expect(
        b.seriesIn(TimeRange.MAX).flatMap((x) => Array.from(x).map(Number)),
      ).toEqual([10, 20]);
    });

    it("should land a member whose read began after a series with no stamps", () => {
      const { joins } = createJoined();
      write(joins, [DATA, createData([30], coreAlignment(2))]);
      joins.landed(INDEX, joins.waiting(INDEX));
      expect(joins.joined(DATA)).toBe(true);
    });

    it("should wait again after a landing that held a series with no stamps", () => {
      const { joins } = createJoins();
      const waits = joins.waiting(INDEX);
      // The read can begin before the stream sends the series.
      write(joins, [DATA, createData([30], coreAlignment(2))]);
      expect(joins.landed(INDEX, waits)).toEqual(new Set([INDEX]));
      expect(keysOf(joins)).toEqual([DATA]);
      expect(joins.bounced(DATA)).toBe(true);
    });

    it("should not cover the span of a held series with no stamps", () => {
      const { store, joins } = createJoins();
      hold(store);
      const waits = joins.waiting(INDEX);
      write(joins, dataAt([1], 0));
      write(joins, [DATA, createData([20], coreAlignment(1))]);
      write(joins, dataAt([3], 2));
      expect(joins.landed(INDEX, waits)).toEqual(new Set([INDEX]));
      expect(store.raw(DATA, BLOCK).coveredEnd.before(at(2))).toBe(true);
      // The member holds the stamped series after it for the next landing.
      expect(joins.catchUpFrom(DATA, RANGE.end.add(TimeSpan.days(1)))).toBe(BLOCK);
    });

    it("should place the samples of the clock's own channel by themselves", () => {
      const { store, joins } = createJoins();
      joins.join(INDEX, INDEX);
      joins.landed(INDEX, joins.waiting(INDEX));
      write(joins, [INDEX, createStamps([1, 2], coreAlignment(0))]);
      expect(leadingOf(store, INDEX)?.alignment).toBe(coreAlignment(0));
      expect(Array.from(leadingOf(store, INDEX) ?? [])).toEqual(
        [1, 2].map((s) => at(s).valueOf()),
      );
    });

    it("should keep the stamps of a joined clock channel once, in any frame order", () => {
      const bytesOf = (...entries: Entry[]): number => {
        const { store, joins } = createJoins();
        joins.join(INDEX, INDEX);
        joins.landed(INDEX, joins.waiting(INDEX));
        write(joins, ...entries);
        return store.raw(INDEX, BLOCK).bytes;
      };
      const own: Entry = [INDEX, createStamps([1, 2], coreAlignment(0))];
      expect(bytesOf(own, dataAt([1, 2], 0))).toBe(bytesOf(own));
      expect(bytesOf(dataAt([1, 2], 0), own)).toBe(bytesOf(own));
    });

    it("should split a series at a block edge and keep its alignments", () => {
      const { store, joins } = createJoined();
      const end = RANGE.end.sub(RANGE.start).seconds;
      write(joins, dataAt([end - 1, end, end + 1], 2));
      const first = store.raw(DATA, BLOCK).fetched;
      expect(first.map((s) => s.alignmentBounds)).toEqual([
        { lower: coreAlignment(0), upper: coreAlignment(3) },
      ]);
      expect(leadingOf(store, DATA)?.alignment).toBe(coreAlignment(3));
      expect(store.open(DATA)?.tile).toBe(BLOCK + 1);
    });

    it("should keep each series' span to its own stamps across a pause at a block edge", () => {
      const { store, joins } = createJoined();
      const end = RANGE.end.sub(RANGE.start).seconds;
      // The channel pauses across the edge, and its alignments go on.
      write(joins, dataAt([end + 5], 2));
      const [before] = store.raw(DATA, BLOCK).fetched;
      expect(before.timeRange).toEqual(spanOf([1, 2]));
      expect(leadingOf(store, DATA)?.timeRange.start).toEqual(at(end + 5));
    });

    it("should show a channel on two clocks in one block, in two spaces", () => {
      const { store, joins } = createJoined();
      // A handoff moves the channel to another writer's clock.
      const other = 9;
      write(joins, dataAt([3, 4], 0, other));
      const b = store.raw(DATA, BLOCK);
      const all = b.seriesIn(TimeRange.MAX);
      expect(all.map((s) => s.clock)).toEqual([INDEX, other]);
      expect(all.map((s) => s.alignment)).toEqual([coreAlignment(0), coreAlignment(0)]);
      expect(new Set(b.clocks)).toEqual(new Set([INDEX, other]));
      const handed = all[1];
      expect(Array.from(store.raw(other, BLOCK).stampsOf(handed) ?? [])).toEqual(
        [3, 4].map((s) => at(s).valueOf()),
      );
    });

    it("should start a new series at a repeated number with other stamps", () => {
      const { store, joins } = createJoined();
      // The number wraps, so the alignments repeat with later stamps.
      write(joins, dataAt([5, 6], 0));
      const all = store.raw(DATA, BLOCK).seriesIn(TimeRange.MAX);
      expect(all.map((s) => s.timeRange.start)).toEqual([at(1), at(5)]);
      expect(all.map((s) => Array.from(s))).toEqual([
        [10, 20],
        [50, 60],
      ]);
    });

    it("should stream on when the stream changes a member's data type", () => {
      const { store, joins } = createJoined();
      write(joins, [
        DATA,
        new Series({
          data: new Float64Array([30]),
          alignment: coreAlignment(2),
          clock: INDEX,
        }),
        createStamps([3], coreAlignment(2)),
      ]);
      expect(joins.joined(DATA)).toBe(true);
      expect(leadingOf(store, DATA)?.dataType).toEqual(DataType.FLOAT64);
      expect(store.raw(DATA, BLOCK).fetched.map((s) => s.dataType)).toEqual([
        DataType.FLOAT32,
      ]);
    });
  });

  it("should place every sample when frames of two stretches interleave", () => {
    const { store, joins } = createJoins();
    joins.landed(INDEX, joins.waiting(INDEX));
    // A writer that stores, and a stream-only writer in the stretch above it.
    const [stored, streamOnly] = [2n << 32n, 3n << 32n];
    const turns: [number[], bigint][] = [
      [[1, 2], stored],
      [[3, 4], streamOnly],
      [[5, 6], stored + 2n],
      [[7, 8], streamOnly + 2n],
      [[9, 10], stored + 4n],
    ];
    turns.forEach(([seconds, alignment]) => {
      const stamps = createStamps(seconds, alignment);
      const data = createData(
        seconds.map((s) => s * 10),
        alignment,
      );
      expect(write(joins, [INDEX, stamps], [DATA, data, stamps]).size).toBe(0);
    });
    const placed = store
      .raw(DATA, BLOCK)
      .fetched.flatMap((s) => Array.from(s).map(Number));
    expect([...placed, ...streamed(store, DATA)]).toEqual([
      10, 20, 30, 40, 50, 60, 70, 80, 90, 100,
    ]);
  });

  describe("invalidate", () => {
    it("should send back a member whose open block the change touches", () => {
      const { joins } = createJoined();
      expect(joins.invalidate(DATA, new TimeRange(at(1), at(2)))).toEqual(
        new Set([INDEX]),
      );
      expect(keysOf(joins)).toEqual([DATA]);
    });

    it("should keep a member joined when the change misses its open block", () => {
      const { joins } = createJoined();
      const earlier = grid.tileRange({ level: block.RAW_LEVEL, tile: BLOCK - 1 });
      expect(joins.invalidate(DATA, earlier).size).toBe(0);
      expect(joins.joined(DATA)).toBe(true);
    });

    it("should send back a member when the change touches the block of the commit point", () => {
      let now = RANGE.end;
      const { joins } = createJoins(() => now);
      joins.landed(INDEX, joins.waiting(INDEX));
      const next = RANGE.span.seconds;
      write(joins, dataAt([1, 2], 0), dataAt([next + 1], 2));
      const change = new TimeRange(at(1), at(2));
      expect(joins.invalidate(DATA, change)).toEqual(new Set([INDEX]));
      expect(keysOf(joins)).toEqual([DATA]);
      joins.landed(INDEX, joins.waiting(INDEX));
      write(joins, dataAt([next + 2], 3));
      now = now.add(cacheReader.COMMIT_MARGIN);
      expect(joins.invalidate(DATA, change).size).toBe(0);
    });

    it("should send back a waiting member when a change drops what its read brought", () => {
      const { store, joins } = createJoins(() => at(10));
      const waits = joins.waiting(INDEX);
      fillRead(store, [1, 2]);
      expect(joins.invalidate(DATA, new TimeRange(at(1), at(2)))).toEqual(
        new Set([INDEX]),
      );
      joins.landed(INDEX, waits);
      expect(keysOf(joins)).toEqual([DATA]);
    });

    it("should send back every join on a change to every channel", () => {
      const { joins } = createJoined();
      expect(joins.invalidate()).toEqual(new Set([INDEX]));
      expect(keysOf(joins)).toEqual([DATA]);
    });

    it("should send back a waiting member whose read began before a missed span", () => {
      const { joins } = createJoins();
      const waits = joins.waiting(INDEX);
      write(joins, dataAt([1, 2], 0));
      expect(joins.invalidate(DATA, new TimeRange(at(3), at(5)), true)).toEqual(
        new Set([INDEX]),
      );
      joins.landed(INDEX, waits);
      expect(keysOf(joins)).toEqual([DATA]);
    });
  });

  describe("flush", () => {
    it("should send back the member and fetch from the block of now", () => {
      const { store, joins } = createJoined();
      expect(joins.flush(DATA)).toEqual(new Set([INDEX]));
      expect(keysOf(joins)).toEqual([DATA]);
      expect(store.open(DATA)).toBeNull();
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(block.rawTile(at(1000)));
    });
  });

  describe("bounced", () => {
    it("should be true for a member that waits again before it placed a sample", () => {
      const { joins } = createJoins();
      joins.landed(INDEX, joins.waiting(INDEX));
      joins.flush(DATA);
      expect(joins.bounced(DATA)).toBe(true);
    });

    it("should be false for a member that placed a sample before it waited", () => {
      const { joins } = createJoined();
      joins.flush(DATA);
      expect(joins.bounced(DATA)).toBe(false);
    });

    it("should be true after a landing that placed a held sample and waited again", () => {
      const { joins } = createJoins();
      const waits = joins.waiting(INDEX);
      write(joins, dataAt([1], 0));
      write(joins, [DATA, createData([20], coreAlignment(1))]);
      expect(joins.landed(INDEX, waits)).toEqual(new Set([INDEX]));
      expect(keysOf(joins)).toEqual([DATA]);
      expect(joins.bounced(DATA)).toBe(true);
    });
  });

  describe("a sample in a block before the catch-up read", () => {
    const createLanded = (from?: number) => {
      const { store, joins } = createJoins();
      const waits = joins.waiting(INDEX).map((w) => ({ ...w, from }));
      joins.landed(INDEX, waits);
      return { store, joins };
    };

    it("should leave the block unread when nothing holds it", () => {
      const { store, joins } = createLanded(BLOCK + 1);
      expect(write(joins, dataAt([5, 6], 5)).size).toBe(0);
      expect(store.open(DATA)).toBeNull();
      expect(joins.joined(DATA)).toBe(true);
      expect(store.raw(DATA, BLOCK).covers(RANGE)).toBe(false);
    });

    it("should wait for a read of the block when a window holds it", () => {
      const { store, joins } = createLanded(BLOCK + 1);
      hold(store);
      expect(write(joins, dataAt([5, 6], 5))).toEqual(new Set([INDEX]));
      expect(store.open(DATA)).toBeNull();
      expect(joins.bounced(DATA)).toBe(false);
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(BLOCK);
      expect(joins.held(DATA)).toHaveLength(1);
    });

    it("should wait again when the sample streamed during the read", () => {
      const { store, joins } = createJoins();
      hold(store);
      const waits = joins.waiting(INDEX).map((w) => ({ ...w, from: BLOCK + 1 }));
      write(joins, dataAt([5, 6], 5));
      write(joins, dataAt([7], 7));
      expect(joins.landed(INDEX, waits)).toEqual(new Set([INDEX]));
      expect(store.open(DATA)).toBeNull();
      expect(joins.bounced(DATA)).toBe(false);
      expect(joins.held(DATA)).toHaveLength(2);
      fillRead(store, [0, 1, 2, 3, 4]);
      const next = joins.waiting(INDEX).map((w) => ({ ...w, from: BLOCK }));
      expect(joins.landed(INDEX, next).size).toBe(0);
      expect(streamed(store, DATA)).toEqual([50, 60, 70]);
    });

    it("should write the sample when a read covers the block", () => {
      const { store, joins } = createLanded(BLOCK + 1);
      fillRead(store, [0, 1, 2, 3, 4], [0, 60]);
      expect(write(joins, dataAt([5, 6], 5)).size).toBe(0);
      expect(streamed(store, DATA)).toEqual([50, 60]);
    });

    it("should write the sample when the channel has no history", () => {
      const { store, joins } = createLanded();
      expect(write(joins, dataAt([5, 6], 5)).size).toBe(0);
      expect(streamed(store, DATA)).toEqual([50, 60]);
    });
  });

  describe("catchUpFrom", () => {
    const LATER = block.rawTile(at(1000));

    it("should go back to the block of a held sample that a window holds", () => {
      const { store, joins } = createJoins();
      hold(store);
      write(joins, dataAt([1], 0));
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(BLOCK);
    });

    it("should not go back to the block of a held sample that nothing holds", () => {
      const { joins } = createJoins();
      write(joins, dataAt([1], 0));
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(LATER);
    });

    it("should not go back to a block that a read covers", () => {
      const { store, joins } = createJoins();
      hold(store);
      fillRead(store, [0], [0, 60]);
      write(joins, dataAt([1], 1));
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(LATER);
    });

    it.each([
      ["an older one", -100_000],
      ["a newer one", 1000],
    ])("should go back to the block in use of a sample after %s", (_, seconds) => {
      const { store, joins } = createJoins();
      hold(store);
      write(joins, dataAt([seconds], 0));
      write(joins, dataAt([1], 1));
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(BLOCK);
    });

    it("should go back to the time range of a first series with no stamps", () => {
      const { joins } = createJoins();
      const s = createData([10], coreAlignment(0));
      write(joins, [DATA, block.derive(s, { timeRange: spanOf([1]) })]);
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(BLOCK);
    });

    it("should start the read of a member with no held stamps at the given time", () => {
      const { joins } = createJoins();
      write(joins, [DATA, createData([10], coreAlignment(0))]);
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(block.rawTile(at(1000)));
    });
  });

  describe("leave", () => {
    it("should keep a member until each of its joins leaves", () => {
      const { store, joins } = createJoined();
      joins.join(DATA, INDEX);
      joins.leave(DATA, INDEX);
      expect(joins.has(DATA)).toBe(true);
      expect(store.open(DATA)).not.toBeNull();
      joins.leave(DATA, INDEX);
      expect(joins.has(DATA)).toBe(false);
      expect(store.open(DATA)).toBeNull();
      expect(keysOf(joins)).toEqual([]);
    });

    it("should keep a member in its join when it joins again on another clock", () => {
      const { store, joins } = createJoined();
      joins.join(DATA, 9);
      expect(joins.clockOf(DATA)).toBe(INDEX);
      joins.leave(DATA, INDEX);
      expect(joins.has(DATA)).toBe(true);
      expect(store.open(DATA)).not.toBeNull();
      write(joins, dataAt([3], 2));
      expect(streamed(store, DATA)).toEqual([10, 20, 30]);
      joins.leave(DATA, INDEX);
      expect(joins.has(DATA)).toBe(false);
    });
  });

  describe("join with no clock", () => {
    it("should join a channel at the clock of its first streamed series", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const joins = new join.Joins(store);
      joins.join(DATA, null);
      expect(joins.has(DATA)).toBe(false);
      expect([...write(joins, dataAt([1, 2], 0))]).toEqual([INDEX]);
      expect(joins.clockOf(DATA)).toBe(INDEX);
      expect(store.clock(DATA)).toBe(INDEX);
      expect(keysOf(joins)).toEqual([DATA]);
      expect(joins.held(DATA)).toHaveLength(1);
    });

    it("should keep the member until each join made before its clock leaves", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const joins = new join.Joins(store);
      joins.join(DATA, null);
      joins.join(DATA, null);
      write(joins, dataAt([1, 2], 0));
      joins.leave(DATA, INDEX);
      expect(joins.has(DATA)).toBe(true);
      joins.leave(DATA, INDEX);
      expect(joins.has(DATA)).toBe(false);
    });

    it("should not join a channel whose joins left before its first series", () => {
      const store = new cacheStore.Store({ dynamicBufferSize: 100 });
      const joins = new join.Joins(store);
      joins.join(DATA, null);
      joins.leave(DATA, null);
      expect(write(joins, dataAt([1, 2], 0)).size).toBe(0);
      expect(joins.has(DATA)).toBe(false);
    });
  });

  describe("held", () => {
    it("should give held samples their stamps and the number of their alignment", () => {
      const { joins } = createJoins();
      write(joins, dataAt([1, 2, 3], 0));
      const [data] = joins.held(DATA);
      expect(Array.from(data.time!)).toEqual([1, 2, 3].map((s) => at(s).valueOf()));
      expect(data.stretch).toBe(1n);
    });

    it("should not time held samples the stream sent with no stamps", () => {
      const { joins } = createJoins();
      write(joins, [DATA, createData([10, 20], coreAlignment(0))]);
      expect(joins.held(DATA).map((h) => h.time)).toEqual([undefined]);
      expect(joins.held(DATA, at(5))).toEqual([]);
    });

    it("should cut held samples at the end, and keep their clock", () => {
      const { joins } = createJoins();
      write(joins, dataAt([1, 2, 3], 0));
      const cut = joins.held(DATA, at(2));
      expect(cut.map(({ series }) => series.length)).toEqual([1]);
      expect(cut.map(({ series }) => series.clock)).toEqual([INDEX]);
      expect(cut.map(({ time }) => Array.from(time!))).toEqual([[at(1).valueOf()]]);
    });
  });
});
