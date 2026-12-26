// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Aggregation,
  type breaker,
  DataType,
  dynamicWindow,
  Rate,
  type Reduction,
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
import { join } from "@/framer/cache/join";
import { points as cachePoints } from "@/framer/cache/points";
import { reader as cacheReader } from "@/framer/cache/reader";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { AccessDeniedError, UnsupportedError } from "@/index";
import { SyntheticCore, type SyntheticCoreProps } from "@/testutil";

const START = TimeStamp.seconds(1_000_000);
const NOW = START.add(TimeSpan.minutes(10));
const POLL = { timeout: 5000, interval: 5 };
const DEBOUNCE = TimeSpan.milliseconds(5);
const BREAKER: breaker.Config = {
  baseInterval: TimeSpan.milliseconds(10),
  maxInterval: TimeSpan.milliseconds(50),
};
const COUNT = 120;
const MINUTES = TimeSpan.minutes(2);
const WINDOW = dynamicWindow(MINUTES);
const BAND: framer.PointsLimit = {
  variant: "points",
  count: COUNT,
  aggregation: "min_max",
};
const LINE: framer.PointsLimit = { ...BAND, aggregation: "average" };
// Longer than the margin after which every write has committed.
const SETTLE = TimeSpan.seconds(3);

const reduceGroup = (group: number[], aggregation: Aggregation): number[] => {
  if (aggregation === "decimate") return [group[0]];
  if (aggregation === "average") return [group.reduce((a, b) => a + b) / group.length];
  const [low, high] = [Math.min(...group), Math.max(...group)];
  return group.indexOf(low) < group.indexOf(high) ? [low, high] : [high, low];
};

// Reduces each series of a raw frame as the Core does: into groups of one number of
// samples, which start at sample 0 of the alignment domain.
const reduce = (frame: framer.Frame, reduction: Reduction): framer.Frame => {
  if (reduction.variant !== "limit") throw new Error("not a limit");
  const { aggregation, pointLimit } = reduction;
  const per = aggregation === "min_max" ? 2 : 1;
  const out = new framer.Frame();
  frame.columns.forEach((column, i) => {
    const s = frame.series[i];
    const count = frame.series
      .filter((_, j) => frame.columns[j] === column)
      .reduce((n, { length }) => n + length, 0);
    const size = count <= pointLimit ? 1 : Math.ceil(count / pointLimit) * per;
    if (size < 2) return out.push(column as channel.Key, s);
    const first = Number(s.alignment & 0xffffffffn);
    const values = Array.from(s.data as Float32Array, Number);
    // A float holds a stamp only to about 100 ns, so stamps reduce from the first one.
    const stamps = s.dataType.equals(DataType.TIMESTAMP);
    const base = stamps ? (s.data as BigInt64Array)[0] : 0n;
    if (stamps)
      (s.data as BigInt64Array).forEach((t, j) => (values[j] = Number(t - base)));
    const points: number[] = [];
    for (let j = 0; j < values.length;) {
      const end = Math.min(j + size - ((first + j) % size), values.length);
      const group = values.slice(j, end);
      points.push(...reduceGroup(group, aggregation));
      if (per === 2 && group.length === 1) points.splice(-1, 1, group[0], group[0]);
      j = end;
    }
    out.push(
      column as channel.Key,
      new Series({
        data: stamps
          ? new BigInt64Array(points.map((p) => base + BigInt(Math.round(p))))
          : new Float32Array(points),
        dataType: s.dataType,
        alignment: s.alignment - BigInt(first % size),
        alignmentMultiple: BigInt(size / per),
        timeRange: s.timeRange,
        clock: s.clock,
      }),
    );
  });
  return out;
};

const createCore = (props: Partial<SyntheticCoreProps> = {}): SyntheticCore =>
  new SyntheticCore({ rate: Rate.hz(100), start: START, now: NOW, ...props });

// Reads as a client does, with true reductions of the raw samples.
const readExact = async (
  core: SyntheticCore,
  tr: TimeRange,
  keys: channel.Key[],
  reduction?: Reduction,
): Promise<framer.Frame> => {
  const raw = core.read(tr, [...new Set([...keys, core.index.key])]);
  return await core.adapt(keys, reduction == null ? raw : reduce(raw, reduction));
};

interface Read {
  tr: TimeRange;
  keys: channel.Key[];
}

interface HarnessProps {
  /** Runs before each reduced read. It can delay it, refuse it, or move its range. */
  onRead?: (read: Read, n: number) => Promise<TimeRange | void> | TimeRange | void;
}

// Wires points to the Core as a feed does.
const createHarness = (core: SyntheticCore, { onRead }: HarnessProps = {}) => {
  const { retrieveChannels, now } = core;
  const store = new cacheStore.Store({ now });
  const joins = new join.Joins(store);
  const reads: Read[] = [];
  const readRemote: cacheReader.Remote = async (tr, keys, reduction) => {
    const read = { tr, keys };
    reads.push(read);
    const changed = await onRead?.(read, reads.length);
    return await readExact(core, changed ?? tr, keys, reduction);
  };
  const reduced = cacheReader.createReduced({ readRemote, batchDebounce: DEBOUNCE });
  const streamer = new cacheStreamer.Multiplexed({
    store,
    joins,
    onWait: () => {},
    openStreamer: async (config, { onReopen, onDrop, onMissed, signal }) => {
      const hardened = new framer.HardenedStreamer(
        async (c) => core.openStreamer(c),
        { ...config, onMissed },
        { breaker: BREAKER, onReopen, onDrop, onRetry: () => {} },
      );
      signal.addEventListener("abort", () => hardened.close());
      await hardened.start();
      return hardened;
    },
    removalDelay: TimeSpan.ZERO,
    breaker: BREAKER,
  });
  // The feed streams the history changes to the store.
  const signals = streamer.demand([core.historyChange.key], (frame) =>
    frame
      .get(core.historyChange.key)
      ?.forEach((s) =>
        s
          .toStrings()
          .forEach((str) =>
            JSON.parse(str).forEach(
              (c: { key: number; time_range: { start: string; end: string } }) =>
                store.invalidate(
                  c.key,
                  new TimeRange(BigInt(c.time_range.start), BigInt(c.time_range.end)),
                ),
            ),
          ),
      ),
  );
  let latestReads = 0;
  const props: cachePoints.Props = {
    store,
    streamer,
    reduced,
    readLatest: async (keys, count, tr) => {
      latestReads++;
      return await core.readLatestTimed(keys, count, tr);
    },
    retrieveChannels,
    now,
    breaker: BREAKER,
  };
  const open = new Set<cachePoints.Points>();
  const subscribe = (
    key: channel.Key,
    window: Window = WINDOW,
    limit: framer.PointsLimit = BAND,
  ): cachePoints.Points => {
    const points = new cachePoints.Points(props, key, window, limit, () => {});
    open.add(points);
    return points;
  };
  return {
    store,
    reads,
    subscribe,
    latestReads: () => latestReads,
    [Symbol.asyncDispose]: async () => {
      open.forEach((p) => p.close());
      signals.close();
      await streamer.close();
      reduced.close();
      joins.close();
      store.close();
    },
  };
};

const succeed = async (points: cachePoints.Points): Promise<void> =>
  await expect.poll(() => points.value().status.variant, POLL).toBe("success");

const valuesOf = (points: cachePoints.Points): number[] =>
  Array.from(points.value().series, Number);

const stampsOf = (points: cachePoints.Points): bigint[] =>
  Array.from(points.value().time!, (t) => t as bigint);

// Compares the band with the raw samples of the Core. A read groups samples by count,
// so a group on the edge of a span can count for either side of the edge.
const expectTrue = (core: SyntheticCore, points: cachePoints.Points): void => {
  const { key } = points;
  const [values, stamps] = [valuesOf(points), stampsOf(points)];
  const width = Number(MINUTES.valueOf()) / (COUNT / 2);
  const raw = core.read(TimeRange.MAX, [core.index.key, key]);
  const samples = Array.from(raw.get(key), Number);
  const times = Array.from(raw.get(core.index.key), (t) => t as bigint);
  for (let i = 0; i < values.length; i += 2) {
    const middle = Number((stamps[i] + stamps[i + 1]) / 2n - START.valueOf());
    const start = Math.floor(
      (Number(START.valueOf() % BigInt(width)) + middle) / width,
    );
    const inner: number[] = [];
    const outer: number[] = [];
    times.forEach((t, j) => {
      const at =
        (Number(START.valueOf() % BigInt(width)) + Number(t - START.valueOf())) / width;
      if (at >= start + 0.5 && at < start + 0.6) inner.push(samples[j]);
      if (at >= start - 0.6 && at < start + 1.6) outer.push(samples[j]);
    });
    expect(values[i]).toBeLessThanOrEqual(values[i + 1]);
    expect(values[i]).toBeGreaterThanOrEqual(Math.min(...outer));
    expect(values[i + 1]).toBeLessThanOrEqual(Math.max(...outer));
    // The newest span can lack its middle.
    if (inner.length === 0) continue;
    expect(values[i]).toBeLessThanOrEqual(Math.min(...inner));
    expect(values[i + 1]).toBeGreaterThanOrEqual(Math.max(...inner));
  }
};

describe("Points", () => {
  describe("window", () => {
    it.each(["min_max", "average", "decimate"] as const)(
      "should draw a short live window with about count points under %s",
      async (aggregation) => {
        const core = createCore();
        await using h = createHarness(core);
        const points = h.subscribe(core.data[0].key, WINDOW, { ...BAND, aggregation });
        await succeed(points);
        const { series, time, end } = points.value();
        expect(series.length).toBeGreaterThanOrEqual(COUNT);
        expect(series.length).toBeLessThanOrEqual(COUNT + 2);
        expect(time?.length).toBe(series.length);
        expect(end?.valueOf()).toBeGreaterThan(NOW.sub(TimeSpan.seconds(1)).valueOf());
      },
    );

    it("should hold the smallest and largest sample of each span", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      expectTrue(core, points);
      for (let i = 0; i < 40; i++) {
        core.advance(TimeSpan.milliseconds(130));
        await sleep.sleep(1);
      }
      expectTrue(core, points);
    });

    it("should give its points in time order inside the window", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      const stamps = stampsOf(points);
      expect(stamps).toEqual([...stamps].sort((a, b) => (a < b ? -1 : 1)));
      expect(stamps.at(-1)).toBeLessThan(points.value().end!.valueOf());
    });

    it("should end at the newest sample of a channel that stopped", async () => {
      const end = START.add(TimeSpan.minutes(3));
      const core = createCore({ end });
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      expect(points.value().series.length).toBeGreaterThanOrEqual(COUNT - 2);
      expect(points.value().end!.after(end)).toBe(false);
      expect(points.value().end!.after(end.sub(TimeSpan.seconds(1)))).toBe(true);
      expectTrue(core, points);
    });

    it("should fill the start of a window whose newest sample is old", async () => {
      const core = createCore({ lag: TimeSpan.seconds(60) });
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      expect(points.value().series.length).toBeGreaterThanOrEqual(COUNT);
      expectTrue(core, points);
    });

    it("should fill a window whose newest sample is just past the slack", async () => {
      const core = createCore({ lag: TimeSpan.seconds(18) });
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      expect(points.value().series.length).toBeGreaterThanOrEqual(COUNT);
      expectTrue(core, points);
    });

    it("should fill the window of a slow channel with one read", async () => {
      const core = createCore({ rate: Rate.hz(0.2) });
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key, WINDOW, LINE);
      await succeed(points);
      expect(points.value().series.length).toBeGreaterThanOrEqual(24);
      expect(h.reads).toHaveLength(1);
    });

    it("should draw a calculation from its history and its stream", async () => {
      const core = createCore({ derived: true });
      await using h = createHarness(core);
      const points = h.subscribe(core.calculated!.key);
      await succeed(points);
      expect(points.value().series.length).toBeGreaterThanOrEqual(COUNT);
      const { end } = points.value();
      core.advance(TimeSpan.seconds(4));
      await expect.poll(() => points.value().end!.after(end!), POLL).toBe(true);
    });

    it("should stop reading a channel that stopped", async () => {
      const core = createCore({ end: START.add(TimeSpan.minutes(3)) });
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      core.advance(SETTLE);
      await expect.poll(() => h.reads.length, POLL).toBe(3);
      core.advance(TimeSpan.minutes(1));
      await sleep.sleep(TimeSpan.milliseconds(1300));
      expect(h.reads).toHaveLength(3);
    });

    it("should succeed with no points for a channel with no samples", async () => {
      const core = createCore({ end: START });
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      expect(points.value().series.length).toBe(0);
      expect(points.value().end).toBeUndefined();
    });
  });

  describe("static window", () => {
    const past = new TimeRange(START, START.add(TimeSpan.minutes(2)));

    it("should read a past window once and stream nothing", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key, staticWindow(past));
      await succeed(points);
      expect(h.reads.map(({ tr }) => tr)).toEqual([past]);
      expect(core.streams(core.data[0].key)).toBe(false);
      expectTrue(core, points);
    });

    it("should stream until the window commits, then stop", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const end = NOW.add(TimeSpan.seconds(2));
      const window = staticWindow(new TimeRange(end.sub(MINUTES), end));
      const points = h.subscribe(core.data[0].key, window);
      await succeed(points);
      expect(core.streams(core.data[0].key)).toBe(true);
      core.advance(TimeSpan.seconds(2));
      core.advance(SETTLE);
      await expect.poll(() => core.streams(core.data[0].key), POLL).toBe(false);
      expect(points.value().end!.after(end)).toBe(false);
      expectTrue(core, points);
    });

    it("should read a window of a calculation that ended a moment ago", async () => {
      const core = createCore({ derived: true });
      await using h = createHarness(core);
      const end = NOW.sub(TimeSpan.seconds(3));
      const window = staticWindow(new TimeRange(end.sub(MINUTES), end));
      const points = h.subscribe(core.calculated!.key, window);
      await succeed(points);
      expect(points.value().series.length).toBeGreaterThanOrEqual(COUNT);
    });

    it("should stop the stream of a virtual channel once the window commits", async () => {
      const core = createCore({ derived: true });
      await using h = createHarness(core);
      const { key } = core.virtual!;
      const end = NOW.add(TimeSpan.seconds(2));
      const points = h.subscribe(
        key,
        staticWindow(new TimeRange(end.sub(MINUTES), end)),
      );
      await succeed(points);
      await expect.poll(() => core.streams(key), POLL).toBe(true);
      core.advance(TimeSpan.seconds(2));
      core.advance(SETTLE);
      await expect.poll(() => core.streams(key), POLL).toBe(false);
      expect(h.reads).toHaveLength(0);
    });
  });

  describe("gap between the read and the stream", () => {
    it("should read a sample that commits after the first read", async () => {
      const core = createCore();
      const hidden = NOW.sub(TimeSpan.milliseconds(700));
      await using h = createHarness(core, {
        onRead: ({ tr }, n) => (n === 1 ? new TimeRange(tr.start, hidden) : undefined),
      });
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      expect(points.value().end!.after(hidden)).toBe(false);
      core.advance(SETTLE);
      await expect.poll(() => h.reads.length, POLL).toBe(2);
      await expect
        .poll(() => {
          expectTrue(core, points);
          return true;
        }, POLL)
        .toBe(true);
    });

    it("should read only the last margin again", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      core.advance(SETTLE);
      await expect.poll(() => h.reads.length, POLL).toBe(2);
      expect(h.reads[1].tr.span.lessThan(TimeSpan.seconds(7))).toBe(true);
      core.advance(SETTLE);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(h.reads).toHaveLength(2);
    });

    it("should read after the stream's ack", async () => {
      const core = createCore({ ackDelay: TimeSpan.milliseconds(60) });
      const streamed: boolean[] = [];
      await using h = createHarness(core, {
        onRead: () => void streamed.push(core.streams(core.data[0].key)),
      });
      const opened = performance.now();
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      expect(streamed).toEqual([true]);
      expect(performance.now() - opened).toBeGreaterThan(4);
    });
  });

  describe("changes", () => {
    it("should read only the range that history changed", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const { key } = core.data[0];
      const points = h.subscribe(key);
      await succeed(points);
      core.advance(SETTLE);
      await expect.poll(() => h.reads.length, POLL).toBe(2);
      const changed = NOW.sub(TimeSpan.minutes(1)).spanRange(TimeSpan.seconds(10));
      core.rewrite(key, changed, 100);
      await expect.poll(() => Math.max(...valuesOf(points)), POLL).toBeGreaterThan(90);
      expect(h.reads).toHaveLength(3);
      expect(h.reads[2].tr.span.lessThan(TimeSpan.seconds(15))).toBe(true);
      core.rewrite(key, changed, -100);
      await expect.poll(() => Math.max(...valuesOf(points)), POLL).toBeLessThan(2);
      expectTrue(core, points);
    });

    it("should not read for a change outside the window", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const { key } = core.data[0];
      const points = h.subscribe(key);
      await succeed(points);
      core.rewrite(key, START.spanRange(TimeSpan.seconds(10)), 100);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(h.reads).toHaveLength(1);
    });

    it("should read again when a change lands during a read", async () => {
      const core = createCore();
      const { key } = core.data[0];
      const changed = NOW.sub(TimeSpan.minutes(1)).spanRange(TimeSpan.seconds(10));
      await using h = createHarness(core, {
        onRead: async (_, n) => {
          if (n !== 1) return;
          // The read answers from before the change.
          core.rewrite(key, changed, 100);
          core.rewrite(key, changed, -100);
          await sleep.sleep(TimeSpan.milliseconds(20));
        },
      });
      const points = h.subscribe(key);
      await succeed(points);
      await expect.poll(() => h.reads.length, POLL).toBe(2);
      expectTrue(core, points);
    });

    it("should move back to older samples when the newest are deleted", async () => {
      const core = createCore({ rate: Rate.hz(10) });
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      // Stream for longer than the window, so no read covers its start.
      for (let i = 0; i < 60; i++) core.advance(TimeSpan.seconds(5));
      const cut = core.now().sub(TimeSpan.minutes(3));
      core.truncate(cut);
      await expect.poll(() => points.value().end?.after(cut), POLL).toBe(false);
      await expect
        .poll(() => points.value().series.length, POLL)
        .toBeGreaterThanOrEqual(COUNT - 2);
      expectTrue(core, points);
    });

    it("should read the range of missed frames", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      core.advance(TimeSpan.seconds(2));
      core.advance(TimeSpan.seconds(2), false);
      core.advance(SETTLE);
      await expect
        .poll(() => {
          expectTrue(core, points);
          return points.value().status.variant;
        }, POLL)
        .toBe("success");
    });

    it("should read the window again after a dropped stream opens", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      const before = h.reads.length;
      core.disconnect();
      core.advance(TimeSpan.seconds(20));
      await expect.poll(() => points.value().status.variant, POLL).toBe("warning");
      expect(points.value().series.length).toBeGreaterThan(0);
      core.reconnect();
      await succeed(points);
      await expect.poll(() => h.reads.length, POLL).toBeGreaterThan(before);
      core.advance(SETTLE);
      await expect
        .poll(
          () => points.value().end?.after(core.now().sub(TimeSpan.seconds(1))),
          POLL,
        )
        .toBe(true);
      expectTrue(core, points);
    });
  });

  describe("shared reads", () => {
    it("should read the channels of one window in one request", async () => {
      const core = createCore({ channels: 20 });
      await using h = createHarness(core);
      const all = core.data.map(({ key }) => h.subscribe(key));
      await Promise.all(all.map(succeed));
      expect(h.reads).toHaveLength(1);
      expect(h.reads[0].keys).toHaveLength(20);
      expect(h.latestReads()).toBe(0);
    });

    it("should draw the other channels when the Core refuses one", async () => {
      const core = createCore({ channels: 3 });
      const refused = core.data[1].key;
      await using h = createHarness(core, {
        onRead: ({ keys }) => {
          if (keys.includes(refused)) throw new AccessDeniedError("no access");
        },
      });
      const [a, b, c] = core.data.map(({ key }) => h.subscribe(key));
      await Promise.all([succeed(a), succeed(c)]);
      await expect.poll(() => b.value().status.variant, POLL).toBe("error");
      expect(b.value().status.description).toContain("no access");
      expect(a.value().series.length).toBeGreaterThanOrEqual(COUNT);
    });
  });

  describe("channels with no stored samples", () => {
    it("should draw a virtual channel from its stream alone", async () => {
      const core = createCore({ derived: true });
      await using h = createHarness(core);
      const points = h.subscribe(core.virtual!.key);
      await succeed(points);
      expect(points.value().series.length).toBe(0);
      await expect.poll(() => core.streams(core.virtual!.key), POLL).toBe(true);
      core.advance(TimeSpan.seconds(4));
      await expect.poll(() => points.value().series.length, POLL).toBeGreaterThan(2);
      expect(h.reads).toHaveLength(0);
    });

    it("should warn and stream when a calculation has no history", async () => {
      const core = createCore({ derived: true });
      await using h = createHarness(core, {
        onRead: () => {
          throw new UnsupportedError("no history");
        },
      });
      const points = h.subscribe(core.calculated!.key);
      await expect.poll(() => points.value().status.variant, POLL).toBe("warning");
      core.advance(TimeSpan.seconds(4));
      await expect.poll(() => points.value().series.length, POLL).toBeGreaterThan(2);
      expect(h.reads).toHaveLength(1);
    });
  });

  describe("failures", () => {
    it("should report a channel of text", async () => {
      const core = createCore();
      core.data[0] = Object.assign(core.data[0], { dataType: DataType.STRING });
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await expect.poll(() => points.value().status.variant, POLL).toBe("error");
      expect(points.value().status.description).toContain(
        "cannot draw a string channel",
      );
      expect(h.reads).toHaveLength(0);
    });

    it("should report a channel it cannot find", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(12_345);
      await expect.poll(() => points.value().status.variant, POLL).toBe("error");
    });

    it("should try a failed read again and keep the streamed samples", async () => {
      const core = createCore();
      await using h = createHarness(core, {
        onRead: (_, n) => {
          if (n < 3) throw new Error("read failed");
        },
      });
      const points = h.subscribe(core.data[0].key);
      await expect.poll(() => points.value().status.variant, POLL).toBe("error");
      await succeed(points);
      expect(h.reads).toHaveLength(3);
      expectTrue(core, points);
    });
  });

  describe("update", () => {
    it("should serve the points it holds until the new ones land", async () => {
      const core = createCore();
      const gate = Promise.withResolvers<void>();
      await using h = createHarness(core, {
        onRead: async (_, n) => (n === 2 ? await gate.promise : undefined),
      });
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      const { series } = points.value();
      points.update(WINDOW, { ...BAND, count: 40 });
      expect(points.value().status.variant).toBe("loading");
      expect(points.value().series).toBe(series);
      gate.resolve();
      await succeed(points);
      expect(points.value().series.length).toBeLessThanOrEqual(42);
      expect(points.value().series.length).toBeGreaterThanOrEqual(40);
    });

    it("should do nothing for an equal request", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      const value = points.value();
      points.update(dynamicWindow(MINUTES), { ...BAND });
      expect(points.value()).toBe(value);
      expect(h.reads).toHaveLength(1);
    });
  });

  describe("snapshot", () => {
    it("should stay the same while nothing changes", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key, WINDOW, LINE);
      await succeed(points);
      expect(points.value()).toBe(points.value());
    });

    it("should release the stream when it closes", async () => {
      const core = createCore();
      await using h = createHarness(core);
      const points = h.subscribe(core.data[0].key);
      await succeed(points);
      points.close();
      await expect.poll(() => core.streams(core.data[0].key), POLL).toBe(false);
    });

    it("should read nothing after it closes during a read", async () => {
      const core = createCore();
      const gate = Promise.withResolvers<void>();
      const read = vi.fn(async () => await gate.promise);
      await using h = createHarness(core, { onRead: read });
      const points = h.subscribe(core.data[0].key);
      await expect.poll(() => read.mock.calls.length, POLL).toBe(1);
      points.close();
      gate.resolve();
      core.advance(SETTLE);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(read).toHaveBeenCalledOnce();
    });
  });
});
