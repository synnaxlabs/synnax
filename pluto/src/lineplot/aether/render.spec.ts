// Copyright 2026 Synnax Labs, Inc.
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

const START = TimeStamp.seconds(1_750_000_000);
const DAY = new TimeRange(START, START.add(TimeSpan.days(1)));
const CONTAINER = box.construct(0, 0, 1000, 500);
const KEY = `${lineplot.LinePlot.TYPE}-plot`;
const LINE_COUNTS = [1, 10, 50];
const PAN_LINES = 10;
// A day of 1 kHz data draws as seven strips per line. Six are long enough to draw their
// middle segments from their series, and one more draw holds the edge segments.
const DRAWS = 7;
// Each frame uploads the edge segments of a line, 40 bytes each: the first and last
// segment of six strips, the one segment of the seventh, and the six that join them.
const SEGMENT_BYTES = 19 * 40;
const SAMPLE = TimeSpan.milliseconds(1);
// The frames a live sample has to land in, one stream yield before each.
const LIVE_FRAMES = 20;

const mount = async (lines: number, live = false) => {
  const now = live ? START.add(TimeSpan.hours(1)) : DAY.end;
  const core = new SyntheticCore({ rate: 1000, start: START, now, channels: lines });
  const m = mountCanvas({
    region: CONTAINER,
    registry: lineplotTest.REGISTRY,
    telem: { factories: [telemTest.createRemoteFactory(core)] },
  });
  const plot = lineplotTest.mount({
    driver: m.stack.driver,
    parent: m.path,
    channels: core.data.map((ch) => ch.key),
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
    "should upload only the edge segments in a static frame with %i lines",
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
    },
  );

  it.each(LINE_COUNTS)(
    "should draw one frame for one live sample with %i lines",
    async (lines) => {
      const m = await mount(lines, true);
      m.core.advance(SAMPLE);
      for (let i = 0; i < LIVE_FRAMES; i++) {
        await new Promise((resolve) => setImmediate(resolve));
        m.frame();
      }
      const { frames, idleFrames, requests } = m.stats();
      expect(frames).toHaveLength(1);
      expect(idleFrames).toBe(0);
      // The new tail of each line draws in its edge segments, so it needs no buffer.
      expect(requests[KEY]).toMatchObject({
        renders: 1,
        uploads: lines,
        created: 0,
        deleted: 0,
      });
    },
  );

  it("should upload only the edge segments when it pans over cached data", async () => {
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

  it("should draw only the upper 2D canvas when the tooltip moves", async () => {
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
  });
});
