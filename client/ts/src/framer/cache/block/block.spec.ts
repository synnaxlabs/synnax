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
  Series,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { block as cacheBlock } from "@/framer/cache/block";
import { dynamic } from "@/framer/cache/dynamic";
import { grid } from "@/framer/cache/grid";

const seconds = (s: number): TimeStamp => TimeStamp.seconds(s);

const createValues = (
  alignment: bigint,
  values: number[],
  timeRange: TimeRange = seconds(1).range(seconds(2)),
): Series => new Series({ data: new Float32Array(values), alignment, timeRange });

const blockAlignment = (index: number, offset: number): bigint =>
  (BigInt(index) << 32n) | BigInt(offset);

describe("block", () => {
  describe("rawTile", () => {
    it("should return the index of the raw block that holds a timestamp", () => {
      const span = grid.tileSpan(cacheBlock.RAW_LEVEL);
      expect(cacheBlock.rawTile(TimeStamp.ZERO)).toBe(0);
      expect(cacheBlock.rawTile(new TimeStamp(span.valueOf() - 1n))).toBe(0);
      expect(cacheBlock.rawTile(new TimeStamp(span.valueOf()))).toBe(1);
      expect(cacheBlock.rawTile(new TimeStamp(span.valueOf() * 7n + 5n))).toBe(7);
    });

    it("should round the index of a timestamp before the epoch down", () => {
      expect(cacheBlock.rawTile(new TimeStamp(-1n))).toBe(-1);
    });
  });

  describe("rawKey", () => {
    it("should key a raw block by channel and index", () => {
      expect(cacheBlock.rawKey(12, 3)).toBe("12/raw/3");
    });
  });

  describe("alignment space", () => {
    // Returns the fetched series of clock 0 after the block takes a, then b.
    const fill = (a: Series, b: Series): readonly Series[] => {
      const block = new cacheBlock.Raw(3, 0);
      block.fill([a], seconds(4));
      block.fill([b], seconds(4));
      return block.fetchedOf(0);
    };

    it("should put series of one number with meeting spans in one space", () => {
      const a = createValues(
        blockAlignment(3, 0),
        [1, 2],
        seconds(1).range(seconds(3)),
      );
      const b = createValues(
        blockAlignment(3, 1),
        [9, 3],
        seconds(2).range(seconds(4)),
      );
      const [first, second, ...rest] = fill(a, b);
      expect(rest).toHaveLength(0);
      expect(first).toBe(a);
      expect(second.alignment).toBe(blockAlignment(3, 2));
      expect(Array.from(second)).toEqual([3]);
    });

    it("should put series of two numbers in two spaces", () => {
      const a = createValues(blockAlignment(3, 0), [1], seconds(1).range(seconds(3)));
      const b = createValues(blockAlignment(4, 0), [1], seconds(1).range(seconds(3)));
      expect(fill(a, b)).toEqual([a, b]);
    });

    it("should put a series with no time range in each space of its number", () => {
      const a = createValues(blockAlignment(3, 0), [1], seconds(1).range(seconds(3)));
      const b = createValues(blockAlignment(3, 0), [1], TimeRange.ZERO);
      expect(fill(a, b)).toEqual([a]);
    });
  });

  describe("split", () => {
    const span = grid.tileSpan(cacheBlock.RAW_LEVEL);
    // Returns index samples at the given offsets from the start of raw block 0.
    const createIndex = (alignment: bigint, ...ms: number[]): Series =>
      new Series({
        data: new BigInt64Array(ms.map((m) => TimeSpan.milliseconds(m).valueOf())),
        dataType: DataType.TIMESTAMP,
        alignment,
        timeRange: new TimeRange(0n, span.mult(3).valueOf()),
      });

    it("should put each series of a read in the raw block of its own stamps", () => {
      const edge = Number(span.milliseconds);
      const reads = [
        [0, 1, 2],
        [edge, edge + 1, edge + 2],
      ].map((ms) => createIndex(500n, ...ms));
      const values = reads.map((t, i) =>
        createValues(
          500n,
          [1, 2, 3].map((v) => v + 6 * i),
          t.timeRange,
        ),
      );
      const parts = cacheBlock.split(values, reads);
      expect(parts.get(0)?.series.flatMap((s) => Array.from(s))).toEqual([1, 2, 3]);
      expect(parts.get(1)?.series.flatMap((s) => Array.from(s))).toEqual([7, 8, 9]);
    });

    it("should split series at block edges and keep their Core alignments", () => {
      const edge = Number(span.milliseconds);
      const ts = createIndex(500n, 1, edge - 1, edge, 2 * edge + 1);
      const values = createValues(500n, [1, 2, 3, 4], ts.timeRange);
      const parts = [...cacheBlock.split([values], [ts]).values()];
      expect(parts.map((p) => p.series.map((s) => Array.from(s)))).toEqual([
        [[1, 2]],
        [[3]],
        [[4]],
      ]);
      expect(parts.map((p) => p.series[0].alignment)).toEqual([500n, 502n, 503n]);
      expect(parts.map((p) => p.timestamps[0].alignment)).toEqual([500n, 502n, 503n]);
      expect(parts.map((p) => p.timestamps[0].timeRange)).toEqual([
        new TimeRange(0n, span.valueOf()),
        new TimeRange(span.valueOf(), span.mult(2).valueOf()),
        new TimeRange(span.mult(2).valueOf(), span.mult(3).valueOf()),
      ]);
    });

    it("should keep the unit of a cut series", () => {
      const ts = createIndex(500n, 1, Number(span.milliseconds) + 1);
      const unit = { unitKey: 2, unit: "V", targetUnit: "psi" };
      const values = new Series({
        data: new Float32Array([1, 2]),
        alignment: 500n,
        timeRange: ts.timeRange,
        ...unit,
      });
      const parts = [...cacheBlock.split([values], [ts]).values()];
      expect(parts).toHaveLength(2);
      parts.forEach((p) => expect(p.series[0]).toMatchObject(unit));
    });

    it("should give each block of a cut series its own buffer", () => {
      const edge = Number(span.milliseconds);
      const ts = createIndex(500n, 1, edge + 1);
      const parts = [
        ...cacheBlock.split([createValues(500n, [1, 2], ts.timeRange)], [ts]).values(),
      ];
      const buffers = parts.flatMap((p) => [p.timestamps[0], p.series[0]]);
      buffers.forEach((s) =>
        expect(s.buffer.byteLength).toBe(s.byteCapacity.valueOf()),
      );
    });

    it("should make parts only for the blocks that hold samples", () => {
      const edge = Number(span.milliseconds);
      const ts = createIndex(500n, 1, 2 * edge + 1);
      const parts = cacheBlock.split([createValues(500n, [1, 2], ts.timeRange)], [ts]);
      expect([...parts.keys()]).toEqual([0, 2]);
    });

    it("should keep a series in one block as it is", () => {
      const ts = createIndex(500n, 1, 2);
      const values = createValues(500n, [1, 2], ts.timeRange);
      const [part] = cacheBlock.split([values], [ts]).values();
      expect(part.series[0].buffer).toBe(values.buffer);
    });

    it("should pair each series of a repeated Core number with its own stamps", () => {
      const ts = [createIndex(500n, 1, 2), createIndex(500n, 3, 4)];
      const values = [
        createValues(500n, [1, 2], ts[0].timeRange),
        createValues(500n, [3, 4], ts[1].timeRange),
      ];
      const [part] = cacheBlock.split(values, ts).values();
      expect(part.series.map((s) => Array.from(s))).toEqual([
        [1, 2],
        [3, 4],
      ]);
      expect(part.timestamps.map((t) => Array.from(t))).toEqual([
        [1, 2].map((m) => TimeSpan.milliseconds(m).valueOf()),
        [3, 4].map((m) => TimeSpan.milliseconds(m).valueOf()),
      ]);
    });

    it("should split a channel's own stamps once", () => {
      const ts = createIndex(500n, 1, 2);
      const [part] = cacheBlock.split([ts], [ts]).values();
      expect(part.series[0].buffer).toBe(part.timestamps[0].buffer);
    });
  });

  describe("Raw", () => {
    const fetched = (offset: number, values: number[], tr: TimeRange): Series =>
      createValues(blockAlignment(0, offset), values, tr);

    it("should span one raw tile of the grid", () => {
      const block = new cacheBlock.Raw(1, 3);
      expect(block.range).toEqual(
        new TimeRange(
          grid.tileSpan(cacheBlock.RAW_LEVEL).mult(3),
          grid.tileSpan(cacheBlock.RAW_LEVEL).mult(4),
        ),
      );
      expect(block.coveredEnd).toEqual(block.range.start);
    });

    describe("covers", () => {
      it("should cover nothing before a fill", () => {
        const block = new cacheBlock.Raw(1, 0);
        expect(block.covers(seconds(1).range(seconds(2)))).toBe(false);
      });

      it("should cover a read that ends at or before the covered end", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.fill([], seconds(10));
        expect(block.covers(seconds(1).range(seconds(10)))).toBe(true);
        expect(block.covers(seconds(9).range(seconds(11)))).toBe(false);
      });

      it("should cover a read past the block once the whole block is covered", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.fill([], block.range.end);
        expect(block.covers(seconds(1).range(seconds(200)))).toBe(true);
      });
    });

    describe("trim", () => {
      it("should drop the series that end by the start and cover from it", () => {
        const block = new cacheBlock.Raw(1, 0);
        const kept = fetched(2, [3, 4], seconds(3).range(seconds(5)));
        block.fill(
          [fetched(0, [1, 2], seconds(1).range(seconds(3))), kept],
          seconds(5),
        );
        block.trim(0, seconds(3));
        expect(block.fetched).toEqual([kept]);
        expect(block.covers(seconds(3).range(seconds(5)))).toBe(true);
        expect(block.covers(seconds(1).range(seconds(5)))).toBe(false);
      });
    });

    describe("split", () => {
      it("should split the series that holds the alignment into two views", () => {
        const block = new cacheBlock.Raw(1, 0);
        const whole = fetched(0, [1, 2, 3, 4], seconds(1).range(seconds(5)));
        block.fill([whole], seconds(5));
        block.split(0, blockAlignment(0, 1), seconds(2));
        const [head, tail] = block.fetched;
        expect(Array.from(head)).toEqual([1]);
        expect(head.timeRange).toEqual(seconds(1).range(seconds(2)));
        expect(Array.from(tail)).toEqual([2, 3, 4]);
        expect(tail.alignment).toBe(blockAlignment(0, 1));
        expect(tail.timeRange).toEqual(seconds(2).range(seconds(5)));
        expect(tail.data.buffer).toBe(whole.data.buffer);
      });

      it("should keep the clock of the series in both views", () => {
        const block = new cacheBlock.Raw(1, 0);
        const whole = new Series({
          data: new Float32Array([1, 2]),
          alignment: blockAlignment(0, 0),
          timeRange: seconds(1).range(seconds(3)),
          clock: 7,
        });
        block.fill([whole], seconds(3));
        block.split(7, blockAlignment(0, 1), seconds(2));
        expect(block.fetched.map((s) => s.clock)).toEqual([7, 7]);
      });
    });

    describe("fill", () => {
      it("should record the covered end and the samples before it", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.fill([fetched(0, [1, 2], seconds(1).range(seconds(3)))], seconds(5));
        expect(block.coveredEnd).toEqual(seconds(5));
        expect(block.fetched.flatMap((s) => Array.from(s))).toEqual([1, 2]);
      });

      it("should stamp the first fill only", () => {
        const block = new cacheBlock.Raw(1, 0);
        expect(block.fetchedAt).toEqual(TimeStamp.ZERO);
        block.fill([], seconds(5));
        const first = block.fetchedAt;
        expect(first.after(TimeStamp.ZERO)).toBe(true);
        block.fill([], seconds(9));
        expect(block.fetchedAt).toBe(first);
      });

      it("should keep the series it already holds when a tail overlaps them", () => {
        const block = new cacheBlock.Raw(1, 0);
        const head = fetched(0, [1, 2, 3], seconds(1).range(seconds(4)));
        block.fill([head], seconds(3));
        block.fill([fetched(2, [3, 4], seconds(3).range(seconds(5)))], seconds(6));
        expect(block.fetched[0]).toBe(head);
        expect(block.fetched.flatMap((s) => Array.from(s))).toEqual([1, 2, 3, 4]);
      });

      it("should start a trimmed series where the series before it ends", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.fill([fetched(0, [1, 2, 3], seconds(1).range(seconds(4)))], seconds(3));
        block.fill([fetched(2, [3, 4], seconds(3).range(seconds(5)))], seconds(6));
        expect(block.fetched[1].timeRange).toEqual(seconds(4).range(seconds(5)));
        expect(block.fetched[1].alignment).toBe(blockAlignment(0, 3));
      });

      it("should end a trimmed series where the series after it starts", () => {
        const block = new cacheBlock.Raw(1, 0);
        const next = fetched(4, [5, 6], seconds(5).range(seconds(7)));
        block.fill(
          [
            fetched(0, [1, 2], seconds(1).range(seconds(3))),
            fetched(2, [3, 4], seconds(3).range(seconds(5))),
            next,
          ],
          seconds(3),
        );
        // The Core's series edges moved, so the tail's first series runs into the next.
        block.fill([fetched(2, [3, 4, 5], seconds(3).range(seconds(6)))], seconds(6));
        expect(block.fetched[1].timeRange).toEqual(seconds(3).range(seconds(5)));
        expect(block.fetched[2]).toBe(next);
        expect(block.fetched.flatMap((s) => Array.from(s))).toEqual([1, 2, 3, 4, 5, 6]);
      });
    });

    describe("expire", () => {
      it("should drop the fetched samples, their coverage, and the seal", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.fill([fetched(0, [1], seconds(1).range(seconds(2)))], seconds(5));
        block.sealed = true;
        expect(block.expire()).toBe(true);
        expect(block.fetched).toEqual([]);
        expect(block.coveredEnd).toEqual(block.range.start);
        expect(block.sealed).toBe(false);
      });

      it("should report a block with nothing to drop", () => {
        expect(new cacheBlock.Raw(1, 0).expire()).toBe(false);
      });
    });

    describe("seriesIn", () => {
      it("should return the fetched series that overlap a range", () => {
        const block = new cacheBlock.Raw(1, 0);
        const early = fetched(0, [1], seconds(1).range(seconds(2)));
        const late = fetched(1, [2], seconds(8).range(seconds(9)));
        block.fill([early, late], seconds(9));
        expect(block.seriesIn(seconds(7).range(seconds(20)))).toEqual([late]);
      });

      it("should return the open buffer after the fetched series", () => {
        const block = new cacheBlock.Raw(1, 0);
        const early = fetched(0, [1], seconds(1).range(seconds(2)));
        block.fill([early], seconds(4));
        const buffer = new dynamic.Dynamic({ dynamicBufferSize: 10 });
        buffer.write(
          new MultiSeries([createValues(9n, [1, 2], seconds(4).range(seconds(6)))]),
        );
        block.buffer = buffer;
        expect(block.seriesIn(seconds(0).range(seconds(20)))).toEqual([
          early,
          buffer.leadingBuffer,
        ]);
      });

      it("should judge the open buffer by the span of its samples", () => {
        const block = new cacheBlock.Raw(1, 0);
        const buffer = new dynamic.Dynamic({ dynamicBufferSize: 10 });
        buffer.write(
          new MultiSeries([createValues(9n, [1, 2], seconds(4).range(seconds(6)))]),
        );
        block.buffer = buffer;
        expect(block.seriesIn(seconds(7).range(seconds(20)))).toEqual([]);
        expect(block.seriesIn(seconds(5).range(seconds(20)))).toEqual([
          buffer.leadingBuffer,
        ]);
      });
    });

    describe("clocks", () => {
      const createOn = (
        clock: number,
        offset: number,
        values: number[],
        tr: TimeRange,
      ): Series =>
        new Series({
          data: new Float32Array(values),
          alignment: blockAlignment(0, offset),
          timeRange: tr,
          clock,
        });

      // Returns the stamp block of the clock, with stamps at the seconds.
      const createStamps = (clock: number, ...at: number[]): cacheBlock.Raw => {
        const block = new cacheBlock.Raw(clock, 0);
        const end = seconds(at[at.length - 1]).add(1n);
        block.fill(
          [
            new Series({
              data: new BigInt64Array(at.map((s) => seconds(s).valueOf())),
              dataType: DataType.TIMESTAMP,
              alignment: blockAlignment(0, 0),
              timeRange: seconds(at[0]).range(end),
              clock,
            }),
          ],
          end,
        );
        return block;
      };

      it("should keep the series of two clocks in spaces of their own", () => {
        const block = new cacheBlock.Raw(3, 0);
        const a = createOn(1, 0, [1, 2], seconds(1).range(seconds(3)));
        const b = createOn(2, 0, [3, 4], seconds(4).range(seconds(6)));
        block.fill([a, b], seconds(6));
        expect(block.fetched).toEqual([a, b]);
        expect(block.fetchedOf(2)).toEqual([b]);
        expect([...block.clocks]).toEqual([1, 2]);
      });

      it("should know a clock that a fill covers with no samples", () => {
        const block = new cacheBlock.Raw(3, 0);
        block.fill([], seconds(3), [1]);
        block.fill([], seconds(5), [2]);
        expect([...block.clocks]).toEqual([1, 2]);
      });

      it("should hold a key on two clocks in one block in two spaces", () => {
        // A handoff: the key's writer moves from clock 1 to clock 2 inside the block.
        const block = new cacheBlock.Raw(3, 0);
        const before = createOn(1, 0, [1, 2], seconds(1).range(seconds(3)));
        const after = createOn(2, 0, [3, 4], seconds(3).range(seconds(5)));
        block.fill([before], seconds(3), [1]);
        block.fill([after], seconds(5), [2]);
        expect(block.seriesIn(TimeRange.MAX)).toEqual([before, after]);
        expect(block.fetchedOf(1)).toEqual([before]);
        expect(block.fetchedOf(2)).toEqual([after]);
      });

      it("should keep a repeated number with other stamps in a space of its own", () => {
        const block = new cacheBlock.Raw(3, 0);
        const first = createOn(1, 0, [1, 2], seconds(1).range(seconds(3)));
        // The Core's number wrapped, so the alignments come back with later stamps.
        const again = createOn(1, 0, [5, 6], seconds(10).range(seconds(12)));
        block.fill([first], seconds(3));
        block.fill([again], seconds(12));
        expect(block.fetchedOf(1)).toEqual([first, again]);
      });

      it("should keep one copy of a clock's series for an alignment range", () => {
        const block = new cacheBlock.Raw(3, 0);
        const a = createOn(1, 0, [1, 2], seconds(1).range(seconds(3)));
        block.fill([a], seconds(3));
        block.fill([createOn(1, 0, [1, 2], seconds(1).range(seconds(3)))], seconds(3));
        expect(block.fetchedOf(1)).toEqual([a]);
      });

      it("should give the series of every clock in time order", () => {
        const block = new cacheBlock.Raw(3, 0);
        const a1 = createOn(1, 0, [1], seconds(1).range(seconds(2)));
        const b = createOn(2, 0, [2], seconds(3).range(seconds(4)));
        const a2 = createOn(1, 1, [3], seconds(5).range(seconds(6)));
        block.fill([a1, a2, b], seconds(6));
        expect(block.seriesIn(TimeRange.MAX)).toEqual([a1, b, a2]);
      });

      it("should end each clock's series at the end of a range by its own stamps", () => {
        const stamps = new Map([
          [1, createStamps(1, 1, 2, 3, 4)],
          [2, createStamps(2, 1, 3, 5, 7)],
        ]);
        const block = new cacheBlock.Raw(3, 0);
        const a = createOn(1, 0, [10, 11, 12, 13], seconds(1).range(seconds(5)));
        const b = createOn(2, 0, [20, 21, 22, 23], seconds(1).range(seconds(8)));
        block.fill([a, b], seconds(8));
        const cut = block.seriesIn(seconds(0).range(seconds(4)), (c) => stamps.get(c));
        expect(cut.map((s) => Array.from(s))).toEqual([
          [10, 11, 12],
          [20, 21],
        ]);
      });

      it("should split and trim at a floor of one clock only", () => {
        const block = new cacheBlock.Raw(3, 0);
        const a = createOn(1, 0, [1, 2, 3, 4], seconds(1).range(seconds(5)));
        const b = createOn(2, 0, [5, 6, 7, 8], seconds(1).range(seconds(5)));
        block.fill([a, b], seconds(5));
        block.split(1, blockAlignment(0, 2), seconds(3));
        block.trim(1, seconds(3));
        expect(block.fetchedOf(1).map((s) => Array.from(s))).toEqual([[3, 4]]);
        expect(block.fetchedOf(2)).toEqual([b]);
      });

      it("should truncate each clock at the stamps of its own clock", () => {
        const stamps = new Map([
          [1, createStamps(1, 1, 2, 3, 4)],
          [2, createStamps(2, 1, 4)],
        ]);
        const block = new cacheBlock.Raw(3, 0);
        const a = createOn(1, 0, [1, 2, 3, 4], seconds(1).range(seconds(5)));
        const b = createOn(2, 0, [5, 6], seconds(1).range(seconds(5)));
        block.fill([a, b], seconds(5));
        const cut = block.truncate(seconds(3), (s) => stamps.get(s.clock)?.stampsOf(s));
        expect(cut).toBe(true);
        expect(block.fetchedOf(1).map((s) => Array.from(s))).toEqual([[1, 2]]);
        expect(block.fetchedOf(2).map((s) => Array.from(s))).toEqual([[5]]);
        expect(block.coveredEnd).toEqual(seconds(3));
      });

      it("should leave the block alone when a cut series has no stamps", () => {
        const block = new cacheBlock.Raw(3, 0);
        const a = createOn(1, 0, [1, 2, 3, 4], seconds(1).range(seconds(5)));
        block.fill([a], seconds(5));
        expect(block.truncate(seconds(3), () => undefined)).toBe(false);
        expect(block.fetchedOf(1)).toEqual([a]);
        expect(block.coveredEnd).toEqual(seconds(5));
      });
    });

    // Returns the stamps of clock 5 at the seconds, from the block offset.
    const createStamps = (offset: number, ...at: number[]): Series =>
      new Series({
        data: new BigInt64Array(at.map((x) => seconds(x).valueOf())),
        dataType: DataType.TIMESTAMP,
        alignment: blockAlignment(0, offset),
        timeRange: seconds(at[0]).range(seconds(at[at.length - 1]).add(1n)),
        clock: 5,
      });

    const createOn = (offset: number, length: number): Series =>
      new Series({
        data: new Float32Array(length),
        alignment: blockAlignment(0, offset),
        clock: 5,
      });

    describe("stampsOf", () => {
      it("should return the stamps at the block offsets of the series", () => {
        const block = new cacheBlock.Raw(5, 0);
        block.fill([createStamps(0, 1, 2, 3, 4)], seconds(5));
        const stamps = block.stampsOf(createOn(1, 2));
        expect(Array.from(stamps!)).toEqual(
          [seconds(2), seconds(3)].map((t) => t.valueOf()),
        );
        expect(stamps?.alignment).toBe(blockAlignment(0, 1));
      });

      it("should join the stamps of two fetched series", () => {
        const block = new cacheBlock.Raw(5, 0);
        block.fill([createStamps(0, 1, 2), createStamps(2, 3, 4)], seconds(5));
        const stamps = block.stampsOf(createOn(1, 2));
        expect(Array.from(stamps!)).toEqual(
          [seconds(2), seconds(3)].map((t) => t.valueOf()),
        );
      });

      it("should return the stamps the stream writes into the block", () => {
        const block = new cacheBlock.Raw(5, 0);
        block.buffer = new dynamic.Dynamic({ dynamicBufferSize: 10 });
        block.buffer.write(new MultiSeries([createStamps(0, 1, 2, 3)]));
        const stamps = block.stampsOf(createOn(2, 1));
        expect(Array.from(stamps!)).toEqual([seconds(3).valueOf()]);
      });

      it("should return undefined when the block holds no stamp at an offset", () => {
        const block = new cacheBlock.Raw(5, 0);
        block.fill([createStamps(0, 1, 2, 3)], seconds(4));
        expect(block.stampsOf(createOn(2, 2))).toBeUndefined();
        expect(new cacheBlock.Raw(5, 0).stampsOf(createOn(0, 1))).toBeUndefined();
      });
    });

    describe("addStamps", () => {
      it("should find a slice of a read after stamps that the stream brought", () => {
        const block = new cacheBlock.Raw(5, 0);
        block.addStamps(createStamps(2, 3, 4, 5));
        // A slice keeps the time range of the whole read.
        block.addStamps(createStamps(0, 1, 2, 3, 4, 5, 6, 7, 8).slice(5));
        expect(Array.from(block.stampsOf(createOn(5, 3))!)).toEqual(
          [seconds(6), seconds(7), seconds(8)].map((t) => t.valueOf()),
        );
      });

      it("should return the stamps that came with other channels' samples", () => {
        const block = new cacheBlock.Raw(5, 0);
        block.addStamps(createStamps(0, 1, 2, 3));
        expect(Array.from(block.stampsOf(createOn(1, 2))!)).toEqual(
          [seconds(2), seconds(3)].map((t) => t.valueOf()),
        );
      });

      it("should claim no coverage for the stamps", () => {
        const block = new cacheBlock.Raw(5, 0);
        block.addStamps(createStamps(0, 1, 2, 3));
        expect(block.coveredEnd).toEqual(block.range.start);
        expect(block.fetched).toEqual([]);
      });

      it("should drop the stamps that a later fill of the block's own samples holds", () => {
        const alone = new cacheBlock.Raw(5, 0);
        alone.fill([createStamps(0, 1, 2, 3, 4)], seconds(5));
        const block = new cacheBlock.Raw(5, 0);
        block.addStamps(createStamps(1, 2, 3));
        block.fill([createStamps(0, 1, 2, 3, 4)], seconds(5));
        expect(block.bytes).toBe(alone.bytes);
        expect(Array.from(block.stampsOf(createOn(1, 2))!)).toEqual(
          [seconds(2), seconds(3)].map((t) => t.valueOf()),
        );
      });

      it.each([
        ["keep the read stamps of a stored clock", channel.MIN_KEY + 5, 2],
        ["drop the read stamps of a calculation's clock", 5, 0],
      ])("should %s when they expire", (_, clock, count) => {
        const block = new cacheBlock.Raw(clock, 0);
        const { data, dataType, alignment, timeRange } = createStamps(0, 1, 2);
        block.fill(
          [new Series({ data, dataType, alignment, timeRange, clock })],
          seconds(3),
        );
        expect(block.expire()).toBe(true);
        expect(block.stampsOf(createOn(0, 2))?.length ?? 0).toBe(count);
        expect(block.covers(seconds(1).range(seconds(3)))).toBe(false);
      });

      it("should keep the stamps when the block's samples expire", () => {
        const block = new cacheBlock.Raw(5, 0);
        block.fill([createStamps(0, 1)], seconds(2));
        block.addStamps(createStamps(1, 2, 3));
        block.expire();
        expect(Array.from(block.stampsOf(createOn(1, 2))!)).toEqual(
          [seconds(2), seconds(3)].map((t) => t.valueOf()),
        );
      });
    });

    describe("unheld", () => {
      it("should return the samples of a piece after the ones the block holds", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.fill([createOn(0, 3)], seconds(4));
        const stamps = createStamps(1, 2, 3, 4, 5);
        expect(block.unheld(createOn(1, 4), stamps).alignment).toBe(
          blockAlignment(0, 3),
        );
        expect(block.unheld(createOn(1, 4), stamps).length).toBe(2);
        expect(block.unheld(createOn(1, 2), stamps.sub(0, 2)).length).toBe(0);
        const later = createOn(3, 2);
        expect(block.unheld(later, createStamps(3, 4, 5))).toBe(later);
      });

      it("should skip the samples of each fetched series that the piece reaches", () => {
        // Sample n is stamped at second n + 1.
        const createTimed = (offset: number, length: number): Series =>
          new Series({
            data: new Float32Array(length),
            alignment: blockAlignment(0, offset),
            timeRange: seconds(offset + 1).range(seconds(offset + length + 1)),
            clock: 5,
          });
        const block = new cacheBlock.Raw(1, 0);
        // A read can return the samples in more than one series.
        block.fill([createTimed(0, 3), createTimed(3, 2)], seconds(6));
        const p = block.unheld(createTimed(1, 6), createStamps(1, 2, 3, 4, 5, 6, 7));
        expect(p.alignment).toBe(blockAlignment(0, 5));
        expect(p.length).toBe(2);
      });

      it("should give the samples it returns the span of their own stamps", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.fill([createOn(0, 3)], seconds(4));
        const p = block.unheld(createOn(1, 4), createStamps(1, 2, 3, 4, 5));
        expect(p.timeRange).toEqual(seconds(4).range(seconds(5).add(1n)));
      });
    });

    describe("timeOf", () => {
      // Returns the block of clock 5, whose stream writes stamps at the seconds 1 to 9,
      // and a block of a channel on that clock, whose stream writes samples from the
      // offset on.
      const createLive = (
        offset: number,
        size = 10,
      ): {
        clock: cacheBlock.Raw;
        data: cacheBlock.Raw;
        write: (n: number) => void;
      } => {
        const clock = new cacheBlock.Raw(5, 0);
        clock.buffer = new dynamic.Dynamic({ dynamicBufferSize: 10 });
        clock.buffer.write(
          new MultiSeries([createStamps(0, 1, 2, 3, 4, 5, 6, 7, 8, 9)]),
        );
        const data = new cacheBlock.Raw(1, 0);
        data.buffer = new dynamic.Dynamic({ dynamicBufferSize: size });
        let at = offset;
        const write = (n: number): void => {
          data.buffer!.write(new MultiSeries([createOn(at, n)]));
          at += n;
        };
        return { clock, data, write };
      };

      const stampsAt = (...at: number[]): bigint[] =>
        at.map((x) => seconds(x).valueOf());

      it("should keep one time series while the stream grows the buffer", () => {
        const { clock, data, write } = createLive(2);
        write(2);
        const first = data.timeOf(data.buffer!.leadingBuffer!, clock);
        expect(Array.from(first!)).toEqual(stampsAt(3, 4));
        write(3);
        const grown = data.timeOf(data.buffer!.leadingBuffer!, clock);
        expect(grown).toBe(first);
        expect(Array.from(grown!)).toEqual(stampsAt(3, 4, 5, 6, 7));
        expect(grown?.alignment).toBe(blockAlignment(0, 2));
        expect(grown?.clock).toBe(5);
      });

      it("should count the bytes of the time series it holds", () => {
        const { clock, data, write } = createLive(2);
        write(2);
        const before = data.bytes;
        data.timeOf(data.buffer!.leadingBuffer!, clock);
        expect(data.bytes).toBe(before + 10 * 8);
        data.buffer = null;
        expect(data.bytes).toBe(0);
      });

      it("should start a new time series when the buffer rolls over", () => {
        const { clock, data, write } = createLive(1, 3);
        write(3);
        const first = data.timeOf(data.buffer!.leadingBuffer!, clock);
        write(2);
        const next = data.timeOf(data.buffer!.leadingBuffer!, clock);
        expect(next).not.toBe(first);
        expect(Array.from(next!)).toEqual(stampsAt(5, 6));
      });

      it("should keep one time series while the clock's buffer rolls over", () => {
        const clock = new cacheBlock.Raw(5, 0);
        const clockBuffer = new dynamic.Dynamic({ dynamicBufferSize: 4 });
        clock.buffer = clockBuffer;
        const stamp = (s: Series): void => {
          const { flushed } = clockBuffer.write(new MultiSeries([s]));
          clock.fill(flushed.series, clock.coveredEnd);
        };
        stamp(createStamps(0, 1, 2, 3, 4));
        const data = new cacheBlock.Raw(1, 0);
        const buffer = new dynamic.Dynamic({ dynamicBufferSize: 10 });
        data.buffer = buffer;
        // Returns length samples on clock 5 from the offset, one second apart.
        const timedOn = (offset: number, length: number): Series =>
          new Series({
            data: new Float32Array(length),
            alignment: blockAlignment(0, offset),
            timeRange: seconds(offset + 1).range(seconds(offset + 1 + length)),
            clock: 5,
          });
        buffer.write(new MultiSeries([timedOn(2, 1)]));
        const first = data.timeOf(buffer.leadingBuffer!, clock);
        stamp(createStamps(4, 5, 6, 7));
        buffer.write(new MultiSeries([timedOn(3, 4)]));
        const grown = data.timeOf(buffer.leadingBuffer!, clock);
        expect(grown).toBe(first);
        expect(Array.from(grown!)).toEqual(stampsAt(3, 4, 5, 6, 7));
      });

      it("should copy no stamps for a variable-length buffer", () => {
        const { clock, data } = createLive(2);
        const buffer = data.buffer!;
        buffer.write(
          new MultiSeries([
            new Series({
              data: ["a", "b"],
              dataType: DataType.STRING,
              alignment: blockAlignment(0, 2),
              clock: 5,
            }),
          ]),
        );
        const before = data.bytes;
        const stamps = data.timeOf(buffer.leadingBuffer!, clock);
        expect(Array.from(stamps!)).toEqual(stampsAt(3, 4));
        expect(data.bytes).toBe(before);
      });

      it("should return the series of the clock that holds every stamp", () => {
        const { clock, data, write } = createLive(0);
        write(9);
        expect(data.timeOf(data.buffer!.leadingBuffer!, clock)).toBe(
          clock.buffer!.leadingBuffer,
        );
      });

      it("should return undefined when the clock holds no stamp of a sample", () => {
        const { clock, data, write } = createLive(6);
        write(2);
        data.timeOf(data.buffer!.leadingBuffer!, clock);
        write(3);
        expect(data.timeOf(data.buffer!.leadingBuffer!, clock)).toBeUndefined();
      });

      it("should return the stamps of a series outside the buffer", () => {
        const { clock, data } = createLive(0);
        const stamps = data.timeOf(createOn(1, 2), clock);
        expect(Array.from(stamps!)).toEqual(stampsAt(2, 3));
      });
    });

    describe("held", () => {
      it("should not hold an empty block", () => {
        expect(new cacheBlock.Raw(1, 0).held).toBe(false);
      });

      it("should hold a block while the stream writes into it", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.buffer = new dynamic.Dynamic({ dynamicBufferSize: 10 });
        expect(block.held).toBe(true);
      });

      it("should hold a block while a fetch fills it", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.pending = Promise.resolve();
        expect(block.held).toBe(true);
      });

      it("should hold a block while a subscription pins it", () => {
        const block = new cacheBlock.Raw(1, 0);
        block.fill([fetched(0, [1], seconds(1).range(seconds(2)))], seconds(5));
        block.pins++;
        expect(block.held).toBe(true);
        block.pins--;
        expect(block.held).toBe(false);
      });

      it("should not hold a block for a series a caller acquires", () => {
        const block = new cacheBlock.Raw(1, 0);
        const series = fetched(0, [1], seconds(1).range(seconds(2)));
        block.fill([series], seconds(5));
        series.acquire();
        expect(block.held).toBe(false);
        series.release();
      });
    });

    it("should stop counting the bytes of the series it drops", () => {
      const block = new cacheBlock.Raw(1, 0);
      block.fill([fetched(0, [1, 2], seconds(1).range(seconds(5)))], seconds(5));
      expect(block.bytes).toBe(2 * 4);
      block.expire();
      expect(block.bytes).toBe(0);
    });

    it("should count the bytes of every series it holds", () => {
      const block = new cacheBlock.Raw(1, 0);
      block.fill([fetched(0, [1, 2], seconds(1).range(seconds(3)))], seconds(5));
      const buffer = new dynamic.Dynamic({ dynamicBufferSize: 10 });
      buffer.write(
        new MultiSeries([createValues(9n, [1], seconds(11).range(seconds(12)))]),
      );
      block.buffer = buffer;
      expect(block.bytes).toBe(2 * 4 + 10 * 4);
    });
  });
});
