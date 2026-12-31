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
  dynamicWindow,
  MultiSeries,
  Rate,
  Series,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { block } from "@/framer/cache/block";
import { join } from "@/framer/cache/join";
import { latest as cacheLatest } from "@/framer/cache/latest";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { AccessDeniedError, UnsupportedError } from "@/index";
import { SyntheticCore, type SyntheticCoreProps } from "@/testutil";

const START = TimeStamp.seconds(1_000_000);
const POLL = { timeout: 5000, interval: 5 };
const RATE = Rate.hz(100);
const PERIOD = RATE.period.valueOf();
const TENTH = TimeSpan.milliseconds(100);

const createCore = (props: Partial<SyntheticCoreProps> = {}): SyntheticCore =>
  new SyntheticCore({
    rate: RATE,
    start: START,
    now: START.add(TimeSpan.minutes(10)),
    ...props,
  });

interface Setup {
  core?: SyntheticCore;
  /** Runs before each read. */
  onRead?: () => void | Promise<void>;
  /** Runs before each channel lookup. */
  onRetrieve?: () => void | Promise<void>;
  /** Replaces the samples that a read returns. */
  readOf?: (read: MultiSeries) => MultiSeries;
  /** Whether a read holds the time of its samples. */
  timed?: () => boolean;
  maxRetries?: number;
}

interface Request {
  key?: channel.Key;
  count?: number;
  window?: Window;
  notify?: (latest: cacheLatest.Latest) => void;
}

/** Wires requests to a Core as a feed does, and counts their reads. */
const createLatest = ({
  core = createCore(),
  onRead = () => {},
  onRetrieve = () => {},
  readOf = (read) => read,
  timed = () => true,
  maxRetries = Infinity,
}: Setup = {}) => {
  const store = new cacheStore.Store({ now: core.now });
  let onMissed: framer.MissedHandler | undefined;
  const streamer = new cacheStreamer.Multiplexed({
    store,
    joins: new join.Joins(store),
    onWait: () => {},
    openStreamer: async (config, hooks) => {
      onMissed = hooks.onMissed;
      // Samples that the Core drops only let time pass here. A spec reports a miss with
      // miss, since each report starts a read, and the specs count reads.
      return core.openStreamer({ ...config, onMissed: () => {} });
    },
    removalDelay: TimeSpan.ZERO,
  });
  let reads = 0;
  const props: cacheLatest.Props = {
    store,
    streamer,
    retrieveChannels: async (keys) => {
      await onRetrieve();
      return await core.retrieveChannels(keys);
    },
    now: core.now,
    breaker: { baseInterval: TimeSpan.milliseconds(10), maxRetries },
    readLatest: async (keys, count, tr) => {
      const frame = new framer.Frame();
      for (const key of keys) {
        reads++;
        await onRead();
        const read = await core.readLatestTimed([key], count, tr);
        frame.push(key, ...readOf(read.get(key)).series);
        // The time of the read's clocks, with none of its series.
        if (timed()) frame.push(read.filter(() => false));
      }
      return frame;
    },
  };
  const opened: cacheLatest.Latest[] = [];
  const open = ({
    key = core.data[0].key,
    count = 100,
    window,
    notify = () => {},
  }: Request = {}): cacheLatest.Latest => {
    const latest: cacheLatest.Latest = new cacheLatest.Latest(
      props,
      key,
      window,
      count,
      () => notify(latest),
    );
    opened.push(latest);
    return latest;
  };
  return {
    core,
    store,
    streamer,
    open,
    /** Opens a request and waits for its read. */
    load: async (request: Request = {}): Promise<cacheLatest.Latest> => {
      const latest = open(request);
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      return latest;
    },
    reads: () => reads,
    /** Reports frames that the Core dropped from the open stream. */
    miss: () => onMissed?.(),
    [Symbol.asyncDispose]: async () => {
      opened.forEach((l) => l.close());
      await streamer.close();
    },
  };
};

const holds = async (latest: cacheLatest.Latest, count: number): Promise<void> =>
  await expect.poll(() => latest.value().series.length, POLL).toBe(count);

const streams = async (
  core: SyntheticCore,
  key: channel.Key,
  is: boolean = true,
): Promise<void> => await expect.poll(() => core.streams(key), POLL).toBe(is);

const seriesOf = (latest: cacheLatest.Latest): Series[] => latest.value().series.series;

/** The values of the held samples of an index channel. */
const valuesOf = (latest: cacheLatest.Latest): bigint[] =>
  Array.from(latest.value().series) as bigint[];

/** Whether the times are one period apart. */
const inOrder = (times: (bigint | null)[]): boolean =>
  times.every((t, i) => i === 0 || (t != null && t - times[i - 1]! === PERIOD));

/** The time of each held sample from timeAt, null for one it does not know. */
const timesAt = (latest: cacheLatest.Latest): (bigint | null)[] =>
  seriesOf(latest).flatMap((s) =>
    Array.from(
      { length: s.length },
      (_, i) => latest.timeAt(s.alignment + BigInt(i))?.valueOf() ?? null,
    ),
  );

/** The time of each held sample from the snapshot, undefined until it knows each. */
const timesOf = (latest: cacheLatest.Latest): bigint[] | undefined => {
  const { series, time } = latest.value();
  if (time == null) return undefined;
  expect(time.series.map((t) => t.length)).toEqual(series.series.map((s) => s.length));
  return Array.from(time) as bigint[];
};

/** Waits until each of count held samples has its time, one period apart. */
const holdsTimed = async (latest: cacheLatest.Latest, count: number): Promise<void> => {
  await holds(latest, count);
  await expect.poll(() => timesOf(latest)?.length, POLL).toBe(count);
  const times = timesOf(latest)!;
  expect(inOrder(times)).toBe(true);
  expect(times.at(-1)! + 1n).toBe(latest.value().end?.valueOf());
  expect(timesAt(latest)).toEqual(times);
};

describe("Latest", () => {
  describe("snapshot", () => {
    it("should return the same snapshot while nothing changes", async () => {
      await using h = createLatest();
      const latest = await h.load();
      expect(latest.value()).toBe(latest.value());
    });

    it("should keep the series and move the end as the stream grows", async () => {
      await using h = createLatest();
      const latest = await h.load();
      h.core.advance(TENTH);
      await holds(latest, 110);
      const before = latest.value();
      h.core.advance(TENTH);
      await holds(latest, 120);
      const after = latest.value();
      expect(after.series).toBe(before.series);
      expect(after.end).toEqual(before.end!.add(TENTH));
    });

    it("should stay the same for an update to an equal window and count", async () => {
      await using h = createLatest();
      const createWindow = () => dynamicWindow(TimeSpan.seconds(10));
      const latest = await h.load({ window: createWindow() });
      const before = latest.value();
      latest.update(createWindow(), 100);
      expect(latest.value()).toBe(before);
      expect(h.reads()).toBe(1);
    });
  });

  describe("data types", () => {
    const { FLOAT32, FLOAT64 } = DataType;

    it("should keep the newest samples of the old type across a type change", async () => {
      await using h = createLatest();
      const { key } = h.core.data[0];
      const latest = await h.load();
      await streams(h.core, key);
      h.core.retype(key, FLOAT64);
      h.core.advance(TENTH);
      const types = () => [
        ...new Set(seriesOf(latest).map((s) => s.dataType.toString())),
      ];
      await expect.poll(types, POLL).toEqual([FLOAT32.toString(), FLOAT64.toString()]);
      expect(latest.value().series.length).toBeGreaterThanOrEqual(100);
    });

    it("should keep a read that holds two data types whole", async () => {
      await using h = createLatest({
        readOf: ({ series }) => {
          const halves = series.flatMap((s) => {
            const half = Math.floor(s.length / 2);
            return [s.slice(0, half), s.slice(half)];
          });
          return new MultiSeries(
            halves.map((s, i) => (i < halves.length / 2 ? s : s.convert(FLOAT64))),
          );
        },
      });
      const latest = await h.load();
      expect(latest.value().series.length).toBe(100);
    });
  });

  describe("held samples", () => {
    it("should serve every sample of a frame larger than the count", async () => {
      await using h = createLatest();
      const { key } = h.core.data[0];
      const latest = await h.load({ count: 10_000 });
      const domain = block.domainOf(seriesOf(latest)[0].alignment) + 1n;
      const start = h.core.now();
      const series = [0, 1].map(
        (i) =>
          new Series({
            data: new Float32Array(10_000).fill(i),
            timeRange: start.add(TimeSpan.seconds(i)).spanRange(TimeSpan.SECOND),
            alignment: (domain << 32n) + BigInt(i * 10_000),
          }),
      );
      h.core.stream(new framer.Frame([key, key], series));
      await holds(latest, 20_000);
    });

    it("should hold about two windows of samples as the stream grows", async () => {
      await using h = createLatest();
      const window = dynamicWindow(TimeSpan.seconds(1));
      const latest = await h.load({ count: 1000, window });
      for (let i = 0; i < 30; i++) {
        h.core.advance(TENTH);
        const recent = h.core.now().sub(TimeSpan.milliseconds(10)).valueOf();
        await expect
          .poll(() => latest.value().end?.valueOf() ?? 0n, POLL)
          .toBeGreaterThan(recent);
      }
      expect(latest.value().series.length).toBeLessThanOrEqual(210);
    });

    it("should drop the samples the window leaves with no stream", async () => {
      await using h = createLatest();
      const window = dynamicWindow(TimeSpan.seconds(1));
      const latest = await h.load({ count: 1000, window });
      expect(latest.value().series.length).toBe(100);
      h.core.advance(TimeSpan.seconds(2), false);
      expect(latest.value().series.length).toBe(0);
    });

    it("should drop samples no value served once they pass the cap", async () => {
      await using h = createLatest();
      const latest = await h.load({ count: 10 });
      for (let i = 0; i < 300; i++) h.core.advance(TimeSpan.seconds(5));
      const recent = h.core.now().sub(TimeSpan.milliseconds(10)).valueOf();
      await expect
        .poll(() => latest.value().end?.valueOf() ?? 0n, POLL)
        .toBeGreaterThan(recent);
      expect(latest.value().series.length).toBeLessThan(150_000);
    });

    it("should keep serving a buffer it served after the buffer closes", async () => {
      await using h = createLatest({ core: createCore({ derived: true }) });
      const { key } = h.core.virtual!;
      // 10,000 text samples make a 400 KB buffer, which a few entries leave nearly
      // empty.
      const latest = await h.load({ key, count: 10_000 });
      const stream = (i: number): void =>
        h.core.stream(
          new framer.Frame(
            key,
            new Series({
              data: [`entry ${i}`],
              dataType: DataType.STRING,
              alignment: BigInt(i),
              timeRange: START.add(TimeSpan.seconds(i)).spanRange(TimeSpan.SECOND),
            }),
          ),
        );
      stream(0);
      stream(1);
      await holds(latest, 2);
      const served = seriesOf(latest)[1];
      // A gap in the alignments closes the buffer.
      stream(5);
      await holds(latest, 3);
      expect(seriesOf(latest)[1]).toBe(served);
    });

    it("should keep every sample over turns of a stored and a stream-only writer", async () => {
      await using h = createLatest();
      const { key } = h.core.data[0];
      const latest = await h.load();
      // The writer that stores streams in the stretch after the read, and the
      // stream-only writer in the stretch after that.
      const stored = block.domainOf(seriesOf(latest)[0].alignment) + 1n;
      const streamOnly = stored + 1n;
      const from = h.core.now();
      const turns: [bigint, number][] = [
        [stored, 0],
        [streamOnly, 0],
        [stored, 10],
        [streamOnly, 10],
        [stored, 20],
      ];
      turns.forEach(([domain, offset], i) =>
        h.core.stream(
          new framer.Frame(
            key,
            new Series({
              data: new Float32Array(10).fill(i + 1),
              timeRange: from.add(TimeSpan.seconds(i)).spanRange(TimeSpan.SECOND),
              alignment: (domain << 32n) + BigInt(offset),
            }),
          ),
        ),
      );
      await expect
        .poll(() => Array.from(latest.value().series, Number).slice(-50), POLL)
        .toEqual([1, 2, 3, 4, 5].flatMap((v) => Array<number>(10).fill(v)));
    });
  });

  describe("read", () => {
    const FAILED = new Error("stream closed unexpectedly");

    it("should keep its samples on a missed invalidation and read on a history one", async () => {
      await using h = createLatest();
      const { key } = h.core.index;
      const latest = await h.load({ key });
      const held = valuesOf(latest);
      h.store.invalidate(key, TimeRange.MAX, true);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(h.reads()).toBe(1);
      expect(latest.value().status.variant).toBe("success");
      expect(valuesOf(latest)).toEqual(held);
      h.store.invalidate(key, TimeRange.MAX);
      await expect.poll(h.reads, POLL).toBeGreaterThan(1);
    });

    // A drop replaces the read that runs with a read up to the newest sample held, then
    // a read fills the samples after it.
    it.each([
      ["while the read waits", false, 1],
      ["before a drop, after the new read", true, 3],
    ])("should serve the samples streamed %s", async (_, drops, reads) => {
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      await using h = createLatest({ onRead: async () => await released });
      const latest = h.open({ key: h.core.index.key, count: 1000 });
      await expect.poll(h.reads, POLL).toBe(1);
      h.core.advance(TENTH);
      await holds(latest, 10);
      expect(latest.value().status.variant).toBe("loading");
      expect(latest.value().reading).toBe(true);
      if (drops) h.core.restart();
      release();
      await expect.poll(h.reads, POLL).toBe(reads);
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      expect(latest.value().reading).toBe(false);
      expect(valuesOf(latest)).toHaveLength(1000);
      expect(inOrder(valuesOf(latest))).toBe(true);
    });

    it("should serve streamed samples while a failed read retries", async () => {
      await using h = createLatest({
        onRead: () => {
          throw FAILED;
        },
      });
      const latest = h.open({ count: 1000 });
      await expect
        .poll(() => latest.value().status.description, POLL)
        .toBe("Stream closed unexpectedly");
      h.core.advance(TENTH);
      await holds(latest, 10);
      expect(latest.value().status).toMatchObject({
        variant: "error",
        message: "Failed to read channel data",
      });
      expect(latest.value().reading).toBe(true);
    });

    it.each([
      ["the Core refuses it", new AccessDeniedError("no access"), 1],
      ["it runs out of retries", FAILED, 3],
    ])("should end once %s, and start again on a miss", async (_, error, reads) => {
      let failing = true;
      await using h = createLatest({
        onRead: () => {
          if (failing) throw error;
        },
        maxRetries: 2,
      });
      const latest = h.open();
      await expect.poll(() => latest.value().reading, POLL).toBe(false);
      expect(h.reads()).toBe(reads);
      await streams(h.core, h.core.data[0].key);
      expect(latest.value().status.variant).toBe("error");
      failing = false;
      h.miss();
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
    });

    it("should keep samples it served under an error when a read lands", async () => {
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      let failed = false;
      await using h = createLatest({
        onRead: async () => {
          if (failed) return await released;
          failed = true;
          throw FAILED;
        },
      });
      const latest = h.open({ count: 1000 });
      await expect.poll(() => latest.value().status.variant, POLL).toBe("error");
      h.core.advance(TENTH);
      await holds(latest, 10);
      const served = seriesOf(latest);
      release();
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      expect(latest.value().series.length).toBe(10);
      expect(seriesOf(latest)).toHaveLength(served.length);
      seriesOf(latest).forEach((s, i) => expect(s).toBe(served[i]));
    });

    it("should skip the read of a load an update replaced after the ack", async () => {
      await using h = createLatest();
      let updated = false;
      // The stream acks the channel, then its status changes, before the load goes on.
      const latest = await h.load({
        notify: (l) => {
          if (updated || l.value().status.message !== "Loading channel data") return;
          updated = true;
          l.update(undefined, 50);
        },
      });
      expect(updated).toBe(true);
      expect(h.reads()).toBe(1);
      expect(latest.value().series.length).toBe(50);
    });

    it("should leave a calculation's streamed samples the read holds out by time", async () => {
      const core = createCore({ derived: true });
      let written = false;
      // The Core writes, and streams, samples the read then holds.
      const onRead = (): void => {
        if (!written) core.advance(TENTH);
        written = true;
      };
      await using h = createLatest({ core, onRead });
      const latest = await h.load({ key: core.calculated!.key });
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(written).toBe(true);
      expect(latest.value().series.length).toBe(100);
    });

    it("should end its wait for the stream's ack on close", async () => {
      await using h = createLatest();
      const waitAcked = vi.spyOn(h.streamer, "waitAcked");
      const latest = h.open();
      await expect.poll(() => waitAcked.mock.calls.length, POLL).toBe(1);
      const signal = waitAcked.mock.calls[0][1];
      expect(signal?.aborted).toBe(false);
      latest.close();
      expect(signal?.aborted).toBe(true);
    });
  });

  describe("a lookup that settles after its load", () => {
    // Opens a latest whose lookups each wait on a gate of their own.
    const createGated = () => {
      const gates: (() => void)[] = [];
      const onRetrieve = async () =>
        await new Promise<void>((resolve) => gates.push(resolve));
      return { ...createLatest({ onRetrieve }), gates };
    };

    it("should keep repeated samples out of the load that replaced it", async () => {
      await using h = createGated();
      const { key } = h.core.data[0];
      const latest = h.open({ key });
      latest.update(undefined, 50);
      await expect.poll(() => h.gates.length, POLL).toBe(2);
      h.gates[0]();
      await streams(h.core, key);
      const write = (): void =>
        h.core.stream(
          new framer.Frame(
            key,
            new Series({
              data: new Float32Array(3),
              alignment: 7n << 32n,
              timeRange: START.spanRange(TimeSpan.seconds(3)),
            }),
          ),
        );
      write();
      await holds(latest, 3);
      write();
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(latest.value().series.length).toBe(3);
      h.gates[1]();
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
    });

    it("should give a closed latest no time", async () => {
      await using h = createGated();
      const { key } = h.core.index;
      const latest = h.open({ key });
      await streams(h.core, key);
      const time = new BigInt64Array([START.valueOf()]);
      h.core.stream(
        new framer.Frame(
          key,
          new Series({
            data: time,
            dataType: DataType.TIMESTAMP,
            clock: key,
            alignment: 7n << 32n,
            timeRange: START.spanRange(TimeSpan.NANOSECOND),
          }),
        ),
      );
      await holds(latest, 1);
      const snapshot = latest.value();
      latest.close();
      h.gates[0]();
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(snapshot.time).toBeUndefined();
    });
  });

  describe("a static window", () => {
    const ENDED = staticWindow(START.spanRange(TimeSpan.seconds(10)));

    it("should read a window that ended and its time with no stream", async () => {
      await using h = createLatest();
      const latest = await h.load({ count: 17, window: ENDED });
      await holdsTimed(latest, 17);
      expect(h.core.streams(h.core.data[0].key)).toBe(false);
      expect(h.core.streams(h.core.index.key)).toBe(false);
    });

    it("should stream a window that ends inside the commit margin", async () => {
      await using h = createLatest();
      const { key } = h.core.data[0];
      const end = h.core
        .now()
        .sub(h.store.commitMargin(key))
        .add(TimeSpan.milliseconds(1));
      h.open({ window: staticWindow(START.range(end)) });
      await streams(h.core, key);
    });

    it("should stream and time samples only while its window reaches now", async () => {
      await using h = createLatest();
      const { key } = h.core.data[0];
      const latest = await h.load({ count: 17, window: ENDED });
      latest.update(dynamicWindow(TimeSpan.seconds(10)), 17);
      await streams(h.core, key);
      h.core.advance(TENTH);
      // The end is just past the newest sample, one period before now.
      const end = h.core.now().sub(RATE.period).valueOf() + 1n;
      await expect.poll(() => latest.value().end?.valueOf(), POLL).toBe(end);
      await holdsTimed(latest, latest.value().series.length);
      latest.update(ENDED, 17);
      await streams(h.core, key, false);
    });
  });

  // The Core stores nothing of a virtual channel, and streams it with clock 0. Each
  // write carries the stamp of its first sample, and the rest are 1ns apart.
  describe("a channel with no clock", () => {
    const at = (seconds: number): TimeStamp => START.add(TimeSpan.seconds(seconds));
    const stamps = (...seconds: number[]): bigint[] =>
      seconds.map((s) => at(s).valueOf());

    const createWrite = (alignment: bigint, seconds: number, length = 1): Series =>
      new Series({
        data: new Float32Array(length).fill(Number(alignment)),
        alignment,
        timeRange: at(seconds).spanRange(TimeSpan.nanoseconds(length)),
      });

    const createVirtual = (setup: Omit<Setup, "core"> = {}) => {
      const core = createCore({ derived: true });
      const h = createLatest({ core, ...setup });
      const { key } = core.virtual!;
      return {
        ...h,
        key,
        open: (request: Request = {}) => h.open({ key, ...request }),
        /** Opens a request and waits for its lookup and its stream. */
        load: async (request: Request = {}) => {
          const latest = await h.load({ key, ...request });
          await streams(core, key);
          return latest;
        },
        /** Streams a write of length samples, stamped at START plus the seconds. */
        write: (alignment: bigint, seconds: number, length?: number): void =>
          core.stream(new framer.Frame(key, createWrite(alignment, seconds, length))),
      };
    };

    describe("a later request", () => {
      it("should start from the newest streamed sample", async () => {
        await using h = createVirtual();
        const first = await h.load({ count: 1 });
        h.write(10n, 0);
        h.write(11n, 1);
        const end = at(1).add(TimeSpan.NANOSECOND);
        await expect.poll(() => first.value().end, POLL).toEqual(end);
        const second = h.open({ count: 1 });
        await holds(second, 1);
        expect(second.value().series.at(0)).toEqual(11);
        expect(second.value().end).toEqual(end);
        expect(second.timeAt(11n)).toEqual(at(1));
      });

      it("should start from a sample that streams while the lookup waits", async () => {
        const { promise: released, resolve: release } = Promise.withResolvers<void>();
        await using h = createVirtual({ onRetrieve: async () => await released });
        const first = h.open({ count: 1 });
        await streams(h.core, h.key);
        h.write(11n, 0);
        await holds(first, 1);
        release();
        await expect.poll(() => first.value().status.variant, POLL).toBe("success");
        const second = h.open({ count: 1 });
        await holds(second, 1);
        expect(second.timeAt(11n)).toEqual(at(0));
      });

      it("should keep the newest sample when a closed request's lookup settles last", async () => {
        // Each lookup waits on its own gate until the gates open for good.
        const gates: (() => void)[] = [];
        let gated = true;
        await using h = createVirtual({
          onRetrieve: async () => {
            if (gated) await new Promise<void>((resolve) => gates.push(resolve));
          },
        });
        const first = h.open({ count: 1 });
        const second = h.open({ count: 1 });
        await streams(h.core, h.key);
        h.write(11n, 0);
        await holds(first, 1);
        first.close();
        h.write(12n, 1);
        const newest = () => Array.from(second.value().series, Number).at(-1);
        await expect.poll(newest, POLL).toBe(12);
        await expect.poll(() => gates.length, POLL).toBe(2);
        gates[1]();
        await expect.poll(() => second.value().status.variant, POLL).toBe("success");
        gates[0]();
        await sleep.sleep(TimeSpan.milliseconds(20));
        gated = false;
        const third = h.open({ count: 1 });
        await expect.poll(() => third.value().series.at(0), POLL).toEqual(12);
        expect(third.timeAt(12n)).toEqual(at(1));
      });

      it("should start empty when nothing streamed the channel", async () => {
        await using h = createVirtual();
        const latest = await h.load();
        expect(latest.value().series.length).toBe(0);
        expect(latest.value().end).toBeUndefined();
      });
    });

    // The Core refuses a read of a calculation over virtual channels.
    it.each(["virtual", "calculated"] as const)(
      "should time each sample of a %s channel from its write",
      async (kind) => {
        const core = createCore({ derived: true });
        const { key } = core[kind]!;
        await using h = createLatest({
          core,
          onRead: () => {
            throw new UnsupportedError("no history");
          },
        });
        const latest = h.open({ key });
        await streams(core, key);
        await expect.poll(() => latest.value().reading, POLL).toBe(false);
        core.stream(new framer.Frame(key, createWrite(10n, 0, 2)));
        core.stream(new framer.Frame(key, createWrite(12n, 1)));
        core.stream(new framer.Frame(key, createWrite(13n, 2, 2)));
        await holds(latest, 5);
        // The second and third writes share one buffer, and keep their own stamps.
        expect(seriesOf(latest)).toHaveLength(2);
        const [t0, t1, t2] = stamps(0, 1, 2);
        expect(timesOf(latest)).toEqual([t0, t0 + 1n, t1, t2, t2 + 1n]);
        expect(timesAt(latest)).toEqual(timesOf(latest));
        expect(latest.timeAt(9n)).toBeNull();
        expect(latest.timeAt(15n)).toBeNull();
      },
    );

    it("should give a held snapshot the time of each sample it grows by", async () => {
      await using h = createVirtual();
      const latest = await h.load();
      h.write(0n, 0);
      h.write(1n, 1);
      await holds(latest, 2);
      const held = latest.value();
      const { time } = held;
      expect(time).toHaveLength(2);
      expect(held.time).toBe(time);
      expect(latest.value().time).toBe(time);
      [2, 3, 4].forEach((i) => h.write(BigInt(i), i));
      await holds(latest, 5);
      expect(held.series.length).toBe(5);
      expect(held.time).toHaveLength(5);
    });

    it("should time each held sample after more writes than its count", async () => {
      await using h = createVirtual();
      const latest = await h.load({ count: 1 });
      // The second and third writes grow one held series past the count.
      [0, 1, 2].forEach((i) => h.write(10n + BigInt(i), i));
      await holds(latest, 2);
      expect(timesOf(latest)).toEqual(stamps(1, 2));
    });

    it("should time every write of a count past the buffer size", async () => {
      await using h = createVirtual();
      const count = 70_000;
      const latest = await h.load({ count });
      const writes = Array.from({ length: count }, (_, i) =>
        createWrite(BigInt(i), i / 1_000),
      );
      h.core.stream(new framer.Frame(Array<number>(count).fill(h.key), writes));
      await holds(latest, count);
      expect(latest.timeAt(0n)).toEqual(at(0));
      expect(latest.timeAt(BigInt(count - 1))).toEqual(at((count - 1) / 1_000));
    });

    it("should keep the stamp of each write when the lookup lands after it", async () => {
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      await using h = createVirtual({ onRetrieve: async () => await released });
      const latest = h.open();
      await streams(h.core, h.key);
      [0, 1, 2].forEach((i) => h.write(10n + 2n * BigInt(i), i, 2));
      await holds(latest, 6);
      // The last two writes share one buffer, which the load closes as it lands.
      expect(seriesOf(latest)).toHaveLength(2);
      release();
      await expect.poll(() => latest.value().status.variant, POLL).toBe("success");
      expect(timesAt(latest)).toEqual(stamps(0, 1, 2).flatMap((t) => [t, t + 1n]));
    });

    it("should keep its stamps while a static window rejects later writes", async () => {
      await using h = createVirtual();
      const window = staticWindow(START.range(at(700)));
      const latest = await h.load({ count: 2, window });
      h.write(10n, 1);
      h.write(11n, 2);
      await holds(latest, 2);
      for (let i = 0; i < 5; i++) h.write(12n + BigInt(i), 700 + i);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(latest.value().series.length).toBe(2);
      expect(timesAt(latest)).toEqual(stamps(1, 2));
    });

    it("should time the writes on both sides of a data type change", async () => {
      await using h = createVirtual();
      const latest = await h.load();
      h.write(10n, 0, 2);
      await holds(latest, 2);
      const retyped = createWrite(12n, 1, 2).convert(DataType.FLOAT64);
      h.core.stream(new framer.Frame(h.key, retyped));
      await holds(latest, 4);
      expect(seriesOf(latest).map((s) => s.dataType.toString())).toEqual([
        DataType.FLOAT32.toString(),
        DataType.FLOAT64.toString(),
      ]);
      expect(timesAt(latest)).toEqual(stamps(0, 1).flatMap((t) => [t, t + 1n]));
    });

    it.each([
      ["a higher number", 5n << 32n, 9n << 32n],
      ["a lower number", 9n << 32n, 5n << 32n],
    ])("should time the samples of a writer that has %s", async (_, first, second) => {
      await using h = createVirtual();
      const latest = await h.load({ count: 2 });
      h.write(first, 0);
      h.write(second, 1);
      await holds(latest, 2);
      expect(timesOf(latest)).toEqual(stamps(0, 1));
      [2, 3].forEach((i) => h.write(second + BigInt(i), i));
      await expect.poll(() => latest.timeAt(first), POLL).toBeNull();
      expect(timesOf(latest)).toEqual(stamps(2, 3));
    });

    // The Core numbers its writers from the start again after a restart.
    it("should time a writer that takes the numbers of a dropped one again", async () => {
      await using h = createVirtual();
      const latest = await h.load({ count: 2 });
      const [first, second] = [5n << 32n, 9n << 32n];
      h.write(first + 10n, 0);
      h.write(second, 1);
      await holds(latest, 2);
      h.write(first, 2);
      await expect.poll(() => latest.timeAt(first), POLL).toEqual(at(2));
      expect(seriesOf(latest).map((s) => s.alignment)).toEqual([second, first]);
      expect(timesOf(latest)).toEqual(stamps(1, 2));
    });

    const writes = (writer: bigint, count: number): bigint[] =>
      Array.from({ length: count }, (_, i) => (writer << 32n) + BigInt(i));
    it.each([
      ["that starts again", 100, writes(9n, 5), writes(9n, 1)],
      ["that passes its old samples", 100, writes(9n, 5), writes(9n, 8)],
      [
        "beside another one",
        100,
        [...writes(9n, 3), ...writes(10n, 3)],
        [...writes(9n, 2), ...writes(10n, 2)],
      ],
      [
        "beside another one that passes its old samples",
        100,
        [...writes(9n, 3), ...writes(10n, 3)],
        [...writes(9n, 2), ...writes(10n, 4)],
      ],
      ["that drops part of the old samples", 4, writes(9n, 4), writes(9n, 3)],
    ])(
      "should keep the time of each sample over a Core restart: a writer %s",
      async (_, count, before, after) => {
        await using h = createVirtual();
        const latest = await h.load({ count });
        const all = stamps(...[...before, ...after].keys());
        before.forEach((a, i) => h.write(a, i));
        await expect
          .poll(() => timesOf(latest), POLL)
          .toEqual(all.slice(0, before.length).slice(-count));
        h.core.restart();
        await streams(h.core, h.key);
        // A reconnect keeps the newest series of a channel that the Core does not
        // store.
        await expect
          .poll(() => timesOf(latest), POLL)
          .toEqual([all[before.length - 1]]);
        const kept = before.at(-1)!;
        expect(latest.timeAt(kept)).toEqual(at(before.length - 1));
        after.forEach((a, i) => h.write(a, before.length + i));
        await expect
          .poll(() => timesOf(latest), POLL)
          .toEqual(all.slice(-after.length - 1).slice(-count));
        // A new sample can have the number of the one it kept, which comes first, so
        // that the search starts at the kept one.
        const newest = [...before, ...after].lastIndexOf(kept);
        expect(latest.timeAt(kept)).toEqual(at(newest));
        expect(after.map((a) => latest.timeAt(a))).toEqual(
          after.map((_, i) => at(before.length + i)),
        );
      },
    );
  });

  describe("the time of a channel on a clock", () => {
    // Returns count stamps of the clock from start, one millisecond apart.
    const createStamps = (
      clock: number,
      alignment: bigint,
      start: TimeStamp,
      count: number,
    ): Series =>
      new Series({
        data: BigInt64Array.from({ length: count }, (_, i) =>
          start.add(TimeSpan.milliseconds(i)).valueOf(),
        ),
        dataType: DataType.TIMESTAMP,
        alignment,
        timeRange: start.spanRange(TimeSpan.milliseconds(count)),
        clock,
      });

    it.each([
      ["an index", {}, true],
      ["a clock that is not an index", { clockOnly: true }, true],
      ["a clock, with no time ranges", { dataUntimed: true }, false],
    ])("should come with the samples on %s", async (_, props, ends) => {
      await using h = createLatest({ core: createCore(props) });
      const { key: clock } = h.core.index;
      const latest = h.open();
      expect(latest.timeAt(0n)).toBeNull();
      await holds(latest, 100);
      for (const count of [110, 120, 130]) {
        h.core.advance(TENTH);
        await holds(latest, count);
        expect(timesOf(latest)).toHaveLength(count);
        expect(inOrder(timesOf(latest)!)).toBe(true);
        expect(timesAt(latest)).toEqual(timesOf(latest));
      }
      seriesOf(latest).forEach((s) => expect(s.clock).toBe(clock));
      const end = ends ? timesOf(latest)!.at(-1)! + 1n : undefined;
      expect(latest.value().end?.valueOf()).toBe(end);
      expect(h.reads()).toBe(1);
      expect(h.core.streams(clock)).toBe(false);
    });

    it("should be the samples of an index channel", async () => {
      await using h = createLatest();
      const latest = await h.load({ key: h.core.index.key });
      const { series, time } = latest.value();
      expect(time?.series).toHaveLength(series.series.length);
      time!.series.forEach((t, i) => expect(t).toBe(series.series[i]));
      expect(timesAt(latest)).toEqual(valuesOf(latest));
    });

    it("should come with the samples an update adds", async () => {
      await using h = createLatest();
      const latest = await h.load({ count: 10 });
      await holdsTimed(latest, 10);
      latest.update(undefined, 200);
      await holdsTimed(latest, 200);
    });

    it("should be null for a sample it does not hold", async () => {
      await using h = createLatest();
      const latest = await h.load({ count: 10 });
      await holdsTimed(latest, 10);
      expect(latest.timeAt(0n)).toBeNull();
      const [{ alignment }] = seriesOf(latest);
      h.core.advance(TimeSpan.seconds(1));
      await expect.poll(() => seriesOf(latest)[0].alignment, POLL).not.toBe(alignment);
      expect(latest.timeAt(alignment)).toBeNull();
    });

    it("should be its own while another writer writes its index", async () => {
      await using h = createLatest();
      const { key: index } = h.core.index;
      const { key } = h.core.data[0];
      const latest = await h.load({ count: 10 });
      await streams(h.core, key);
      const start = h.core.now().add(TimeSpan.hours(1));
      const [own, other] = [7n << 32n, 8n << 32n];
      const times = createStamps(index, own, start, 2);
      const { timeRange } = times;
      const data = new Series({
        data: new Float32Array(2),
        alignment: own,
        timeRange,
        clock: index,
      });
      h.core.stream(new framer.Frame([index, key], [times, data]));
      const later = createStamps(index, other, start.add(TimeSpan.seconds(1)), 1_000);
      h.core.stream(new framer.Frame(index, later));
      await expect.poll(() => latest.timeAt(own), POLL).toEqual(start);
      expect(latest.timeAt(own + 1n)).toEqual(start.add(TimeSpan.milliseconds(1)));
    });

    describe("stamps that stream after their samples", () => {
      const LATE = 7n << 32n;
      const FIRST = START.add(TimeSpan.hours(1));
      const NONE = [null, null, null, null];

      // Opens a request on a clock that has no channel, so no request can name it.
      const openLate = async () => {
        const h = createLatest({ core: createCore({ clockOnly: true }) });
        const { key: clock } = h.core.index;
        const { key } = h.core.data[0];
        const notify = vi.fn();
        const latest = await h.load({ count: 10, notify });
        await streams(h.core, key);
        return {
          ...h,
          latest,
          notify,
          clock,
          /** Four samples from the given one on, with no time range. */
          samples: (from: number = 0): Series =>
            new Series({
              data: new Float32Array(4),
              alignment: LATE + BigInt(from),
              timeRange: TimeRange.ZERO,
              clock,
            }),
          /** The stamps of the samples [from, to). */
          stamps: (from: number, to: number): Series => {
            const start = FIRST.add(TimeSpan.milliseconds(from));
            return createStamps(clock, LATE + BigInt(from), start, to - from);
          },
          stream: (...parts: [channel.Key, Series][]): void =>
            h.core.stream(
              new framer.Frame(
                parts.map(([k]) => k),
                parts.map(([, s]) => s),
              ),
            ),
          key,
        };
      };

      // Each case lists its frames, and each frame the spans of stamps it holds.
      const CASES: [string, [number, number][][]][] = [
        ["in one frame", [[[0, 4]]]],
        ["in two parts", [[[0, 2]], [[2, 4]]]],
        [
          "twice in one frame",
          [
            [
              [0, 4],
              [0, 4],
            ],
          ],
        ],
        ["twice in two frames", [[[0, 2]], [[0, 2]], [[2, 4]]]],
        ["with an older one last", [[[0, 2]], [[2, 4]], [[0, 2]]]],
      ];

      it.each(CASES)("should time each sample once, %s", async (_, frames) => {
        await using h = await openLate();
        const { latest, clock, stamps } = h;
        h.stream([h.key, h.samples()]);
        await holds(latest, 14);
        expect(timesAt(latest).slice(-4)).toEqual(NONE);
        h.notify.mockClear();
        frames.forEach((spans) =>
          h.stream(...spans.map((s): [channel.Key, Series] => [clock, stamps(...s)])),
        );
        await expect
          .poll(() => timesAt(latest).slice(-4), POLL)
          .toEqual(Array.from(stamps(0, 4)));
        expect(latest.value().series.length).toBe(14);
        expect(h.notify).toHaveBeenCalled();
        expect(h.reads()).toBe(1);
        expect(h.core.streams(clock)).toBe(false);
      });

      it("should time samples whose stamps come with the next samples", async () => {
        await using h = await openLate();
        const { latest, key, clock, samples, stamps } = h;
        h.stream([key, samples()]);
        h.stream([key, samples(4)], [clock, stamps(0, 4)]);
        const times = () => timesAt(latest).slice(-8);
        await expect.poll(times, POLL).toEqual([...stamps(0, 4), ...NONE]);
        h.stream([clock, stamps(4, 8)]);
        await expect.poll(times, POLL).toEqual([...stamps(0, 8)]);
        expect(h.reads()).toBe(1);
      });
    });

    // The Core streams the data in a frame after the frame of its clock's stamps, so
    // the frame carries no time.
    describe("a stream that carries no time", () => {
      it.each([
        ["value", timesOf],
        ["timeAt", timesAt],
      ])("should read the time once for %s", async (_, times) => {
        await using h = createLatest({ core: createCore({ dataFramedApart: true }) });
        const latest = await h.load();
        h.core.advance(TENTH);
        await holds(latest, 110);
        await expect.poll(() => times(latest)?.at(-1) ?? null, POLL).not.toBeNull();
        expect(times(latest)).toHaveLength(110);
        expect(inOrder(times(latest)!)).toBe(true);
        expect(h.reads()).toBe(2);
      });

      it("should tell its consumer of new samples, and of their time once it is read", async () => {
        const core = createCore({ dataFramedApart: true });
        await using h = createLatest({ core });
        const notify = vi.fn();
        const latest = await h.load({ notify });
        await streams(core, core.data[0].key);
        notify.mockClear();
        core.advance(TENTH);
        await expect.poll(() => notify.mock.calls.length, POLL).toBeGreaterThan(0);
        const { alignment } = seriesOf(latest).at(-1)!;
        expect(latest.timeAt(alignment)).toBeNull();
        notify.mockClear();
        await expect.poll(() => notify.mock.calls.length, POLL).toBeGreaterThan(0);
        expect(latest.timeAt(alignment)).not.toBeNull();
      });

      it("should read no time for samples with no time range", async () => {
        const core = createCore({ dataFramedApart: true, dataUntimed: true });
        await using h = createLatest({ core });
        const latest = await h.load();
        core.advance(TENTH);
        await holds(latest, 110);
        const untimed = seriesOf(latest)[1];
        expect(untimed.timeRange.isZero).toBe(true);
        expect(latest.timeAt(untimed.alignment)).toBeNull();
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(h.reads()).toBe(1);
      });

      it("should time a buffer that grows while the read of its time runs", async () => {
        const core = createCore({ dataFramedApart: true });
        const { promise: released, resolve: release } = Promise.withResolvers<void>();
        await using h = createLatest({
          core,
          onRead: async () => {
            if (h.reads() > 1) await released;
          },
        });
        const latest = await h.load();
        core.advance(TENTH);
        await holds(latest, 110);
        const growing = seriesOf(latest).at(-1)!;
        const { alignment, length } = growing;
        expect(latest.timeAt(alignment)).toBeNull();
        expect(h.reads()).toBe(2);
        core.advance(TENTH);
        await holds(latest, 120);
        expect(growing).toHaveLength(length + 10);
        release();
        await expect.poll(() => latest.timeAt(alignment), POLL).not.toBeNull();
        await holdsTimed(latest, 120);
      });
    });

    describe("a read of the time", () => {
      const REFUSED = new UnsupportedError("time read refused");

      // Opens a request whose read held no time, with the hooks of the reads after it.
      const openUntimed = async (after: Pick<Setup, "onRead" | "timed">) => {
        let opened = false;
        const notify = vi.fn();
        const h = createLatest({
          onRead: async () => {
            if (opened) await after.onRead?.();
          },
          timed: () => opened && (after.timed?.() ?? true),
        });
        const latest = await h.load({ notify });
        opened = true;
        const [{ alignment }] = seriesOf(latest);
        return {
          ...h,
          latest,
          notify,
          /** The reads of the time. */
          reads: () => h.reads() - 1,
          time: (offset: bigint = 0n) => latest.timeAt(alignment + offset),
          /** Asks for the time after the span, and lets a read it starts end. */
          askAfter: async (span: TimeSpan): Promise<void> => {
            h.core.advance(span, false);
            latest.timeAt(alignment);
            await sleep.sleep(TimeSpan.milliseconds(20));
          },
        };
      };

      it("should wait 5 seconds after a read that brings none", async () => {
        let bringsTime = false;
        await using h = await openUntimed({ timed: () => bringsTime });
        await h.askAfter(TimeSpan.ZERO);
        await h.askAfter(TimeSpan.ZERO);
        bringsTime = true;
        await h.askAfter(TimeSpan.seconds(4));
        expect(h.reads()).toBe(1);
        expect(h.time()).toBeNull();
        await h.askAfter(TimeSpan.seconds(1));
        expect(h.reads()).toBe(2);
        expect(h.time()).not.toBeNull();
      });

      it("should end after three reads that bring none", async () => {
        await using h = await openUntimed({ timed: () => false });
        for (const reads of [1, 2, 3, 3]) {
          await h.askAfter(TimeSpan.seconds(5));
          expect(h.reads()).toBe(reads);
          expect(h.time()).toBeNull();
        }
      });

      it.each([
        ["stop once the Core refuses it", REFUSED, 1],
        ["start again after a failure", new Error("connection lost"), 2],
      ])("should %s", async (_, error, reads) => {
        let failing = true;
        await using h = await openUntimed({
          onRead: () => {
            if (failing) throw error;
          },
        });
        await h.askAfter(TimeSpan.ZERO);
        expect(h.reads()).toBe(1);
        failing = false;
        await h.askAfter(TimeSpan.seconds(5));
        expect(h.reads()).toBe(reads);
        expect(h.time() != null).toBe(reads === 2);
      });

      it("should start no other while it runs", async () => {
        const { promise: released, resolve: release } = Promise.withResolvers<void>();
        await using h = await openUntimed({ onRead: async () => await released });
        [0n, 1n, 0n].forEach((i) => expect(h.time(i)).toBeNull());
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(h.reads()).toBe(1);
        release();
        await expect.poll(() => h.time(), POLL).not.toBeNull();
        expect(h.reads()).toBe(1);
      });

      it("should do nothing when it lands after close", async () => {
        const { promise: released, resolve: release } = Promise.withResolvers<void>();
        await using h = await openUntimed({ onRead: async () => await released });
        h.time();
        expect(h.reads()).toBe(1);
        h.latest.close();
        h.notify.mockClear();
        release();
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(h.notify).not.toHaveBeenCalled();
        expect(h.time()).toBeNull();
      });
    });
  });
});
