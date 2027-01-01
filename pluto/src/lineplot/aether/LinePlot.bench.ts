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
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { type Bench, test } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { lineplot } from "@/lineplot/aether";
import { lineplotTest } from "@/lineplot/aether/testutil";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { buildStack } from "@/testutil/internal";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

// Times one frame of a 1000 by 500 pixel plot of 1 kHz channels, with every tile it
// draws cached. The frame runs through a recording GL context, so the timings cover the
// CPU side of a frame and leave out the GPU.

const START = TimeStamp.seconds(1_750_000_000);
const WEEK = new TimeRange(START, START.add(TimeSpan.days(7)));
const HOUR = new TimeRange(
  START.add(TimeSpan.days(3)),
  START.add(TimeSpan.days(3)).add(TimeSpan.hours(1)),
);
const LIVE_SPAN = TimeSpan.minutes(10);
const FRAME = TimeSpan.milliseconds(16);
const CONTAINER = box.construct(0, 0, 1000, 500);
const LINE_COUNTS = [1, 10, 50];

interface Plot {
  core: SyntheticCore;
  setViewport: (viewport: box.Box) => void;
  frame: () => void;
  close: () => Promise<void>;
}

// viewportOf returns the viewport that shows the range of the week.
const viewportOf = (tr: TimeRange): box.Box => {
  const week = Number(WEEK.span.valueOf());
  const x = Number(tr.start.span(WEEK.start).valueOf()) / week;
  return box.construct(x, 0, Number(tr.span.valueOf()) / week, 1);
};

const yieldTask = async (): Promise<void> =>
  await new Promise((resolve) => setImmediate(resolve));

const mount = async (
  lines: number,
  data: Omit<telem.ChannelDataProps, "channel">,
  viewport: box.Box,
): Promise<Plot> => {
  const now =
    data.window.variant === "dynamic" ? WEEK.start.add(TimeSpan.hours(1)) : WEEK.end;
  const core = new SyntheticCore({ rate: 1000, start: START, now, channels: lines });
  const client = telemTest.createClient(core);
  const recorder = canvasTest.record();
  recorder.resize(CONTAINER, 1);
  const stack = buildStack({
    registry: { [lineTest.Host.TYPE]: lineTest.Host, ...lineplotTest.REGISTRY },
    render: recorder,
    telem: { factories: [new telem.RemoteFactory(client)] },
  });
  const host = [...stack.basePath, "gl"];
  stack.driver.update(host, lineTest.Host.TYPE, {});
  const plot = lineplotTest.mount({
    driver: stack.driver,
    parent: host,
    channels: core.data.map((ch) => ch.key),
    data,
    container: CONTAINER,
    viewport,
  });
  const entry = recorder.loopCalls
    .map((call) => call.args[0])
    .findLast((e) => e.key.startsWith(lineplot.LinePlot.TYPE));
  if (entry == null) throw new Error("plot did not request a render");
  const frame = (): void => {
    recorder.clear();
    entry.render([entry.region]);
  };
  await plot.settle(frame);
  const drawn = recorder.gl.calls.filter((c) => c.op === "drawArraysInstanced").length;
  if (drawn < lines) throw new Error(`plot drew ${drawn} strips for ${lines} lines`);
  return {
    core,
    setViewport: plot.setViewport,
    frame,
    close: async () => {
      stack.driver.delete([aetherTest.ROOT_KEY]);
      await client.feed.close();
    },
  };
};

const compareLineCounts = async (
  bench: Bench,
  create: (lines: number) => Promise<() => unknown>,
): Promise<void> => {
  const frames = [];
  for (const lines of LINE_COUNTS)
    frames.push(bench(`${lines} lines`, await create(lines)));
  await bench.compare(...frames);
};

const plots: Plot[] = [];
const closeAll = async (): Promise<void> => {
  await Promise.all(plots.splice(0).map(async (p) => await p.close()));
};

const createStatic = (viewport: box.Box) => async (lines: number) => {
  const plot = await mount(lines, { window: staticWindow(WEEK) }, viewport);
  plots.push(plot);
  return plot.frame;
};

test("static week, week view", async ({ bench }) => {
  await compareLineCounts(bench, createStatic(box.DECIMAL));
  await closeAll();
});

test("static week, hour view", async ({ bench }) => {
  await compareLineCounts(bench, createStatic(viewportOf(HOUR)));
  await closeAll();
});

const createLive = (viewport: box.Box) => async (lines: number) => {
  const plot = await mount(lines, { window: dynamicWindow(LIVE_SPAN) }, viewport);
  plots.push(plot);
  return async () => {
    plot.core.advance(FRAME);
    await yieldTask();
    plot.frame();
  };
};

// Each frame of a live plot draws 16 ms of new samples, which the stream lands before
// it. The yield that lands them costs about 15 µs.
test("live 10 minutes", async ({ bench }) => {
  await compareLineCounts(bench, createLive(box.DECIMAL));
  await closeAll();
});

// The newest sample is in the view, so the view follows it.
test("live 10 minutes, newest minute view", async ({ bench }) => {
  await compareLineCounts(bench, createLive(box.construct(0.9, 0, 0.1, 1)));
  await closeAll();
});

// The newest sample is not in the view, so the view keeps its times.
test("live 10 minutes, older minute view", async ({ bench }) => {
  await compareLineCounts(bench, createLive(box.construct(0.5, 0, 0.1, 1)));
  await closeAll();
});

// A pan moves the hour view by a sixtieth of its span per frame. It sweeps one day
// back and forth, so after the first sweep every tile it crosses comes from the cache.
// The yield that lands those tiles costs about 15 µs.
test("pan an hour view", async ({ bench }) => {
  await compareLineCounts(bench, async (lines) => {
    const start = viewportOf(HOUR);
    const step = box.width(start) / 60;
    const steps = Math.round(
      Number(TimeSpan.days(1).valueOf() / HOUR.span.valueOf()) * 60,
    );
    let i = 0;
    const next = (): box.Box => {
      const phase = i++ % (2 * steps);
      const offset = (phase < steps ? phase : 2 * steps - phase) * step;
      return box.translate(start, { x: offset, y: 0 });
    };
    const plot = await mount(lines, { window: staticWindow(WEEK) }, start);
    plots.push(plot);
    const pan = async (): Promise<void> => {
      plot.setViewport(next());
      await yieldTask();
      plot.frame();
    };
    for (let s = 0; s < 2 * steps; s++) await pan();
    // Reads still in flight after the sweep land in the cache.
    await sleep.sleep(TimeSpan.milliseconds(200));
    return pan;
  });
  await closeAll();
});
