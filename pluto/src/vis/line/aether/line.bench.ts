// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import inspector from "node:inspector";

import {
  type bounds,
  box,
  color,
  DataType,
  MultiSeries,
  scale,
  Series,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { type BenchRunOptions, test } from "vitest";

import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { line } from "@/vis/line/aether";
import { pair } from "@/vis/line/aether/pair";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

// Measures back-fill fetch speed under render-loop contention and the per-frame cost
// the plot pays once the back-fill lands.

// Samples per iterator response (client framer/iterator.ts).
const CHUNK = 1e5;
const FRAME_INTERVAL_MS = 1000 / 60;
// Cells above MAX_CHUNKS are dropped since run cost grows quadratically with chunks.
const MAX_CHUNKS = 2600;

interface Spec {
  name: string;
  rate: number;
  span: TimeSpan;
  channels: number;
  sharedIndex: boolean;
}

const RATES: [string, number][] = [
  ["1Hz", 1],
  ["100Hz", 100],
  ["1kHz", 1e3],
];

const SPANS: [string, TimeSpan][] = [
  ["1d", TimeSpan.days(1)],
  ["7d", TimeSpan.days(7)],
  ["30d", TimeSpan.days(30)],
  ["1y", TimeSpan.days(365)],
];

const chunkCount = ({ rate, span }: Pick<Spec, "rate" | "span">): number =>
  Math.ceil((rate * span.seconds) / CHUNK);

const MATRIX: Spec[] = RATES.flatMap(([rateName, rate]) =>
  SPANS.map(([spanName, span]) => ({
    name: `${rateName} ${spanName}`,
    rate,
    span,
    channels: 1,
    sharedIndex: true,
  })),
).filter((s) => chunkCount(s) <= MAX_CHUNKS);

// Channel scaling is measured on one small cell to keep the suite bounded.
const CHANNEL_SPECS: Spec[] = [2, 5, 10].flatMap((channels) =>
  [true, false].map((sharedIndex) => ({
    name: `100Hz 1d ${channels}ch ${sharedIndex ? "shared index" : "separate indexes"}`,
    rate: 100,
    span: TimeSpan.days(1),
    channels,
    sharedIndex,
  })),
);

const fillRamp = (x: BigInt64Array, y: Float32Array, period: bigint): void => {
  for (let i = 0; i < x.length; i++) {
    x[i] = BigInt(i) * period;
    y[i] = i % 1000;
  }
};

interface Chunks {
  x: Series[];
  ys: Series[][];
}

const buildChunks = ({ rate, span, channels }: Spec): Chunks => {
  const total = Math.round(rate * span.seconds);
  const period = BigInt(Math.round(1e9 / rate));
  interface Template {
    x: BigInt64Array<ArrayBuffer>;
    y: Float32Array<ArrayBuffer>;
  }
  const templates = new Map<number, Template>();
  const template = (len: number): Template => {
    let t = templates.get(len);
    if (t == null) {
      const x = new BigInt64Array(new ArrayBuffer(len * 8));
      const y = new Float32Array(new ArrayBuffer(len * 4));
      fillRamp(x, y, period);
      t = { x, y };
      templates.set(len, t);
    }
    return t;
  };
  const x: Series[] = [];
  const ys: Series[][] = Array.from({ length: channels }, () => []);
  for (let i = 0; i < total; i += CHUNK) {
    const len = Math.min(CHUNK, total - i);
    const t = template(len);
    const start = period * BigInt(i);
    const timeRange = new TimeRange(
      new TimeStamp(start),
      new TimeStamp(start + period * BigInt(len)),
    );
    const alignment = BigInt(i);
    x.push(
      new Series({ data: t.x, dataType: DataType.TIMESTAMP, timeRange, alignment }),
    );
    for (const y of ys)
      y.push(
        new Series({ data: t.y, dataType: DataType.FLOAT32, timeRange, alignment }),
      );
  }
  return { x, ys };
};

// One data-path frame per line, omitting GL upload, so slowdowns are a lower bound.
const frame = (x: MultiSeries, y: MultiSeries): void => {
  pair.windowBounds(x, y, x.bounds, line.DEFAULT_OVERLAP_THRESHOLD, y.bounds);
  line.buildDrawOperations(x, y, line.DEFAULT_OVERLAP_THRESHOLD);
};

// Drain frames walk only the short live window that is on screen during back-fill.
const buildLive = (): { x: MultiSeries; y: MultiSeries } => {
  const len = 2000;
  const period = BigInt(1e7);
  const xData = new BigInt64Array(new ArrayBuffer(len * 8));
  const yData = new Float32Array(new ArrayBuffer(len * 4));
  fillRamp(xData, yData, period);
  const x: Series[] = [];
  const y: Series[] = [];
  for (let i = 0; i < 3; i++) {
    const start = period * BigInt(i * len);
    const timeRange = new TimeRange(
      new TimeStamp(start),
      new TimeStamp(start + period * BigInt(len)),
    );
    const alignment = BigInt(i * len);
    x.push(
      new Series({ data: xData, dataType: DataType.TIMESTAMP, timeRange, alignment }),
    );
    y.push(
      new Series({ data: yData, dataType: DataType.FLOAT32, timeRange, alignment }),
    );
  }
  return { x: new MultiSeries(x), y: new MultiSeries(y) };
};

const LIVE = buildLive();

interface Landed {
  xs: MultiSeries[];
  ys: MultiSeries[];
}

// The real reader stages the whole drain and lands it in the cache as one batch.
const drain = (chunks: Chunks, spec: Spec, rendering: boolean): Landed => {
  const { channels, sharedIndex } = spec;
  const stagedX: Series[][] = Array.from({ length: channels }, () => []);
  const stagedY: Series[][] = Array.from({ length: channels }, () => []);
  let last = performance.now();
  for (let i = 0; i < chunks.x.length; i++) {
    const shared = sharedIndex ? chunks.x[i] : null;
    for (let ch = 0; ch < channels; ch++) {
      stagedX[ch].push(shared ?? new Series(chunks.x[i]));
      stagedY[ch].push(chunks.ys[ch][i]);
    }
    if (rendering && performance.now() - last >= FRAME_INTERVAL_MS) {
      frame(LIVE.x, LIVE.y);
      last = performance.now();
    }
  }
  return {
    xs: stagedX.map((s) => new MultiSeries(s)),
    ys: stagedY.map((s) => new MultiSeries(s)),
  };
};

// Weight counts the index series a drain stages.
const opts = (spec: Spec): BenchRunOptions | undefined => {
  const weight = chunkCount(spec) * (spec.sharedIndex ? 1 : spec.channels);
  if (weight > 300)
    return { time: 0, iterations: 1, warmupTime: 0, warmupIterations: 0 };
  if (weight > 20)
    return { time: 0, iterations: 3, warmupTime: 0, warmupIterations: 1 };
  return undefined;
};

// The largest cases load for a minute or more.
const LOAD_TIMEOUT = TimeSpan.minutes(5).milliseconds;

for (const spec of [...MATRIX, ...CHANNEL_SPECS]) {
  const chunks = buildChunks(spec);
  const o = opts(spec);
  const name = `${spec.name} (${chunkCount(spec)} chunks)`;
  test(name, { timeout: LOAD_TIMEOUT }, async ({ bench }) => {
    // The drain benches keep their landed result so frame after load reuses it.
    // bench.compare would interleave them, so they run in order.
    let landed: Landed | null = null;
    const exec = (rendering: boolean): void => {
      landed = drain(chunks, spec, rendering);
    };
    await bench("fetch only", () => exec(false)).run(o);
    await bench("fetch during render loop", () => exec(true)).run(o);
    // One frame over the landed back-fill, the recurring cost the plot pays after.
    await bench(
      "frame after load",
      {
        beforeAll: () => {
          landed ??= drain(chunks, spec, false);
        },
      },
      () => {
        if (landed == null) throw new Error("no landed back-fill");
        for (let ch = 0; ch < spec.channels; ch++) frame(landed.xs[ch], landed.ys[ch]);
      },
    ).run(o);
  });
}

const RENDER_SAMPLES = 1e6;
const RENDER_PROPS: line.LineProps = {
  region: box.construct(0, 0, 800, 600),
  dataToDecimalScale: scale.XY.IDENTITY,
};

const renderSource = (series: Series[]): telem.SeriesSourceSpec => {
  const data = new MultiSeries(series);
  return {
    type: telemTest.TestSource.TYPE,
    props: { testId: telemTest.source([data.bounds, data]).id },
    variant: "source",
    valueType: "series",
  };
};

/** @returns a function that renders one frame of a line with the given samples. */
const mountLine = (y: (i: number) => number): (() => void) => {
  const xs: Series[] = [];
  const ys: Series[] = [];
  for (let start = 0; start < RENDER_SAMPLES; start += CHUNK) {
    const xData = new Float32Array(CHUNK);
    const yData = new Float32Array(CHUNK);
    for (let i = 0; i < CHUNK; i++) {
      xData[i] = start + i;
      yData[i] = y(start + i);
    }
    const timeRange = new TimeRange(start, start + CHUNK);
    const alignment = BigInt(start);
    const dataType = DataType.FLOAT32;
    xs.push(new Series({ data: xData, dataType, timeRange, alignment }));
    ys.push(new Series({ data: yData, dataType, timeRange, alignment }));
  }
  const { gl, calls } = canvasTest.createGL();
  const recorder = canvasTest.record();
  (recorder as { gl: unknown }).gl = gl;
  recorder.resize(RENDER_PROPS.region, 1);
  const h = renderAether(lineTest.Host, {
    state: {},
    render: recorder,
    registry: { [line.Line.TYPE]: line.Line },
    children: {
      line: {
        type: line.Line.TYPE,
        state: {
          x: renderSource(xs),
          y: renderSource(ys),
          color: color.construct("#ff0000"),
        },
      },
    },
  });
  const component = h.child<line.Line>("line");
  // Clearing the call log keeps it from growing across frames.
  const frame = (): void => {
    calls.length = 0;
    lineTest.frame(component, RENDER_PROPS);
  };
  frame();
  return frame;
};

test("render 1M samples", async ({ bench }) => {
  const finite = mountLine((i) => Math.sin(i / 100));
  // 5000 NaN bursts of 50 samples each.
  const bursts = mountLine((i) => (i % 200 >= 150 ? NaN : Math.sin(i / 100)));
  await bench.compare(bench("all finite", finite), bench("NaN bursts", bursts));
});

// About the most raw samples the cache keeps of a live channel (client framer/cache
// store), so the size of the series that grows as samples arrive.
const LIVE_SAMPLES = 2 ** 17;
// The y samples that arrive between two frames, as at 1 kHz and 60 frames a second.
const LIVE_STEP = 16;
const LIVE_OPTS: BenchRunOptions = {
  time: 0,
  iterations: 200,
  warmupTime: 0,
  warmupIterations: 20,
};
// Leaves room for the samples that the bench's frames add.
const LIVE_PREFILL = LIVE_SAMPLES - 4096;
const LIVE_RANGE = new TimeRange(TimeStamp.seconds(0), TimeStamp.seconds(1e6));

// A live channel: its series and the time of each. The last series grows in place.
interface LiveChannel {
  series: Series[];
  times: Series[];
  // period is the time between two samples in milliseconds.
  period: number;
  written: number;
  source: telemTest.TestSource<[bounds.Bounds, MultiSeries]>;
}

const allocLive = (dataType: DataType, clock: number, alignment: bigint): Series =>
  Series.alloc({
    capacity: LIVE_SAMPLES,
    dataType,
    timeRange: LIVE_RANGE,
    alignment,
    clock,
  });

const publish = (ch: LiveChannel): void => {
  const data = new MultiSeries(ch.series);
  ch.source.time = new MultiSeries(ch.times);
  ch.source.setValue([data.bounds, data]);
};

const createLive = (clock: number, period: number, count: number): LiveChannel => {
  const data = new MultiSeries([]);
  const ch: LiveChannel = {
    series: [allocLive(DataType.FLOAT32, clock, 0n)],
    times: [allocLive(DataType.TIMESTAMP, clock, 0n)],
    period,
    written: 0,
    source: telemTest.source<[bounds.Bounds, MultiSeries]>([data.bounds, data]),
  };
  append(ch, count);
  return ch;
};

// Writes count samples to the live series, as the cache does when they arrive. With no
// samples, the source keeps its value, as the cache keeps its snapshot.
const append = (ch: LiveChannel, count: number): void => {
  if (count === 0) return;
  const start = ch.written;
  ch.series
    .at(-1)
    ?.write(
      new Series(
        Float32Array.from({ length: count }, (_, i) => Math.sin((start + i) / 100)),
      ),
    );
  ch.times.at(-1)?.write(
    new Series({
      data: BigInt64Array.from({ length: count }, (_, i) =>
        TimeStamp.milliseconds((start + i) * ch.period).valueOf(),
      ),
      dataType: DataType.TIMESTAMP,
    }),
  );
  ch.written += count;
  publish(ch);
};

// Replaces the live series with a full copy, as the cache compacts a buffer it flushes,
// and starts a new live series after it.
const flush = (ch: LiveChannel): void => {
  const compact = (s: Series): Series =>
    new Series({
      data: s.data.slice(),
      dataType: s.dataType,
      timeRange: s.timeRange,
      alignment: s.alignment,
      clock: s.clock,
    });
  const last = ch.series.length - 1;
  const { clock } = ch.series[last];
  const next = ch.series[last].alignment + BigInt(ch.series[last].length);
  ch.series[last] = compact(ch.series[last]);
  ch.times[last] = compact(ch.times[last]);
  ch.series.push(allocLive(DataType.FLOAT32, clock, next));
  ch.times.push(allocLive(DataType.TIMESTAMP, clock, next));
  publish(ch);
};

const liveSpec = (ch: LiveChannel): telem.SeriesSourceSpec => ({
  type: telemTest.TestSource.TYPE,
  props: { testId: ch.source.id },
  variant: "source",
  valueType: "series",
});

// Returns the bytes that the calls send to the GPU.
const uploaded = (calls: canvasTest.Call[]): number =>
  calls.reduce((sum, { op, args }) => {
    const data =
      op === "bufferData" ? args[1] : op === "bufferSubData" ? args[2] : undefined;
    return ArrayBuffer.isView(data) ? sum + data.byteLength : sum;
  }, 0);

interface LiveCase {
  // Adds the samples of the next frame, outside the time of the frame.
  prep: () => void;
  // Reads the line's y bounds, renders it, and finds the point under a target, as a
  // plot does in a frame.
  frame: () => void;
  // Returns the mean bytes uploaded and draw calls of the frames since the mount.
  perFrame: () => { bytes: number; draws: number };
  // Unmounts the line, so the case's series and buffers can be freed.
  release: () => void;
}

interface LiveOptions {
  // The frames between two flushes of the live series, or 0 for none.
  flushEvery?: number;
  // The samples that each frame adds to y.
  step?: number;
  // The samples that each frame adds to x. It defaults to those x takes in the time of
  // y's step.
  xStep?: number;
}

// The window of x that the plot bounds y in, and the x value that it finds a point at.
const LIVE_WINDOW = { lower: 0, upper: 1 };
const LIVE_TARGET = 0.5;

/**
 * @param clocks - the clocks of x and y. On two clocks, x samples at half y's rate.
 * @returns the frames of a plot that draws the line while y gets step samples a frame,
 * and x gets xStep.
 */
const mountLive = (
  clocks: 1 | 2,
  { flushEvery = 0, step = LIVE_STEP, xStep }: LiveOptions = {},
): LiveCase => {
  const y = createLive(1, 1, LIVE_PREFILL);
  const xPeriod = clocks === 1 ? 1 : 2;
  const x = createLive(clocks, xPeriod, LIVE_PREFILL / xPeriod);
  const { gl, calls } = canvasTest.createGL();
  const recorder = canvasTest.record();
  (recorder as { gl: unknown }).gl = gl;
  recorder.resize(RENDER_PROPS.region, 1);
  const h = renderAether(lineTest.Host, {
    state: {},
    render: recorder,
    registry: { [line.Line.TYPE]: line.Line },
    children: {
      line: {
        type: line.Line.TYPE,
        state: { x: liveSpec(x), y: liveSpec(y), color: color.construct("#ff0000") },
      },
    },
  });
  const component = h.child<line.Line>("line");
  let bytes = 0;
  let draws = 0;
  let frames = 0;
  // Counts the GL calls of the frames since the last count.
  const count = (): void => {
    bytes += uploaded(calls);
    draws += calls.filter((c) => c.op === "drawArraysInstanced").length;
    calls.length = 0;
  };
  const prep = (): void => {
    count();
    if (flushEvery > 0 && frames > 0 && frames % flushEvery === 0) {
      flush(y);
      flush(x);
    }
    append(y, step);
    append(x, xStep ?? step / xPeriod);
  };
  const frame = (): void => {
    component.yBounds(LIVE_WINDOW);
    lineTest.frame(component, RENDER_PROPS);
    component.findByXValue(RENDER_PROPS, LIVE_TARGET);
    frames++;
  };
  prep();
  frame();
  count();
  [bytes, draws, frames] = [0, 0, 0];
  const perFrame = () => {
    count();
    return {
      bytes: Math.round(bytes / Math.max(frames, 1)),
      draws: draws / Math.max(frames, 1),
    };
  };
  return { prep, frame, perFrame, release: () => h.unmount() };
};

interface ProfileNode {
  id: number;
  callFrame: { url: string };
  children: ProfileNode[];
}

interface HeapProfile {
  head: ProfileNode;
  samples: Array<{ size: number; nodeId: number }>;
}

// Code that is not the line's: the inspector, the bench, and the test sources and GL.
const harness = (url: string): boolean =>
  url.startsWith("node:") || url.includes("/testutil/") || url.endsWith(".bench.ts");

// The frames whose heap the bench samples for each case.
const HEAP_FRAMES = 50;

/**
 * @returns the mean heap bytes that the line allocates in a frame. A V8 built-in counts
 * as the code that calls it.
 */
const heapPerFrame = ({ prep, frame }: LiveCase): number => {
  const session = new inspector.Session();
  session.connect();
  // The inspector answers a session in the same thread before post returns.
  const post = (method: string, params: object = {}): unknown => {
    const answer: { error: Error | null; result: unknown } = {
      error: null,
      result: undefined,
    };
    session.post(method, params, (error, result) => {
      [answer.error, answer.result] = [error, result];
    });
    if (answer.error != null) throw answer.error;
    return answer.result;
  };
  post("HeapProfiler.enable");
  let bytes = 0;
  for (let f = 0; f < HEAP_FRAMES; f++) {
    prep();
    post("HeapProfiler.startSampling", {
      samplingInterval: 1,
      includeObjectsCollectedByMajorGC: true,
      includeObjectsCollectedByMinorGC: true,
    });
    frame();
    const { profile } = post("HeapProfiler.stopSampling") as { profile: HeapProfile };
    const urls = new Map<number, string>();
    const walk = (n: ProfileNode, caller: string): void => {
      const url = n.callFrame.url === "" ? caller : n.callFrame.url;
      urls.set(n.id, url);
      n.children.forEach((child) => walk(child, url));
    };
    walk(profile.head, "");
    for (const { size, nodeId } of profile.samples)
      if (!harness(urls.get(nodeId) ?? "")) bytes += size;
  }
  session.disconnect();
  return Math.round(bytes / HEAP_FRAMES);
};

// The cases run in order, and each unmounts before the next mounts, so the garbage of
// one case is not collected in the frames of another.
test("render a live XY line", async ({ bench }) => {
  const cases: Record<string, () => LiveCase> = {
    "one clock": () => mountLive(1),
    "one clock, flush every 50 frames": () => mountLive(1, { flushEvery: 50 }),
    "two clocks": () => mountLive(2),
    "two clocks, new y samples only": () => mountLive(2, { xStep: 0 }),
    "two clocks, no new samples": () => mountLive(2, { step: 0 }),
  };
  for (const [name, mount] of Object.entries(cases)) {
    const c = mount();
    await bench(name, { beforeEach: c.prep }, c.frame).run(LIVE_OPTS);
    const { bytes, draws } = c.perFrame();
    const heap = heapPerFrame(c);
    console.log(
      `${name}: ${bytes} bytes uploaded, ${draws} draw calls, and ${heap} heap bytes per frame`,
    );
    c.release();
  }
});
