// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type breaker,
  dynamicWindow,
  math,
  Rate,
  type Series,
  Size,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import type { framer } from "@/framer";
import { block as cacheBlock } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { join } from "@/framer/cache/join";
import { plot } from "@/framer/cache/plot";
import { reader as cacheReader } from "@/framer/cache/reader";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { tile as cacheTile } from "@/framer/cache/tile";
import { AccessDeniedError, UnsupportedError, ValidationError } from "@/index";
import { SyntheticCore, type SyntheticCoreProps } from "@/testutil";

// More points than any window here holds samples, so every sample draws.
const EXACT = 2 ** 20;

const START = TimeStamp.seconds(1_000_000);
const RATE = Rate.hz(100);
const PERIOD = RATE.period.valueOf();
const POLL = { timeout: 5000, interval: 5 };
// Long enough for a read that should not start to start.
const QUIET = TimeSpan.milliseconds(50);
const DEBOUNCE = TimeSpan.milliseconds(5);
const BREAKER: breaker.Config = {
  baseInterval: TimeSpan.milliseconds(10),
  maxInterval: TimeSpan.milliseconds(50),
};
const RAW: framer.PlotLimit = {
  variant: "plot",
  count: EXACT,
  aggregation: "min_max",
};
const TILED: framer.PlotLimit = {
  variant: "plot",
  count: 100,
  aggregation: "min_max",
};
const DENIED = {
  variant: "error",
  message: "Failed to read channel data",
  description: "You do not have permission to do that. No read access",
};

/** Returns the range between two times in minutes after the start. */
const minutes = (start: number, end: number): TimeRange =>
  new TimeRange(START.add(TimeSpan.minutes(start)), START.add(TimeSpan.minutes(end)));

// A live window that draws raw samples, and a static one that draws tiles.
const LIVE = dynamicWindow(TimeSpan.seconds(30));
const HOME = staticWindow(minutes(0, 8));

// Returns true when the range is one whole tile of the grid.
const isTile = (tr: TimeRange): boolean => {
  const level = Math.log2(Number(tr.span.valueOf() / TimeSpan.MILLISECOND.valueOf()));
  return (
    Number.isInteger(level) &&
    grid.tileRange({ level, tile: grid.tileAt(tr.start, level) }).equals(tr)
  );
};

// Checks that each sample is the Core's value of the channel at its stamp.
const expectPair = (key: channel.Key, data: Series, time: Series): void =>
  expect(Array.from(data)).toEqual(
    Array.from(time, (t) => {
      const i = Number(((t as bigint) - START.valueOf()) / PERIOD);
      return Math.fround(Math.sin(i / 1000 + key));
    }),
  );

// Checks that each series has the stamps of its raw samples.
const expectTimed = (key: channel.Key, { series, time }: framer.Snapshot): void => {
  expect(time?.series).toHaveLength(series.series.length);
  series.series.forEach((s, i) => expectPair(key, s, time!.series[i]));
};

// Returns the time ranges of the series that the plot draws, oldest first.
const drawnRanges = (points: plot.Plot): TimeRange[] =>
  points
    .value()
    .series.series.map((s) => s.timeRange)
    .sort((a, b) => TimeRange.sort(a, b));

// Returns the largest span inside the snapshot that no series draws.
const largestGap = (points: plot.Plot): bigint => {
  const sorted = drawnRanges(points);
  let end = sorted[0].end.valueOf();
  let gap = 0n;
  for (const tr of sorted.slice(1)) {
    const start = tr.start.valueOf();
    if (start - end > gap) gap = start - end;
    if (tr.end.valueOf() > end) end = tr.end.valueOf();
  }
  return gap;
};

const createCore = (props: Partial<SyntheticCoreProps> = {}): SyntheticCore =>
  new SyntheticCore({
    rate: RATE,
    start: START,
    now: START.add(TimeSpan.minutes(10)),
    ...props,
  });

// Streams a tenth of a second on each step, and waits the pause after it.
const streamOn = async (
  core: SyntheticCore,
  steps: number,
  pause: TimeSpan,
  onStep: () => void = () => {},
): Promise<void> => {
  for (let i = 0; i < steps; i++) {
    core.advance(TimeSpan.milliseconds(100));
    onStep();
    await sleep.sleep(pause);
  }
};

interface Read {
  tr: TimeRange;
  keys: channel.Key[];
  reduction?: Parameters<cacheReader.Remote>[2];
  /** The samples of the read, once it lands. */
  frame?: framer.Frame;
}

interface Setup {
  store?: cacheStore.Props;
  /** Whether a read of tiles holds the time of its samples. */
  timed?: boolean;
  /** Runs before each read of a range. */
  onRead?: (read: Read) => void | Promise<void>;
  /** Runs once a read of a range has its samples, before it lands. */
  onAnswer?: (read: Read) => void | Promise<void>;
  /** Runs once a read of newest samples has them, before it lands. */
  onLatest?: () => void | Promise<void>;
  /** Runs once a read of oldest samples has them, before it lands. */
  onEarliest?: () => void | Promise<void>;
  maxRetries?: number;
  lateInterval?: TimeSpan;
}

/**
 * Wires plots to the Core as a feed does, and records their reads. Each plot pulls a
 * value on every change, as a consumer does.
 */
const createPlot = (
  core: SyntheticCore,
  {
    store: storeProps,
    timed = true,
    onRead = () => {},
    onAnswer = () => {},
    onLatest = () => {},
    onEarliest = () => {},
    maxRetries,
    lateInterval = DEBOUNCE,
  }: Setup = {},
) => {
  const store = new cacheStore.Store({ now: core.now, ...storeProps });
  const joins = new join.Joins(store);
  const { retrieveChannels, now } = core;
  const reads: Read[] = [];
  const readRemote: cacheReader.Remote = async (tr, keys, reduction) => {
    const read: Read = { tr, keys, reduction };
    reads.push(read);
    await onRead(read);
    read.frame =
      timed || reduction == null
        ? await core.readTimed(tr, keys, reduction)
        : core.read(tr, keys, reduction);
    await onAnswer(read);
    return read.frame;
  };
  const latest: TimeRange[] = [];
  const earliest: TimeRange[] = [];
  const reader = new cacheReader.Reader({
    readRemote,
    retrieveChannels,
    store,
    batchDebounce: DEBOUNCE,
    now,
  });
  const reduced = cacheReader.createReduced({
    readRemote,
    batchDebounce: DEBOUNCE,
    paired: true,
  });
  const streamer = new cacheStreamer.Multiplexed({
    store,
    joins,
    onWait: (indexes) => joiner.wake(indexes),
    openStreamer: async (config) => core.openStreamer(config),
    removalDelay: TimeSpan.ZERO,
    breaker: BREAKER,
  });
  const joiner = new join.Joiner({ joins, reader, streamer, now, breaker: BREAKER });
  const props: plot.Props = {
    store,
    joins,
    reader,
    tiles: new cacheTile.Reader({ reduced, store, now }),
    streamer,
    joiner,
    retrieveChannels,
    readLatest: async (keys, count, tr) => {
      latest.push(tr);
      const frame = await core.readLatestTimed(keys, count, tr);
      await onLatest();
      return frame;
    },
    readEarliest: async (keys, count, tr) => {
      earliest.push(tr);
      const frame = await core.readEarliestTimed(keys, count, tr);
      await onEarliest();
      return frame;
    },
    now,
    breaker: maxRetries == null ? BREAKER : { ...BREAKER, maxRetries },
    lateInterval,
  };
  const open = new Set<plot.Plot>();
  const subscribe = (
    key: channel.Key,
    window: Window,
    limit: framer.PlotLimit,
  ): plot.Plot => {
    const points: plot.Plot = new plot.Plot(props, key, window, limit, () =>
      setTimeout(() => {
        if (open.has(points)) points.value();
      }, 0),
    );
    open.add(points);
    points.value();
    return points;
  };
  const unsubscribe = (points: plot.Plot): void => {
    open.delete(points);
    points.close();
  };
  return {
    store,
    joins,
    subscribe,
    unsubscribe,
    reads,
    /** Returns the reads of tiles. */
    tileReads: () => reads.filter(({ reduction }) => reduction != null),
    /** The ranges of the reads of newest, and of oldest, samples. */
    latest,
    earliest,
    /** Waits until the stream of the channel holds each sample from its join on. */
    joined: async (key: channel.Key): Promise<void> =>
      await expect.poll(() => joins.joined(key), POLL).toBe(true),
    /** Whether the newest series that the plot draws is the buffer of the stream. */
    servesBuffer: (points: plot.Plot): boolean =>
      points.value().series.series.at(-1) ===
      (store.open(points.key)?.buffer?.leadingBuffer ?? null),
    [Symbol.asyncDispose]: async () => {
      open.forEach(unsubscribe);
      joiner.close();
      await streamer.close();
      await reader.close();
      reduced.close();
      joins.close();
      store.close();
    },
  };
};

const loads = async (points: plot.Plot): Promise<void> =>
  await expect.poll(() => points.value().status.variant, POLL).toBe("success");

// Waits until the plot ends at a time.
const endsAt = async (points: plot.Plot, end: TimeStamp): Promise<void> =>
  await expect.poll(() => points.value().end?.valueOf(), POLL).toBe(end.valueOf());

describe("Plot", () => {
  describe("snapshot", () => {
    it("should return the same snapshot while nothing changes", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const points = h.subscribe(core.data[0].key, HOME, TILED);
      await loads(points);
      expect(points.value().series.length).toBeGreaterThan(0);
      expect(points.value()).toBe(points.value());
    });

    it("should return the same snapshot for a channel it cannot find", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const points = h.subscribe(12_345, LIVE, RAW);
      await expect.poll(() => points.value().status.variant, POLL).toBe("error");
      expect(points.value()).toBe(points.value());
    });

    it("should keep the snapshot while the view moves inside its tiles", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const span = TimeSpan.minutes(2);
      const level = grid.level(minutes(0, 2));
      const tile = grid.tileRange({
        level,
        tile: grid.tileAt(START.add(span.mult(2)), level),
      });
      const limitAt = (end: TimeStamp): framer.PlotLimit => ({
        ...TILED,
        view: new TimeRange(end.sub(span), end),
      });
      let end = tile.start.add(TimeSpan.seconds(10));
      const points = h.subscribe(core.data[0].key, HOME, limitAt(end));
      await loads(points);
      const before = points.value();
      const reads = h.tileReads().length;
      for (let i = 0; i < 10; i++) {
        end = end.add(TimeSpan.milliseconds(1));
        points.update(HOME, limitAt(end));
        expect(points.value()).toBe(before);
      }
      await sleep.sleep(QUIET);
      expect(h.tileReads()).toHaveLength(reads);
      points.update(HOME, limitAt(tile.end.add(TimeSpan.seconds(1))));
      expect(points.value()).not.toBe(before);
      await expect.poll(() => h.tileReads().length, POLL).toBeGreaterThan(reads);
    });

    it("should draw a settling view from held tiles and read none", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const points = h.subscribe(core.data[0].key, HOME, TILED);
      await loads(points);
      const reads = h.tileReads().length;
      const view = minutes(2, 3);
      points.update(HOME, { ...TILED, view, settling: true });
      expect(points.value().series.length).toBeGreaterThan(0);
      await sleep.sleep(QUIET);
      expect(h.tileReads()).toHaveLength(reads);
      points.update(HOME, { ...TILED, view });
      points.value();
      await expect.poll(() => h.tileReads().length, POLL).toBeGreaterThan(reads);
    });

    it("should keep the series and move the end as the stream grows", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const points = h.subscribe(core.index.key, LIVE, RAW);
      await h.joined(points.key);
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => h.servesBuffer(points), POLL).toBe(true);
      const before = points.value();
      const { length } = before.series;
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => points.value().series.length, POLL).toBe(length + 10);
      const after = points.value();
      expect(after).not.toBe(before);
      expect(after.series).toBe(before.series);
      expect(after.end).toEqual(before.end!.add(TimeSpan.milliseconds(100)));
    });

    it("should end its stream when it closes", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const key = core.data[0].key;
      const points = h.subscribe(key, LIVE, RAW);
      await h.joined(key);
      expect(core.streams(key)).toBe(true);
      h.unsubscribe(points);
      await expect.poll(() => core.streams(key), POLL).toBe(false);
    });

    it("should draw a waiting join's samples, and keep them as the status changes", async () => {
      const core = createCore();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      await using h = createPlot(core, {
        onRead: async ({ reduction }) => {
          if (reduction == null) await gate;
        },
      });
      const key = core.data[0].key;
      const points = h.subscribe(key, LIVE, RAW);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        await expect.poll(() => points.value().end, POLL).toBeDefined();
        core.advance(TimeSpan.seconds(2));
        await expect.poll(() => points.value().series.length, POLL).toBe(200);
        const before = points.value();
        expectTimed(key, before);
        core.disconnect();
        await expect
          .poll(() => points.value().status.variant, POLL)
          .not.toBe(before.status.variant);
        const after = points.value();
        expect(after.series).toBe(before.series);
        expect(after.end).toEqual(before.end);
      } finally {
        release();
      }
    });

    it.each([
      ["the stream fills one", { dynamicBufferSize: 20 }, 0.3, 0],
      ["the stream crosses a block edge", {}, 4, 1],
    ])("should serve the new buffer when %s", async (_, store, seconds, blocks) => {
      const core = createCore();
      await using h = createPlot(core, { store });
      const points = h.subscribe(core.index.key, LIVE, RAW);
      const open = () => h.store.open(points.key);
      await h.joined(points.key);
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => h.servesBuffer(points), POLL).toBe(true);
      const filled = open()?.buffer?.leadingBuffer;
      const block = cacheBlock.rawTile(core.now());
      core.advance(TimeSpan.seconds(seconds));
      await expect.poll(() => open()?.buffer?.leadingBuffer, POLL).not.toBe(filled);
      expect(open()?.tile).toBe(block + blocks);
      expect(h.servesBuffer(points)).toBe(true);
    });
  });

  describe("newest stored sample", () => {
    const END = START.add(TimeSpan.minutes(5));
    // The end of the span of the last sample before END.
    const LAST = END.sub(TimeSpan.milliseconds(10)).add(TimeSpan.nanoseconds(1));
    // A static window that streams.
    const OPEN = staticWindow(new TimeRange(START, TimeStamp.MAX));
    // A Core whose writer stopped at END, an hour before its clock.
    const createIdle = (): SyntheticCore =>
      createCore({ now: END.add(TimeSpan.hours(1)), end: END });

    it("should end a dynamic window at the newest stored sample once it is read", async () => {
      const core = createIdle();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      await using h = createPlot(core, { onLatest: async () => await gate });
      const points = h.subscribe(core.data[0].key, LIVE, RAW);
      await sleep.sleep(QUIET);
      expect(points.value().status.variant).toBe("loading");
      expect(points.value().end).toBeUndefined();
      release();
      await loads(points);
      expect(points.value().series.length).toBe(0);
      expect(points.value().end).toEqual(LAST);
    });

    it.each([
      ["dynamic", LIVE, RAW],
      ["static", OPEN, TILED],
    ])(
      "should read the newest sample of a %s window again after a history change",
      async (_, window, limit) => {
        const core = createIdle();
        await using h = createPlot(core);
        const key = core.data[0].key;
        const points = h.subscribe(key, window, limit);
        await endsAt(points, LAST);
        expect(points.value().streaming).toBe(true);
        const from = END.sub(TimeSpan.minutes(1));
        core.truncate(from);
        h.store.invalidate(key, new TimeRange(from, TimeStamp.MAX));
        expect(points.value().end).toEqual(LAST);
        await endsAt(points, LAST.sub(TimeSpan.minutes(1)));
      },
    );

    it("should join the clock of the first series that a channel with no samples streams", async () => {
      const core = createCore({ now: START });
      await using h = createPlot(core);
      const { key } = core.data[0];
      const points = h.subscribe(key, LIVE, RAW);
      await loads(points);
      expect(h.joins.has(key)).toBe(false);
      expect(points.value().series.length).toBe(0);
      expect(points.value().end).toBeUndefined();
      core.advance(TimeSpan.seconds(1));
      await h.joined(key);
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => points.value().series.length, POLL).toBeGreaterThan(0);
      points.value().series.series.forEach((s) => expect(s.clock).toBe(core.index.key));
    });

    it("should read no newest sample for a static window that ended, until it turns dynamic", async () => {
      const core = createIdle();
      await using h = createPlot(core);
      const points = h.subscribe(core.data[0].key, staticWindow(minutes(0, 1)), TILED);
      await loads(points);
      expect(points.value().end).toBeUndefined();
      expect(points.value().streaming).toBe(false);
      expect(h.latest).toEqual([]);
      points.update(LIVE, TILED);
      await endsAt(points, LAST);
    });

    it("should size the tiles of a static window that streams by the span up to now", async () => {
      const core = createIdle();
      await using h = createPlot(core);
      const points = h.subscribe(core.data[0].key, OPEN, TILED);
      await loads(points);
      const view = new TimeRange(START, core.now());
      const level = grid.level(view);
      const coarsest = grid.pointLimit({
        tile: { level, tile: grid.tileAt(START, level) },
        view,
        points: TILED.count,
        drawn: "min_max",
        aggregation: "min_max",
      });
      const limits = h
        .tileReads()
        .map(({ reduction: r }) => (r?.variant === "limit" ? r.pointLimit : 0));
      expect(Math.max(...limits)).toBe(coarsest);
    });

    it("should read the newest stored sample only inside a new static window", async () => {
      const core = createIdle();
      let release = (): void => {};
      let gate: Promise<void> = Promise.resolve();
      await using h = createPlot(core, { onLatest: async () => await gate });
      const points = h.subscribe(core.data[0].key, OPEN, TILED);
      await endsAt(points, LAST);
      gate = new Promise<void>((resolve) => (release = resolve));
      const next = new TimeRange(END.add(TimeSpan.minutes(10)), TimeStamp.MAX);
      points.update(staticWindow(next), TILED);
      expect(points.value().status.variant).toBe("loading");
      expect(points.value().end).toBeUndefined();
      release();
      await loads(points);
      expect(points.value().end).toBeUndefined();
      expect(h.latest).toEqual([new TimeRange(START, TimeStamp.MAX), next]);
    });

    it("should load a static window that opens past the newest stored sample", async () => {
      const core = createIdle();
      await using h = createPlot(core);
      const next = new TimeRange(END.add(TimeSpan.minutes(10)), TimeStamp.MAX);
      const points = h.subscribe(core.data[0].key, staticWindow(next), TILED);
      await loads(points);
      expect(points.value().end).toBeUndefined();
      expect(h.latest).toEqual([next]);
    });

    it("should drop the newest sample once the clock passes the end", async () => {
      const core = createIdle();
      await using h = createPlot(core);
      const range = new TimeRange(START, core.now().add(TimeSpan.seconds(5)));
      const points = h.subscribe(core.data[0].key, staticWindow(range), RAW);
      await endsAt(points, LAST);
      expect(points.value().streaming).toBe(true);
      core.advance(TimeSpan.minutes(1));
      await expect.poll(() => points.value().streaming, POLL).toBe(false);
      expect(points.value().end).toBeUndefined();
    });

    it("should stop a failing read once the window stops streaming", async () => {
      const core = createIdle();
      await using h = createPlot(core, {
        onLatest: () => {
          throw new Error("connection reset");
        },
      });
      const points = h.subscribe(core.data[0].key, OPEN, TILED);
      await expect.poll(() => points.value().status.variant, POLL).toBe("error");
      points.update(staticWindow(minutes(0, 1)), TILED);
      await loads(points);
      const reads = h.latest.length;
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(h.latest).toHaveLength(reads);
      expect(points.value().status.variant).toBe("success");
      expect(points.value().series.length).toBeGreaterThan(0);
    });

    it("should report no stored sample when the Core cannot read the channel", async () => {
      const core = createIdle();
      await using h = createPlot(core, {
        onLatest: () => {
          throw new UnsupportedError("cannot open iterator on virtual channel");
        },
      });
      const points = h.subscribe(core.data[0].key, LIVE, RAW);
      await loads(points);
      expect(points.value().end).toBeUndefined();
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(h.latest).toHaveLength(1);
    });

    it("should clear the failure once a retried read lands", async () => {
      const core = createIdle();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      await using h = createPlot(core, {
        onLatest: async () => {
          // The first read fails after every other read landed, so none clears it.
          if (h.latest.length > 1) return;
          await gate;
          throw new Error("connection reset");
        },
      });
      const points = h.subscribe(core.data[0].key, LIVE, RAW);
      await sleep.sleep(QUIET);
      release();
      await expect.poll(() => h.latest.length, POLL).toBe(2);
      await loads(points);
      expect(points.value().end).toEqual(LAST);
    });

    it("should stop the channel when the read is denied", async () => {
      const core = createIdle();
      await using h = createPlot(core, {
        onLatest: () => {
          throw new AccessDeniedError("no read access");
        },
      });
      const points = h.subscribe(core.data[0].key, LIVE, RAW);
      await expect.poll(() => points.value().status, POLL).toMatchObject(DENIED);
      // Only a stopped channel keeps the failure once its window stops streaming.
      points.update(staticWindow(minutes(0, 1)), TILED);
      await sleep.sleep(QUIET);
      expect(points.value().status).toMatchObject(DENIED);
      expect(h.latest).toHaveLength(1);
    });
  });

  describe("long window", () => {
    const MONTH = dynamicWindow(TimeSpan.days(30));
    const RAW_SPAN = grid.tileSpan(cacheBlock.RAW_LEVEL);
    const createSlow = (): SyntheticCore =>
      createCore({ rate: Rate.hz(0.5), now: START.add(TimeSpan.days(31)) });

    it("should read raw samples only at the live edge", async () => {
      const core = createSlow();
      await using h = createPlot(core);
      const points = h.subscribe(core.data[0].key, MONTH, TILED);
      const raw = () => h.reads.filter(({ reduction }) => reduction == null);
      await expect.poll(() => raw().length, POLL).toBeGreaterThan(0);
      await loads(points);
      const edge = core.now().sub(RAW_SPAN.mult(2));
      raw().forEach(({ tr }) =>
        expect(tr.start.valueOf()).toBeGreaterThanOrEqual(edge.valueOf()),
      );
      expect(points.value().series.series.length).toBeLessThan(64);
    });

    it("should draw no span twice while the tiles of a new window land", async () => {
      const core = createCore();
      let gate = Promise.resolve();
      const { promise: stalled, resolve: release } = Promise.withResolvers<void>();
      await using h = createPlot(core, {
        onRead: async ({ reduction }) => {
          if (reduction != null) await gate;
        },
      });
      // Its last tile reaches past the start of the raw samples of the next window.
      const ended = minutes(0, 9.5);
      const points = h.subscribe(core.index.key, staticWindow(ended), TILED);
      await loads(points);
      gate = stalled;
      points.update(dynamicWindow(TimeSpan.minutes(10)), TILED);
      await expect
        .poll(() => points.value().series.bounds.upper, POLL)
        .toBeGreaterThan(Number(ended.end.valueOf()));
      const ranges = drawnRanges(points);
      ranges
        .slice(1)
        .forEach((tr, i) => expect(tr.overlapsWith(ranges[i])).toBe(false));
      release();
      await loads(points);
    });

    describe("a writer that trails the commit point", () => {
      const LAG = TimeSpan.seconds(3);
      const WINDOW = dynamicWindow(TimeSpan.minutes(5));
      const edge = grid.tileRange({
        level: cacheBlock.RAW_LEVEL,
        tile: cacheBlock.rawTile(START.add(TimeSpan.minutes(10))),
      }).start;

      // The commit point passes the edge 1 s in, and the writer 3 s in. Each event is
      // between the two.
      it.each<[string, (core: SyntheticCore) => void]>([
        ["", () => {}],
        [
          " after the stream missed frames",
          (core) => core.advance(TimeSpan.milliseconds(100), false),
        ],
        [
          " after the stream dropped",
          (core) => {
            core.disconnect();
            core.reconnect();
          },
        ],
      ])("should draw each late sample at a block edge%s", async (_, event) => {
        const core = createCore({ now: edge, lag: LAG });
        await using h = createPlot(core);
        const points = h.subscribe(core.index.key, WINDOW, RAW);
        await h.joined(core.index.key);
        await streamOn(core, 15, DEBOUNCE, () => points.value());
        event(core);
        // The plot reads what it asks for before the late samples come.
        points.value();
        await sleep.sleep(QUIET);
        await h.joined(core.index.key);
        await streamOn(core, 35, DEBOUNCE, () => points.value());
        await loads(points);
        const times = points
          .value()
          .series.series.flatMap((s) => Array.from(s) as bigint[]);
        const steps = new Set(times.slice(1).map((t, i) => t - times[i]));
        expect([...steps]).toEqual([PERIOD]);
        expect(times.at(-1)).toBeGreaterThan(edge.valueOf());
      });

      it("should reduce the last block of a writer that stopped", async () => {
        const core = createCore({ now: edge, end: edge.sub(TimeSpan.seconds(1)) });
        await using h = createPlot(core);
        const points = h.subscribe(core.data[0].key, WINDOW, TILED);
        await h.joined(points.key);
        await loads(points);
        const raw = points.value().series.length;
        core.advance(grid.tileSpan(cacheBlock.RAW_LEVEL).mult(2));
        await loads(points);
        const { length } = points.value().series;
        expect(length).toBeGreaterThan(0);
        expect(length).toBeLessThan(raw / 2);
      });
    });

    it("should read each tile once as the edge moves", async () => {
      const core = createSlow();
      await using h = createPlot(core);
      const points = h.subscribe(core.data[0].key, MONTH, TILED);
      for (let i = 0; i < 8; i++) {
        await loads(points);
        core.advance(RAW_SPAN);
        points.value();
      }
      await loads(points);
      const tiles = h.tileReads().map(({ tr }) => tr);
      expect(tiles.filter((tr) => !isTile(tr))).toEqual([]);
      const ranges = tiles.map((tr) => `${tr.start.valueOf()}/${tr.end.valueOf()}`);
      expect(new Set(ranges).size).toBe(ranges.length);
    });

    it("should draw only min_max tiles as the edge moves when it keeps extremes", async () => {
      const core = createSlow();
      let slow = false;
      await using h = createPlot(core, {
        // A slow min_max read leaves time for a stand-in to draw.
        onRead: async ({ reduction: r }) => {
          if (slow && r?.variant === "limit" && r.aggregation === "min_max")
            await sleep.sleep(TimeSpan.milliseconds(50));
        },
      });
      // Returns the series of each tile read that drops extremes.
      const averaged = (): Series[] =>
        h.reads.flatMap(({ reduction: r, frame }) =>
          r?.variant === "limit" && r.aggregation !== "min_max"
            ? (frame?.series ?? [])
            : [],
        );
      const points = h.subscribe(core.data[0].key, MONTH, {
        ...TILED,
        aggregation: "average",
        extremesKept: true,
      });
      let drawn = 0;
      await loads(points);
      slow = true;
      for (let i = 0; i < 8; i++) {
        core.advance(RAW_SPAN);
        for (let j = 0; j < 30; j++) {
          const dropped = averaged();
          const { series } = points.value().series;
          drawn += series.filter((s) => dropped.includes(s)).length;
          await sleep.sleep(TimeSpan.milliseconds(5));
        }
      }
      expect(drawn).toBe(0);
    });
  });

  describe("calculation", () => {
    // Streams half a second at a time until the Core commits the time.
    const streamPast = async (
      core: SyntheticCore,
      store: cacheStore.Store,
      time: TimeStamp,
    ): Promise<void> => {
      const committed = time.add(store.commitMargin(core.calculated!.key));
      while (!core.now().after(committed)) {
        core.advance(TimeSpan.milliseconds(500));
        await sleep.sleep(TimeSpan.milliseconds(5));
      }
    };

    it("should draw a calculation's streamed samples until history refills the block the stream left", async () => {
      const core = createCore({ derived: true });
      const { key } = core.calculated!;
      let stalled = false;
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const refills: TimeRange[] = [];
      await using h = createPlot(core, {
        onRead: async ({ tr, keys, reduction }) => {
          if (!stalled || reduction != null || !keys.includes(key)) return;
          refills.push(tr);
          await gate;
        },
      });
      const points = h.subscribe(key, LIVE, RAW);
      // Each drawn series keeps its stamps, and the series leave no gap from 20 s
      // before the end of the block on.
      const expectWhole = (reach: TimeStamp): void => {
        const { series, time } = points.value();
        const starts = series.series.map((s) => s.timeRange.start);
        expect(TimeStamp.min(...starts).before(reach)).toBe(true);
        expect(largestGap(points)).toBeLessThanOrEqual(PERIOD);
        expect(time?.series.map((t) => t.length)).toEqual(
          series.series.map((s) => s.length),
        );
      };
      try {
        await h.joined(key);
        const left = cacheBlock.rawTile(core.now());
        const range = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile: left });
        const reach = range.end.sub(TimeSpan.seconds(20));
        stalled = true;
        // The block gives way to history once the commit point passes it.
        await streamPast(core, h.store, range.end);
        await expect
          .poll(() => refills.some((tr) => tr.start.equals(range.start)), POLL)
          .toBe(true);
        const block = h.store.raw(key, left);
        expect(block.covers(range)).toBe(false);
        expectWhole(reach);
        stalled = false;
        release();
        await expect.poll(() => block.coveredEnd.equals(range.end), POLL).toBe(true);
        expectWhole(reach);
      } finally {
        release();
      }
    });

    it("should keep a calculation drawn across a block edge beside a plot of its input", async () => {
      const tile = cacheBlock.rawTile(START.add(TimeSpan.minutes(10)));
      const { end } = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile });
      const core = createCore({ now: end.sub(TimeSpan.seconds(1)), derived: true });
      const { key } = core.calculated!;
      const input = core.data[0].key;
      await using h = createPlot(core);
      const points = h.subscribe(key, LIVE, RAW);
      h.subscribe(input, LIVE, RAW);
      await Promise.all([h.joined(key), h.joined(input)]);
      // The input's commit point passes the edge before the calculation's does.
      const reach = end.sub(TimeSpan.seconds(20));
      while (core.now().before(end.add(TimeSpan.seconds(7)))) {
        core.advance(TimeSpan.milliseconds(250));
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(drawnRanges(points)[0].start.before(reach)).toBe(true);
        expect(largestGap(points)).toBeLessThanOrEqual(PERIOD);
      }
    });

    describe("a catch-up read past the commit point", () => {
      const tile = cacheBlock.rawTile(START.add(TimeSpan.minutes(10)));
      const { end } = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile });
      const trusted = new TimeRange(end.sub(TimeSpan.milliseconds(1500)), end);
      // The read fills the block up to this clock, past the commit point.
      const NOW = end.sub(TimeSpan.milliseconds(500));

      // Returns the drawn values whose stamps are in the trusted range.
      const drawn = (points: plot.Plot): number[] => {
        const { series, time } = points.value();
        return series.series.flatMap((s, i) =>
          Array.from(s, Number).filter((_, j) => {
            const stamp = time?.series[i].at(j) as bigint | undefined;
            return stamp != null && trusted.contains(new TimeStamp(stamp));
          }),
        );
      };

      it("should give its samples to history when the stream writes none of the block", async () => {
        const core = createCore({ now: NOW, derived: true });
        const { key } = core.calculated!;
        await using h = createPlot(core);
        const points = h.subscribe(key, LIVE, RAW);
        await h.joined(key);
        await expect.poll(() => drawn(points).length, POLL).toBeGreaterThanOrEqual(99);
        const count = drawn(points).length;
        core.pause([key], TimeSpan.milliseconds(500));
        // An input that arrives late changes the history of the trusted samples.
        core.rewrite(key, trusted, 1000);
        await streamPast(core, h.store, end);
        await expect
          .poll(() => drawn(points).filter((v) => v > 500).length, POLL)
          .toBe(count);
      });

      it("should give the samples of a block before the newest one to history", async () => {
        const core = createCore({
          now: end.add(TimeSpan.milliseconds(500)),
          derived: true,
        });
        const { key } = core.calculated!;
        await using h = createPlot(core);
        const points = h.subscribe(key, LIVE, RAW);
        await h.joined(key);
        await expect.poll(() => drawn(points).length, POLL).toBeGreaterThanOrEqual(149);
        const count = drawn(points).length;
        core.rewrite(key, trusted, 1000);
        await streamPast(core, h.store, end);
        await expect
          .poll(() => drawn(points).filter((v) => v > 500).length, POLL)
          .toBe(count);
      });

      it("should give its samples to history when it lands after the stream left the block", async () => {
        const core = createCore({ now: NOW, derived: true });
        const { key } = core.calculated!;
        const { promise: gate, resolve: release } = Promise.withResolvers<void>();
        let answered = false;
        await using h = createPlot(core, {
          onAnswer: async ({ tr, keys }) => {
            if (!keys.includes(key) || !tr.end.equals(TimeStamp.MAX)) return;
            answered = true;
            await gate;
          },
        });
        const points = h.subscribe(key, LIVE, RAW);
        try {
          await expect.poll(() => answered, POLL).toBe(true);
          core.pause([key], TimeSpan.milliseconds(500));
          core.rewrite(key, trusted, 1000);
          core.advance(TimeSpan.milliseconds(500));
        } finally {
          release();
        }
        await h.joined(key);
        const count = drawn(points).length;
        expect(count).toBeGreaterThanOrEqual(99);
        await streamPast(core, h.store, end);
        await expect
          .poll(() => drawn(points).filter((v) => v > 500).length, POLL)
          .toBe(count);
      });
    });
  });

  describe("high rate", () => {
    const LIVE_SAMPLES = 2 ** 14;
    const PAUSE = TimeSpan.milliseconds(5);
    const GAP = TimeSpan.milliseconds(10).valueOf();
    const createFast = (rate: number = 2000): SyntheticCore =>
      createCore({ rate: Rate.hz(rate), now: START.add(TimeSpan.minutes(1)) });

    // Returns the raw samples the store holds of the channel near the clock.
    const heldSamples = (
      store: cacheStore.Store,
      key: channel.Key,
      now: TimeStamp,
    ): number => {
      const last = cacheBlock.rawTile(now);
      return math.sum(
        [last - 2, last - 1, last].flatMap(
          (i) =>
            store
              .findRaw(key, i)
              ?.seriesIn(TimeRange.MAX)
              .map((s) => s.length) ?? [],
        ),
      );
    };

    it("should keep the held and drawn samples bounded", async () => {
      const core = createFast();
      await using h = createPlot(core, { store: { liveSamples: LIVE_SAMPLES } });
      const keys = [core.index.key, core.data[0].key];
      const points = keys.map((key) => h.subscribe(key, LIVE, TILED));
      await Promise.all(keys.map(h.joined));
      await streamOn(core, 200, PAUSE);
      await Promise.all(points.map(loads));
      for (const key of keys)
        expect(heldSamples(h.store, key, core.now())).toBeLessThanOrEqual(LIVE_SAMPLES);
      const floor = h.store.floor(core.index.key);
      expect(floor).toBeDefined();
      const reach = core.now().sub(TimeSpan.seconds(29)).valueOf();
      points.forEach((p) => {
        const { series } = p.value();
        expect(series.length).toBeLessThanOrEqual(LIVE_SAMPLES);
        expect(series.series[0].timeRange.start.valueOf()).toBeLessThanOrEqual(reach);
        const raw = series.series.filter((s) => s.timeRange.start.equals(floor!.start));
        expect(raw).toHaveLength(1);
      });
      // A pair reads its tiles together, so their spans match.
      const [x, y] = points.map((p) =>
        p
          .value()
          .series.series.filter((s) => !s.timeRange.end.after(floor!.start))
          .map((s) => s.timeRange.toString()),
      );
      expect(x.length).toBeGreaterThan(0);
      expect(y).toEqual(x);
    });

    it("should read no tiles of the samples the store drops while the view settles", async () => {
      const core = createFast();
      await using h = createPlot(core, { store: { liveSamples: LIVE_SAMPLES } });
      const key = core.index.key;
      const points = h.subscribe(key, LIVE, TILED);
      await h.joined(key);
      await streamOn(core, 100, PAUSE);
      await loads(points);
      await sleep.sleep(QUIET);
      const reads = h.tileReads().length;
      points.update(LIVE, { ...TILED, settling: true });
      const kept = h.store.floor(key)?.kept;
      await streamOn(core, 100, PAUSE);
      expect(h.store.floor(key)?.kept?.after(kept!)).toBe(true);
      points.value();
      await sleep.sleep(QUIET);
      expect(h.tileReads()).toHaveLength(reads);
      points.update(LIVE, TILED);
      points.value();
      await expect.poll(() => h.tileReads().length, POLL).toBeGreaterThan(reads);
    });

    it("should draw the samples the store drops until their tiles land", async () => {
      const core = createFast();
      let stalled = false;
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      await using h = createPlot(core, {
        store: { liveSamples: LIVE_SAMPLES },
        onRead: async ({ reduction }) => {
          if (reduction != null && stalled) await gate;
        },
      });
      const key = core.index.key;
      const points = h.subscribe(key, LIVE, TILED);
      try {
        await h.joined(key);
        await streamOn(core, 100, PAUSE);
        await loads(points);
        stalled = true;
        const kept = h.store.floor(key)?.kept;
        await streamOn(core, 100, PAUSE);
        expect(h.store.floor(key)?.kept?.after(kept!)).toBe(true);
        expect(largestGap(points)).toBeLessThanOrEqual(GAP);
      } finally {
        release();
      }
    });

    it("should draw a data channel's samples the store drops until their tiles land", async () => {
      const core = createFast(5000);
      await using h = createPlot(core);
      const index = core.index.key;
      const data = core.data[0].key;
      h.subscribe(index, LIVE, TILED);
      await h.joined(index);
      // A later join reads further, so the data channel's first series crosses a
      // series edge of the index, where the floor moves.
      core.advance(TimeSpan.milliseconds(20));
      await sleep.sleep(TimeSpan.milliseconds(1));
      const points = h.subscribe(data, LIVE, TILED);
      await h.joined(data);
      const gaps: bigint[] = [];
      for (let i = 0; i < 90; i++) {
        await streamOn(core, 1, TimeSpan.milliseconds(1));
        gaps.push(largestGap(points));
      }
      expect(gaps.filter((gap) => gap > GAP)).toEqual([]);
    });

    it("should move past the samples of a floor once its tiles land", async () => {
      const core = createFast();
      let stalls: { tr: TimeRange; resolve: () => void }[] = [];
      let stalled = false;
      await using h = createPlot(core, {
        store: { liveSamples: LIVE_SAMPLES },
        onRead: async ({ tr, reduction }) => {
          if (reduction != null && stalled)
            await new Promise<void>((resolve) => stalls.push({ tr, resolve }));
        },
      });
      const key = core.index.key;
      const points = h.subscribe(key, LIVE, TILED);
      // Lands the tiles of each floor once the floor after it moves, so the tiles of
      // the newest floor are always missing.
      const release = (): void => {
        const kept = h.store.floor(key)?.kept;
        if (kept == null) return;
        const landed = stalls.filter(({ tr }) => !tr.end.after(kept));
        stalls = stalls.filter((s) => !landed.includes(s));
        landed.forEach(({ resolve }) => resolve());
      };
      try {
        await h.joined(key);
        stalled = true;
        await streamOn(core, 300, PAUSE, release);
        const kept = h.store.floor(key)!.kept!;
        const before = points
          .value()
          .series.series.filter((s) => s.timeRange.start.before(kept));
        expect(math.sum(before.map((s) => s.length))).toBeLessThan(LIVE_SAMPLES);
        expect(largestGap(points)).toBeLessThanOrEqual(GAP);
      } finally {
        stalled = false;
        stalls.forEach(({ resolve }) => resolve());
      }
    });

    it("should reduce the tile that raw samples cut at the group size of the tile before it", async () => {
      const core = createCore({
        rate: Rate.hz(5000),
        now: START.add(TimeSpan.minutes(4)),
      });
      await using h = createPlot(core);
      const window = dynamicWindow(TimeSpan.minutes(4));
      const points = h.subscribe(core.data[0].key, window, TILED);
      await h.joined(points.key);
      // Moves the floor into a raw block, so the tile before it is cut.
      await streamOn(core, 150, TimeSpan.milliseconds(1));
      const [whole, cut] = points
        .value()
        .series.series.filter((s) => s.alignmentMultiple > 1n)
        .sort((a, b) => TimeRange.sort(a.timeRange, b.timeRange))
        .slice(-2);
      const blockSpan = grid.tileSpan(cacheBlock.RAW_LEVEL);
      expect(cut.timeRange.span.lessThan(blockSpan)).toBe(true);
      const ratio = Number(cut.alignmentMultiple) / Number(whole.alignmentMultiple);
      expect(ratio).toBeGreaterThan(0.9);
    });
  });

  describe("failed reads", () => {
    it("should read raw samples again after a failed read", async () => {
      const core = createCore();
      await using h = createPlot(core, {
        onRead: () => {
          if (h.reads.length === 1) throw new Error("stream closed unexpectedly");
        },
      });
      const window = dynamicWindow(TimeSpan.minutes(2));
      const points = h.subscribe(core.data[0].key, window, RAW);
      await loads(points);
      expect(h.reads.length).toBeGreaterThan(1);
      expect(points.value().series.length).toBeGreaterThanOrEqual(12_000);
    });

    it("should read a tile again after a failed read", async () => {
      const core = createCore();
      await using h = createPlot(core, {
        onRead: () => {
          if (h.reads.length === 1) throw new Error("connection reset");
        },
      });
      const points = h.subscribe(core.data[0].key, HOME, TILED);
      await expect.poll(() => h.reads.length, POLL).toBeGreaterThan(0);
      const [{ tr }] = h.reads;
      await expect
        .poll(() => h.reads.filter((r) => r.tr.equals(tr)).length, POLL)
        .toBe(2);
      await loads(points);
    });

    it("should use one retry for all the tiles that fail together", async () => {
      const core = createCore();
      const failures = 2;
      await using h = createPlot(core, {
        onRead: ({ tr }) => {
          if (h.reads.filter((r) => r.tr.equals(tr)).length <= failures)
            throw new Error("connection reset");
        },
        maxRetries: failures,
      });
      const points = h.subscribe(core.data[0].key, HOME, TILED);
      await loads(points);
      expect(new Set(h.reads.map((r) => r.tr.toString())).size).toBeGreaterThan(
        failures,
      );
    });

    it("should stop finding a channel once its retries run out", async () => {
      const core = createCore();
      let retrieves = 0;
      core.retrieveChannels = async () => {
        retrieves++;
        throw new Error("stream closed unexpectedly");
      };
      await using h = createPlot(core, { maxRetries: 1 });
      const points = h.subscribe(core.data[0].key, LIVE, RAW);
      await expect
        .poll(() => points.value().status, POLL)
        .toMatchObject({ variant: "error", description: "Stream closed unexpectedly" });
      await sleep.sleep(TimeSpan.milliseconds(100));
      points.value();
      expect(retrieves).toBe(2);
    });

    it("should read a window that ended once the Core comes back", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const live = staticWindow(minutes(8, 11));
      const points = h.subscribe(core.data[0].key, live, RAW);
      await expect.poll(() => points.value().series.length, POLL).toBeGreaterThan(0);
      core.disconnect();
      await sleep.sleep(TimeSpan.milliseconds(100));
      points.update(staticWindow(minutes(0, 2)), RAW);
      points.value();
      core.reconnect();
      await expect
        .poll(() => points.value().series.length, POLL)
        .toBeGreaterThanOrEqual(12_000);
    });

    it("should draw the other channels when the Core refuses one", async () => {
      const core = createCore({ channels: 2 });
      const [allowed, refused] = core.data.map(({ key }) => key);
      await using h = createPlot(core, {
        onRead: ({ keys }) => {
          if (keys.includes(refused)) throw new AccessDeniedError("no read access");
        },
      });
      const [a, b] = [allowed, refused].map((key) =>
        h.subscribe(key, dynamicWindow(TimeSpan.minutes(8)), TILED),
      );
      await loads(a);
      expect(a.value().series.length).toBeGreaterThan(0);
      await expect.poll(() => b.value().status, POLL).toMatchObject(DENIED);
    });

    it("should stop reading raw samples after a definitive failure", async () => {
      const core = createCore();
      await using h = createPlot(core, {
        onRead: () => {
          throw new AccessDeniedError("no read access");
        },
      });
      const window = dynamicWindow(TimeSpan.minutes(2));
      const points = h.subscribe(core.data[0].key, window, RAW);
      await expect.poll(() => points.value().status, POLL).toMatchObject(DENIED);
      await sleep.sleep(TimeSpan.milliseconds(100));
      const { length } = h.reads;
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(h.reads).toHaveLength(length);
    });

    it("should keep a rejected tile's error until the request changes", async () => {
      const core = createCore();
      await using h = createPlot(core, {
        onRead: () => {
          if (h.reads.length === 1) throw new ValidationError("reduction rejected");
        },
      });
      const points = h.subscribe(core.data[0].key, HOME, TILED);
      const failure = {
        variant: "error",
        message: "Failed to read channel data",
        description: "Reduction rejected",
      };
      await expect.poll(() => points.value().status, POLL).toMatchObject(failure);
      // A history change reads the other tiles again, and the reads succeed.
      const { length } = h.reads;
      h.store.invalidate(points.key);
      await expect.poll(() => h.reads.length, POLL).toBeGreaterThan(length);
      await sleep.sleep(QUIET);
      expect(points.value().status).toMatchObject(failure);
      const [{ tr }] = h.reads;
      expect(h.reads.filter((r) => r.tr.equals(tr))).toHaveLength(1);
      points.update(HOME, { ...TILED, view: minutes(0, 8) });
      await sleep.sleep(QUIET);
      expect(points.value().status).toMatchObject(failure);
      points.update(HOME, { ...TILED, count: 200 });
      await loads(points);
      const before = h.reads.length;
      points.update(HOME, TILED);
      points.value();
      await expect
        .poll(() => h.reads.slice(before).some((r) => r.tr.equals(tr)), POLL)
        .toBe(true);
    });
  });

  describe("late samples", () => {
    const EDGE = grid.tileRange({
      level: cacheBlock.RAW_LEVEL,
      tile: cacheBlock.rawTile(START.add(TimeSpan.minutes(10))),
    }).start;

    // Draws the window that ends at the newest sample, as a line plot does.
    const follow = (points: plot.Plot, span: TimeSpan): bigint[] => {
      const { end } = points.value();
      if (end == null) return [];
      const view = new TimeRange(end.sub(span), end);
      points.update(dynamicWindow(span), { ...RAW, view });
      return points
        .value()
        .series.series.flatMap((s) => Array.from(s) as bigint[])
        .filter((t) => t >= view.start.valueOf() && t < end.valueOf());
    };

    // Waits until the window holds each sample up to the newest one written, once.
    const drawsAll = async (
      core: SyntheticCore,
      points: plot.Plot,
      span: TimeSpan,
    ): Promise<void> => {
      const newest = core.readLatest([core.index.key], 1).series[0].at(-1, true);
      await expect
        .poll(() => {
          const times = follow(points, span);
          const steps = new Set(times.slice(1).map((t, i) => t - times[i]));
          return { steps: [...steps], count: times.length, newest: times.at(-1) };
        }, POLL)
        .toEqual({ steps: [PERIOD], count: Number(span.valueOf() / PERIOD), newest });
    };

    interface Late {
      name: string;
      span: TimeSpan;
      lag: TimeSpan;
      now?: TimeStamp;
    }

    it.each<Late>([
      {
        name: "0.8 s late in a 500 ms window",
        span: TimeSpan.milliseconds(500),
        lag: TimeSpan.milliseconds(800),
      },
      {
        name: "40 s late in a 30 s window",
        span: TimeSpan.seconds(30),
        lag: TimeSpan.seconds(40),
      },
      {
        name: "2 min late in a 5 min window",
        span: TimeSpan.minutes(5),
        lag: TimeSpan.minutes(2),
      },
      {
        name: "that has not passed the block edge of the commit point",
        span: TimeSpan.minutes(5),
        lag: TimeSpan.seconds(3),
        now: EDGE.add(TimeSpan.milliseconds(1500)),
      },
    ])(
      "should draw each sample of a writer $name",
      async ({ span, lag, now = EDGE.add(TimeSpan.seconds(30)) }) => {
        const core = createCore({ now, lag });
        await using h = createPlot(core);
        const points = h.subscribe(core.index.key, dynamicWindow(span), RAW);
        await h.joined(core.index.key);
        await loads(points);
        await streamOn(core, 40, DEBOUNCE, () => follow(points, span));
        await drawsAll(core, points, span);
      },
    );

    const FIVE = TimeSpan.minutes(5);
    const TWO_MINUTES = TimeSpan.minutes(2);
    const createLate = (props: Partial<SyntheticCoreProps> = {}): SyntheticCore =>
      createCore({
        now: EDGE.add(TimeSpan.milliseconds(1500)),
        lag: TimeSpan.seconds(3),
        ...props,
      });

    it("should draw late data that streams with no time range", async () => {
      const core = createLate({ dataUntimed: true });
      await using h = createPlot(core);
      const { key } = core.data[0];
      const points = h.subscribe(key, dynamicWindow(FIVE), RAW);
      await h.joined(key);
      await loads(points);
      await streamOn(core, 5, DEBOUNCE);
      const newest = core.now().sub(TimeSpan.seconds(3)).sub(RATE.period.mult(2));
      await expect
        .poll(() => {
          const { time } = points.value();
          return time?.series.some((s) => (s.at(-1) as bigint) >= newest.valueOf());
        }, POLL)
        .toBe(true);
    });

    it("should read again for samples that come while the tile is read", async () => {
      const core = createLate();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      await using h = createPlot(core, {
        onAnswer: async ({ reduction }) => {
          if (reduction != null) await gate;
        },
      });
      const points = h.subscribe(core.index.key, dynamicWindow(FIVE), RAW);
      await h.joined(core.index.key);
      await expect.poll(() => h.tileReads().length, POLL).toBeGreaterThan(0);
      await expect
        .poll(() => h.tileReads().every(({ frame }) => frame != null), POLL)
        .toBe(true);
      await streamOn(core, 3, DEBOUNCE);
      release();
      await drawsAll(core, points, FIVE);
    });

    it("should stay loaded and read at most once in each interval", async () => {
      const core = createLate();
      await using h = createPlot(core, { lateInterval: TimeSpan.milliseconds(100) });
      const points = h.subscribe(core.index.key, dynamicWindow(FIVE), RAW);
      await h.joined(core.index.key);
      await loads(points);
      const reads = h.tileReads().length;
      const started = performance.now();
      const variants = new Set<string>();
      // The writer stays before the edge.
      await streamOn(core, 14, TimeSpan.milliseconds(20), () =>
        variants.add(points.value().status.variant),
      );
      const intervals = Math.ceil((performance.now() - started) / 100);
      const late = h.tileReads().length - reads;
      expect(late).toBeGreaterThan(0);
      expect(late).toBeLessThanOrEqual(intervals + 1);
      expect([...variants]).toEqual(["success"]);
    });

    it("should read a complete tile once when a late sample repeats", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const { key } = core.index;
      // The start of the window cuts its first tile, which is then never cached.
      const range = minutes(0.5, 20);
      const points = h.subscribe(key, staticWindow(range), RAW);
      await h.joined(key);
      await loads(points);
      const reads = h.tileReads().length;
      const old = new TimeRange(range.start, range.start.add(TimeSpan.seconds(1)));
      core.stream(await core.readTimed(old, [key]));
      await sleep.sleep(QUIET);
      expect(points.value().status.variant).toBe("success");
      expect(h.tileReads()).toHaveLength(reads);
    });

    it("should move the end of a static window that streams to late samples", async () => {
      const core = createCore({ lag: TWO_MINUTES });
      await using h = createPlot(core);
      const window = staticWindow(minutes(0, 20));
      const points = h.subscribe(core.index.key, window, RAW);
      await h.joined(core.index.key);
      await loads(points);
      await streamOn(core, 5, DEBOUNCE);
      const newest = core.now().sub(TWO_MINUTES).sub(RATE.period);
      await endsAt(points, newest.add(TimeSpan.nanoseconds(1)));
      const last = (): unknown => points.value().series.series.at(-1)?.at(-1);
      await expect.poll(last, POLL).toBe(newest.valueOf());
    });

    describe("after a static window ends", () => {
      const lag = TimeSpan.seconds(4);
      const range = new TimeRange(EDGE.sub(TimeSpan.minutes(2)), EDGE);
      const inRange = Number(range.span.valueOf() / PERIOD);
      const drawn = (points: plot.Plot): number =>
        points.value().series.series.reduce((n, s) => n + s.length, 0);

      it("should draw the samples that come after a window that streamed ends", async () => {
        const core = createCore({ now: EDGE.sub(TimeSpan.seconds(1)), lag });
        await using h = createPlot(core);
        const points = h.subscribe(core.index.key, staticWindow(range), RAW);
        await h.joined(core.index.key);
        await loads(points);
        // The last sample of the window comes 5 s in.
        await streamOn(core, 60, DEBOUNCE, () => points.value());
        await expect.poll(() => drawn(points), POLL).toBe(inRange);
        await expect.poll(() => core.streams(core.index.key), POLL).toBe(false);
      });

      it("should draw the samples that come after the plot opens", async () => {
        const core = createCore({ now: EDGE.add(TimeSpan.seconds(2)), lag });
        await using h = createPlot(core);
        const points = h.subscribe(core.index.key, staticWindow(range), RAW);
        await loads(points);
        expect(drawn(points)).toBeLessThan(inRange);
        await expect.poll(() => core.streams(core.index.key), POLL).toBe(true);
        await streamOn(core, 30, DEBOUNCE, () => points.value());
        await expect.poll(() => drawn(points), POLL).toBe(inRange);
        await expect.poll(() => core.streams(core.index.key), POLL).toBe(false);
      });

      const drawsStored = async (
        core: SyntheticCore,
        points: plot.Plot,
        { start }: TimeRange,
      ): Promise<void> => {
        const newest = core.readLatest([core.index.key], 1).series[0].at(-1, true);
        const stored = ((newest as bigint) - start.valueOf()) / PERIOD + 1n;
        await expect.poll(() => drawn(points), POLL).toBe(Number(stored));
      };

      it("should draw the late samples that wait for a read as the window ends", async () => {
        // The writer goes from the second to last tile into the last one, then pauses
        // before the window ends.
        const span = TimeSpan.minutes(4);
        const level = grid.level(new TimeRange(EDGE, EDGE.add(span)));
        const { end } = grid.tileRange({ level, tile: grid.tileAt(EDGE, level) });
        const window = new TimeRange(end.sub(span), end);
        const core = createCore({
          now: end.sub(TimeSpan.seconds(61)),
          lag: TimeSpan.seconds(99),
        });
        // Only the first late sample reads the tiles again in time.
        await using h = createPlot(core, { lateInterval: TimeSpan.HOUR });
        const { key } = core.index;
        const points = h.subscribe(key, staticWindow(window), RAW);
        await h.joined(key);
        await loads(points);
        for (let i = 0; i < 55; i++) {
          core.advance(TimeSpan.seconds(1));
          points.value();
          await sleep.sleep(DEBOUNCE);
        }
        core.pause([key], TimeSpan.seconds(10));
        await drawsStored(core, points, window);
      });

      it("should draw the samples stored between the read of its tiles and its stream", async () => {
        // The writer goes from the second to last tile into the last one.
        const core = createCore({
          now: EDGE.add(TimeSpan.seconds(2)),
          lag: TimeSpan.seconds(80),
        });
        let written = false;
        await using h = createPlot(core, {
          onAnswer: () => {
            if (written || !h.tileReads().every(({ frame }) => frame != null)) return;
            written = true;
            core.advance(TimeSpan.seconds(30));
          },
        });
        const points = h.subscribe(core.index.key, staticWindow(range), RAW);
        await loads(points);
        await drawsStored(core, points, range);
      });

      it("should not stream a window that has samples after it", async () => {
        const core = createCore({ now: EDGE.add(TimeSpan.seconds(10)), lag });
        await using h = createPlot(core);
        const points = h.subscribe(core.index.key, staticWindow(range), RAW);
        await loads(points);
        await sleep.sleep(QUIET);
        points.value();
        expect(drawn(points)).toBe(inRange);
        expect(core.streams(core.index.key)).toBe(false);
      });

      it("should stream again once a delete removes the samples after the end", async () => {
        const core = createCore({ now: EDGE.add(TimeSpan.seconds(10)), lag });
        await using h = createPlot(core);
        const { key } = core.index;
        const points = h.subscribe(key, staticWindow(range), RAW);
        await loads(points);
        await sleep.sleep(QUIET);
        expect(core.streams(key)).toBe(false);
        const from = EDGE.sub(TimeSpan.seconds(1));
        core.truncate(from);
        h.store.invalidate(key, new TimeRange(from, TimeStamp.MAX));
        await expect.poll(() => core.streams(key), POLL).toBe(true);
      });

      it("should stop streaming when the window moves to one that is complete", async () => {
        const core = createCore({ now: EDGE.add(TimeSpan.seconds(2)), lag });
        await using h = createPlot(core);
        const { key } = core.index;
        const points = h.subscribe(key, staticWindow(range), RAW);
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        const end = EDGE.sub(TimeSpan.minutes(1));
        points.update(staticWindow(new TimeRange(range.start, end)), RAW);
        await loads(points);
        await expect.poll(() => core.streams(key), POLL).toBe(false);
      });

      it("should wait again after its reads failed more than the breaker allows", async () => {
        const core = createCore({ now: EDGE.add(TimeSpan.seconds(2)), lag });
        let down = true;
        await using h = createPlot(core, {
          maxRetries: 1,
          onLatest: () => {
            if (down) throw new Error("connection reset");
          },
        });
        const { key } = core.index;
        const points = h.subscribe(key, staticWindow(range), RAW);
        await expect.poll(() => h.latest.length, POLL).toBeGreaterThan(3);
        expect(points.value().series.length).toBeGreaterThan(0);
        down = false;
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        await loads(points);
        await streamOn(core, 30, DEBOUNCE, () => points.value());
        await expect.poll(() => drawn(points), POLL).toBe(inRange);
      });

      it("should stop streaming when the plot closes", async () => {
        const core = createCore({ now: EDGE.add(TimeSpan.seconds(2)), lag });
        await using h = createPlot(core);
        const points = h.subscribe(core.index.key, staticWindow(range), RAW);
        await expect
          .poll(() => {
            points.value();
            return core.streams(core.index.key);
          }, POLL)
          .toBe(true);
        points.close();
        await expect.poll(() => core.streams(core.index.key), POLL).toBe(false);
      });
    });

    it("should give no end to a static window for samples before it", async () => {
      const core = createLate();
      await using h = createPlot(core);
      const now = core.now();
      const window = staticWindow(new TimeRange(now, now.add(TimeSpan.minutes(10))));
      const points = h.subscribe(core.index.key, window, RAW);
      await expect.poll(() => points.value().status.variant, POLL).not.toBe("loading");
      await streamOn(core, 5, DEBOUNCE);
      // The first streamed sample names the clock to join.
      await h.joined(core.index.key);
      await sleep.sleep(QUIET);
      expect(points.value().end).toBeUndefined();
    });

    describe("next to a view", () => {
      const span = TimeSpan.seconds(8);
      const level = grid.level(new TimeRange(EDGE, EDGE.add(span)));
      const end = EDGE.sub(grid.tileSpan(level).mult(4));
      // The newest sample is just before the end of the view.
      const createEnding = (): SyntheticCore =>
        createCore({ now: end.add(TWO_MINUTES), lag: TWO_MINUTES });
      const subscribe = async (
        core: SyntheticCore,
        h: ReturnType<typeof createPlot>,
        view = new TimeRange(end.sub(span), end),
      ): Promise<plot.Plot> => {
        const points = h.subscribe(core.index.key, dynamicWindow(FIVE), {
          ...RAW,
          view,
        });
        await h.joined(core.index.key);
        return points;
      };
      const upper = (points: plot.Plot): number => points.value().series.bounds.upper;

      it("should join the view to the first late sample after it", async () => {
        const core = createEnding();
        await using h = createPlot(core);
        const points = await subscribe(core, h);
        await loads(points);
        expect(upper(points)).toBeLessThan(Number(end.valueOf()));
        await streamOn(core, 5, DEBOUNCE);
        await expect
          .poll(() => upper(points), POLL)
          .toBeGreaterThanOrEqual(Number(end.valueOf()));
        // Later samples are farther, so they cause no read.
        await loads(points);
        await sleep.sleep(QUIET);
        const reads = h.earliest.length;
        await streamOn(core, 5, DEBOUNCE);
        await sleep.sleep(QUIET);
        expect(h.earliest).toHaveLength(reads);
      });

      it("should read the sample again when a late one comes during its read", async () => {
        const core = createEnding();
        const { promise: gate, resolve: release } = Promise.withResolvers<void>();
        await using h = createPlot(core, { onEarliest: async () => await gate });
        const points = await subscribe(core, h);
        await expect.poll(() => h.earliest.length, POLL).toBe(1);
        await streamOn(core, 3, DEBOUNCE);
        await sleep.sleep(QUIET);
        release();
        await expect
          .poll(() => upper(points), POLL)
          .toBeGreaterThanOrEqual(Number(end.valueOf()));
      });

      it("should stay loaded while late samples come before the view", async () => {
        const core = createEnding();
        await using h = createPlot(core, {
          onLatest: async () => await sleep.sleep(TimeSpan.milliseconds(5)),
        });
        const start = end.add(TimeSpan.minutes(1));
        const view = new TimeRange(start, start.add(span));
        const points = await subscribe(core, h, view);
        await loads(points);
        const reads = h.latest.length;
        const variants = new Set<string>();
        await streamOn(core, 20, DEBOUNCE, () =>
          variants.add(points.value().status.variant),
        );
        await expect.poll(() => h.latest.length, POLL).toBeGreaterThan(reads);
        expect([...variants]).toEqual(["success"]);
      });
    });

    it("should read no tile again for a writer on time", async () => {
      const core = createCore({ now: EDGE.sub(TimeSpan.seconds(1)) });
      await using h = createPlot(core);
      const points = h.subscribe(core.index.key, dynamicWindow(FIVE), RAW);
      await h.joined(core.index.key);
      await loads(points);
      await streamOn(core, 40, DEBOUNCE, () => points.value());
      await loads(points);
      const ranges = h.tileReads().map(({ tr }) => tr.toString());
      expect(new Set(ranges).size).toBe(ranges.length);
    });
  });

  describe("view", () => {
    it.each([
      ["a zoomed view", { view: minutes(0, 1) }],
      ["kept extremes", { aggregation: "average", extremesKept: true }],
    ] as const)("should finish loading the tiles of %s", async (_, limit) => {
      const core = createCore();
      await using h = createPlot(core);
      const points = h.subscribe(core.data[0].key, HOME, { ...TILED, ...limit });
      await loads(points);
      expect(points.value().series.length).toBeGreaterThan(0);
    });

    it("should draw the whole window at once when a zoomed view leaves", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const points = h.subscribe(core.index.key, HOME, TILED);
      await loads(points);
      const whole = points.value().series.bounds;
      points.update(HOME, { ...TILED, view: minutes(0, 1) });
      expect(points.value().status.variant).toBe("loading");
      await loads(points);
      points.update(HOME, TILED);
      expect(points.value().series.bounds).toEqual(whole);
    });

    it("should draw held tiles while a view zooms in twice", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const view = minutes(2, 4);
      const points = h.subscribe(core.index.key, HOME, { ...TILED, view });
      await loads(points);
      // No read lands inside the loop, as it never waits.
      for (const zoomed of [minutes(2.5, 3), minutes(2.6, 2.7)]) {
        points.update(HOME, { ...TILED, view: zoomed });
        const { lower, upper } = points.value().series.bounds;
        expect(lower).toBeLessThanOrEqual(Number(zoomed.start.valueOf()));
        expect(upper).toBeGreaterThanOrEqual(Number(zoomed.end.valueOf()));
      }
    });

    it("should draw a view that reaches past a static window", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const range = minutes(4, 6);
      const limit = { ...TILED, view: minutes(2, 8) };
      const points = h.subscribe(core.index.key, staticWindow(range), limit);
      await loads(points);
      const { lower, upper } = points.value().series.bounds;
      expect(lower).toBeLessThan(Number(range.start.valueOf()));
      expect(upper).toBeGreaterThan(Number(range.end.valueOf()));
    });

    it("should draw only the tiles that overlap its bound, each whole", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const window = staticWindow(minutes(4, 6));
      const view = minutes(0, 10);
      const bound = minutes(0, 1);
      const points = h.subscribe(core.index.key, window, { ...TILED, view, bound });
      await loads(points);
      const level = grid.level(view);
      const last = grid.tileRange({ level, tile: grid.tileAt(bound.end, level) });
      const { upper } = points.value().series.bounds;
      expect(upper).toBeGreaterThan(Number(bound.end.valueOf()));
      expect(upper).toBeLessThan(Number(last.end.valueOf()));
      // A bound that moves inside a tile reads none again.
      const { length } = h.reads;
      const moved = new TimeRange(bound.start, bound.end.add(TimeSpan.seconds(1)));
      points.update(window, { ...TILED, view, bound: moved });
      expect(points.value().status.variant).toBe("success");
      await sleep.sleep(QUIET);
      expect(h.reads).toHaveLength(length);
    });
  });

  describe("pins", () => {
    const span = TimeSpan.minutes(4);
    const level = grid.level(minutes(0, 4));
    const tile = grid.tileAt(START, level) + 1;
    const { start } = grid.tileRange({ level, tile });
    const home = new TimeRange(start, start.add(span));
    // Returns the point limit of the tile, or of its part from a time on.
    const pointLimit = (view: TimeRange, from?: TimeStamp): number =>
      grid.pointLimit({
        tile: { level, tile, ...(from != null && { start: from }) },
        view,
        points: TILED.count,
        drawn: TILED.aggregation,
        aggregation: TILED.aggregation,
      });
    const tileKey = (key: channel.Key): string =>
      cacheTile.storeKey({
        key,
        level,
        tile,
        pointLimit: pointLimit(home),
        aggregation: TILED.aggregation,
      });

    it("should evict the tiles it unpins past the budget", async () => {
      const core = createCore();
      await using h = createPlot(core, { store: { budget: Size.bytes(1) } });
      const points = h.subscribe(core.data[0].key, staticWindow(home), TILED);
      await loads(points);
      expect(h.store.get(tileKey(points.key))?.pins).toBe(1);
      h.unsubscribe(points);
      expect(h.store.get(tileKey(points.key))).toBeUndefined();
    });

    it("should release the raw blocks the window moves past", async () => {
      const core = createCore();
      await using h = createPlot(core, { store: { budget: Size.bytes(1) } });
      const key = core.index.key;
      const window = TimeSpan.seconds(10);
      const first = cacheBlock.rawTile(core.now().sub(window));
      const points = h.subscribe(key, dynamicWindow(window), RAW);
      await loads(points);
      expect(h.store.findRaw(key, first)).toBeDefined();
      for (let i = 0; i < 6; i++) {
        core.advance(TimeSpan.seconds(30));
        await loads(points);
      }
      await expect.poll(() => h.store.findRaw(key, first), POLL).toBeUndefined();
    });

    it("should never pin a cached tile for a cut tile at its position", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const key = core.data[0].key;
      const whole = h.subscribe(key, staticWindow(home), TILED);
      await loads(whole);
      h.unsubscribe(whole);
      expect(h.store.get(tileKey(key))?.pins).toBe(0);
      const shift = TimeSpan.seconds(1);
      const shifted = new TimeRange(home.start.add(shift), home.end.add(shift));
      // The cut keeps the whole tile's key, so only the cut check stops the pin.
      expect(pointLimit(shifted, shifted.start)).toBe(pointLimit(home));
      const cut = h.subscribe(key, staticWindow(shifted), TILED);
      await loads(cut);
      expect(h.store.get(tileKey(key))?.pins).toBe(0);
    });
  });

  describe("time", () => {
    it.each([
      ["an index", false],
      ["a clock that is not an index", true],
    ])("should give each raw sample its stamp on %s", async (_, clockOnly) => {
      const core = createCore({ clockOnly });
      await using h = createPlot(core);
      const { key } = core.data[0];
      const points = h.subscribe(key, LIVE, RAW);
      await h.joined(key);
      const read = points.value().series.length;
      core.advance(TimeSpan.seconds(1));
      // The newest sample's span ends 1 ns after its stamp, a period before now.
      const newest = core.now().valueOf() - PERIOD;
      await endsAt(points, new TimeStamp(newest + 1n));
      const { series, time } = points.value();
      expect(series.length).toBeGreaterThan(Math.max(read, 100));
      series.series.forEach((s) => expect(s.clock).toBe(core.index.key));
      expectTimed(key, points.value());
      expect(time?.series.at(-1)?.at(-1)).toBe(newest);
    });

    it("should grow the time of the series that the stream grows", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const key = core.data[0].key;
      // The index joins first, so the data's buffer starts inside the index's buffer.
      h.subscribe(core.index.key, LIVE, RAW);
      await h.joined(core.index.key);
      core.advance(TimeSpan.milliseconds(100));
      const points = h.subscribe(key, LIVE, RAW);
      await h.joined(key);
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => h.servesBuffer(points), POLL).toBe(true);
      const { series, time } = points.value();
      const { length } = series;
      const grown = time!.series.at(-1)!;
      const stamps = grown.length;
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => points.value().series.length, POLL).toBe(length + 10);
      expect(points.value().series).toBe(series);
      expect(points.value().time?.series.at(-1)).toBe(grown);
      expect(grown).toHaveLength(stamps + 10);
      expectTimed(key, points.value());
    });

    it.each([
      ["raw samples", staticWindow(minutes(0, 0.5)), RAW],
      ["tiles", HOME, TILED],
    ])("should time an index channel by its own %s", async (_, window, limit) => {
      const core = createCore();
      await using h = createPlot(core);
      const [index, data] = [core.index.key, core.data[0].key].map((key) =>
        h.subscribe(key, window, limit),
      );
      await expect
        .poll(() => [index, data].map((p) => p.value().status.variant), POLL)
        .toEqual(["success", "success"]);
      const { series, time } = index.value();
      expect(series.length).toBeGreaterThan(0);
      expect(time?.series).toHaveLength(series.series.length);
      time!.series.forEach((t, i) => expect(t).toBe(series.series[i]));
      expect(Array.from(data.value().time!)).toEqual(Array.from(series));
    });

    it.each([
      ["an index", false],
      ["a clock that is not an index", true],
    ])("should give each tile sample its stamp on %s", async (_, clockOnly) => {
      const core = createCore({ clockOnly });
      await using h = createPlot(core);
      const points = h.subscribe(core.data[0].key, HOME, TILED);
      await loads(points);
      const { series, time, stretches } = points.value();
      expect(series.series.some((s) => s.alignmentMultiple > 1n)).toBe(true);
      series.series.forEach((s) => expect(s.clock).toBe(core.index.key));
      expect(stretches).toEqual(series.series.map(() => 1n));
      expect(time?.series.map((t) => t.length)).toEqual(
        series.series.map((s) => s.length),
      );
      // The Core reduces the stamps of the clock with each tile of the channel.
      const stamps = h
        .tileReads()
        .flatMap(({ tr, reduction }) => [
          ...core.read(tr, [core.index.key], reduction).get(core.index.key),
        ]);
      expect(Array.from(time!)).toEqual(stamps.sort((a, b) => Number(a) - Number(b)));
    });

    it("should leave out the time of a tile whose read is untimed", async () => {
      const core = createCore();
      await using h = createPlot(core, { timed: false });
      const points = h.subscribe(
        core.data[0].key,
        dynamicWindow(TimeSpan.minutes(8)),
        TILED,
      );
      await loads(points);
      await h.joined(points.key);
      core.advance(TimeSpan.milliseconds(100));
      await expect.poll(() => h.servesBuffer(points), POLL).toBe(true);
      const { series } = points.value();
      const { length } = series;
      core.advance(TimeSpan.milliseconds(100));
      // A poll of the value would retry a throw, so this one polls the held series.
      await expect.poll(() => series.length, POLL).toBe(length + 10);
      expect(points.value().series).toBe(series);
      expect(points.value().time).toBeUndefined();
    });

    it("should start a new stretch where a new writer starts", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const key = core.data[0].key;
      const points = h.subscribe(key, LIVE, RAW);
      await h.joined(key);
      core.advance(TimeSpan.seconds(1));
      core.restart();
      core.advance(TimeSpan.seconds(1));
      await expect.poll(() => points.value().stretches?.at(-1), POLL).toBe(2n);
      const { series, stretches } = points.value();
      expect(stretches).toHaveLength(series.series.length);
      expect(stretches?.[0]).toBe(1n);
      expect(stretches).toEqual([...stretches!].sort((a, b) => Number(a - b)));
      expectTimed(key, points.value());
    });
  });

  describe("neighbors", () => {
    // Counts the reads of the sample before a view. A window that ended can also read
    // the newest sample of all time.
    const nearestReads = (h: ReturnType<typeof createPlot>): number =>
      h.latest.filter((tr) => !tr.equals(TimeRange.MAX)).length;
    const at = (i: number): TimeStamp => START.add(TimeSpan.seconds(2 * i));
    // A view between samples 100 and 101 that no tile of its level holds a sample of.
    const between = new TimeRange(
      at(100).add(TimeSpan.milliseconds(500)),
      at(100).add(TimeSpan.milliseconds(1500)),
    );
    const BETWEEN = { ...TILED, view: between };
    // One sample every 2 s, as the Core's metrics write them.
    const createSparse = (props: Partial<SyntheticCoreProps> = {}): SyntheticCore =>
      createCore({ rate: Rate.hz(0.5), ...props });
    const stamps = (points: plot.Plot): bigint[] =>
      Array.from(points.value().series, (s) => s as bigint);
    // Waits until the plot draws only the samples of the numbers.
    const draws = async (points: plot.Plot, ...samples: number[]): Promise<void> =>
      await expect
        .poll(() => stamps(points), POLL)
        .toEqual(samples.map((i) => at(i).valueOf()));

    it("should draw the values, times, and stretch of the samples on each side", async () => {
      const core = createSparse();
      await using h = createPlot(core);
      const { key } = core.data[0];
      const points = h.subscribe(key, HOME, BETWEEN);
      await expect.poll(() => points.value().series.length, POLL).toBe(2);
      const { series, time, stretches } = points.value();
      const stored = core.read(new TimeRange(at(100), at(102)), [key]).get(key);
      expect(Array.from(series)).toEqual(Array.from(stored));
      expect(Array.from(time!, (t) => t as bigint)).toEqual([
        at(100).valueOf(),
        at(101).valueOf(),
      ]);
      const stretch = cacheBlock.domainOf(stored.series[0].alignment);
      expect(stretches).toEqual([stretch, stretch]);
      series.series.forEach((s, i) => {
        expect(s.timeRange).toEqual(time!.series[i].timeRange);
        expect(s.timeRange.span.valueOf()).toBe(1n);
      });
    });

    it("should join the tiles to the nearest samples past them", async () => {
      const core = createCore();
      await using h = createPlot(core);
      const { key } = core.data[0];
      const view = new TimeRange(
        START.add(TimeSpan.seconds(123)),
        START.add(TimeSpan.seconds(181)),
      );
      const level = grid.level(view);
      const first = grid.tileRange({ level, tile: grid.tileAt(view.start, level) });
      const last = grid.tileRange({
        level,
        tile: grid.tileAt(view.end.sub(TimeSpan.nanoseconds(1)), level),
      });
      const index = core.index.key;
      const before = core
        .readLatest([index], 1, new TimeRange(TimeStamp.MIN, first.start))
        .get(index)
        .at(-1) as bigint;
      const after = core
        .readEarliest([index], 1, new TimeRange(last.end, TimeStamp.MAX))
        .get(index)
        .at(0) as bigint;
      expect(before).toBeLessThan(first.start.valueOf());
      expect(after).toBeGreaterThanOrEqual(last.end.valueOf());
      const points = h.subscribe(key, HOME, { ...TILED, view });
      await loads(points);
      const { series, time } = points.value();
      expect(Array.from(time!.series[0])).toEqual([before]);
      expect(Array.from(time!.series.at(-1)!)).toEqual([after]);
      expectPair(key, series.series[0], time!.series[0]);
      expectPair(key, series.series.at(-1)!, time!.series.at(-1)!);
    });

    it("should read the nearest samples once while the view moves inside its tiles", async () => {
      const core = createSparse();
      await using h = createPlot(core);
      const limitAt = (offset: TimeSpan): framer.PlotLimit => ({
        ...TILED,
        view: new TimeRange(between.start.add(offset), between.end.add(offset)),
      });
      const points = h.subscribe(core.index.key, HOME, BETWEEN);
      await draws(points, 100, 101);
      const value = points.value();
      for (let i = 1; i <= 10; i++) {
        points.update(HOME, limitAt(TimeSpan.microseconds(i)));
        expect(points.value()).toBe(value);
      }
      await sleep.sleep(QUIET);
      expect([nearestReads(h), h.earliest.length]).toEqual([1, 1]);
      points.update(HOME, limitAt(TimeSpan.seconds(10)));
      await draws(points, 105, 106);
      expect([nearestReads(h), h.earliest.length]).toEqual([2, 2]);
    });

    it("should read no nearest samples for a static window with no view", async () => {
      const core = createSparse();
      await using h = createPlot(core);
      const points = h.subscribe(core.index.key, HOME, TILED);
      await loads(points);
      await sleep.sleep(QUIET);
      expect([...h.latest, ...h.earliest]).toEqual([]);
      expect(stamps(points)[0]).toBe(START.valueOf());
    });

    it("should read no nearest samples for a live window with no view", async () => {
      // An xy line sends no view. One sample an hour, so the window reaches past the
      // raw samples at its edge, and the sample before its first tile is an hour old.
      const newest = START.add(TimeSpan.hours(9));
      const core = createCore({
        rate: Rate.hz(1 / 3600),
        now: newest.add(TimeSpan.minutes(5)),
      });
      await using h = createPlot(core);
      const points = h.subscribe(core.index.key, dynamicWindow(TimeSpan.minutes(10)), {
        ...TILED,
        aggregation: "decimate",
      });
      await loads(points);
      await sleep.sleep(QUIET);
      // The newest stored sample of a dynamic window reads over all time.
      expect(h.latest).toEqual([TimeRange.MAX]);
      expect(h.earliest).toEqual([]);
      expect(stamps(points)).toEqual([newest.valueOf()]);
    });

    it("should draw no nearest sample from outside the bound", async () => {
      const core = createSparse();
      await using h = createPlot(core);
      const boundFrom = (start: TimeStamp): framer.PlotLimit => ({
        ...BETWEEN,
        bound: new TimeRange(start, between.end),
      });
      const points = h.subscribe(core.index.key, HOME, boundFrom(at(100)));
      await draws(points, 100);
      // The bound moves inside the tiles, so the sample before them leaves it.
      points.update(HOME, boundFrom(at(100).add(TimeSpan.milliseconds(1))));
      expect(stamps(points)).toEqual([]);
      await sleep.sleep(QUIET);
      expect([nearestReads(h), h.earliest.length]).toEqual([1, 1]);
    });

    it("should read a nearest sample again after a history change", async () => {
      const core = createSparse();
      await using h = createPlot(core);
      const points = h.subscribe(core.index.key, HOME, BETWEEN);
      await draws(points, 100, 101);
      core.truncate(at(101));
      h.store.invalidate(points.key, new TimeRange(at(101), TimeStamp.MAX));
      await draws(points, 100);
    });

    it("should read a nearest sample again after a history change during its read", async () => {
      const core = createSparse();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      await using h = createPlot(core, {
        // The first read holds the samples from before the change, as a read that the
        // change races does.
        onEarliest: async () => {
          if (h.earliest.length === 1) await gate;
        },
      });
      const points = h.subscribe(core.index.key, HOME, BETWEEN);
      await expect.poll(() => h.earliest.length, POLL).toBe(1);
      await sleep.sleep(DEBOUNCE);
      core.truncate(at(101));
      h.store.invalidate(points.key, new TimeRange(at(101), TimeStamp.MAX));
      release();
      await draws(points, 100);
      // No sample is left after the view, so the wait for late samples reads once more.
      await expect.poll(() => h.earliest.length, POLL).toBe(3);
    });

    it("should read no nearest sample while the view settles", async () => {
      const core = createSparse();
      await using h = createPlot(core);
      const points = h.subscribe(core.index.key, HOME, { ...BETWEEN, settling: true });
      await sleep.sleep(QUIET);
      expect([...h.latest, ...h.earliest]).toEqual([]);
      points.update(HOME, BETWEEN);
      await draws(points, 100, 101);
    });

    it("should draw the nearest samples in a read that keeps extremes", async () => {
      const core = createSparse();
      await using h = createPlot(core);
      const limit = { ...BETWEEN, extremesKept: true };
      const points = h.subscribe(core.data[0].key, HOME, limit);
      await expect.poll(() => points.value().series.length, POLL).toBe(2);
    });

    it("should draw the nearest samples once a failed read retries", async () => {
      const core = createSparse();
      await using h = createPlot(core, {
        onEarliest: () => {
          if (h.earliest.length === 1) throw new Error("connection reset");
        },
      });
      const points = h.subscribe(core.index.key, HOME, BETWEEN);
      await draws(points, 100, 101);
      expect(h.earliest).toHaveLength(2);
      await loads(points);
    });

    it("should draw no nearest sample of a channel the Core cannot read", async () => {
      const core = createSparse();
      const refuse = (): never => {
        throw new UnsupportedError("cannot open iterator on virtual channel");
      };
      await using h = createPlot(core, { onLatest: refuse, onEarliest: refuse });
      const points = h.subscribe(core.index.key, HOME, BETWEEN);
      await loads(points);
      expect(stamps(points)).toEqual([]);
      await sleep.sleep(QUIET);
      expect([nearestReads(h), h.earliest.length]).toEqual([1, 1]);
    });

    it("should stop reading a nearest sample once a read is denied", async () => {
      const core = createSparse();
      await using h = createPlot(core, {
        onEarliest: () => {
          throw new AccessDeniedError("no read access");
        },
      });
      const points = h.subscribe(core.index.key, HOME, BETWEEN);
      await expect.poll(() => points.value().status, POLL).toMatchObject(DENIED);
      await sleep.sleep(QUIET);
      expect(h.earliest).toHaveLength(1);
      expect(stamps(points)).toEqual([at(100).valueOf()]);
      // A new point count lets a rejected read run again.
      points.update(HOME, { ...BETWEEN, count: 200 });
      points.value();
      await expect.poll(() => h.earliest.length, POLL).toBe(2);
    });

    it("should take no nearest sample from where raw samples start", async () => {
      // A gap in the samples spans the start of raw samples: the edge of the raw block
      // before the commit point.
      const level = cacheBlock.RAW_LEVEL;
      const gapStart = grid
        .tileRange({ level, tile: grid.tileAt(at(250), level) + 1 })
        .start.sub(TimeSpan.seconds(10));
      const core = createSparse({ now: gapStart });
      core.pause(
        [core.index.key, ...core.data.map((c) => c.key)],
        TimeSpan.seconds(20),
      );
      core.advance(TimeSpan.seconds(20));
      await using h = createPlot(core);
      const view = new TimeRange(
        gapStart.add(TimeSpan.seconds(1)),
        gapStart.add(TimeSpan.seconds(5)),
      );
      const window = dynamicWindow(TimeSpan.minutes(8));
      const points = h.subscribe(core.index.key, window, { ...RAW, view });
      await expect
        .poll(() => stamps(points).some((t) => t > gapStart.valueOf()), POLL)
        .toBe(true);
      await loads(points);
      const served = stamps(points);
      expect(served[0]).toBeLessThan(gapStart.valueOf());
      served.slice(1).forEach((t, i) => expect(t).toBeGreaterThan(served[i]));
    });
  });
});
