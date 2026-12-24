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
import { describe, expect, it, vi } from "vitest";

import type { channel } from "@/channel";
import type { framer } from "@/framer";
import { block as cacheBlock } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { join } from "@/framer/cache/join";
import { plot as cachePlot } from "@/framer/cache/plot";
import { reader as cacheReader } from "@/framer/cache/reader";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { tile as cacheTile } from "@/framer/cache/tile";
import { AccessDeniedError, UnsupportedError, ValidationError } from "@/index";
import { SyntheticCore } from "@/testutil";

// More points than any window here holds samples, so every sample draws.
const EXACT = 2 ** 20;

const START = TimeStamp.seconds(1_000_000);
const POLL = { timeout: 5000, interval: 5 };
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

// Returns true when the range is one whole tile of the grid.
const isTile = (tr: TimeRange): boolean => {
  const level = Math.log2(Number(tr.span.valueOf() / TimeSpan.MILLISECOND.valueOf()));
  return (
    Number.isInteger(level) &&
    grid.tileRange({ level, tile: grid.tileAt(tr.start, level) }).equals(tr)
  );
};

const PERIOD = Rate.hz(100).period.valueOf();

// Returns true when each sample of the data series is the Core's value of the channel
// at the stamp in the same position of the time series.
const pairs = (key: channel.Key, data: Series, time: Series): boolean =>
  data.length === time.length &&
  Array.from(time).every((t, j) => {
    const i = Number(((t as bigint) - START.valueOf()) / PERIOD);
    return data.at(j) === Math.fround(Math.sin(i / 1000 + key));
  });

const leadingOf = (store: cacheStore.Store, key: channel.Key): Series | null =>
  store.open(key)?.buffer?.leadingBuffer ?? null;

// Returns the largest span inside the snapshot that no series draws.
const largestGap = (points: cachePlot.Plot): bigint => {
  const sorted = points
    .value()
    .series.series.map((s) => s.timeRange)
    .sort((a, b) => TimeRange.sort(a, b));
  let end = sorted[0].end.valueOf();
  let gap = 0n;
  for (const tr of sorted.slice(1)) {
    const start = tr.start.valueOf();
    if (start - end > gap) gap = start - end;
    if (tr.end.valueOf() > end) end = tr.end.valueOf();
  }
  return gap;
};

const createCore = (): SyntheticCore =>
  new SyntheticCore({
    rate: Rate.hz(100),
    start: START,
    now: START.add(TimeSpan.minutes(10)),
  });

// Wires points to the Core as a feed does. Each points pulls a value on every change,
// as a consumer does.
const createPlot = (
  core: SyntheticCore,
  readRemote: cacheReader.Remote = async (tr, keys, reduction) =>
    await core.readTimed(tr, keys, reduction),
  storeProps: cacheStore.Props = {},
  pointsBreaker: breaker.Config = BREAKER,
  readLatest: cachePlot.Props["readLatest"] = async (keys, count, tr) =>
    await core.readLatestTimed(keys, count, tr),
  readEarliest: cachePlot.Props["readEarliest"] = async (keys, count, tr) =>
    await core.readEarliestTimed(keys, count, tr),
) => {
  const store = new cacheStore.Store({ now: core.now, ...storeProps });
  const joins = new join.Joins(store);
  const { retrieveChannels, now } = core;
  const reader = new cacheReader.Reader({
    readRemote,
    retrieveChannels,
    store,
    batchDebounce: DEBOUNCE,
    now,
  });
  const tiles = new cacheTile.Reader({
    readRemote,
    store,
    batchDebounce: DEBOUNCE,
    now,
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
  const props: cachePlot.Props = {
    store,
    joins,
    reader,
    tiles,
    streamer,
    joiner,
    retrieveChannels,
    readLatest,
    readEarliest,
    now,
    breaker: pointsBreaker,
  };
  const open = new Set<cachePlot.Plot>();
  const subscribe = (
    key: channel.Key,
    window: Window,
    limit: framer.PlotLimit,
  ): cachePlot.Plot => {
    const points: cachePlot.Plot = new cachePlot.Plot(props, key, window, limit, () =>
      setTimeout(() => {
        if (open.has(points)) points.value();
      }, 0),
    );
    open.add(points);
    points.value();
    return points;
  };
  const unsubscribe = (points: cachePlot.Plot): void => {
    open.delete(points);
    points.close();
  };
  const close = async (): Promise<void> => {
    open.forEach(unsubscribe);
    joiner.close();
    await streamer.close();
    await reader.close();
    tiles.close();
    joins.close();
    store.close();
  };
  return { store, joins, subscribe, unsubscribe, close };
};

describe("Plot", () => {
  describe("snapshot", () => {
    const window = dynamicWindow(TimeSpan.seconds(30));

    it("should return the same snapshot while nothing changes", async () => {
      const core = createCore();
      const { subscribe, close } = createPlot(core);
      const range = new TimeRange(START, START.add(TimeSpan.minutes(8)));
      const points = subscribe(core.data[0].key, staticWindow(range), TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value()).toBe(points.value());
      } finally {
        await close();
      }
    });

    it("should return the same snapshot for a channel it cannot find", async () => {
      const core = createCore();
      const { subscribe, close } = createPlot(core);
      const points = subscribe(12_345, window, RAW);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("error");
        expect(points.value()).toBe(points.value());
      } finally {
        await close();
      }
    });

    it("should keep the snapshot while the view moves inside its tiles", async () => {
      const core = createCore();
      let tileReads = 0;
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        if (reduction != null) tileReads++;
        return core.read(tr, keys, reduction);
      });
      const range = new TimeRange(START, START.add(TimeSpan.minutes(8)));
      const span = TimeSpan.minutes(2);
      const level = grid.level(new TimeRange(START, START.add(span)));
      const tile = grid.tileRange({
        level,
        tile: grid.tileAt(START.add(span.mult(2)), level),
      });
      const limitAt = (end: TimeStamp): framer.PlotLimit => ({
        ...TILED,
        view: new TimeRange(end.sub(span), end),
      });
      let end = tile.start.add(TimeSpan.seconds(10));
      const points = subscribe(core.data[0].key, staticWindow(range), limitAt(end));
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const before = points.value();
        const reads = tileReads;
        for (let i = 0; i < 10; i++) {
          end = end.add(TimeSpan.milliseconds(1));
          points.update(staticWindow(range), limitAt(end));
          expect(points.value()).toBe(before);
        }
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(tileReads).toBe(reads);
        points.update(staticWindow(range), limitAt(tile.end.add(TimeSpan.seconds(1))));
        expect(points.value()).not.toBe(before);
        await expect.poll(() => tileReads, POLL).toBeGreaterThan(reads);
      } finally {
        await close();
      }
    });

    it("should draw a settling view from held tiles and read none", async () => {
      const core = createCore();
      let tileReads = 0;
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        if (reduction != null) tileReads++;
        return core.read(tr, keys, reduction);
      });
      const window = staticWindow(new TimeRange(START, START.add(TimeSpan.minutes(8))));
      const points = subscribe(core.data[0].key, window, TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const reads = tileReads;
        const view = new TimeRange(
          START.add(TimeSpan.minutes(2)),
          START.add(TimeSpan.minutes(3)),
        );
        points.update(window, { ...TILED, view, settling: true });
        expect(points.value().series.length).toBeGreaterThan(0);
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(tileReads).toBe(reads);
        points.update(window, { ...TILED, view });
        points.value();
        await expect.poll(() => tileReads, POLL).toBeGreaterThan(reads);
      } finally {
        await close();
      }
    });

    it("should change the series when a tile lands", async () => {
      const core = createCore();
      const { subscribe, close } = createPlot(core);
      const range = new TimeRange(START, START.add(TimeSpan.minutes(8)));
      const points = subscribe(core.data[0].key, staticWindow(range), TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().series.length).toBeGreaterThan(0);
      } finally {
        await close();
      }
    });

    it("should keep the series and move the end as the stream grows", async () => {
      const core = createCore();
      const { store, joins, subscribe, close } = createPlot(core);
      const key = core.index.key;
      const points = subscribe(key, window, RAW);
      const servesBuffer = () =>
        points.value().series.series.at(-1) === leadingOf(store, key);
      try {
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(servesBuffer, POLL).toBe(true);
        const before = points.value();
        const { length } = before.series;
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => points.value().series.length, POLL).toBe(length + 10);
        const after = points.value();
        expect(after).not.toBe(before);
        expect(after.series).toBe(before.series);
        expect(after.end?.valueOf()).toBe(
          before.end!.add(TimeSpan.milliseconds(100)).valueOf(),
        );
      } finally {
        await close();
      }
    });

    it("should keep the end of a waiting join's samples when the status changes", async () => {
      const core = createCore();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        if (reduction == null) await gate;
        return core.read(tr, keys, reduction);
      });
      const key = core.data[0].key;
      const points = subscribe(key, window, RAW);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        await expect.poll(() => points.value().end, POLL).toBeDefined();
        core.advance(TimeSpan.seconds(2));
        await expect.poll(() => points.value().series.length, POLL).toBe(200);
        const before = points.value();
        core.disconnect();
        await expect
          .poll(() => points.value().status.variant, POLL)
          .not.toBe(before.status.variant);
        const after = points.value();
        expect(after.series).toBe(before.series);
        expect(after.end?.valueOf()).toBe(before.end?.valueOf());
      } finally {
        release();
        await close();
      }
    });

    it("should serve the new buffer when the stream fills one", async () => {
      const core = createCore();
      const { store, joins, subscribe, close } = createPlot(core, undefined, {
        dynamicBufferSize: 20,
      });
      const key = core.index.key;
      const points = subscribe(key, window, RAW);
      const servesBuffer = () =>
        points.value().series.series.at(-1) === leadingOf(store, key);
      try {
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(servesBuffer, POLL).toBe(true);
        const filled = leadingOf(store, key);
        core.advance(TimeSpan.milliseconds(300));
        await expect.poll(() => leadingOf(store, key) !== filled, POLL).toBe(true);
        expect(servesBuffer()).toBe(true);
      } finally {
        await close();
      }
    });
    it("should serve the new block when the stream crosses a block edge", async () => {
      const core = createCore();
      const { store, joins, subscribe, close } = createPlot(core);
      const key = core.index.key;
      const points = subscribe(key, window, RAW);
      const servesBuffer = () =>
        points.value().series.series.at(-1) === leadingOf(store, key);
      try {
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(servesBuffer, POLL).toBe(true);
        const block = cacheBlock.rawTile(core.now());
        core.advance(TimeSpan.seconds(4));
        await expect.poll(() => store.open(key)?.tile, POLL).toBe(block + 1);
        expect(servesBuffer()).toBe(true);
      } finally {
        await close();
      }
    });
  });

  describe("newest stored sample", () => {
    const window = dynamicWindow(TimeSpan.seconds(30));
    const END = START.add(TimeSpan.minutes(5));
    // The end of the span of the last sample before END.
    const LAST = END.sub(TimeSpan.milliseconds(10)).add(TimeSpan.nanoseconds(1));
    // A Core whose writer stopped at END, an hour before its clock.
    const createIdle = (end: TimeStamp = END): SyntheticCore =>
      new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: END.add(TimeSpan.hours(1)),
        end,
      });

    it("should end a dynamic window at the newest stored sample", async () => {
      const core = createIdle();
      const { subscribe, close } = createPlot(core);
      const points = subscribe(core.data[0].key, window, RAW);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().series.length).toBe(0);
        expect(points.value().end?.valueOf()).toBe(LAST.valueOf());
      } finally {
        await close();
      }
    });

    it("should report loading until the newest stored sample is read", async () => {
      const core = createIdle();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const { subscribe, close } = createPlot(
        core,
        undefined,
        {},
        BREAKER,
        async (keys, count, tr) => {
          await gate;
          return core.readLatest(keys, count, tr);
        },
      );
      const points = subscribe(core.data[0].key, window, RAW);
      try {
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(points.value().status.variant).toBe("loading");
        expect(points.value().end).toBeUndefined();
        release();
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().end?.valueOf()).toBe(LAST.valueOf());
      } finally {
        await close();
      }
    });

    it("should read the newest stored sample again after a history change", async () => {
      const core = createIdle();
      const { store, subscribe, close } = createPlot(core);
      const key = core.data[0].key;
      const points = subscribe(key, window, RAW);
      try {
        await expect
          .poll(() => points.value().end?.valueOf(), POLL)
          .toBe(LAST.valueOf());
        const from = END.sub(TimeSpan.minutes(1));
        core.truncate(from);
        store.invalidate(key, new TimeRange(from, TimeStamp.MAX));
        await expect
          .poll(() => points.value().end?.valueOf(), POLL)
          .toBe(LAST.sub(TimeSpan.minutes(1)).valueOf());
      } finally {
        await close();
      }
    });

    it("should report no end for a channel that stores no samples", async () => {
      const core = createIdle(START);
      const { subscribe, close } = createPlot(core);
      const points = subscribe(core.data[0].key, window, RAW);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().end).toBeUndefined();
      } finally {
        await close();
      }
    });

    it("should join the clock of the first series the stream brings", async () => {
      const core = new SyntheticCore({ rate: Rate.hz(100), start: START, now: START });
      const { joins, subscribe, close } = createPlot(core);
      const { key } = core.data[0];
      const points = subscribe(key, window, RAW);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(joins.has(key)).toBe(false);
        expect(points.value().series.length).toBe(0);
        core.advance(TimeSpan.seconds(1));
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.seconds(1));
        await expect.poll(() => points.value().series.length, POLL).toBeGreaterThan(0);
        points
          .value()
          .series.series.forEach((s) => expect(s.clock).toBe(core.index.key));
      } finally {
        await close();
      }
    });

    it("should not read the newest stored sample for a static window that ended", async () => {
      const core = createIdle();
      let reads = 0;
      const { subscribe, close } = createPlot(
        core,
        undefined,
        {},
        BREAKER,
        async (keys, count, tr) => {
          reads++;
          return core.readLatest(keys, count, tr);
        },
      );
      const range = new TimeRange(START, START.add(TimeSpan.minutes(1)));
      const points = subscribe(core.data[0].key, staticWindow(range), TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().end).toBeUndefined();
        expect(points.value().streaming).toBe(false);
        expect(reads).toBe(0);
      } finally {
        await close();
      }
    });

    it("should end a static window that streams at its newest stored sample", async () => {
      const core = createIdle();
      const { subscribe, close } = createPlot(core);
      const open = staticWindow(new TimeRange(START, TimeStamp.MAX));
      const points = subscribe(core.data[0].key, open, TILED);
      try {
        await expect
          .poll(() => points.value().end?.valueOf(), POLL)
          .toBe(LAST.valueOf());
        expect(points.value().streaming).toBe(true);
      } finally {
        await close();
      }
    });

    it("should read the newest stored sample only inside a static window", async () => {
      const core = createIdle();
      const ranges: TimeRange[] = [];
      const { subscribe, close } = createPlot(
        core,
        undefined,
        {},
        BREAKER,
        async (keys, count, tr) => {
          ranges.push(tr);
          return core.readLatest(keys, count, tr);
        },
      );
      const range = new TimeRange(END.add(TimeSpan.minutes(10)), TimeStamp.MAX);
      const points = subscribe(core.data[0].key, staticWindow(range), TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().end).toBeUndefined();
        expect(ranges).toEqual([range]);
      } finally {
        await close();
      }
    });

    it("should size the tiles of a static window that streams by the span up to now", async () => {
      const core = createIdle();
      const limits: number[] = [];
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        if (reduction?.variant === "limit") limits.push(reduction.pointLimit);
        return core.read(tr, keys, reduction);
      });
      const open = staticWindow(new TimeRange(START, TimeStamp.MAX));
      const points = subscribe(core.data[0].key, open, TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const view = new TimeRange(START, core.now());
        const level = grid.level(view);
        const coarsest = grid.pointLimit({
          tile: { level, tile: grid.tileAt(START, level) },
          view,
          points: TILED.count,
          drawn: "min_max",
          aggregation: "min_max",
        });
        expect(Math.max(...limits)).toBe(coarsest);
      } finally {
        await close();
      }
    });

    it("should read the newest stored sample when a static window turns dynamic", async () => {
      const core = createIdle();
      const { subscribe, close } = createPlot(core);
      const range = new TimeRange(START, START.add(TimeSpan.minutes(1)));
      const points = subscribe(core.data[0].key, staticWindow(range), RAW);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        points.update(window, RAW);
        await expect
          .poll(() => points.value().end?.valueOf(), POLL)
          .toBe(LAST.valueOf());
      } finally {
        await close();
      }
    });

    it("should read the newest stored sample of a new window", async () => {
      const core = createIdle();
      let release = (): void => {};
      let gate: Promise<void> = Promise.resolve();
      const ranges: TimeRange[] = [];
      const { subscribe, close } = createPlot(
        core,
        undefined,
        {},
        BREAKER,
        async (keys, count, tr) => {
          ranges.push(tr);
          await gate;
          return core.readLatest(keys, count, tr);
        },
      );
      const first = new TimeRange(START, TimeStamp.MAX);
      const points = subscribe(core.data[0].key, staticWindow(first), TILED);
      try {
        await expect
          .poll(() => points.value().end?.valueOf(), POLL)
          .toBe(LAST.valueOf());
        gate = new Promise<void>((resolve) => (release = resolve));
        const next = new TimeRange(END.add(TimeSpan.minutes(10)), TimeStamp.MAX);
        points.update(staticWindow(next), TILED);
        expect(points.value().status.variant).toBe("loading");
        expect(points.value().end).toBeUndefined();
        release();
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().end).toBeUndefined();
        expect(ranges).toEqual([first, next]);
      } finally {
        await close();
      }
    });

    it("should reread a static window's newest sample after invalidation", async () => {
      const core = createIdle();
      const { store, subscribe, close } = createPlot(core);
      const key = core.data[0].key;
      const open = staticWindow(new TimeRange(START, TimeStamp.MAX));
      const points = subscribe(key, open, TILED);
      try {
        await expect
          .poll(() => points.value().end?.valueOf(), POLL)
          .toBe(LAST.valueOf());
        const from = END.sub(TimeSpan.minutes(1));
        core.truncate(from);
        store.invalidate(key, new TimeRange(from, TimeStamp.MAX));
        await expect
          .poll(() => points.value().end?.valueOf(), POLL)
          .toBe(LAST.sub(TimeSpan.minutes(1)).valueOf());
      } finally {
        await close();
      }
    });

    it("should drop the newest sample once the clock passes the end", async () => {
      const core = createIdle();
      const { subscribe, close } = createPlot(core);
      const range = new TimeRange(START, core.now().add(TimeSpan.seconds(5)));
      const points = subscribe(core.data[0].key, staticWindow(range), RAW);
      try {
        await expect
          .poll(() => points.value().end?.valueOf(), POLL)
          .toBe(LAST.valueOf());
        expect(points.value().streaming).toBe(true);
        core.advance(TimeSpan.minutes(1));
        await expect.poll(() => points.value().streaming, POLL).toBe(false);
        expect(points.value().end).toBeUndefined();
      } finally {
        await close();
      }
    });

    it("should stop a failing read once the window stops streaming", async () => {
      const core = createIdle();
      let reads = 0;
      const { subscribe, close } = createPlot(
        core,
        undefined,
        {},
        BREAKER,
        async () => {
          reads++;
          throw new Error("connection reset");
        },
      );
      const open = staticWindow(new TimeRange(START, TimeStamp.MAX));
      const points = subscribe(core.data[0].key, open, TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("error");
        const ended = new TimeRange(START, START.add(TimeSpan.minutes(1)));
        points.update(staticWindow(ended), TILED);
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const settled = reads;
        await sleep.sleep(TimeSpan.milliseconds(100));
        expect(reads).toBe(settled);
        expect(points.value().status.variant).toBe("success");
        expect(points.value().series.length).toBeGreaterThan(0);
      } finally {
        await close();
      }
    });

    it("should report no stored sample when the Core cannot read the channel", async () => {
      const core = createIdle();
      let reads = 0;
      const { subscribe, close } = createPlot(
        core,
        undefined,
        {},
        BREAKER,
        async () => {
          reads++;
          throw new UnsupportedError("cannot open iterator on virtual channel");
        },
      );
      const points = subscribe(core.data[0].key, window, RAW);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().end).toBeUndefined();
        await sleep.sleep(TimeSpan.milliseconds(100));
        expect(reads).toBe(1);
      } finally {
        await close();
      }
    });

    it("should clear the failure once a retried read lands", async () => {
      const core = createIdle();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      let reads = 0;
      const { subscribe, close } = createPlot(
        core,
        undefined,
        {},
        BREAKER,
        async (keys, count, tr) => {
          // The first read fails after every other read landed, so none clears it.
          if (reads++ === 0) {
            await gate;
            throw new Error("connection reset");
          }
          return core.readLatest(keys, count, tr);
        },
      );
      const points = subscribe(core.data[0].key, window, RAW);
      try {
        await sleep.sleep(TimeSpan.milliseconds(50));
        release();
        await expect.poll(() => reads, POLL).toBe(2);
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().end?.valueOf()).toBe(LAST.valueOf());
      } finally {
        await close();
      }
    });

    it("should stop the channel when the read is denied", async () => {
      const core = createIdle();
      const { subscribe, close } = createPlot(
        core,
        undefined,
        {},
        BREAKER,
        async () => {
          throw new AccessDeniedError("no read access");
        },
      );
      const points = subscribe(core.data[0].key, window, RAW);
      try {
        await expect
          .poll(() => points.value().status, POLL)
          .toMatchObject({
            variant: "error",
            message: "Failed to read channel data",
            description: "You do not have permission to do that. no read access",
          });
      } finally {
        await close();
      }
    });
  });

  describe("long window", () => {
    it("should read raw samples only at the live edge", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(0.5),
        start: START,
        now: START.add(TimeSpan.days(31)),
      });
      const raw: TimeRange[] = [];
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        if (reduction == null) raw.push(tr);
        return await core.readTimed(tr, keys, reduction);
      });
      const window = dynamicWindow(TimeSpan.days(30));
      const points = subscribe(core.data[0].key, window, TILED);
      try {
        await expect.poll(() => raw.length, POLL).toBeGreaterThan(0);
        const edge = core.now().sub(grid.tileSpan(cacheBlock.RAW_LEVEL).mult(2));
        raw.forEach((tr) =>
          expect(tr.start.valueOf()).toBeGreaterThanOrEqual(edge.valueOf()),
        );
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().series.series.length).toBeLessThan(64);
      } finally {
        await close();
      }
    });

    it("should read each tile once as the edge moves", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(0.5),
        start: START,
        now: START.add(TimeSpan.days(31)),
      });
      const reduced: TimeRange[] = [];
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        if (reduction != null) reduced.push(tr);
        return await core.readTimed(tr, keys, reduction);
      });
      const window = dynamicWindow(TimeSpan.days(30));
      const points = subscribe(core.data[0].key, window, TILED);
      const block = grid.tileSpan(cacheBlock.RAW_LEVEL);
      try {
        for (let i = 0; i < 8; i++) {
          await expect.poll(() => points.value().status.variant, POLL).toBe("success");
          core.advance(block);
          points.value();
        }
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(reduced.filter((tr) => !isTile(tr))).toEqual([]);
        const ranges = reduced.map((tr) => `${tr.start.valueOf()}/${tr.end.valueOf()}`);
        expect(new Set(ranges).size).toBe(ranges.length);
      } finally {
        await close();
      }
    });

    it("should draw only min_max tiles as the edge moves when it keeps extremes", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(0.5),
        start: START,
        now: START.add(TimeSpan.days(31)),
      });
      // The series of each tile read that drops extremes.
      const averaged = new Set<Series>();
      let slow = false;
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        const frame = await core.readTimed(tr, keys, reduction);
        if (reduction?.variant !== "limit") return frame;
        if (reduction.aggregation !== "min_max")
          keys.forEach((k) => frame.get(k).series.forEach((s) => averaged.add(s)));
        // A slow min_max read leaves time for a stand-in to draw.
        else if (slow) await sleep.sleep(TimeSpan.milliseconds(50));
        return frame;
      });
      const window = dynamicWindow(TimeSpan.days(30));
      const points = subscribe(core.data[0].key, window, {
        ...TILED,
        aggregation: "average",
        extremesKept: true,
      });
      const block = grid.tileSpan(cacheBlock.RAW_LEVEL);
      let drawn = 0;
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        slow = true;
        for (let i = 0; i < 8; i++) {
          core.advance(block);
          for (let j = 0; j < 30; j++) {
            const { series } = points.value().series;
            drawn += series.filter((s) => averaged.has(s)).length;
            await sleep.sleep(TimeSpan.milliseconds(5));
          }
        }
        expect(drawn).toBe(0);
      } finally {
        await close();
      }
    });
  });

  describe("calculation", () => {
    it("should draw a calculation's streamed samples until history refills the block the stream left", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: START.add(TimeSpan.minutes(10)),
        derived: true,
      });
      const calc = core.calculated!;
      let stalled = false;
      const stalls: Array<() => void> = [];
      const refills: TimeRange[] = [];
      const { joins, store, subscribe, close } = createPlot(
        core,
        async (tr, keys, reduction) => {
          if (stalled && reduction == null && keys.includes(calc.key)) {
            refills.push(tr);
            await new Promise<void>((resolve) => stalls.push(resolve));
          }
          return await core.readTimed(tr, keys, reduction);
        },
      );
      const points = subscribe(calc.key, dynamicWindow(TimeSpan.seconds(30)), RAW);
      try {
        await expect.poll(() => joins.joined(calc.key), POLL).toBe(true);
        const left = cacheBlock.rawTile(core.now());
        const leftRange = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile: left });
        stalled = true;
        // The block gives way to history once the commit point passes it.
        const committed = leftRange.end.add(cacheReader.CALCULATION_COMMIT_MARGIN);
        while (!core.now().after(committed)) {
          core.advance(TimeSpan.milliseconds(500));
          await sleep.sleep(TimeSpan.milliseconds(5));
        }
        await expect
          .poll(() => refills.some((tr) => tr.start.equals(leftRange.start)), POLL)
          .toBe(true);
        expect(store.raw(calc.key, left).covers(leftRange)).toBe(false);
        // The window reaches 30 s back, into the block that refills.
        const reach = leftRange.end.sub(TimeSpan.seconds(20));
        const firstDrawn = (): TimeStamp =>
          points
            .value()
            .series.series.reduce(
              (first, s) => TimeStamp.min(first, s.timeRange.start),
              TimeStamp.MAX,
            );
        expect(firstDrawn().before(reach)).toBe(true);
        expect(largestGap(points)).toBeLessThanOrEqual(PERIOD);
        // Each drawn series keeps its stamps while the read waits.
        const { series, time } = points.value();
        expect(time?.series.map((t) => t.length)).toEqual(
          series.series.map((s) => s.length),
        );
        stalled = false;
        stalls.forEach((resolve) => resolve());
        await expect
          .poll(() => store.raw(calc.key, left).coveredEnd.equals(leftRange.end), POLL)
          .toBe(true);
        // The read of the calculation keeps the stamps of its clock.
        const refilled = points.value();
        expect(refilled.time?.series.map((t) => t.length)).toEqual(
          refilled.series.series.map((s) => s.length),
        );
        expect(firstDrawn().before(reach)).toBe(true);
        expect(largestGap(points)).toBeLessThanOrEqual(PERIOD);
      } finally {
        stalls.forEach((resolve) => resolve());
        await close();
      }
    });

    it("should give history a calculation's samples that a catch-up read trusted past the commit point", async () => {
      const tile = cacheBlock.rawTile(START.add(TimeSpan.minutes(10)));
      const { end } = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile });
      // The catch-up read fills the block up to the clock, past the commit point, and
      // the stream writes none of the block.
      const core = new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: end.sub(TimeSpan.milliseconds(500)),
        derived: true,
      });
      const calc = core.calculated!;
      const { joins, subscribe, close } = createPlot(core);
      const points = subscribe(calc.key, dynamicWindow(TimeSpan.seconds(30)), RAW);
      const trusted = new TimeRange(end.sub(TimeSpan.milliseconds(1500)), end);
      // Returns the drawn values whose stamps are in tr.
      const drawnIn = (tr: TimeRange): number[] => {
        const { series, time } = points.value();
        return series.series.flatMap((s, i) =>
          Array.from(time?.series[i] ?? [])
            .map((t, j) => ({ t: new TimeStamp(t as bigint), v: s.at(j) as number }))
            .filter(({ t }) => tr.contains(t))
            .map(({ v }) => v),
        );
      };
      try {
        await expect.poll(() => joins.joined(calc.key), POLL).toBe(true);
        await expect
          .poll(() => drawnIn(trusted).length, POLL)
          .toBeGreaterThanOrEqual(99);
        const count = drawnIn(trusted).length;
        core.pause([calc.key], TimeSpan.milliseconds(500));
        // An input that arrives late changes the history of the trusted samples.
        core.rewrite(calc.key, trusted, 1000);
        while (!core.now().after(end.add(cacheReader.CALCULATION_COMMIT_MARGIN))) {
          core.advance(TimeSpan.milliseconds(500));
          await sleep.sleep(TimeSpan.milliseconds(5));
        }
        await expect
          .poll(() => drawnIn(trusted).filter((v) => v > 500).length, POLL)
          .toBe(count);
      } finally {
        await close();
      }
    });
  });

  describe("high rate", () => {
    const LIVE_SAMPLES = 2 ** 14;

    // Returns the raw samples the store holds of the channel near the clock.
    const heldSamples = (
      store: cacheStore.Store,
      key: channel.Key,
      now: TimeStamp,
    ): number => {
      let sum = 0;
      for (let i = cacheBlock.rawTile(now) - 2; i <= cacheBlock.rawTile(now); i++)
        store
          .findRaw(key, i)
          ?.seriesIn(TimeRange.MAX)
          .forEach((s) => (sum += s.length));
      return sum;
    };

    it("should keep the held and drawn samples bounded", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(2000),
        start: START,
        now: START.add(TimeSpan.minutes(1)),
      });
      const { store, joins, subscribe, close } = createPlot(core, undefined, {
        liveSamples: LIVE_SAMPLES,
      });
      const span = TimeSpan.seconds(30);
      const window = dynamicWindow(span);
      const keys = [core.index.key, core.data[0].key];
      const points = keys.map((key) => subscribe(key, window, TILED));
      try {
        await expect.poll(() => keys.every((k) => joins.joined(k)), POLL).toBe(true);
        for (let i = 0; i < 200; i++) {
          core.advance(TimeSpan.milliseconds(100));
          await sleep.sleep(TimeSpan.milliseconds(5));
        }
        await expect
          .poll(() => points.every((p) => p.value().status.variant === "success"), POLL)
          .toBe(true);
        for (const key of keys)
          expect(heldSamples(store, key, core.now())).toBeLessThanOrEqual(LIVE_SAMPLES);
        const floor = store.floor(core.index.key);
        expect(floor).toBeDefined();
        points.forEach((p) => {
          const { series } = p.value();
          expect(series.length).toBeLessThanOrEqual(LIVE_SAMPLES);
          expect(series.series[0].timeRange.start.valueOf()).toBeLessThanOrEqual(
            core.now().sub(span).add(TimeSpan.seconds(1)).valueOf(),
          );
          const raw = series.series.filter((s) =>
            s.timeRange.start.equals(floor!.start),
          );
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
      } finally {
        await close();
      }
    });

    it("should draw the samples the store drops until their tiles land", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(2000),
        start: START,
        now: START.add(TimeSpan.minutes(1)),
      });
      let stalled = false;
      const stalls: Array<() => void> = [];
      const { joins, store, subscribe, close } = createPlot(
        core,
        async (tr, keys, reduction) => {
          if (reduction != null && stalled)
            await new Promise<void>((resolve) => stalls.push(resolve));
          return core.read(tr, keys, reduction);
        },
        { liveSamples: LIVE_SAMPLES },
      );
      const key = core.index.key;
      const points = subscribe(key, dynamicWindow(TimeSpan.seconds(30)), TILED);
      try {
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        for (let i = 0; i < 100; i++) {
          core.advance(TimeSpan.milliseconds(100));
          await sleep.sleep(TimeSpan.milliseconds(5));
        }
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        stalled = true;
        const kept = store.floor(key)?.kept;
        for (let i = 0; i < 100; i++) {
          core.advance(TimeSpan.milliseconds(100));
          await sleep.sleep(TimeSpan.milliseconds(5));
        }
        expect(store.floor(key)?.kept?.after(kept!)).toBe(true);
        expect(largestGap(points)).toBeLessThanOrEqual(
          TimeSpan.milliseconds(10).valueOf(),
        );
      } finally {
        stalls.forEach((resolve) => resolve());
        await close();
      }
    });

    it("should draw a data channel's samples the store drops until their tiles land", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(5000),
        start: START,
        now: START.add(TimeSpan.minutes(1)),
      });
      const { joins, subscribe, close } = createPlot(core);
      const window = dynamicWindow(TimeSpan.seconds(30));
      const index = core.index.key;
      const data = core.data[0].key;
      subscribe(index, window, TILED);
      await expect.poll(() => joins.joined(index), POLL).toBe(true);
      // A later join reads further, so the data channel's first series crosses a
      // series edge of the index, where the floor moves.
      core.advance(TimeSpan.milliseconds(20));
      await sleep.sleep(TimeSpan.milliseconds(1));
      const points = subscribe(data, window, TILED);
      try {
        await expect.poll(() => joins.joined(data), POLL).toBe(true);
        let largest = 0n;
        for (let i = 0; i < 90; i++) {
          core.advance(TimeSpan.milliseconds(100));
          await sleep.sleep(TimeSpan.milliseconds(1));
          const gap = largestGap(points);
          if (gap > largest) largest = gap;
        }
        expect(largest).toBeLessThanOrEqual(TimeSpan.milliseconds(10).valueOf());
      } finally {
        await close();
      }
    });

    it("should move past the samples of a floor once its tiles land", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(2000),
        start: START,
        now: START.add(TimeSpan.minutes(1)),
      });
      let stalls: Array<{ tr: TimeRange; resolve: () => void }> = [];
      let stalled = false;
      const { joins, store, subscribe, close } = createPlot(
        core,
        async (tr, keys, reduction) => {
          if (reduction != null && stalled)
            await new Promise<void>((resolve) => stalls.push({ tr, resolve }));
          return core.read(tr, keys, reduction);
        },
        { liveSamples: LIVE_SAMPLES },
      );
      const key = core.index.key;
      const points = subscribe(key, dynamicWindow(TimeSpan.seconds(30)), TILED);
      // Lands the tiles of each floor once the floor after it moves, so the tiles of
      // the newest floor are always missing.
      const release = (): void => {
        const kept = store.floor(key)?.kept;
        if (kept == null) return;
        const landed = stalls.filter(({ tr }) => !tr.end.after(kept));
        stalls = stalls.filter((s) => !landed.includes(s));
        landed.forEach(({ resolve }) => resolve());
      };
      try {
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        stalled = true;
        for (let i = 0; i < 300; i++) {
          core.advance(TimeSpan.milliseconds(100));
          release();
          await sleep.sleep(TimeSpan.milliseconds(5));
        }
        const kept = store.floor(key)!.kept!;
        const before = math.sum(
          points
            .value()
            .series.series.filter((s) => s.timeRange.start.before(kept))
            .map((s) => s.length),
        );
        expect(before).toBeLessThan(LIVE_SAMPLES);
        expect(largestGap(points)).toBeLessThanOrEqual(
          TimeSpan.milliseconds(10).valueOf(),
        );
      } finally {
        stalled = false;
        stalls.forEach(({ resolve }) => resolve());
        await close();
      }
    });
  });

  it("should read raw samples again after a failed read", async () => {
    const core = createCore();
    let failures = 1;
    const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
      if (failures-- > 0) throw new Error("stream closed unexpectedly");
      return await core.readTimed(tr, keys, reduction);
    });
    const window = dynamicWindow(TimeSpan.minutes(2));
    const points = subscribe(core.data[0].key, window, RAW);
    try {
      await expect.poll(() => points.value().status.variant, POLL).toBe("success");
      expect(failures).toBeLessThan(0);
      expect(points.value().series.length).toBeGreaterThanOrEqual(12_000);
    } finally {
      await close();
    }
  });

  it("should stop finding a channel once its retries run out", async () => {
    const core = createCore();
    let retrieves = 0;
    core.retrieveChannels = async () => {
      retrieves++;
      throw new Error("stream closed unexpectedly");
    };
    const { subscribe, close } = createPlot(
      core,
      undefined,
      {},
      {
        ...BREAKER,
        maxRetries: 1,
      },
    );
    const points = subscribe(
      core.data[0].key,
      dynamicWindow(TimeSpan.seconds(30)),
      RAW,
    );
    try {
      await expect
        .poll(() => points.value().status, POLL)
        .toMatchObject({ variant: "error", description: "stream closed unexpectedly" });
      await sleep.sleep(TimeSpan.milliseconds(100));
      points.value();
      expect(retrieves).toBe(2);
    } finally {
      await close();
    }
  });

  it("should read a window that stops streaming while its read waits", async () => {
    const core = createCore();
    const { subscribe, close } = createPlot(core);
    const now = core.now();
    const live = new TimeRange(
      now.sub(TimeSpan.minutes(2)),
      now.add(TimeSpan.minutes(1)),
    );
    const points = subscribe(core.data[0].key, staticWindow(live), RAW);
    try {
      await expect.poll(() => points.value().series.length, POLL).toBeGreaterThan(0);
      core.disconnect();
      await sleep.sleep(TimeSpan.milliseconds(100));
      const past = new TimeRange(START, START.add(TimeSpan.minutes(2)));
      points.update(staticWindow(past), RAW);
      points.value();
      core.reconnect();
      await expect
        .poll(() => points.value().series.length, POLL)
        .toBeGreaterThanOrEqual(12_000);
    } finally {
      await close();
    }
  });

  it("should draw the other channels when the Core refuses one", async () => {
    const core = new SyntheticCore({
      rate: Rate.hz(100),
      start: START,
      now: START.add(TimeSpan.minutes(10)),
      channels: 2,
    });
    const [allowed, refused] = core.data.map(({ key }) => key);
    const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
      if (keys.includes(refused)) throw new AccessDeniedError("no read access");
      return await core.readTimed(tr, keys, reduction);
    });
    const [a, b] = [allowed, refused].map((key) =>
      subscribe(key, dynamicWindow(TimeSpan.minutes(8)), TILED),
    );
    try {
      await expect.poll(() => a.value().status.variant, POLL).toBe("success");
      expect(a.value().series.length).toBeGreaterThan(0);
      await expect
        .poll(() => b.value().status, POLL)
        .toMatchObject({
          variant: "error",
          description: "You do not have permission to do that. no read access",
        });
    } finally {
      await close();
    }
  });

  it("should stop reading raw samples after a definitive failure", async () => {
    const core = createCore();
    let reads = 0;
    const { subscribe, close } = createPlot(core, async () => {
      reads++;
      throw new AccessDeniedError("no read access");
    });
    const points = subscribe(core.data[0].key, dynamicWindow(TimeSpan.minutes(2)), RAW);
    try {
      await expect
        .poll(() => points.value().status, POLL)
        .toMatchObject({
          variant: "error",
          message: "Failed to read channel data",
          description: "You do not have permission to do that. no read access",
        });
      await sleep.sleep(TimeSpan.milliseconds(100));
      const settled = reads;
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(reads).toBe(settled);
    } finally {
      await close();
    }
  });

  it("should keep a rejected tile's error until the request changes", async () => {
    const core = createCore();
    let reduced = 0;
    const { store, subscribe, close } = createPlot(
      core,
      async (tr, keys, reduction) => {
        if (reduction != null && reduced++ === 0)
          throw new ValidationError("reduction rejected");
        return core.read(tr, keys, reduction);
      },
    );
    const key = core.data[0].key;
    const window = staticWindow(new TimeRange(START, START.add(TimeSpan.minutes(8))));
    const points = subscribe(key, window, TILED);
    const failure = {
      variant: "error",
      message: "Failed to read channel data",
      description: "reduction rejected",
    };
    try {
      await expect.poll(() => points.value().status, POLL).toMatchObject(failure);
      // A history change reads the other tiles again, and the reads succeed.
      const before = reduced;
      store.invalidate(key);
      await expect.poll(() => reduced, POLL).toBeGreaterThan(before);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(points.value().status).toMatchObject(failure);
      points.update(window, { ...TILED, count: 200 });
      await expect.poll(() => points.value().status.variant, POLL).toBe("success");
    } finally {
      await close();
    }
  });

  it("should keep a rejected tile stopped while the view moves", async () => {
    const core = createCore();
    let rejected = 0;
    const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
      if (reduction != null && rejected++ === 0)
        throw new ValidationError("reduction rejected");
      return core.read(tr, keys, reduction);
    });
    const range = new TimeRange(START, START.add(TimeSpan.minutes(8)));
    const window = staticWindow(range);
    const points = subscribe(core.data[0].key, window, TILED);
    try {
      await expect
        .poll(() => points.value().status.description, POLL)
        .toBe("reduction rejected");
      points.update(window, { ...TILED, view: range });
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(points.value().status).toMatchObject({
        variant: "error",
        message: "Failed to read channel data",
        description: "reduction rejected",
      });
    } finally {
      await close();
    }
  });

  it.each([
    ["a zoomed view", { view: new TimeRange(START, START.add(TimeSpan.minutes(1))) }],
    ["kept extremes", { aggregation: "average", extremesKept: true }],
  ] as const)("should finish loading the tiles of %s", async (_, limit) => {
    const core = createCore();
    const { subscribe, close } = createPlot(core);
    const window = staticWindow(new TimeRange(START, START.add(TimeSpan.minutes(8))));
    const points = subscribe(core.data[0].key, window, { ...TILED, ...limit });
    try {
      await expect.poll(() => points.value().status.variant, POLL).toBe("success");
      expect(points.value().series.length).toBeGreaterThan(0);
    } finally {
      await close();
    }
  });

  it("should draw a view that reaches past a static window", async () => {
    const core = createCore();
    const { subscribe, close } = createPlot(core);
    const range = new TimeRange(
      START.add(TimeSpan.minutes(4)),
      START.add(TimeSpan.minutes(6)),
    );
    const view = new TimeRange(
      START.add(TimeSpan.minutes(2)),
      START.add(TimeSpan.minutes(8)),
    );
    const points = subscribe(core.index.key, staticWindow(range), { ...TILED, view });
    try {
      await expect.poll(() => points.value().status.variant, POLL).toBe("success");
      const { lower, upper } = points.value().series.bounds;
      expect(lower).toBeLessThan(Number(range.start.valueOf()));
      expect(upper).toBeGreaterThan(Number(range.end.valueOf()));
    } finally {
      await close();
    }
  });

  describe("bound", () => {
    const range = new TimeRange(
      START.add(TimeSpan.minutes(4)),
      START.add(TimeSpan.minutes(6)),
    );
    const view = new TimeRange(START, START.add(TimeSpan.minutes(10)));
    const bound = new TimeRange(START, START.add(TimeSpan.minutes(1)));

    it("should draw only the tiles that overlap its bound, each whole", async () => {
      const core = createCore();
      const { subscribe, close } = createPlot(core);
      const points = subscribe(core.index.key, staticWindow(range), {
        ...TILED,
        view,
        bound,
      });
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const level = grid.level(view);
        const last = grid.tileRange({ level, tile: grid.tileAt(bound.end, level) });
        const { upper } = points.value().series.bounds;
        expect(upper).toBeGreaterThan(Number(bound.end.valueOf()));
        expect(upper).toBeLessThan(Number(last.end.valueOf()));
      } finally {
        await close();
      }
    });

    it("should read no tile again when its bound moves inside a tile", async () => {
      const core = createCore();
      let reads = 0;
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        reads++;
        return core.read(tr, keys, reduction);
      });
      const window = staticWindow(range);
      const points = subscribe(core.index.key, window, { ...TILED, view, bound });
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const settled = reads;
        const moved = new TimeRange(bound.start, bound.end.add(TimeSpan.seconds(1)));
        points.update(window, { ...TILED, view, bound: moved });
        expect(points.value().status.variant).toBe("success");
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(reads).toBe(settled);
      } finally {
        await close();
      }
    });
  });

  it("should evict the tiles it unpins past the budget", async () => {
    const core = createCore();
    const { store, subscribe, unsubscribe, close } = createPlot(core, undefined, {
      budget: Size.bytes(1),
    });
    const key = core.data[0].key;
    const span = TimeSpan.minutes(4);
    const level = grid.level(new TimeRange(START, START.add(span)));
    const at = grid.tileAt(START, level) + 1;
    const { start } = grid.tileRange({ level, tile: at });
    const home = new TimeRange(start, start.add(span));
    const pointLimit = grid.pointLimit({
      tile: { level, tile: at },
      view: home,
      points: TILED.count,
      drawn: TILED.aggregation,
      aggregation: TILED.aggregation,
    });
    const tile = cacheTile.storeKey({
      key,
      level,
      tile: at,
      pointLimit,
      aggregation: TILED.aggregation,
    });
    try {
      const points = subscribe(key, staticWindow(home), TILED);
      await expect.poll(() => points.value().status.variant, POLL).toBe("success");
      expect(store.get(tile)?.pins).toBe(1);
      unsubscribe(points);
      expect(store.get(tile)).toBeUndefined();
    } finally {
      await close();
    }
  });

  it("should release the raw blocks the window moves past", async () => {
    const core = createCore();
    const { store, subscribe, close } = createPlot(core, undefined, {
      budget: Size.bytes(1),
    });
    const key = core.index.key;
    const span = TimeSpan.seconds(10);
    const first = cacheBlock.rawTile(core.now().sub(span));
    const points = subscribe(key, dynamicWindow(span), RAW);
    try {
      await expect.poll(() => points.value().status.variant, POLL).toBe("success");
      expect(store.findRaw(key, first)).toBeDefined();
      for (let i = 0; i < 6; i++) {
        core.advance(TimeSpan.seconds(30));
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
      }
      await expect.poll(() => store.findRaw(key, first), POLL).toBeUndefined();
    } finally {
      await close();
    }
  });

  it("should reduce the tile that raw samples cut at the group size of the tile before it", async () => {
    const core = new SyntheticCore({
      rate: Rate.hz(5000),
      start: START,
      now: START.add(TimeSpan.minutes(4)),
    });
    const { joins, subscribe, close } = createPlot(core);
    const key = core.data[0].key;
    const points = subscribe(key, dynamicWindow(TimeSpan.minutes(4)), TILED);
    try {
      await expect.poll(() => joins.joined(key), POLL).toBe(true);
      // Moves the floor into a raw block, so the tile before it is cut.
      for (let i = 0; i < 150; i++) {
        core.advance(TimeSpan.milliseconds(100));
        await sleep.sleep(TimeSpan.milliseconds(1));
      }
      const [whole, cut] = points
        .value()
        .series.series.filter((s) => s.alignmentMultiple > 1n)
        .sort((a, b) => TimeRange.sort(a.timeRange, b.timeRange))
        .slice(-2);
      expect(cut.timeRange.span.lessThan(grid.tileSpan(cacheBlock.RAW_LEVEL))).toBe(
        true,
      );
      const ratio = Number(cut.alignmentMultiple) / Number(whole.alignmentMultiple);
      expect(ratio).toBeGreaterThan(0.9);
    } finally {
      await close();
    }
  });

  it("should never pin a cached tile for a cut tile at its position", async () => {
    const core = createCore();
    const { store, subscribe, unsubscribe, close } = createPlot(core);
    const key = core.data[0].key;
    const span = TimeSpan.minutes(4);
    const level = grid.level(new TimeRange(START, START.add(span)));
    const at = grid.tileAt(START, level) + 1;
    const { start } = grid.tileRange({ level, tile: at });
    const home = new TimeRange(start, start.add(span));
    const pointLimit = grid.pointLimit({
      tile: { level, tile: at },
      view: home,
      points: TILED.count,
      drawn: TILED.aggregation,
      aggregation: TILED.aggregation,
    });
    const uncut = cacheTile.storeKey({
      key,
      level,
      tile: at,
      pointLimit,
      aggregation: TILED.aggregation,
    });
    try {
      const whole = subscribe(key, staticWindow(home), TILED);
      await expect.poll(() => whole.value().status.variant, POLL).toBe("success");
      unsubscribe(whole);
      expect(store.get(uncut)?.pins).toBe(0);
      const shift = TimeSpan.seconds(1);
      const shifted = new TimeRange(home.start.add(shift), home.end.add(shift));
      // The cut keeps the whole tile's key, so only the cut check stops the pin.
      const cutLimit = grid.pointLimit({
        tile: { level, tile: at, start: shifted.start },
        view: shifted,
        points: TILED.count,
        drawn: TILED.aggregation,
        aggregation: TILED.aggregation,
      });
      expect(cutLimit).toBe(pointLimit);
      const cut = subscribe(key, staticWindow(shifted), TILED);
      await expect.poll(() => cut.value().status.variant, POLL).toBe("success");
      expect(store.get(uncut)?.pins).toBe(0);
    } finally {
      await close();
    }
  });

  describe("time", () => {
    const home = new TimeRange(START, START.add(TimeSpan.minutes(8)));
    const raw = new TimeRange(START, START.add(TimeSpan.seconds(30)));

    it("should give each raw series the stamps of its samples", async () => {
      const core = createCore();
      const { joins, subscribe, close } = createPlot(core);
      const key = core.data[0].key;
      const points = subscribe(key, dynamicWindow(TimeSpan.seconds(30)), RAW);
      try {
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.seconds(1));
        // The newest sample's span ends 1ns after its stamp, a period before now.
        const newest = core.now().valueOf() - PERIOD + 1n;
        await expect.poll(() => points.value().end?.valueOf(), POLL).toBe(newest);
        const { series, time } = points.value();
        expect(series.length).toBeGreaterThan(100);
        expect(time?.series).toHaveLength(series.series.length);
        series.series.forEach((s, i) =>
          expect(pairs(key, s, time!.series[i])).toBe(true),
        );
      } finally {
        await close();
      }
    });

    it("should grow the time of the series that the stream grows", async () => {
      const core = createCore();
      const { store, joins, subscribe, close } = createPlot(core);
      const key = core.data[0].key;
      const window = dynamicWindow(TimeSpan.seconds(30));
      // The index joins first, so the data's buffer starts inside the index's buffer.
      subscribe(core.index.key, window, RAW);
      const servesBuffer = (points: cachePlot.Plot): boolean =>
        points.value().series.series.at(-1) === leadingOf(store, key);
      try {
        await expect.poll(() => joins.joined(core.index.key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        const points = subscribe(key, window, RAW);
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => servesBuffer(points), POLL).toBe(true);
        const before = points.value();
        core.advance(TimeSpan.milliseconds(100));
        await expect
          .poll(() => points.value().series.length, POLL)
          .toBe(before.series.length + 10);
        const { series, time } = points.value();
        expect(series).toBe(before.series);
        series.series.forEach((s, i) =>
          expect(pairs(key, s, time!.series[i])).toBe(true),
        );
      } finally {
        await close();
      }
    });

    it("should keep the time of the series that the stream grows", async () => {
      const core = createCore();
      const { store, joins, subscribe, close } = createPlot(core);
      const key = core.data[0].key;
      const window = dynamicWindow(TimeSpan.seconds(30));
      // The index joins first, so the data's buffer starts inside the index's buffer.
      subscribe(core.index.key, window, RAW);
      const servesBuffer = (points: cachePlot.Plot): boolean =>
        points.value().series.series.at(-1) === leadingOf(store, key);
      try {
        await expect.poll(() => joins.joined(core.index.key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        const points = subscribe(key, window, RAW);
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        await expect.poll(() => servesBuffer(points), POLL).toBe(true);
        const before = points.value().time?.series.at(-1);
        expect(before).toBeDefined();
        core.advance(TimeSpan.milliseconds(100));
        await expect
          .poll(() => points.value().time?.series.at(-1)?.length, POLL)
          .toBe(before!.length + 10);
        expect(points.value().time?.series.at(-1)).toBe(before);
      } finally {
        await close();
      }
    });

    it("should time an index channel by its own series", async () => {
      const core = createCore();
      const { subscribe, close } = createPlot(core);
      const points = subscribe(core.index.key, staticWindow(raw), RAW);
      try {
        await expect.poll(() => points.value().series.length, POLL).toBe(3000);
        const { series, time } = points.value();
        expect(time?.series).toHaveLength(series.series.length);
        time!.series.forEach((t, i) => expect(t).toBe(series.series[i]));
      } finally {
        await close();
      }
    });

    it("should give each tile series the stamps that its read reduced with it", async () => {
      const core = createCore();
      const { subscribe, close } = createPlot(core);
      const data = subscribe(core.data[0].key, staticWindow(home), TILED);
      const index = subscribe(core.index.key, staticWindow(home), TILED);
      try {
        await expect.poll(() => data.value().status.variant, POLL).toBe("success");
        await expect.poll(() => index.value().status.variant, POLL).toBe("success");
        const { series, time, stretches } = data.value();
        expect(series.length).toBeGreaterThan(0);
        expect(time?.series.map((t) => t.length)).toEqual(
          series.series.map((s) => s.length),
        );
        expect(Array.from(time!)).toEqual(Array.from(index.value().series));
        expect(stretches).toEqual(series.series.map(() => 1n));
      } finally {
        await close();
      }
    });

    it("should leave out the time of a tile whose read is untimed", async () => {
      const core = createCore();
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) =>
        core.read(tr, keys, reduction),
      );
      const points = subscribe(core.data[0].key, staticWindow(home), TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().series.length).toBeGreaterThan(0);
        expect(points.value().time).toBeUndefined();
      } finally {
        await close();
      }
    });

    // Refuses the time of each tile that starts before end. The other tiles land last.
    const refuseBefore =
      (core: SyntheticCore, end: TimeStamp): cacheReader.Remote =>
      async (tr, keys, reduction) => {
        const frame = await core.readTimed(tr, keys, reduction);
        if (reduction == null) return frame;
        if (!tr.start.before(end)) await sleep.sleep(TimeSpan.milliseconds(20));
        else
          vi.spyOn(frame, "time").mockImplementation(() => {
            throw new AccessDeniedError("no access to the time");
          });
        return frame;
      };

    it("should give the refusal of any tile's time, whichever lands last", async () => {
      const core = createCore();
      const middle = START.add(TimeSpan.minutes(4));
      const { subscribe, close } = createPlot(core, refuseBefore(core, middle));
      const points = subscribe(core.data[0].key, staticWindow(home), TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(points.value().series.series.length).toBeGreaterThan(1);
        expect(points.value().timeStatus).toMatchObject({
          variant: "error",
          description: expect.stringContaining("no access to the time"),
        });
      } finally {
        await close();
      }
    });

    it("should keep the refusal of a tile's time while the stream grows", async () => {
      const core = createCore();
      const { store, joins, subscribe, close } = createPlot(
        core,
        refuseBefore(core, core.now()),
      );
      const { key } = core.data[0];
      const window = dynamicWindow(TimeSpan.minutes(9));
      // The index joins first, so the data's buffer starts inside the index's buffer.
      subscribe(core.index.key, window, TILED);
      try {
        await expect.poll(() => joins.joined(core.index.key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        const points = subscribe(key, window, TILED);
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.milliseconds(100));
        const servesBuffer = (): boolean =>
          points.value().series.series.at(-1) === leadingOf(store, key);
        await expect.poll(servesBuffer, POLL).toBe(true);
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const before = points.value();
        expect(before.timeStatus?.variant).toBe("error");
        core.advance(TimeSpan.milliseconds(100));
        await expect
          .poll(() => points.value().end?.after(before.end!), POLL)
          .toBe(true);
        // The snapshot grew in place, with no rebuild.
        expect(points.value().series).toBe(before.series);
        expect(points.value().timeStatus).toBe(before.timeStatus);
      } finally {
        await close();
      }
    });

    it("should give a waiting join's held samples their stamps", async () => {
      const core = createCore();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const { subscribe, close } = createPlot(core, async (tr, keys, reduction) => {
        if (reduction == null) await gate;
        return await core.readTimed(tr, keys, reduction);
      });
      const key = core.data[0].key;
      const points = subscribe(key, dynamicWindow(TimeSpan.seconds(30)), RAW);
      try {
        await expect.poll(() => core.streams(key), POLL).toBe(true);
        core.advance(TimeSpan.seconds(2));
        await expect.poll(() => points.value().series.length, POLL).toBe(200);
        const { series, time } = points.value();
        expect(time?.series).toHaveLength(series.series.length);
        series.series.forEach((s, i) =>
          expect(pairs(key, s, time!.series[i])).toBe(true),
        );
      } finally {
        release();
        await close();
      }
    });
  });

  describe("clock that is not an index", () => {
    const createClockOnly = (): SyntheticCore =>
      new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: START.add(TimeSpan.minutes(10)),
        clockOnly: true,
      });

    it("should draw history and streamed samples with the stamps of their clock", async () => {
      const core = createClockOnly();
      const { joins, subscribe, close } = createPlot(core);
      const { key } = core.data[0];
      const points = subscribe(key, dynamicWindow(TimeSpan.seconds(30)), RAW);
      try {
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        const read = points.value().series.length;
        core.advance(TimeSpan.seconds(1));
        await expect
          .poll(() => points.value().series.length, POLL)
          .toBeGreaterThan(read);
        const { series, time } = points.value();
        expect(time?.length).toBe(series.length);
        series.series.forEach((s, i) => {
          expect(s.clock).toBe(core.index.key);
          expect(pairs(key, s, time!.series[i])).toBe(true);
        });
        expect(Number(time!.series.at(-1)!.at(-1))).toBe(
          Number(core.now().valueOf() - PERIOD),
        );
      } finally {
        await close();
      }
    });
  });

  describe("alignment space", () => {
    it("should name the space of reduced tiles by their clock and number", async () => {
      const core = new SyntheticCore({
        rate: Rate.hz(100),
        start: START,
        now: START.add(TimeSpan.minutes(10)),
        clockOnly: true,
      });
      const { subscribe, close } = createPlot(core);
      const range = new TimeRange(START, START.add(TimeSpan.minutes(8)));
      const points = subscribe(core.data[0].key, staticWindow(range), TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const { series, stretches } = points.value();
        expect(series.series.some((s) => s.alignmentMultiple > 1n)).toBe(true);
        expect(series.series.map((s) => s.clock)).toEqual(
          series.series.map(() => core.index.key),
        );
        expect(stretches).toEqual(series.series.map(() => 1n));
      } finally {
        await close();
      }
    });
  });

  describe("stretches", () => {
    it("should start a new stretch where a new writer starts", async () => {
      const core = createCore();
      const { joins, subscribe, close } = createPlot(core);
      const key = core.data[0].key;
      const points = subscribe(key, dynamicWindow(TimeSpan.seconds(30)), RAW);
      try {
        await expect.poll(() => joins.joined(key), POLL).toBe(true);
        core.advance(TimeSpan.seconds(1));
        core.restart();
        core.advance(TimeSpan.seconds(1));
        await expect.poll(() => points.value().stretches?.at(-1), POLL).toBe(2n);
        const { series, stretches, time } = points.value();
        expect(stretches).toHaveLength(series.series.length);
        expect(stretches?.[0]).toBe(1n);
        expect(stretches).toEqual([...stretches!].sort((a, b) => Number(a - b)));
        series.series.forEach((s, i) =>
          expect(pairs(key, s, time!.series[i])).toBe(true),
        );
      } finally {
        await close();
      }
    });
  });

  describe("neighbors", () => {
    // One sample every 2 s, as the Core's metrics write them.
    const createSparse = (): SyntheticCore =>
      new SyntheticCore({
        rate: Rate.hz(0.5),
        start: START,
        now: START.add(TimeSpan.minutes(10)),
      });
    const at = (i: number): TimeStamp => START.add(TimeSpan.seconds(2 * i));
    const home = staticWindow(new TimeRange(START, START.add(TimeSpan.minutes(8))));
    // A view between samples 100 and 101 that no tile of its level holds a sample of.
    const between = new TimeRange(
      at(100).add(TimeSpan.milliseconds(500)),
      at(100).add(TimeSpan.milliseconds(1500)),
    );
    const stamps = (points: cachePlot.Plot): bigint[] =>
      Array.from(points.value().series, (s) => s as bigint);
    // Counts the reads of the samples nearest the tiles, which no other read of a
    // window that does not stream makes.
    const createCounted = (core: SyntheticCore) => {
      const reads = { latest: 0, earliest: 0 };
      const points = createPlot(
        core,
        undefined,
        undefined,
        undefined,
        async (keys, count, tr) => {
          reads.latest++;
          return await core.readLatestTimed(keys, count, tr);
        },
        async (keys, count, tr) => {
          reads.earliest++;
          return await core.readEarliestTimed(keys, count, tr);
        },
      );
      return { ...points, reads };
    };

    it("should draw the samples on each side of a view between two samples", async () => {
      const core = createSparse();
      const { subscribe, close } = createPlot(core);
      const points = subscribe(core.index.key, home, { ...TILED, view: between });
      try {
        await expect
          .poll(() => stamps(points), POLL)
          .toEqual([at(100).valueOf(), at(101).valueOf()]);
      } finally {
        await close();
      }
    });

    it("should draw the values, times, and stretch of a data channel's samples", async () => {
      const core = createSparse();
      const { subscribe, close } = createPlot(core);
      const { key } = core.data[0];
      const points = subscribe(key, home, { ...TILED, view: between });
      try {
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
      } finally {
        await close();
      }
    });

    it("should join the tiles to the nearest samples past them", async () => {
      const core = createCore();
      const { subscribe, close } = createPlot(core);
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
      const before = core
        .readLatest([core.index.key], 1, new TimeRange(TimeStamp.MIN, first.start))
        .get(core.index.key)
        .at(-1) as bigint;
      const after = core
        .readEarliest([core.index.key], 1, new TimeRange(last.end, TimeStamp.MAX))
        .get(core.index.key)
        .at(0) as bigint;
      const range = new TimeRange(START, START.add(TimeSpan.minutes(8)));
      const points = subscribe(key, staticWindow(range), { ...TILED, view });
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const { series, time } = points.value();
        const times = time!.series;
        expect(Array.from(times[0], (t) => t as bigint)).toEqual([before]);
        expect(Array.from(times.at(-1)!, (t) => t as bigint)).toEqual([after]);
        expect(before).toBeLessThan(first.start.valueOf());
        expect(after).toBeGreaterThanOrEqual(last.end.valueOf());
        expect(pairs(key, series.series[0], times[0])).toBe(true);
        expect(pairs(key, series.series.at(-1)!, times.at(-1)!)).toBe(true);
      } finally {
        await close();
      }
    });

    it("should read the nearest samples once while the view moves inside its tiles", async () => {
      const core = createSparse();
      const { subscribe, reads, close } = createCounted(core);
      const limitAt = (offset: TimeSpan): framer.PlotLimit => ({
        ...TILED,
        view: new TimeRange(between.start.add(offset), between.end.add(offset)),
      });
      const points = subscribe(core.index.key, home, limitAt(TimeSpan.ZERO));
      try {
        await expect.poll(() => stamps(points).length, POLL).toBe(2);
        expect(reads).toEqual({ latest: 1, earliest: 1 });
        const value = points.value();
        for (let i = 1; i <= 10; i++) {
          points.update(home, limitAt(TimeSpan.microseconds(i)));
          expect(points.value()).toBe(value);
        }
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(reads).toEqual({ latest: 1, earliest: 1 });
        points.update(home, limitAt(TimeSpan.seconds(10)));
        await expect
          .poll(() => stamps(points), POLL)
          .toEqual([at(105).valueOf(), at(106).valueOf()]);
        expect(reads).toEqual({ latest: 2, earliest: 2 });
      } finally {
        await close();
      }
    });

    it("should read no nearest samples for a static window with no view", async () => {
      const core = createSparse();
      const { subscribe, reads, close } = createCounted(core);
      const points = subscribe(core.index.key, home, TILED);
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(reads).toEqual({ latest: 0, earliest: 0 });
        expect(stamps(points)[0]).toBe(START.valueOf());
      } finally {
        await close();
      }
    });

    it("should read no nearest samples for a live window with no view", async () => {
      // An xy line sends no view. One sample an hour, so the window reaches past the
      // raw samples at its edge, and the sample before its first tile is an hour old.
      const newest = START.add(TimeSpan.hours(9));
      const core = new SyntheticCore({
        rate: Rate.hz(1 / 3600),
        start: START,
        now: newest.add(TimeSpan.minutes(5)),
      });
      // The newest stored sample of a dynamic window reads over all time.
      const reads: TimeRange[] = [];
      const { subscribe, close } = createPlot(
        core,
        undefined,
        undefined,
        undefined,
        async (keys, count, tr) => {
          if (!tr.equals(TimeRange.MAX)) reads.push(tr);
          return await core.readLatestTimed(keys, count, tr);
        },
        async (keys, count, tr) => {
          reads.push(tr);
          return await core.readEarliestTimed(keys, count, tr);
        },
      );
      const points = subscribe(core.index.key, dynamicWindow(TimeSpan.minutes(10)), {
        ...TILED,
        aggregation: "decimate",
      });
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(reads).toEqual([]);
        expect(stamps(points)).toEqual([newest.valueOf()]);
      } finally {
        await close();
      }
    });

    it("should draw no nearest sample from outside the bound", async () => {
      const core = createSparse();
      const { subscribe, reads, close } = createCounted(core);
      const boundFrom = (start: TimeStamp): framer.PlotLimit => ({
        ...TILED,
        view: between,
        bound: new TimeRange(start, between.end),
      });
      const points = subscribe(core.index.key, home, boundFrom(at(100)));
      try {
        await expect.poll(() => stamps(points), POLL).toEqual([at(100).valueOf()]);
        // The bound moves inside the tiles, so the sample before them leaves it.
        points.update(home, boundFrom(at(100).add(TimeSpan.milliseconds(1))));
        expect(stamps(points)).toEqual([]);
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(reads).toEqual({ latest: 1, earliest: 1 });
      } finally {
        await close();
      }
    });

    it("should read a nearest sample again after a history change", async () => {
      const core = createSparse();
      const { store, subscribe, close } = createPlot(core);
      const key = core.index.key;
      const points = subscribe(key, home, { ...TILED, view: between });
      try {
        await expect
          .poll(() => stamps(points), POLL)
          .toEqual([at(100).valueOf(), at(101).valueOf()]);
        const from = at(101);
        core.truncate(from);
        store.invalidate(key, new TimeRange(from, TimeStamp.MAX));
        await expect.poll(() => stamps(points), POLL).toEqual([at(100).valueOf()]);
      } finally {
        await close();
      }
    });

    it("should read a nearest sample again after a history change during its read", async () => {
      const core = createSparse();
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      let reads = 0;
      const { store, subscribe, close } = createPlot(
        core,
        undefined,
        undefined,
        undefined,
        undefined,
        async (keys, count, tr) => {
          // The first read gets the samples from before the change, as a read that
          // the change races does.
          const first = ++reads === 1;
          const frame = await core.readEarliestTimed(keys, count, tr);
          if (first) await gate;
          return frame;
        },
      );
      const key = core.index.key;
      const points = subscribe(key, home, { ...TILED, view: between });
      try {
        await expect.poll(() => reads, POLL).toBe(1);
        const from = at(101);
        core.truncate(from);
        store.invalidate(key, new TimeRange(from, TimeStamp.MAX));
        release();
        await expect.poll(() => stamps(points), POLL).toEqual([at(100).valueOf()]);
        expect(reads).toBe(2);
      } finally {
        await close();
      }
    });

    it("should read no nearest sample while the view settles", async () => {
      const core = createSparse();
      const { subscribe, reads, close } = createCounted(core);
      const points = subscribe(core.index.key, home, {
        ...TILED,
        view: between,
        settling: true,
      });
      try {
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(reads).toEqual({ latest: 0, earliest: 0 });
        points.update(home, { ...TILED, view: between });
        await expect
          .poll(() => stamps(points), POLL)
          .toEqual([at(100).valueOf(), at(101).valueOf()]);
      } finally {
        await close();
      }
    });

    it("should draw the nearest samples in a read that keeps extremes", async () => {
      const core = createSparse();
      const { subscribe, close } = createPlot(core);
      const points = subscribe(core.data[0].key, home, {
        ...TILED,
        view: between,
        extremesKept: true,
      });
      try {
        await expect.poll(() => points.value().series.length, POLL).toBe(2);
      } finally {
        await close();
      }
    });

    it("should draw the nearest samples once a failed read retries", async () => {
      const core = createSparse();
      let failed = false;
      const { subscribe, close } = createPlot(
        core,
        undefined,
        undefined,
        undefined,
        undefined,
        async (keys, count, tr) => {
          if (!failed) {
            failed = true;
            throw new Error("connection reset");
          }
          return await core.readEarliestTimed(keys, count, tr);
        },
      );
      const points = subscribe(core.index.key, home, { ...TILED, view: between });
      try {
        await expect
          .poll(() => stamps(points), POLL)
          .toEqual([at(100).valueOf(), at(101).valueOf()]);
        expect(failed).toBe(true);
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
      } finally {
        await close();
      }
    });

    it("should draw no nearest sample of a channel the Core cannot read", async () => {
      const core = createSparse();
      const reads = { latest: 0, earliest: 0 };
      const unsupported = (side: keyof typeof reads) => async (): Promise<never> => {
        reads[side]++;
        throw new UnsupportedError("cannot open iterator on virtual channel");
      };
      const { subscribe, close } = createPlot(
        core,
        undefined,
        undefined,
        undefined,
        unsupported("latest"),
        unsupported("earliest"),
      );
      const points = subscribe(core.index.key, home, { ...TILED, view: between });
      try {
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        expect(stamps(points)).toEqual([]);
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(reads).toEqual({ latest: 1, earliest: 1 });
      } finally {
        await close();
      }
    });

    it("should stop reading a nearest sample once a read is denied", async () => {
      const core = createSparse();
      let reads = 0;
      const { subscribe, close } = createPlot(
        core,
        undefined,
        undefined,
        undefined,
        undefined,
        async () => {
          reads++;
          throw new AccessDeniedError("no read access");
        },
      );
      const points = subscribe(core.index.key, home, { ...TILED, view: between });
      try {
        await expect
          .poll(() => points.value().status, POLL)
          .toMatchObject({
            variant: "error",
            message: "Failed to read channel data",
            description: "You do not have permission to do that. no read access",
          });
        await sleep.sleep(TimeSpan.milliseconds(50));
        expect(reads).toBe(1);
        expect(stamps(points)).toEqual([at(100).valueOf()]);
        // A new point count lets a rejected read run again.
        points.update(home, { ...TILED, view: between, count: 200 });
        await expect
          .poll(() => {
            points.value();
            return reads;
          }, POLL)
          .toBe(2);
      } finally {
        await close();
      }
    });

    it("should take no nearest sample from where raw samples start", async () => {
      // A gap in the samples spans the start of raw samples: the edge of the raw block
      // before the commit point.
      const level = cacheBlock.RAW_LEVEL;
      const gapStart = grid
        .tileRange({ level, tile: grid.tileAt(at(250), level) + 1 })
        .start.sub(TimeSpan.seconds(10));
      const core = new SyntheticCore({
        rate: Rate.hz(0.5),
        start: START,
        now: gapStart,
      });
      core.pause(
        [core.index.key, ...core.data.map((c) => c.key)],
        TimeSpan.seconds(20),
      );
      core.advance(TimeSpan.seconds(20));
      const { subscribe, close } = createPlot(core);
      const view = new TimeRange(
        gapStart.add(TimeSpan.seconds(1)),
        gapStart.add(TimeSpan.seconds(5)),
      );
      const points = subscribe(core.index.key, dynamicWindow(TimeSpan.minutes(8)), {
        ...RAW,
        view,
      });
      try {
        await expect
          .poll(() => stamps(points).some((t) => t > gapStart.valueOf()), POLL)
          .toBe(true);
        await expect.poll(() => points.value().status.variant, POLL).toBe("success");
        const served = stamps(points);
        expect(served[0]).toBeLessThan(gapStart.valueOf());
        served.slice(1).forEach((t, i) => expect(t).toBeGreaterThan(served[i]));
      } finally {
        await close();
      }
    });
  });
});
