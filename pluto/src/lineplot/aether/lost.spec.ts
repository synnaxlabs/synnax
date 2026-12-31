// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, framer } from "@synnaxlabs/client";
import { SyntheticCore, type SyntheticCoreProps } from "@synnaxlabs/client/testutil";
import {
  box,
  dynamicWindow,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import { lineplot } from "@/lineplot/aether";
import { lineplotTest } from "@/lineplot/aether/testutil";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { mountCanvas } from "@/testutil/internal";
import { line } from "@/vis/line/aether";

const { mockUse } = vi.hoisted(() => ({ mockUse: vi.fn() }));

vi.mock("@/synnax/aether", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return { synnax: { ...(actual.synnax as object), use: mockUse } };
});

const START = TimeStamp.seconds(1_750_000_000);
// Each channel sends a sample a millisecond before the first time on the Core's clock.
const NOW = START.add(TimeSpan.days(2)).add(TimeSpan.milliseconds(1));
const CONTAINER = box.construct(0, 0, 1000, 500);
const KEY = `${lineplot.LinePlot.TYPE}-plot`;
const Y_AXIS = "y1";
const SWEEP = TimeSpan.milliseconds(250);
const POLL = { timeout: 5000, interval: 1 };
// The samples that tell how often a channel sends.
const SPACING_COUNT = 100;

const ROLLING = dynamicWindow(TimeSpan.seconds(30));
const PAST = staticWindow(
  new TimeRange(NOW.sub(TimeSpan.hours(2)), NOW.sub(TimeSpan.hours(1))),
);
const running = (from: TimeSpan, left: TimeSpan) =>
  staticWindow(new TimeRange(NOW.sub(from), NOW.add(left)));

const NONE: line.Lost = { x: null, y: null };
const STALE: line.Lost = { x: null, y: "stale" };

interface LineOptions {
  y: channel.Key;
  x?: channel.Key;
  window?: telem.ChannelDataProps["window"];
  group?: string;
  visible?: boolean;
  color?: string;
  opacity?: number;
}

const lineState = ({ y, x, window = ROLLING, ...rest }: LineOptions) => ({
  x:
    x == null
      ? telem.channelData({ channel: y, window, time: true })
      : telem.channelData({ channel: x, window }),
  y: telem.channelData({ channel: y, window }),
  spacing: {
    x: x == null ? undefined : telem.channelSpacing({ channel: x }),
    y: telem.channelSpacing({ channel: y }),
  },
  color: "#ff0000",
  ...rest,
});

// Creates a Core whose channels sent a sample each period until now.
const createCore = (
  period: TimeSpan,
  props: Partial<SyntheticCoreProps> = {},
): SyntheticCore =>
  new SyntheticCore({ rate: 1 / period.seconds, start: START, now: NOW, ...props });

const mount = (
  core: SyntheticCore,
  initial: LineOptions[],
  {
    feed: feedProps,
    plot: plotState,
    xAxis,
  }: {
    feed?: Partial<framer.FeedProps>;
    plot?: Record<string, unknown>;
    xAxis?: Record<string, unknown>;
  } = {},
) => {
  const streams = vi.fn();
  // The channels of each read of the stamps.
  const spacingReads: channel.Key[][] = [];
  const readLatest = feedProps?.readLatest ?? core.readLatestTimed.bind(core);
  const client = telemTest.createClient(core, {
    batchDebounce: TimeSpan.milliseconds(2),
    removalDelay: TimeSpan.ZERO,
    openStreamer: async (config) => {
      streams();
      return core.openStreamer(config);
    },
    ...feedProps,
    readLatest: async (keys, count, tr) => {
      if (count === SPACING_COUNT) spacingReads.push(keys);
      return await readLatest(keys, count, tr);
    },
  });
  onTestFinished(async () => await client.feed.close());
  // The channel of each read of the stamps that is open.
  const open = new Map<object, channel.Key>();
  const subscribe = client.feed.subscribe.bind(client.feed);
  vi.spyOn(client.feed, "subscribe").mockImplementation((request) => {
    const subscription = subscribe(request);
    const { limit, keys } = request;
    if (limit.variant !== "latest" || limit.count !== SPACING_COUNT)
      return subscription;
    const close = subscription.close.bind(subscription);
    open.set(subscription, keys[0]);
    subscription.close = () => {
      open.delete(subscription);
      close();
    };
    return subscription;
  });
  const m = mountCanvas({
    region: CONTAINER,
    registry: lineplotTest.REGISTRY,
    telem: { factories: [new telem.RemoteFactory(client)] },
  });
  // The clock of the Core is far behind the local one, so the plot has to use the skew.
  // Only the plot reads this client: the telemetry provider mounted before it.
  mockUse.mockReturnValue({
    connection: {
      status: {
        details: {
          get clockSkew() {
            return new TimeSpan(TimeStamp.now().valueOf() - core.now().valueOf());
          },
        },
      },
    },
  });
  const { driver } = m.stack;
  const path = [...m.path, "plot"];
  const setPlot = (next: Record<string, unknown> = {}): void =>
    driver.update(path, lineplot.LinePlot.TYPE, {
      container: CONTAINER,
      viewport: box.DECIMAL,
      visible: true,
      ...plotState,
      ...next,
    });
  setPlot();
  driver.update([...path, "x1"], lineplot.XAxis.TYPE, {
    location: "bottom",
    ...xAxis,
  });
  driver.update([...path, "x1", "y1"], lineplot.YAxis.TYPE, {
    axisKey: Y_AXIS,
    location: "left",
  });
  const linePath = (i: number) => [...path, "x1", "y1", `l${i}`];
  const lines = initial.map((options, i) => {
    driver.update(linePath(i), line.Line.TYPE, lineState(options));
    return driver.find<line.Line>(linePath(i));
  });
  // The page pushes back what the worker told it.
  const setLine = (i: number, options: LineOptions): void => {
    driver.update(linePath(i), line.Line.TYPE, {
      ...lineState(options),
      lost: lines[i].state.lost,
    });
    lines[i] = driver.find<line.Line>(linePath(i));
  };
  const removeLine = (i: number): void => driver.delete(linePath(i));
  // Lets the reads that are in flight land, then draws and sweeps once.
  const tick = async (): Promise<void> => {
    await sleep.sleep(TimeSpan.milliseconds(1));
    m.frame();
    vi.advanceTimersByTime(SWEEP.milliseconds);
  };
  const ticks = async (count: number): Promise<void> => {
    for (let i = 0; i < count; i++) await tick();
  };
  const lost = (): line.Lost[] => lines.map(({ state }) => state.lost);
  const becomes = async (...expected: line.Lost[]): Promise<void> =>
    await expect
      .poll(async () => {
        await tick();
        return lost();
      }, POLL)
      .toEqual(expected);
  // Waits until each line holds its newest sample.
  const loaded = async (): Promise<void> =>
    await expect
      .poll(async () => {
        await tick();
        return lines.every((l) => !l.loading && !l.fetching);
      }, POLL)
      .toBe(true);
  // Waits until the answers of the reads of the stamps are in the lines.
  const answered = async (reads = 1): Promise<void> => {
    await expect
      .poll(async () => {
        await tick();
        return spacingReads.length;
      }, POLL)
      .toBeGreaterThanOrEqual(reads);
    await ticks(10);
  };
  return {
    ...m,
    plot: driver.find<lineplot.LinePlot>(path),
    lines,
    setLine,
    removeLine,
    setPlot,
    tick,
    ticks,
    lost,
    becomes,
    loaded,
    answered,
    streams,
    spacingReads,
    open,
  };
};

describe("lines that lost data", () => {
  beforeEach(() => {
    mockUse.mockReturnValue(null);
    vi.useFakeTimers({
      toFake: ["requestAnimationFrame", "setInterval", "clearInterval"],
    });
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  const FAST = TimeSpan.milliseconds(20);
  const SLOW = TimeSpan.seconds(40);
  // Longer than a fast channel can stay quiet.
  const STOP = TimeSpan.seconds(31);

  describe("the pace of a channel", () => {
    it("should lose a fast channel after 30 seconds, until its next sample", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }]);
      await m.loaded();
      core.pause([y], TimeSpan.seconds(29.9));
      await m.ticks(20);
      expect(m.lost()).toEqual([NONE]);
      expect(m.spacingReads).toEqual([]);
      core.pause([y], TimeSpan.seconds(0.2));
      await m.becomes(STALE);
      core.advance(FAST);
      await m.becomes(NONE);
    });

    it("should lose a slow channel after three of its gaps", async () => {
      const core = createCore(SLOW);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }]);
      await m.loaded();
      core.pause([y], TimeSpan.seconds(39));
      await m.answered();
      expect(m.lost()).toEqual([NONE]);
      core.pause([y], TimeSpan.seconds(80));
      await m.ticks(10);
      expect(m.lost()).toEqual([NONE]);
      core.pause([y], TimeSpan.seconds(2));
      await m.becomes(STALE);
    });

    it.each([
      ["a window that holds no sample", ROLLING, box.DECIMAL],
      ["a day", dynamicWindow(TimeSpan.days(1)), box.DECIMAL],
      [
        "a zoom into a day",
        dynamicWindow(TimeSpan.days(1)),
        box.construct({ x: 0.4, y: 0 }, { x: 0.5, y: 1 }),
      ],
    ])("should give an hourly channel its limit in %s", async (_, window, viewport) => {
      const hour = TimeSpan.hours(1);
      const core = createCore(hour);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y, window }], { plot: { viewport } });
      await m.loaded();
      core.pause([y], hour.mult(2.9));
      await m.answered();
      expect(m.lost()).toEqual([NONE]);
      core.pause([y], hour.mult(0.2));
      await m.becomes(STALE);
    });
  });

  describe("a held view", () => {
    const ZOOM = box.construct({ x: 0.2, y: 0.2 }, { x: 0.4, y: 0.8 });
    const xAxis = { axisKey: "x1", type: "time" };

    it("should tell that a line stopped and sends again, and keep the view", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }], { xAxis });
      await m.loaded();
      m.setPlot({ viewport: ZOOM });
      await m.loaded();
      const held = m.plot.getPersistedView(ZOOM);
      expect(held).toMatchObject({
        variant: "time",
        y: { [Y_AXIS]: { lines: ["l0"] } },
      });
      core.pause([y], STOP);
      await m.becomes(STALE);
      expect(m.plot.getPersistedView(ZOOM)).toEqual(held);
      core.advance(FAST);
      await m.becomes(NONE);
      expect(m.plot.getPersistedView(ZOOM)).toEqual(held);
    });

    it("should tell that a line stopped when the plot opens on the view", async () => {
      const core = createCore(FAST, { end: NOW.sub(TimeSpan.minutes(1)) });
      const open: lineplot.HeldView = {
        variant: "time",
        timeRange: {
          start: Number(NOW.sub(TimeSpan.seconds(90)).valueOf()),
          end: Number(NOW.sub(TimeSpan.seconds(80)).valueOf()),
        },
        y: { [Y_AXIS]: { lower: 2, upper: 4, lines: ["l0"], units: "" } },
      };
      const m = mount(core, [{ y: core.data[0].key }], {
        xAxis,
        plot: { resets: 1, open },
      });
      await m.becomes(STALE);
      expect(m.plot.getPersistedView(box.DECIMAL)).toEqual(open);
    });
  });

  describe("reads", () => {
    it("should show no loss before the stamps of a stopped channel land", async () => {
      const core = createCore(FAST, { end: NOW.sub(TimeSpan.minutes(1)) });
      const { promise, resolve } = Promise.withResolvers<void>();
      const m = mount(core, [{ y: core.data[0].key }], {
        feed: {
          readLatest: async (keys, count, tr) => {
            if (count === SPACING_COUNT) await promise;
            return await core.readLatestTimed(keys, count, tr);
          },
        },
      });
      await m.loaded();
      await m.answered();
      expect(m.lost()).toEqual([NONE]);
      resolve();
      await m.becomes(STALE);
    });

    describe("a plot that opens again", () => {
      // Streams a line for a minute, closes it for 31 seconds, and opens it again. It
      // then serves an old block while the read of its newest sample waits.
      const reopen = async (stops: boolean) => {
        const core = createCore(FAST);
        const { key: y } = core.data[0];
        const options = { y, window: dynamicWindow(TimeSpan.minutes(1)) };
        let gate = Promise.resolve();
        const m = mount(core, [options], {
          feed: {
            readLatest: async (keys, count, tr) => {
              if (count === 1) await gate;
              return await core.readLatestTimed(keys, count, tr);
            },
          },
        });
        await m.loaded();
        for (let i = 0; i < 60; i++) {
          core.advance(TimeSpan.seconds(1));
          await m.tick();
        }
        m.removeLine(0);
        if (stops) core.pause([y], STOP);
        else core.advance(STOP);
        const { promise, resolve } = Promise.withResolvers<void>();
        gate = promise;
        onTestFinished(() => resolve());
        m.setLine(0, options);
        // The line starts its wait at the first check that sees the old block, so the
        // clock must not move before the block lands.
        await expect
          .poll(async () => {
            vi.advanceTimersByTime(2 * SWEEP.milliseconds);
            await m.tick();
            return m.lines[0].fetching;
          }, POLL)
          .toBe(true);
        return { core, y, m, resolve };
      };

      it("should not ask for the stamps of a channel that sends", async () => {
        const { m, resolve } = await reopen(false);
        expect(m.lost()).toEqual([NONE]);
        resolve();
        await m.loaded();
        await m.ticks(5);
        expect(m.lost()).toEqual([NONE]);
        expect(m.spacingReads).toEqual([]);
      });

      it("should show the loss 5 seconds into a load that never ends", async () => {
        const { core, y, m } = await reopen(true);
        core.pause([y], TimeSpan.seconds(4.9));
        await m.ticks(5);
        expect(m.lost()).toEqual([NONE]);
        core.pause([y], TimeSpan.seconds(0.2));
        await m.becomes(STALE);
      });
    });

    it("should show the loss 5 seconds into a read that never answers", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const { promise, resolve } = Promise.withResolvers<framer.Frame>();
      const m = mount(core, [{ y }], {
        feed: {
          readLatest: async (keys, count, tr) =>
            count === SPACING_COUNT
              ? await promise
              : await core.readLatestTimed(keys, count, tr),
        },
      });
      onTestFinished(async () => resolve(await core.readLatestTimed([y], 1)));
      await m.loaded();
      core.pause([y], STOP);
      await m.answered();
      core.pause([y], TimeSpan.seconds(4.9));
      await m.ticks(5);
      expect(m.lost()).toEqual([NONE]);
      core.pause([y], TimeSpan.seconds(0.2));
      await m.becomes(STALE);
    });

    it("should count no gaps while the read fails, then use the pace", async () => {
      const core = createCore(SLOW);
      const { key: y } = core.data[0];
      let isDown = true;
      const m = mount(core, [{ y }], {
        feed: {
          breaker: { baseInterval: TimeSpan.milliseconds(5) },
          readLatest: async (keys, count, tr) => {
            if (isDown && count === SPACING_COUNT) throw new Error("no history");
            return await core.readLatestTimed(keys, count, tr);
          },
        },
      });
      await m.loaded();
      core.pause([y], TimeSpan.seconds(39));
      await m.becomes(STALE);
      isDown = false;
      await m.becomes(NONE);
    });

    it("should read the stamps of 200 lines at once, and stop as they come back", async () => {
      const core = createCore(FAST, { channels: 200 });
      const keys = core.data.map(({ key }) => key);
      const m = mount(
        core,
        keys.map((y) => ({ y })),
      );
      await m.loaded();
      for (let i = 0; i < 5; i++) {
        core.advance(TimeSpan.seconds(1));
        await m.ticks(4);
      }
      expect(m.spacingReads).toEqual([]);
      const streams = m.streams.mock.calls.length;
      // The device stops, so its time channel stops too.
      core.pause([core.index.key, ...keys], STOP);
      await m.becomes(...keys.map(() => STALE));
      expect(m.spacingReads.map((r) => r.length)).toEqual([200]);
      expect([...m.spacingReads[0]].sort()).toEqual([...keys].sort());
      expect(m.streams).toHaveBeenCalledTimes(streams);
      expect(m.open.size).toBe(200);
      core.advance(FAST);
      await m.becomes(...keys.map(() => NONE));
      await expect
        .poll(async () => {
          await m.tick();
          return m.open.size;
        }, POLL)
        .toBe(0);
      expect(m.spacingReads).toHaveLength(1);
    });

    it("should keep following a slow channel that sends again", async () => {
      const core = createCore(SLOW);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }]);
      await m.loaded();
      core.pause([y], TimeSpan.seconds(39));
      await m.answered();
      core.advance(TimeSpan.seconds(1));
      await m.ticks(10);
      core.pause([y], TimeSpan.seconds(39));
      await m.ticks(10);
      expect(m.lost()).toEqual([NONE]);
      expect(m.spacingReads).toHaveLength(1);
      expect([...m.open.values()]).toEqual([y]);
    });
  });

  describe("windows", () => {
    it("should lose a range while it runs, and not after its end", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const window = running(TimeSpan.minutes(1), TimeSpan.minutes(1));
      const m = mount(core, [{ y, window }]);
      await m.loaded();
      core.pause([y], STOP);
      await m.becomes(STALE);
      core.pause([y], TimeSpan.seconds(30));
      await m.becomes(NONE);
      expect(m.open.size).toBe(0);
    });

    it("should know the last sample from before a range that runs", async () => {
      const core = createCore(TimeSpan.hours(1));
      const { key: y } = core.data[0];
      core.pause([y], TimeSpan.minutes(50));
      const from = core.now().sub(TimeSpan.minutes(10));
      const window = staticWindow(new TimeRange(from, TimeStamp.MAX));
      const m = mount(core, [{ y, window }]);
      await m.loaded();
      await m.answered();
      expect(m.lost()).toEqual([NONE]);
      core.pause([y], TimeSpan.hours(3));
      await m.becomes(STALE);
    });

    it.each([
      ["a rolling window", ROLLING],
      ["a range that runs", running(TimeSpan.minutes(1), TimeSpan.days(1))],
    ])("should miss a channel that never sent in %s", async (_, window) => {
      const core = createCore(FAST, { end: START });
      const m = mount(core, [{ y: core.data[0].key, window }]);
      await m.becomes({ x: null, y: "missing" });
    });

    it("should lose nothing on a past range", async () => {
      const core = createCore(TimeSpan.seconds(1), {
        channels: 2,
        end: NOW.sub(TimeSpan.minutes(90)),
      });
      const [dead, deleted] = core.data.map(({ key }) => key);
      const m = mount(core, [
        { y: dead, window: PAST },
        { y: deleted, window: PAST },
      ]);
      await m.loaded();
      core.delete(deleted);
      await m.ticks(20);
      expect(m.lost()).toEqual([NONE, NONE]);
      expect(m.spacingReads).toEqual([]);
    });

    it("should tell a deleted channel in a rolling window", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }]);
      await m.loaded();
      core.delete(y);
      await m.becomes({ x: null, y: "deleted" });
    });
  });

  describe("lines of one signal", () => {
    it("should answer for a group with the line that takes samples", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [
        { y, window: PAST, group: "l" },
        { y, group: "l" },
      ]);
      await m.loaded();
      core.pause([y], STOP);
      await m.becomes(STALE, STALE);
    });

    it("should stop the read of each line when the channel sends again", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [
        { y, window: PAST, group: "l" },
        { y, group: "l" },
      ]);
      await m.loaded();
      core.pause([y], STOP);
      await m.becomes(STALE, STALE);
      // The first line now takes samples too, so it answers before the second.
      m.setLine(0, { y, group: "l" });
      await m.loaded();
      await m.ticks(5);
      expect(m.lost()).toEqual([STALE, STALE]);
      core.advance(FAST);
      await m.becomes(NONE, NONE);
      await m.ticks(5);
      expect(m.open.size).toBe(0);
    });

    it("should answer for each line with no group alone", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y, window: PAST }, { y }]);
      await m.loaded();
      core.pause([y], STOP);
      await m.becomes(NONE, STALE);
    });
  });

  describe("the channel of the x axis", () => {
    it("should name the axis whose channel stopped", async () => {
      const core = createCore(FAST, { channels: 2 });
      const [y, x] = core.data.map(({ key }) => key);
      const m = mount(core, [{ y, x }]);
      await m.loaded();
      core.pause([x], STOP);
      await m.becomes({ x: "stale", y: null });
    });
  });

  describe("changes to a line", () => {
    const lose = async (channels = 1) => {
      const core = createCore(FAST, { channels });
      const [y] = core.data.map(({ key }) => key);
      const m = mount(core, [{ y }]);
      await m.loaded();
      core.pause([y], STOP);
      await m.becomes(STALE);
      return { core, m, y };
    };

    it("should forget the loss of a hidden line, and find it again", async () => {
      const { m, y } = await lose();
      m.setLine(0, { y, visible: false });
      await m.becomes(NONE);
      expect(m.open.size).toBe(0);
      m.setLine(0, { y, visible: true });
      await m.becomes(STALE);
    });

    it("should forget the loss at once on another channel", async () => {
      const { core, m } = await lose(2);
      m.setLine(0, { y: core.data[1].key });
      expect(m.lost()).toEqual([NONE]);
      expect(m.open.size).toBe(0);
    });

    it("should keep the loss on a new color, opacity, and window", async () => {
      const { m, y } = await lose();
      m.setLine(0, { y, color: "#00ff00" });
      expect(m.lost()).toEqual([STALE]);
      m.setLine(0, { y, opacity: 0.25 });
      expect(m.lost()).toEqual([STALE]);
      m.setLine(0, { y, window: dynamicWindow(TimeSpan.minutes(1)) });
      expect(m.lost()).toEqual([STALE]);
      await m.ticks(5);
      expect(m.lost()).toEqual([STALE]);
    });

    it("should close its read and stop the sweep when the plot unmounts", async () => {
      const { m } = await lose();
      expect(m.open.size).toBe(1);
      const clear = vi.spyOn(globalThis, "clearInterval");
      m.stack.driver.delete([...m.path, "plot"]);
      expect(m.open.size).toBe(0);
      expect(clear).toHaveBeenCalledTimes(1);
    });
  });

  describe("draws", () => {
    it.each([
      ["live", false],
      ["held", true],
    ])("should draw a %s view the same after the checks", async (_, hold) => {
      const core = createCore(TimeSpan.milliseconds(1));
      const { key: y } = core.data[0];
      // A window that moves drops the samples it leaves a moment later, which changes
      // the draws.
      const window = running(TimeSpan.minutes(1), TimeSpan.minutes(1));
      const m = mount(core, [{ y, window }]);
      await m.loaded();
      if (hold) m.setPlot({ hold: true });
      await m.ticks(5);
      m.setPlot({ hold, clearOverScan: 1 });
      m.stats();
      m.frame();
      const before = m.stats().requests[KEY];
      core.pause([y], STOP);
      await m.becomes(STALE);
      m.stats();
      vi.advanceTimersByTime(SWEEP.mult(4).milliseconds);
      m.setPlot({ hold, clearOverScan: 2 });
      m.frame();
      const { requests } = m.stats();
      expect(requests[KEY]).toMatchObject({
        draws: before.draws,
        created: 0,
        deleted: 0,
      });
    });

    it("should ask for no frame on a loss", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }]);
      await m.loaded();
      m.setPlot({ hold: true });
      await m.ticks(5);
      m.stats();
      core.pause([y], STOP);
      await m.becomes(STALE);
      expect(m.stats().frames).toHaveLength(0);
    });
  });

  describe("a plot that does not show", () => {
    it("should ask nothing until it shows", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }]);
      await m.loaded();
      m.setPlot({ visible: false });
      core.pause([y], STOP);
      await m.ticks(20);
      expect(m.lost()).toEqual([NONE]);
      expect(m.spacingReads).toEqual([]);
      m.setPlot({ visible: true });
      await m.becomes(STALE);
    });

    it("should come back with no false loss", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }]);
      await m.loaded();
      m.setPlot({ visible: false });
      for (let i = 0; i < 6; i++) {
        core.advance(TimeSpan.seconds(10));
        await m.ticks(3);
      }
      expect(m.lost()).toEqual([NONE]);
      m.setPlot({ visible: true });
      // The sweep comes before the first frame.
      vi.advanceTimersByTime(SWEEP.milliseconds);
      expect(m.lost()).toEqual([NONE]);
      await m.ticks(10);
      expect(m.lost()).toEqual([NONE]);
      expect(m.spacingReads).toEqual([]);
    });

    it("should not lose a line while a hidden page draws no frame", async () => {
      const core = createCore(FAST);
      const { key: y } = core.data[0];
      const m = mount(core, [{ y }]);
      await m.loaded();
      vi.stubGlobal("requestAnimationFrame", () => 0);
      for (let i = 0; i < 6; i++) {
        core.advance(TimeSpan.seconds(10));
        await sleep.sleep(TimeSpan.milliseconds(5));
        vi.advanceTimersByTime(SWEEP.milliseconds);
        expect(m.lost()).toEqual([NONE]);
      }
    });
  });
});
