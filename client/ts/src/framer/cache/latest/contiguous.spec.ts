// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Rate, Series, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { framer } from "@/framer";
import { ReadAdapter, scopeAlignments } from "@/framer/adapter";
import { join } from "@/framer/cache/join";
import { latest as cacheLatest } from "@/framer/cache/latest";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { SyntheticCore } from "@/testutil";

const START = TimeStamp.seconds(1_000_000);
const POLL = { timeout: 5000, interval: 5 };
// The clock of the calculation, which no channel has.
const CLOCK = 5;
const A = 7n << 32n;
const B = 3n << 32n;

const stampOf = (i: number): bigint => START.add(TimeSpan.seconds(i)).valueOf();

// The exact number of each output. Output i has the value i and the stamp at i seconds.
const EXACT = {
  // Two inputs share each stamp, so the number grows by two.
  "two inputs with equal stamps": Array.from(
    { length: 24 },
    (_, i) => A + BigInt(2 * i),
  ),
  "one input that leads": Array.from({ length: 24 }, (_, i) => A + BigInt(i)),
  // A skipped sample moves the numbers of a read behind the exact ones.
  "an input whose samples make no output at first": Array.from(
    { length: 24 },
    (_, i) => A + BigInt(i < 4 ? 3 * i : i + 8),
  ),
  "an input with one sample that makes no output": Array.from(
    { length: 24 },
    (_, i) => A + BigInt(i < 4 ? i : i + 1),
  ),
  "a lead that changes and comes back": Array.from({ length: 24 }, (_, i) =>
    i >= 5 && i < 10 ? B + BigInt(2 * i) : A + BigInt(2 * i),
  ),
};

// Returns the outputs in [from, to), with their times, as the Core sends them: a series
// ends where the number does not go on. The contiguous form starts at an exact number
// and counts on until the upper half of the number changes.
const frameOf = (
  key: number,
  exact: bigint[],
  from: number,
  to: number,
  contiguous = false,
): framer.Frame => {
  const frame = new framer.Frame();
  for (let i = from; i < to;) {
    let end = i + 1;
    const goesOn = (j: number): boolean =>
      contiguous ? exact[j] >> 32n === exact[i] >> 32n : exact[j] === exact[j - 1] + 1n;
    while (end < to && goesOn(end)) end++;
    const at = Array.from({ length: end - i }, (_, j) => i + j);
    const props = {
      alignment: exact[i],
      clock: CLOCK,
      timeRange: new TimeRange(stampOf(i), stampOf(end - 1) + 1n),
    };
    const data = new Series({
      ...props,
      data: new Float32Array(at),
      dataType: DataType.FLOAT32,
    });
    const time = new Series({
      ...props,
      data: new BigInt64Array(at.map(stampOf)),
      dataType: DataType.TIMESTAMP,
    });
    frame.push(key, data);
    frame.push(CLOCK, time);
    i = end;
  }
  if (contiguous) scopeAlignments(frame.series);
  return frame;
};

describe("Latest of a calculation that a read numbers anew", () => {
  // Serves the outputs before stored from history, and the others by the stream.
  const create = async (exact: bigint[], stored: number) => {
    const core = new SyntheticCore({
      rate: Rate.hz(1),
      start: START,
      now: START.add(TimeSpan.minutes(10)),
      derived: true,
    });
    const { key } = core.calculated!;
    const adapter = await ReadAdapter.open(
      async (keys) => await core.retrieveChannels(keys),
      [key],
    );
    const store = new cacheStore.Store({ now: core.now });
    const streamer = new cacheStreamer.Multiplexed({
      store,
      joins: new join.Joins(store),
      onWait: () => {},
      openStreamer: async (config, { onMissed }) =>
        core.openStreamer({ ...config, onMissed }),
      removalDelay: TimeSpan.ZERO,
    });
    const demand = vi.spyOn(streamer, "demand");
    const history = { stored, gate: Promise.resolve(), fail: false };
    const reads: boolean[] = [];
    const latest = new cacheLatest.Latest(
      {
        store,
        streamer,
        retrieveChannels: async (keys) => await core.retrieveChannels(keys),
        now: core.now,
        breaker: { baseInterval: TimeSpan.milliseconds(1), maxRetries: Infinity },
        readLatest: async (_, count, tr, contiguous = false) => {
          reads.push(contiguous);
          const { stored, fail } = history;
          await history.gate;
          if (fail) throw new Error("the Core is busy");
          const after = exact.findIndex((_, i) => stampOf(i) >= tr.start.valueOf());
          if (after === -1) return new framer.Frame();
          const from = Math.max(after, stored - count, 0);
          return await adapter.adapt(frameOf(key, exact, from, stored, contiguous));
        },
      },
      key,
      undefined,
      100,
      () => {},
    );
    return {
      core,
      latest,
      history,
      reads,
      // The keys of each stream that the latest asked for.
      demanded: () => demand.mock.calls.map(([keys]) => keys),
      stream: (from: number, to: number) => {
        core.stream(frameOf(key, exact, from, to));
      },
      streams: async () => await expect.poll(() => core.streams(key), POLL).toBe(true),
      // Expects each output before end once, in order, each with its own time.
      expectOutputs: async (end: number) => {
        const all = Array.from({ length: end }, (_, i) => i);
        await expect.poll(() => Array.from(latest.value().series), POLL).toEqual(all);
        const { series, time } = latest.value();
        expect(Array.from(time ?? [])).toEqual(all.map(stampOf));
        const byNumber = series.series.flatMap((s) =>
          Array.from({ length: s.length }, (_, i) =>
            latest.timeAt(s.alignment + BigInt(i))?.valueOf(),
          ),
        );
        expect(byNumber).toEqual(all.map(stampOf));
        const backward = series.series.toReversed().map((s) => {
          const last = s.length - 1;
          return [s.at(last), latest.timeAt(s.alignment + BigInt(last))?.valueOf()];
        });
        expect(backward).toEqual(
          backward.map(([value]) => [value, stampOf(value as number)]),
        );
        const { lower } = series.series[0].alignmentBounds;
        expect(latest.timeAt(lower - 1n)).toBeNull();
      },
      close: async () => {
        latest.close();
        await streamer.close();
      },
    };
  };

  describe.each(Object.entries(EXACT))("%s", (_, exact) => {
    it("should add the outputs that stream after the read", async () => {
      const c = await create(exact, 12);
      await c.streams();
      await c.expectOutputs(12);
      c.stream(12, 14);
      c.stream(14, 24);
      await c.expectOutputs(24);
      expect(c.reads).toEqual([true]);
      // The clock is no channel, so the Core cannot stream it.
      expect(c.demanded()).toEqual([[c.core.calculated!.key]]);
      await c.close();
    });

    it.each([3, 6, 8, 11])(
      "should keep each output once when the stream repeats those from %s on",
      async (from) => {
        const c = await create(exact, 12);
        const { promise, resolve } = Promise.withResolvers<void>();
        c.history.gate = promise;
        await c.streams();
        await expect.poll(() => c.reads.length, POLL).toBe(1);
        c.stream(from, 14);
        c.stream(14, 16);
        resolve();
        await c.expectOutputs(16);
        c.stream(16, 24);
        await c.expectOutputs(24);
        await c.close();
      },
    );

    it.each([4, 6, 8, 11])(
      "should keep each time when the stream repeats those from %s on after the read",
      async (from) => {
        const c = await create(exact, 12);
        await c.streams();
        await c.expectOutputs(12);
        c.stream(from, 14);
        await c.expectOutputs(14);
        c.stream(14, 24);
        await c.expectOutputs(24);
        await c.close();
      },
    );

    it.each([
      ["with no value served during the new read", false],
      ["with a value served during the new read", true],
    ])("should keep each output once after a lost link, %s", async (_, served) => {
      const c = await create(exact, 12);
      await c.streams();
      await c.expectOutputs(12);
      c.stream(12, 14);
      await c.expectOutputs(14);
      const { promise, resolve } = Promise.withResolvers<void>();
      c.history.gate = promise;
      const reads = c.reads.length;
      c.core.disconnect();
      // The Core made outputs 14 to 17 while the link was down.
      c.history.stored = 18;
      c.core.reconnect();
      await c.streams();
      await expect.poll(() => c.reads.length, POLL).toBeGreaterThan(reads);
      c.stream(16, 20);
      if (served) c.latest.value();
      resolve();
      await c.expectOutputs(20);
      c.stream(20, 24);
      await c.expectOutputs(24);
      await c.close();
    });

    it("should keep the times of outputs shown before a late read", async () => {
      const c = await create(exact, 12);
      c.history.fail = true;
      await c.streams();
      await expect
        .poll(() => c.latest.value().status.variant, POLL)
        .not.toBe("loading");
      c.stream(4, 9);
      await expect.poll(() => c.latest.value().series.length, POLL).toBe(5);
      c.history.fail = false;
      // The outputs before those shown stay out, as for any channel.
      const want = Array.from({ length: 8 }, (_, i) => i + 4);
      await expect.poll(() => Array.from(c.latest.value().series), POLL).toEqual(want);
      const { series, time } = c.latest.value();
      expect(Array.from(time ?? [])).toEqual(want.map(stampOf));
      expect(
        series.series.flatMap((s) =>
          Array.from({ length: s.length }, (_, i) =>
            c.latest.timeAt(s.alignment + BigInt(i))?.valueOf(),
          ),
        ),
      ).toEqual(want.map(stampOf));
      expect(c.reads.at(-1)).toBe(false);
      await c.close();
    });
  });
});
