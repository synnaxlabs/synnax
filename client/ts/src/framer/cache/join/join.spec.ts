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
import { store as cacheStore } from "@/framer/cache/store";

const INDEX = 1;
// Returns the stamp count of the index's clock.
const countsOf = (count: number): Map<number, number> => new Map([[INDEX, count]]);
const DATA = 2;
const BLOCK = 100;
const RANGE = grid.tileRange({ level: block.RAW_LEVEL, tile: BLOCK });

const at = (seconds: number): TimeStamp => RANGE.start.add(TimeSpan.seconds(seconds));

const spanOf = (seconds: number[]): TimeRange =>
  new TimeRange(at(seconds[0]), at(seconds[seconds.length - 1]).add(1));

const createIndex = (seconds: number[], alignment: bigint): Series =>
  new Series({
    data: new BigInt64Array(seconds.map((s) => at(s).valueOf())),
    dataType: DataType.TIMESTAMP,
    alignment,
    timeRange: spanOf(seconds),
    clock: INDEX,
  });

const createData = (
  values: number[],
  alignment: bigint,
  timeRange: TimeRange = TimeRange.ZERO,
): Series =>
  // The Core stamps each streamed series with the clock of its channel.
  new Series({ data: new Float32Array(values), alignment, timeRange, clock: INDEX });

const createFrame = (...entries: Array<[channel.Key, Series]>) =>
  new Map(entries.map(([k, s]) => [k, [s]]));

const createJoins = () => {
  const store = new cacheStore.Store({ dynamicBufferSize: 100 });
  const joins = new join.Joins(store);
  joins.join(DATA, INDEX);
  return { store, joins };
};

// Lands an empty catch-up read for both members and writes one placed frame.
const createJoined = () => {
  const { store, joins } = createJoins();
  joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
  joins.write(
    createFrame([INDEX, createIndex([1, 2], 0n)], [DATA, createData([10, 20], 0n)]),
  );
  return { store, joins };
};

// Returns the waits of the given members, as a catch-up read of them begins.
const waitsOf = (joins: join.Joins, ...keys: channel.Key[]): join.Wait[] =>
  joins.waiting(INDEX).filter((w) => keys.includes(w.key));

const keysOf = (joins: join.Joins): channel.Key[] =>
  joins.waiting(INDEX).map((w) => w.key);

const leadingOf = (store: cacheStore.Store, ch: channel.Key): Series | null =>
  store.open(ch)?.buffer?.leadingBuffer ?? null;

const streamed = (store: cacheStore.Store, ch: channel.Key): number[] =>
  Array.from(leadingOf(store, ch) ?? []).map(Number);

// Returns the series of the channel's raw blocks in time order, the open one last.
const seriesOf = (
  store: cacheStore.Store,
  ch: channel.Key,
  ...blocks: number[]
): Series[] => {
  const fetched = blocks.flatMap((b) => [...store.raw(ch, b).fetched]);
  const leading = leadingOf(store, ch);
  return leading == null ? fetched : [...fetched, leading];
};

// Returns whether each series after the first starts where the one before it ends.
const touches = (series: Series[]): boolean[] =>
  series.slice(1).map((s, i) => series[i].timeRange.end.equals(s.timeRange.start));

// Fills the block with a read of both members' samples at the seconds.
const fillRead = (store: cacheStore.Store, seconds: number[]): void => {
  const span = spanOf(seconds);
  const alignment = block.alignmentOf(BLOCK, 0);
  store
    .raw(INDEX, BLOCK)
    .fill([createIndex(seconds, alignment)], span.end, countsOf(seconds.length));
  store
    .raw(DATA, BLOCK)
    .fill([createData(seconds, alignment, span)], span.end, countsOf(seconds.length));
};

const NEXT_DOMAIN = block.alignmentOf(1, 0);

describe("Joins", () => {
  describe("landed", () => {
    it("should hold the series of waiting members until the join lands", () => {
      const { store, joins } = createJoins();
      const { waiting } = joins.write(
        createFrame(
          [INDEX, createIndex([1, 2, 3], 0n)],
          [DATA, createData([10, 20, 30], 0n)],
        ),
      );
      expect(waiting.size).toBe(0);
      expect(leadingOf(store, DATA)).toBeNull();
      expect(keysOf(joins)).toEqual([INDEX, DATA]);
      expect(joins.landed(INDEX, waitsOf(joins, INDEX, DATA)).size).toBe(0);
      expect(keysOf(joins)).toEqual([]);
      expect(joins.joined(DATA)).toBe(true);
      expect(streamed(store, DATA)).toEqual([10, 20, 30]);
      expect(leadingOf(store, DATA)?.alignment).toBe(block.alignmentOf(BLOCK, 0));
      expect(store.raw(DATA, BLOCK).coveredEnd).toEqual(at(3).add(1));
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
      joins.join(INDEX, INDEX);
      const waits = joins.waiting(INDEX);
      joins.leave(DATA, INDEX);
      joins.join(DATA, INDEX);
      joins.landed(INDEX, waits);
      expect(joins.joined(DATA)).toBe(false);
      expect(keysOf(joins)).toEqual([DATA]);
    });

    it("should keep a data member waiting until its index lands", () => {
      const { joins } = createJoins();
      joins.landed(INDEX, waitsOf(joins, DATA));
      expect(joins.joined(DATA)).toBe(false);
      expect(keysOf(joins)).toEqual([INDEX]);
    });

    it("should give streamed samples the block offsets after the read's samples", () => {
      const { store, joins } = createJoins();
      const fetched = spanOf([1, 2, 3, 4]);
      store
        .raw(INDEX, BLOCK)
        .fill(
          [createIndex([1, 2, 3, 4], block.alignmentOf(BLOCK, 0))],
          fetched.end,
          countsOf(4),
        );
      store
        .raw(DATA, BLOCK)
        .fill(
          [createData([10, 20, 30, 40], block.alignmentOf(BLOCK, 0), fetched)],
          fetched.end,
          countsOf(4),
        );
      joins.write(
        createFrame(
          [INDEX, createIndex([3, 4, 5, 6], 10n)],
          [DATA, createData([30, 40, 50, 60], 10n)],
        ),
      );
      expect(joins.landed(INDEX, waitsOf(joins, INDEX, DATA)).size).toBe(0);
      expect(streamed(store, DATA)).toEqual([50, 60]);
      expect(leadingOf(store, DATA)?.alignment).toBe(block.alignmentOf(BLOCK, 4));
      expect(store.raw(INDEX, BLOCK).count(INDEX)).toBe(6);
      expect(store.raw(DATA, BLOCK).count(INDEX)).toBe(6);
    });

    it("should place streamed samples that a read's coverage claimed", () => {
      const { store, joins } = createJoins();
      // A read claims coverage past its newest sample when a writer lags.
      const claimed = at(10);
      const fetched = spanOf([1, 2, 3, 4]);
      store
        .raw(INDEX, BLOCK)
        .fill(
          [createIndex([1, 2, 3, 4], block.alignmentOf(BLOCK, 0))],
          claimed,
          countsOf(4),
        );
      store
        .raw(DATA, BLOCK)
        .fill(
          [createData([10, 20, 30, 40], block.alignmentOf(BLOCK, 0), fetched)],
          claimed,
          countsOf(4),
        );
      joins.write(
        createFrame(
          [INDEX, createIndex([4, 5, 6], 10n)],
          [DATA, createData([40, 50, 60], 10n)],
        ),
      );
      expect(joins.landed(INDEX, waitsOf(joins, INDEX, DATA)).size).toBe(0);
      expect(streamed(store, DATA)).toEqual([50, 60]);
      expect(leadingOf(store, DATA)?.alignment).toBe(block.alignmentOf(BLOCK, 4));
      expect(store.raw(INDEX, BLOCK).coveredEnd).toEqual(claimed);
    });

    it("should place samples the data read missed and the index read held", () => {
      const { store, joins } = createJoins();
      store
        .raw(INDEX, BLOCK)
        .fill(
          [createIndex([1, 2, 3, 4, 5, 6], block.alignmentOf(BLOCK, 0))],
          at(6).add(1),
          countsOf(6),
        );
      store
        .raw(DATA, BLOCK)
        .fill(
          [
            createData(
              [10, 20, 30, 40],
              block.alignmentOf(BLOCK, 0),
              spanOf([1, 2, 3, 4]),
            ),
          ],
          at(4).add(1),
          countsOf(4),
        );
      joins.write(
        createFrame(
          [INDEX, createIndex([5, 6, 7, 8], 10n)],
          [DATA, createData([50, 60, 70, 80], 10n)],
        ),
      );
      expect(joins.landed(INDEX, waitsOf(joins, INDEX, DATA)).size).toBe(0);
      expect(joins.bounced(DATA)).toBe(false);
      expect(streamed(store, DATA)).toEqual([50, 60, 70, 80]);
      expect(leadingOf(store, DATA)?.alignment).toBe(block.alignmentOf(BLOCK, 4));
    });

    it("should give fresh samples the offsets after a block's newest sample", () => {
      const { store, joins } = createJoins();
      // The read holds samples 5 and 6 past its coverage, which ends at sample 4.
      store
        .raw(INDEX, BLOCK)
        .fill(
          [createIndex([1, 2, 3, 4, 5, 6], block.alignmentOf(BLOCK, 0))],
          at(4).add(1),
          countsOf(4),
        );
      joins.write(createFrame([INDEX, createIndex([5, 6, 7, 8], 10n)]));
      joins.landed(INDEX, waitsOf(joins, INDEX));
      expect(leadingOf(store, INDEX)?.length).toBe(2);
      expect(leadingOf(store, INDEX)?.alignment).toBe(block.alignmentOf(BLOCK, 6));
    });

    it("should send back a member whose read missed samples before the stream", () => {
      const { store, joins } = createJoins();
      const fetched = spanOf([1, 2, 3, 4]);
      store
        .raw(INDEX, BLOCK)
        .fill(
          [createIndex([1, 2, 3, 4], block.alignmentOf(BLOCK, 0))],
          fetched.end,
          countsOf(4),
        );
      joins.write(
        createFrame(
          [INDEX, createIndex([5, 6], 10n)],
          [DATA, createData([50, 60], 10n)],
        ),
      );
      expect(joins.landed(INDEX, waitsOf(joins, INDEX, DATA))).toEqual(
        new Set([INDEX]),
      );
      expect(keysOf(joins)).toEqual([DATA]);
      expect(joins.bounced(DATA)).toBe(true);
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(BLOCK);
      expect(leadingOf(store, DATA)).toBeNull();
    });

    it("should place a historyless member's first samples at their index offsets", () => {
      const { store, joins } = createJoins();
      const fetched = spanOf([1, 2, 3, 4]);
      store
        .raw(INDEX, BLOCK)
        .fill(
          [createIndex([1, 2, 3, 4], block.alignmentOf(BLOCK, 0))],
          fetched.end,
          countsOf(4),
        );
      joins.landed(INDEX, waitsOf(joins, INDEX));
      joins.write(
        createFrame(
          [INDEX, createIndex([5, 6], 10n)],
          [DATA, createData([50, 60], 10n)],
        ),
      );
      expect(joins.landed(INDEX, waitsOf(joins, DATA), true).size).toBe(0);
      expect(streamed(store, DATA)).toEqual([50, 60]);
      expect(leadingOf(store, DATA)?.alignment).toBe(block.alignmentOf(BLOCK, 4));
    });
  });

  describe("write", () => {
    it("should leave the series of a channel outside every join out of the store", () => {
      const { store, joins } = createJoined();
      const other = 3;
      const series = createData([1, 2], 0n, spanOf([1, 2]));
      expect(joins.write(createFrame([other, series]))).toEqual({
        waiting: new Set(),
        refused: new Map(),
      });
      expect(store.open(other)).toBeNull();
      expect(store.findRaw(other, BLOCK)).toBeUndefined();
    });

    it("should place untimed data samples by their Core alignment", () => {
      const { store } = createJoined();
      expect(streamed(store, DATA)).toEqual([10, 20]);
      expect(store.raw(DATA, BLOCK).coveredEnd).toEqual(at(2).add(1));
    });

    // A data series on another clock than its index fails, and the status names the
    // channels and no clock key.
    const unpaired = {
      variant: "error",
      name: "pressure",
      message: "Samples do not pair with time",
      description:
        "Channel pressure has samples that do not pair with the time of its index " +
        "channel pressure_time.",
    };

    // Records the names of DATA and INDEX in the store.
    const name = (store: cacheStore.Store): void => {
      store.setChannel(
        new channel.Channel({
          key: INDEX,
          name: "pressure_time",
          dataType: DataType.TIMESTAMP,
          isIndex: true,
        }).payload,
      );
      store.setChannel(
        new channel.Channel({
          key: DATA,
          name: "pressure",
          dataType: DataType.FLOAT32,
          index: INDEX,
        }).payload,
      );
    };

    it("should refuse a data series whose clock is not its index", () => {
      const { store, joins } = createJoined();
      name(store);
      const other = new Series({
        data: new Float32Array([30]),
        alignment: 2n,
        clock: INDEX + 10,
      });
      const { refused } = joins.write(
        createFrame([INDEX, createIndex([3], 2n)], [DATA, other]),
      );
      expect(refused).toEqual(new Map([[DATA, expect.objectContaining(unpaired)]]));
      expect(streamed(store, DATA)).toEqual([10, 20]);
    });

    it("should name a channel the store has no record of by its key", () => {
      const { joins } = createJoined();
      const other = new Series({
        data: new Float32Array([30]),
        alignment: 2n,
        clock: INDEX + 10,
      });
      const { refused } = joins.write(
        createFrame([INDEX, createIndex([3], 2n)], [DATA, other]),
      );
      expect(refused.get(DATA)).toEqual(
        expect.objectContaining({
          name: `${DATA}`,
          description: `Channel ${DATA} has samples that do not pair with the time of its index channel.`,
        }),
      );
    });

    it("should place data written in the same frame ahead of its index", () => {
      const { store, joins } = createJoined();
      joins.write(
        createFrame([DATA, createData([30], 2n)], [INDEX, createIndex([3], 2n)]),
      );
      expect(streamed(store, DATA)).toEqual([10, 20, 30]);
    });

    it("should place data framed apart from its index after later index frames", () => {
      const { store, joins } = createJoined();
      joins.write(createFrame([INDEX, createIndex([3, 4], 2n)]));
      joins.write(createFrame([INDEX, createIndex([5, 6], 4n)]));
      const { waiting } = joins.write(createFrame([DATA, createData([30, 40], 2n)]));
      expect(waiting).toEqual(new Set());
      joins.write(createFrame([DATA, createData([50, 60], 4n)]));
      expect(streamed(store, DATA)).toEqual([10, 20, 30, 40, 50, 60]);
      expect(store.raw(DATA, BLOCK).coveredEnd).toEqual(at(6).add(1));
    });

    it("should place a data series that spans two index series", () => {
      const { store, joins } = createJoined();
      joins.write(createFrame([INDEX, createIndex([3, 4], 2n)]));
      joins.write(createFrame([INDEX, createIndex([5, 6], 4n)]));
      const { waiting } = joins.write(
        createFrame([DATA, createData([30, 40, 50, 60], 2n)]),
      );
      expect(waiting).toEqual(new Set());
      expect(joins.joined(DATA)).toBe(true);
      expect(streamed(store, DATA)).toEqual([10, 20, 30, 40, 50, 60]);
      expect(store.raw(DATA, BLOCK).count(INDEX)).toBe(6);
    });

    it("should take the time range of data samples from their index samples", () => {
      const { store, joins } = createJoined();
      joins.write(createFrame([INDEX, createIndex([3, 4], 2n)]));
      joins.write(createFrame([DATA, createData([30, 40], 2n, spanOf([50, 60]))]));
      expect(store.raw(DATA, BLOCK).coveredEnd).toEqual(at(4).add(1));
    });

    it("should drop data series the stream carried before their index", () => {
      const { store, joins } = createJoins();
      joins.write(createFrame([DATA, createData([10, 20], 0n)]));
      joins.write(
        createFrame([INDEX, createIndex([3, 4], 2n)], [DATA, createData([30, 40], 2n)]),
      );
      expect(joins.landed(INDEX, waitsOf(joins, INDEX, DATA)).size).toBe(0);
      expect(joins.joined(DATA)).toBe(true);
      expect(streamed(store, DATA)).toEqual([30, 40]);
    });

    it("should keep the join through a gap in its index stream", () => {
      const { store, joins } = createJoined();
      const { waiting } = joins.write(
        createFrame([INDEX, createIndex([4, 5], 5n)], [DATA, createData([40, 50], 5n)]),
      );
      expect(waiting.size).toBe(0);
      expect(joins.joined(DATA)).toBe(true);
      expect(store.raw(INDEX, BLOCK).count(INDEX)).toBe(4);
      expect(store.raw(DATA, BLOCK).count(INDEX)).toBe(4);
    });

    it("should keep the join through a gap into a new Core domain", () => {
      const { joins } = createJoined();
      joins.write(createFrame([INDEX, createIndex([3], block.alignmentOf(1, 0))]));
      const { waiting } = joins.write(
        createFrame([INDEX, createIndex([4], block.alignmentOf(2, 5))]),
      );
      expect(waiting.size).toBe(0);
      expect(joins.joined(INDEX)).toBe(true);
    });

    it("should hold data that comes ahead of its index after a stream-only stretch", () => {
      const { joins } = createJoins();
      joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
      // A stream-only writer streams in a stretch above the one that the writer which
      // stores after it continues.
      const streamOnly = block.alignmentOf(5, 0);
      joins.write(
        createFrame(
          [INDEX, createIndex([1, 2], streamOnly)],
          [DATA, createData([10, 20], streamOnly)],
        ),
      );
      const { waiting } = joins.write(createFrame([DATA, createData([30, 40], 0n)]));
      expect(waiting).toEqual(new Set([INDEX]));
      joins.write(createFrame([INDEX, createIndex([3, 4], 0n)]));
      expect(joins.held(DATA).map((h) => Array.from(h.series).map(Number))).toEqual([
        [30, 40],
      ]);
    });

    describe("pauses", () => {
      it("should place a data series after a pause past a hole", () => {
        const { store, joins } = createJoined();
        const { waiting } = joins.write(
          createFrame(
            [INDEX, createIndex([3, 4, 5], 2n)],
            [DATA, createData([50], 4n)],
          ),
        );
        expect(waiting.size).toBe(0);
        expect(joins.joined(DATA)).toBe(true);
        const series = seriesOf(store, DATA, BLOCK);
        expect(series.map((s) => Array.from(s).map(Number))).toEqual([[10, 20], [50]]);
        expect(series.map((s) => s.alignment)).toEqual([
          block.alignmentOf(BLOCK, 0),
          block.alignmentOf(BLOCK, 4),
        ]);
        expect(store.raw(DATA, BLOCK).count(INDEX)).toBe(5);
      });

      it("should count every stamp of a block that a pause ends", () => {
        const { store, joins } = createJoined();
        // The data channel pauses from second 3 into the next block.
        const { waiting } = joins.write(
          createFrame(
            [INDEX, createIndex([3, 64, 66, 67], 2n)],
            [DATA, createData([67], 5n)],
          ),
        );
        expect(waiting.size).toBe(0);
        const first = store.raw(DATA, BLOCK);
        expect(first.coveredEnd).toEqual(RANGE.end);
        expect(first.count(INDEX)).toBe(4);
        const next = seriesOf(store, DATA, BLOCK + 1);
        expect(next.map((s) => Array.from(s).map(Number))).toEqual([[67]]);
        expect(next[0].alignment).toBe(block.alignmentOf(BLOCK + 1, 1));
      });

      it("should send back a member whose first sample after a landing skips stamps", () => {
        const { store, joins } = createJoins();
        joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
        const { waiting } = joins.write(
          createFrame([INDEX, createIndex([1, 2], 0n)], [DATA, createData([20], 1n)]),
        );
        expect(waiting).toEqual(new Set([INDEX]));
        expect(keysOf(joins)).toEqual([DATA]);
        expect(store.raw(DATA, BLOCK).fetched).toEqual([]);
      });
    });

    describe("runs", () => {
      it("should keep a new run in one block apart from the run before it", () => {
        const { store, joins } = createJoined();
        joins.write(
          createFrame(
            [INDEX, createIndex([5, 6], NEXT_DOMAIN)],
            [DATA, createData([30, 40], NEXT_DOMAIN)],
          ),
        );
        [INDEX, DATA].forEach((ch) => {
          const series = seriesOf(store, ch, BLOCK);
          expect(series.map((s) => s.length)).toEqual([2, 2]);
          expect(touches(series)).toEqual([false]);
          expect(series[0].timeRange).toEqual(spanOf([1, 2]));
          expect(series[1].timeRange.start).toEqual(at(5));
          expect(series[1].alignment).toBe(block.alignmentOf(BLOCK, 2));
        });
      });

      it.each([8, 1000])(
        "should keep the series of one run touching across blocks with %d sample buffers",
        (dynamicBufferSize) => {
          const store = new cacheStore.Store({ dynamicBufferSize });
          const joins = new join.Joins(store);
          joins.join(DATA, INDEX);
          joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
          const seconds = Array.from({ length: 400 }, (_, i) => i / 2);
          for (let i = 0; i < seconds.length; i += 3) {
            const chunk = seconds.slice(i, i + 3);
            const alignment = BigInt(i);
            joins.write(
              createFrame(
                [INDEX, createIndex(chunk, alignment)],
                [DATA, createData(chunk, alignment)],
              ),
            );
          }
          const blocks = [BLOCK, BLOCK + 1, BLOCK + 2, BLOCK + 3];
          [INDEX, DATA].forEach((ch) => {
            const series = seriesOf(store, ch, ...blocks);
            expect(series.length).toBeGreaterThan(blocks.length);
            expect(touches(series)).not.toContain(false);
          });
        },
      );

      it("should continue the samples of a read when a stream joins mid-run", () => {
        const { store, joins } = createJoins();
        fillRead(store, [1, 2]);
        joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
        joins.write(
          createFrame(
            [INDEX, createIndex([3, 4], 2n)],
            [DATA, createData([30, 40], 2n)],
          ),
        );
        [INDEX, DATA].forEach((ch) =>
          expect(touches(seriesOf(store, ch, BLOCK))).toEqual([true]),
        );
      });

      it("should keep a run apart from a read's samples of the run before it", () => {
        const { store, joins } = createJoins();
        fillRead(store, [1, 2]);
        joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
        joins.write(
          createFrame(
            [INDEX, createIndex([3, 4], NEXT_DOMAIN)],
            [DATA, createData([30, 40], NEXT_DOMAIN)],
          ),
        );
        [INDEX, DATA].forEach((ch) =>
          expect(touches(seriesOf(store, ch, BLOCK))).toEqual([false]),
        );
      });
    });

    it("should keep the clock of the streamed samples", () => {
      const { store } = createJoined();
      expect(leadingOf(store, DATA)?.clock).toBe(INDEX);
    });

    it("should send back only a data member whose alignment has no index samples", () => {
      const { store, joins } = createJoined();
      const { waiting } = joins.write(createFrame([DATA, createData([90], 50n)]));
      expect(waiting).toEqual(new Set([INDEX]));
      expect(keysOf(joins)).toEqual([DATA]);
      expect(joins.joined(INDEX)).toBe(true);
      expect(store.open(DATA)).toBeNull();
    });

    it("should stream on when the stream changes a member's data type", () => {
      const { store, joins } = createJoined();
      const { waiting } = joins.write(
        createFrame(
          [INDEX, createIndex([3], 2n)],
          [
            DATA,
            new Series({ data: new Float64Array([30]), alignment: 2n, clock: INDEX }),
          ],
        ),
      );
      expect(waiting.size).toBe(0);
      expect(keysOf(joins)).toEqual([]);
      expect(
        seriesOf(store, DATA, BLOCK).map((s) => [
          s.dataType,
          Array.from(s).map(Number),
        ]),
      ).toEqual([
        [DataType.FLOAT32, [10, 20]],
        [DataType.FLOAT64, [30]],
      ]);
    });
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

    it("should send back every join on a change to every channel", () => {
      const { joins } = createJoined();
      expect(joins.invalidate()).toEqual(new Set([INDEX]));
      expect(keysOf(joins)).toEqual([INDEX, DATA]);
    });

    describe("missed", () => {
      // Joins both members, streams the samples at seconds 1 to 4 and 7 to 8, and
      // outdates the span of seconds 5 and 6 that the stream missed. Another writer
      // wrote the missed samples, so the samples at 7 and 8 continue the alignments
      // of the ones before, and the join covers the span.
      const createMissed = () => {
        const { store, joins } = createJoins();
        store.setChannel(
          new channel.Channel({
            key: INDEX,
            name: "time",
            dataType: DataType.TIMESTAMP,
            isIndex: true,
          }).payload,
        );
        store.setChannel(
          new channel.Channel({
            key: DATA,
            name: "data",
            dataType: DataType.FLOAT32,
            index: INDEX,
          }).payload,
        );
        joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
        joins.write(
          createFrame(
            [INDEX, createIndex([1, 2, 3, 4], 0n)],
            [DATA, createData([10, 20, 30, 40], 0n, spanOf([1, 2, 3, 4]))],
          ),
        );
        joins.write(
          createFrame(
            [INDEX, createIndex([7, 8], 4n)],
            [DATA, createData([70, 80], 4n, spanOf([7, 8]))],
          ),
        );
        const missed = new TimeRange(at(5), at(7));
        joins.invalidate(INDEX, missed, true);
        joins.invalidate(DATA, missed, true);
        return { store, joins };
      };

      it("should keep the samples before the missed span", () => {
        const { store } = createMissed();
        for (const ch of [INDEX, DATA]) {
          const block = store.raw(ch, BLOCK);
          expect(block.coveredEnd).toEqual(at(5));
          expect(block.count(INDEX)).toBe(4);
          expect(block.fetched.map((s) => s.length)).toEqual([4]);
        }
        expect(Array.from(store.raw(DATA, BLOCK).fetched[0])).toEqual([10, 20, 30, 40]);
      });

      it("should number the samples after the span past the kept samples", () => {
        const { store, joins } = createMissed();
        expect(keysOf(joins)).toEqual([INDEX, DATA]);
        // The stream delivers a sample while the members wait for their read.
        joins.write(
          createFrame([INDEX, createIndex([9], 6n)], [DATA, createData([90], 6n)]),
        );
        // The catch-up read fetches from the coverage end of the block.
        const waits = waitsOf(joins, INDEX, DATA);
        const seconds = [5, 6, 7, 8, 9];
        const read = spanOf(seconds);
        const alignment = block.alignmentOf(BLOCK, 4);
        store
          .raw(INDEX, BLOCK)
          .fill([createIndex(seconds, alignment)], read.end, countsOf(9));
        store
          .raw(DATA, BLOCK)
          .fill(
            [createData([50, 60, 70, 80, 90], alignment, read)],
            read.end,
            countsOf(9),
          );
        joins.landed(INDEX, waits);
        joins.write(
          createFrame([INDEX, createIndex([10], 7n)], [DATA, createData([100], 7n)]),
        );
        const values = seriesOf(store, DATA, BLOCK).flatMap((s) => Array.from(s));
        expect(values).toEqual([10, 20, 30, 40, 50, 60, 70, 80, 90, 100]);
        expect(leadingOf(store, DATA)?.alignment).toBe(block.alignmentOf(BLOCK, 9));
        expect(store.raw(INDEX, BLOCK).count(INDEX)).toBe(10);
      });

      it("should drop the block when the span starts before its samples", () => {
        const { store, joins } = createJoins();
        store.setChannel(
          new channel.Channel({
            key: INDEX,
            name: "time",
            dataType: DataType.TIMESTAMP,
            isIndex: true,
          }).payload,
        );
        joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
        joins.write(createFrame([INDEX, createIndex([1, 2], 0n)]));
        joins.invalidate(INDEX, new TimeRange(RANGE.start, at(1)), true);
        const block = store.raw(INDEX, BLOCK);
        expect(block.fetched).toEqual([]);
        expect(block.coveredEnd).toEqual(RANGE.start);
      });

      it("should send back a waiting join whose read began before the span", () => {
        const { store, joins } = createJoins();
        const waits = waitsOf(joins, INDEX, DATA);
        joins.write(
          createFrame(
            [INDEX, createIndex([1, 2], 0n)],
            [DATA, createData([10, 20], 0n)],
          ),
        );
        joins.write(
          createFrame(
            [INDEX, createIndex([5, 6], 4n)],
            [DATA, createData([50, 60], 4n)],
          ),
        );
        expect(joins.invalidate(INDEX, new TimeRange(at(3), at(5)), true)).toEqual(
          new Set([INDEX]),
        );
        joins.landed(INDEX, waits);
        expect(keysOf(joins)).toEqual([INDEX, DATA]);
        expect(store.raw(INDEX, BLOCK).fetched).toEqual([]);
      });

      it.each([
        ["its index is joined", INDEX],
        ["its index waits", DATA],
      ])("should send back a data member that waits while %s", (_, landed) => {
        const { joins } = createJoins();
        joins.landed(INDEX, waitsOf(joins, landed));
        const waits = waitsOf(joins, DATA);
        expect(joins.invalidate(DATA, new TimeRange(at(3), at(5)), true)).toEqual(
          new Set([INDEX]),
        );
        joins.landed(INDEX, waits);
        expect(keysOf(joins)).toContain(DATA);
      });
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
      joins.landed(INDEX, waitsOf(joins, INDEX, DATA));
      joins.flush(DATA);
      expect(joins.bounced(DATA)).toBe(true);
    });

    it("should be false for a member that placed a sample before it waited", () => {
      const { joins } = createJoined();
      joins.flush(DATA);
      expect(joins.bounced(DATA)).toBe(false);
    });
  });

  describe("catchUpFrom", () => {
    it("should start an index member's read at its first held sample", () => {
      const { joins } = createJoins();
      joins.write(createFrame([INDEX, createIndex([1], 0n)]));
      expect(joins.catchUpFrom(INDEX, at(1000))).toBe(BLOCK);
    });

    it("should start a data member's read at its first held time range", () => {
      const { joins } = createJoins();
      joins.write(createFrame([DATA, createData([10], 0n, spanOf([1]))]));
      expect(joins.catchUpFrom(DATA, at(1000))).toBe(BLOCK);
    });

    it("should start an untimed data member's read at the given time", () => {
      const { joins } = createJoins();
      joins.write(createFrame([DATA, createData([10], 0n)]));
      const later = at(1000);
      expect(joins.catchUpFrom(DATA, later)).toBe(joins.catchUpFrom(INDEX, later));
      expect(joins.catchUpFrom(DATA, later)).toBeGreaterThan(BLOCK);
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
      expect(joins.has(INDEX)).toBe(false);
      expect(store.open(DATA)).toBeNull();
      expect(keysOf(joins)).toEqual([]);
    });
  });

  describe("held", () => {
    it("should give held samples the stamps and stretch of their index samples", () => {
      const { joins } = createJoins();
      joins.write(
        createFrame(
          [INDEX, createIndex([1, 2, 3], NEXT_DOMAIN)],
          [DATA, createData([10, 20, 30], NEXT_DOMAIN)],
        ),
      );
      const [data] = joins.held(DATA);
      expect(Array.from(data.time!)).toEqual([1, 2, 3].map((s) => at(s).valueOf()));
      expect(data.stretch).toBe(1n);
      const [index] = joins.held(INDEX);
      expect(index.time).toBe(index.series);
      expect(index.stretch).toBe(1n);
    });

    it("should not time held samples whose index samples have not streamed", () => {
      const { joins } = createJoins();
      joins.write(createFrame([DATA, createData([10, 20], 0n)]));
      expect(joins.held(DATA).map((h) => h.time)).toEqual([undefined]);
    });

    it("should give the samples of a waiting member the stamps of a joined index", () => {
      const { joins } = createJoins();
      joins.landed(INDEX, waitsOf(joins, INDEX));
      joins.write(
        createFrame(
          [INDEX, createIndex([1, 2], NEXT_DOMAIN)],
          [DATA, createData([10, 20], NEXT_DOMAIN)],
        ),
      );
      expect(joins.joined(INDEX)).toBe(true);
      expect(joins.joined(DATA)).toBe(false);
      const held = joins.held(DATA);
      expect(held.map((h) => Array.from(h.time!))).toEqual([
        [1, 2].map((s) => at(s).valueOf()),
      ]);
      expect(held.map((h) => h.stretch)).toEqual([1n]);
    });

    it("should time held samples that span two held index series", () => {
      const { joins } = createJoins();
      joins.write(
        createFrame(
          [INDEX, createIndex([1, 2], 0n)],
          [DATA, createData([10, 20, 30, 40], 0n)],
        ),
      );
      joins.write(createFrame([INDEX, createIndex([3, 4], 2n)]));
      expect(joins.held(DATA).map((h) => Array.from(h.time ?? []))).toEqual([
        [1, 2, 3, 4].map((s) => at(s).valueOf()),
      ]);
    });

    it("should cut the samples of a waiting member that span two index series", () => {
      const { joins } = createJoined();
      joins.flush(DATA);
      joins.write(createFrame([INDEX, createIndex([3, 4], 2n)]));
      joins.write(createFrame([INDEX, createIndex([5, 6], 4n)]));
      joins.write(createFrame([DATA, createData([30, 40, 50, 60], 2n)]));
      const held = joins.held(DATA);
      expect(held.flatMap((h) => Array.from(h.series).map(Number))).toEqual([
        30, 40, 50, 60,
      ]);
      expect(held.flatMap((h) => Array.from(h.time!))).toEqual(
        [3, 4, 5, 6].map((s) => at(s).valueOf()),
      );
      expect(held.map((h) => h.series.alignment)).toEqual([
        block.alignmentOf(BLOCK, 2),
        block.alignmentOf(BLOCK, 4),
      ]);
    });
  });

  describe("clocks", () => {
    it("should keep the clock of held series that end cuts", () => {
      const { joins } = createJoins();
      joins.write(
        createFrame(
          [INDEX, createIndex([1, 2, 3], 0n)],
          [DATA, createData([10, 20, 30], 0n)],
        ),
      );
      const whole = joins.held(DATA);
      const cut = joins.held(DATA, at(2));
      expect(whole.map(({ series }) => series.clock)).toEqual([INDEX]);
      expect(cut.map(({ series }) => series.length)).toEqual([1]);
      expect(cut.map(({ series }) => series.clock)).toEqual([INDEX]);
      expect(joins.held(INDEX, at(2)).map(({ series }) => series.clock)).toEqual([
        INDEX,
      ]);
    });
  });
});
