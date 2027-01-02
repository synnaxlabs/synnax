// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { SyntheticCore } from "@synnaxlabs/client/testutil";
import {
  box,
  dynamicWindow,
  MultiSeries,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { lineplot } from "@/lineplot/aether";
import { lineplotTest } from "@/lineplot/aether/testutil";
import { telemTest } from "@/telem/aether/testutil";
import { mountCanvas } from "@/testutil/internal";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";

const START = TimeStamp.seconds(1_750_000_000);
const DAY = new TimeRange(START, START.add(TimeSpan.days(1)));
const CONTAINER = box.construct(0, 0, 1000, 500);
const KEY = `${lineplot.LinePlot.TYPE}-plot`;
const LINE_COUNTS = [1, 10, 50];
const PAN_LINES = 10;
// A day of 1 kHz data draws as six strips per line and a tail of its newest samples.
// One more draw holds the 6 segments that join the strips and the tail, and the 1
// segment of the tail.
const DRAWS = 7;
// Each frame uploads the 7 segments that the CPU places for a line.
const SEGMENT_BYTES = 112;
const SAMPLE = TimeSpan.milliseconds(1);
// The frames a live sample has to land in, one stream yield before each.
const LIVE_FRAMES = 20;
// The samples that a 1 kHz channel streams in one 60 fps frame.
const LIVE_TICK = TimeSpan.milliseconds(16);
// The lines that join a live plot after its first line opened its index's stream.
const JOINED_LINES = 10;
// The tick labels of both axes, over a static day and over a live 10 minute window. The
// x axis draws no end label that has no room inside the container.
const STATIC_LABELS = 13;
const LIVE_LABELS = 16;

// passes returns the pass records of a plot frame that draws the axes and the lines,
// where the axes draw the given number of labels.
const passes = (labels: number) => ({
  axes: { renders: 1, cpu: expect.any(Number), text: labels },
  lines: { renders: 1, cpu: expect.any(Number), text: 0 },
  breaks: { renders: 1, cpu: expect.any(Number), text: 0 },
});

// mount mounts a plot of the first lines of the channels of a synthetic Core.
const mount = async (lines: number, live = false, channels = lines) => {
  const now = live ? START.add(TimeSpan.hours(1)) : DAY.end;
  const core = new SyntheticCore({ rate: 1000, start: START, now, channels });
  const m = mountCanvas({
    region: CONTAINER,
    registry: lineplotTest.REGISTRY,
    telem: { factories: [telemTest.createRemoteFactory(core)] },
  });
  const plot = lineplotTest.mount({
    driver: m.stack.driver,
    parent: m.path,
    channels: core.data.slice(0, lines).map((ch) => ch.key),
    data: { window: live ? dynamicWindow(TimeSpan.minutes(10)) : staticWindow(DAY) },
    container: CONTAINER,
    viewport: box.DECIMAL,
  });
  await plot.settle(() => m.frame());
  m.frame();
  m.stats();
  m.recorder.clear();
  m.calls.length = 0;
  return { ...m, core, plot };
};

// stream streams the span of samples, then draws the frames they land in.
const stream = async (m: Awaited<ReturnType<typeof mount>>, span: TimeSpan) => {
  m.core.advance(span);
  for (let i = 0; i < LIVE_FRAMES; i++) {
    await new Promise((resolve) => setImmediate(resolve));
    m.frame();
  }
};

// countDraws counts the GL draw calls, to check the stats against the context.
const countDraws = (calls: { op: string }[]): number =>
  calls.filter((c) => c.op === "drawArraysInstanced").length;

describe("line plot render counts", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["requestAnimationFrame"] });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it.each(LINE_COUNTS)(
    "should draw no frame and ask for none over 60 idle frames with %i lines",
    async (lines) => {
      const m = await mount(lines);
      m.frame(60);
      const { frames, idleFrames } = m.stats();
      expect(frames).toHaveLength(0);
      expect(idleFrames).toBe(0);
      expect(vi.getTimerCount()).toBe(0);
    },
  );

  it("should settle after a track changes, then draw no frame over 60 idle frames", async () => {
    const m = await mount(1);
    const plot = m.stack.driver.find<lineplot.LinePlot>(m.plot.path);
    const before = plot.state.tracks;
    m.stack.driver.update([...m.plot.path, "x1", "y1"], lineplot.YAxis.TYPE, {
      location: "left",
      label: "Pressure",
    });
    m.frame(5);
    expect(plot.state.tracks).not.toEqual(before);
    m.stats();
    m.frame(60);
    const { frames, idleFrames } = m.stats();
    expect(frames).toHaveLength(0);
    expect(idleFrames).toBe(0);
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each(LINE_COUNTS)(
    "should upload only the segments the CPU places in a static frame with %i lines",
    async (lines) => {
      const m = await mount(lines);
      m.plot.setViewport(box.DECIMAL);
      m.frame();
      const { frames, requests } = m.stats();
      expect(frames).toHaveLength(1);
      expect(requests[KEY]).toMatchObject({
        renders: 1,
        draws: DRAWS * lines,
        uploads: lines,
        bytes: SEGMENT_BYTES * lines,
        created: 0,
        deleted: 0,
      });
      expect(countDraws(m.calls)).toBe(DRAWS * lines);
      // The axes draw the same labels at any line count.
      expect(requests[KEY].passes).toEqual(passes(STATIC_LABELS));
    },
  );

  it.each(LINE_COUNTS)(
    "should draw one frame for one live sample with %i lines",
    async (lines) => {
      const m = await mount(lines, true);
      await stream(m, SAMPLE);
      const { frames, idleFrames, requests } = m.stats();
      expect(frames).toHaveLength(1);
      expect(idleFrames).toBe(0);
      // The new tail of each line draws with the segments that join its strips, so it
      // needs no buffer.
      expect(requests[KEY]).toMatchObject({
        renders: 1,
        uploads: lines,
        created: 0,
        deleted: 0,
      });
      expect(requests[KEY].passes).toEqual(passes(LIVE_LABELS));
    },
  );

  it("should create no buffer as the lines that joined a live plot grow", async () => {
    // The first line opens the index's stream, so the buffers of the lines that join
    // after it start inside the index's buffer.
    const m = await mount(1, true, JOINED_LINES + 1);
    await stream(m, LIVE_TICK);
    const joined = lineplotTest.mount({
      driver: m.stack.driver,
      parent: m.path,
      channels: m.core.data.slice(1).map((ch) => ch.key),
      data: { window: dynamicWindow(TimeSpan.minutes(10)) },
      container: CONTAINER,
      viewport: box.DECIMAL,
    });
    await joined.settle(() => m.frame());
    // Two seconds of samples give each joined line complete groups, which draw from
    // buffers.
    await stream(m, TimeSpan.seconds(2));
    m.stats();
    for (let i = 0; i < 10; i++) await stream(m, LIVE_TICK);
    const { requests } = m.stats();
    expect(requests[KEY]).toMatchObject({ created: 0, deleted: 0 });
  });

  it("should upload only the segments the CPU places when it pans over cached data", async () => {
    const m = await mount(PAN_LINES);
    const step = box.translate(box.DECIMAL, xy.construct(0.01, 0));
    m.plot.setViewport(step);
    await m.plot.settle(() => m.frame());
    m.plot.setViewport(box.DECIMAL);
    await m.plot.settle(() => m.frame());
    m.frame();
    m.stats();
    m.calls.length = 0;
    m.plot.setViewport(step);
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(requests[KEY]).toMatchObject({
      renders: 1,
      uploads: PAN_LINES,
      created: 0,
      deleted: 0,
    });
    expect(countDraws(m.calls)).toBe(DRAWS * PAN_LINES);
  });

  it("should draw the plot once when the canvas resizes", async () => {
    const m = await mount(PAN_LINES);
    m.resize(box.construct(0, 0, 1000, 600));
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(Object.keys(requests)).toEqual([KEY]);
    expect(requests[KEY]).toMatchObject({ renders: 1, created: 0 });
  });

  it("should draw only the canvases above the lines when the tooltip moves", async () => {
    const m = await mount(PAN_LINES);
    const tooltip = [...m.plot.path, "tooltip"];
    m.stack.driver.update(tooltip, lineplot.tooltip.Tooltip.TYPE, { position: null });
    m.frame();
    m.stats();
    m.recorder.clear();
    m.calls.length = 0;
    m.stack.driver.update(tooltip, lineplot.tooltip.Tooltip.TYPE, {
      position: xy.construct(500, 250),
    });
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(frames[0].reasons).toEqual(["tool"]);
    expect(requests[KEY]).toMatchObject({ renders: 1, draws: 0, uploads: 0 });
    expect(countDraws(m.calls)).toBe(0);
    expect(m.recorder.lower2d.calls).toHaveLength(0);
    expect(m.recorder.upper2d.calls.length).toBeGreaterThan(0);
    expect(m.recorder.overlay2d.calls.length).toBeGreaterThan(0);
    expect(Object.keys(requests[KEY].passes)).toEqual([
      "breaks",
      "tooltipMarks",
      "tooltipCards",
    ]);
  });
});

describe("line plot look-back", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["requestAnimationFrame"] });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should draw x's look-back without another input once y starts to hold x", () => {
    const { values, stamps } = lineTest;
    const m = mountCanvas({ region: CONTAINER, registry: lineplotTest.REGISTRY });
    // x on clock 1 has 10, 20, and 30 at seconds 2, 3, and 4, and 5 and 40 before them.
    const x = telemTest.source<lineTest.Data>([
      { lower: 10, upper: 30 },
      new MultiSeries([values([10, 20, 30], 1)]),
    ]);
    x.time = new MultiSeries([stamps([2, 3, 4], 1)]);
    x.lookBack = {
      data: new MultiSeries([values([5, 40], 1)]),
      time: new MultiSeries([stamps([1, 1.5], 1)]),
      end: TimeStamp.seconds(2),
    };
    // y on clock 2 has two samples before x's first sample. With no time, it holds
    // nothing.
    const yData: lineTest.Data = [
      { lower: 1, upper: 4 },
      new MultiSeries([values([1, 2, 3, 4], 2)]),
    ];
    const y = telemTest.source<lineTest.Data>(yData);
    const plot = [...m.path, "plot"];
    const yAxis = [...plot, "x1", "y1"];
    const { driver } = m.stack;
    driver.update(plot, lineplot.LinePlot.TYPE, {
      container: CONTAINER,
      viewport: box.DECIMAL,
    });
    driver.update([...plot, "x1"], lineplot.XAxis.TYPE, { location: "bottom" });
    driver.update(yAxis, lineplot.YAxis.TYPE, { location: "left" });
    driver.update([...yAxis, "l"], line.Line.TYPE, {
      x: telemTest.seriesSourceSpec(x),
      y: telemTest.seriesSourceSpec(y),
      color: "#ff0000",
    });
    const l = driver.find<line.Line>([...yAxis, "l"]);
    m.frame(20);
    const afterDraw = vi.spyOn(l, "afterDraw");
    // y's time arrives, as on a slow fetch, and the plot draws until it asks for no
    // frame.
    y.time = new MultiSeries([stamps([1.2, 1.7, 2.5, 3.5], 2)]);
    y.setValue(yData);
    m.frame(20);
    const drawn = afterDraw.mock.lastCall?.[0].ops.map((op) =>
      Array.from({ length: op.count }, (_, i) => Number(op.x.at(op.xOffset + i, true))),
    );
    expect(drawn).toEqual([[5, 40, 10, 20]]);
  });
});
