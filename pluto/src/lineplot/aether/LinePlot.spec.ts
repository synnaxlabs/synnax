// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  createTestClient,
  newStoredChannel,
  SyntheticCore,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import {
  bounds,
  box,
  color,
  DataType,
  dynamicWindow,
  id,
  MultiSeries,
  sleep,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";
import { lineplot } from "@/lineplot/aether";
import { measure } from "@/lineplot/measure/aether";
import { range } from "@/lineplot/range/aether";
import { rule } from "@/lineplot/rule/aether";
import { tooltip } from "@/lineplot/tooltip/aether";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { buildStack } from "@/testutil/internal";
import { grid } from "@/vis/grid";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const stubLineStateZ = z.object({
  loading: z.boolean(),
  fetching: z.boolean().default(false),
  /** The reason the line asks the plot to draw again on each update, if any. */
  request: render.renderReasonZ.optional(),
  /** The priority the line asks for with its reason, if any. */
  priority: render.priorityZ.optional(),
});

// Line needs a live GL context, so a stub with its TYPE stands in for the walk.
class StubLine extends aether.Leaf<typeof stubLineStateZ> {
  static readonly TYPE = line.Line.TYPE;
  override schema = stubLineStateZ;

  get loading(): boolean {
    return this.state.loading;
  }

  get fetching(): boolean {
    return this.state.fetching;
  }

  findLost(): null {
    return null;
  }

  reportLost(): void {}

  override afterUpdate(ctx: aether.Context): void {
    const { request, priority } = this.state;
    if (request != null) render.request(ctx, request, priority);
  }
}

interface Mount {
  plot: lineplot.LinePlot;
  /** The Aether path of the plot. */
  path: string[];
  recorder: canvasTest.Recorder;
  setLineLoading: (loading: boolean) => void;
  setLineFetching: (fetching: boolean) => void;
  /** Makes the line ask the plot to draw again for reason. */
  requestFromLine: (reason: render.RenderReason, priority?: render.Priority) => void;
  pump: () => void;
  hide: () => void;
  /** Sets the container of the plot, and how far past it the plot clears. */
  setContainer: (container: box.Box, overscan: xy.XY) => void;
  remove: () => void;
  /** Moves the pointer over the element of the component at path, or off the canvas
   * with null. */
  point: (path: string[] | null) => void;
}

describe("LinePlot", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  const mount = (lineLoading: boolean | null): Mount => {
    const recorder = new canvasTest.Recorder();
    const stack = buildStack({
      registry: {
        [lineplot.LinePlot.TYPE]: lineplot.LinePlot,
        [lineplot.XAxis.TYPE]: lineplot.XAxis,
        [lineplot.YAxis.TYPE]: lineplot.YAxis,
        [StubLine.TYPE]: StubLine,
      },
      render: recorder,
    });
    const base = [...stack.basePath, "plot"];
    stack.driver.update(base, lineplot.LinePlot.TYPE, {
      container: box.DECIMAL,
      viewport: box.DECIMAL,
    });
    stack.driver.update([...base, "x1"], lineplot.XAxis.TYPE, { location: "bottom" });
    stack.driver.update([...base, "x1", "y1"], lineplot.YAxis.TYPE, {
      location: "left",
    });
    if (lineLoading != null)
      stack.driver.update([...base, "x1", "y1", "l1"], StubLine.TYPE, {
        loading: lineLoading,
      });
    teardowns.push(() => stack.driver.delete([aetherTest.ROOT_KEY]));
    return {
      plot: stack.driver.find<lineplot.LinePlot>(base),
      path: base,
      recorder,
      setLineLoading: (loading) =>
        stack.driver.update([...base, "x1", "y1", "l1"], StubLine.TYPE, { loading }),
      setLineFetching: (fetching) =>
        stack.driver.update([...base, "x1", "y1", "l1"], StubLine.TYPE, {
          loading: false,
          fetching,
        }),
      requestFromLine: (reason, priority) =>
        stack.driver.update([...base, "x1", "y1", "l1"], StubLine.TYPE, {
          loading: false,
          request: reason,
          priority,
        }),
      pump: () => recorder.renderLast(lineplot.LinePlot.TYPE),
      hide: () =>
        stack.driver.update(base, lineplot.LinePlot.TYPE, {
          container: box.DECIMAL,
          viewport: box.DECIMAL,
          visible: false,
        }),
      setContainer: (container, clearOverScan) =>
        stack.driver.update(base, lineplot.LinePlot.TYPE, {
          container,
          viewport: box.DECIMAL,
          clearOverScan,
        }),
      remove: () => stack.driver.delete(base),
      point: (path) =>
        stack.providers.render?.pointer.set(
          path == null
            ? { position: null, target: null }
            : { position: { x: 10, y: 10 }, target: path },
        ),
    };
  };

  describe("loading", () => {
    it("should keep drawing and sync state while a line loads", () => {
      const m = mount(true);
      m.pump();
      expect(m.plot.state.loading).toBe(true);
      expect(m.recorder.scissorCalls.length).toBeGreaterThan(0);
    });

    it("should clear the state once every line settles", () => {
      const m = mount(true);
      m.pump();
      m.setLineLoading(false);
      m.pump();
      expect(m.plot.state.loading).toBe(false);
    });

    it("should not report loading for a plot with no lines", () => {
      const m = mount(null);
      m.pump();
      expect(m.plot.state.loading).toBe(false);
    });
  });

  describe("fetching", () => {
    it("should keep drawing and sync state while a line fetches", () => {
      const m = mount(false);
      m.setLineFetching(true);
      m.pump();
      expect(m.plot.state.fetching).toBe(true);
      expect(m.plot.state.loading).toBe(false);
      expect(m.recorder.scissorCalls.length).toBeGreaterThan(0);
    });

    it("should clear the state once the line settles", () => {
      const m = mount(false);
      m.setLineFetching(true);
      m.pump();
      m.setLineFetching(false);
      m.pump();
      expect(m.plot.state.fetching).toBe(false);
    });
  });

  describe("pointer", () => {
    const TOOL_RENDER = expect.objectContaining({
      key: `${lineplot.LinePlot.TYPE}-plot`,
      priority: "high",
      canvases: ["overlay2d", "upper2d"],
    });

    it("should draw its tools again as the pointer moves over it or a child", () => {
      const m = mount(false);
      m.recorder.clear();
      m.point(m.path);
      m.point([...m.path, "x1"]);
      expect(m.recorder.loopCalls.map((c) => c.args[0])).toEqual([
        TOOL_RENDER,
        TOOL_RENDER,
      ]);
    });

    it("should draw its tools again once as the pointer leaves it", () => {
      const m = mount(false);
      m.point(m.path);
      m.recorder.clear();
      m.point(null);
      m.point(["other"]);
      expect(m.recorder.loopCalls.map((c) => c.args[0])).toEqual([TOOL_RENDER]);
    });

    it("should not draw for a pointer over another component", () => {
      const m = mount(false);
      m.recorder.clear();
      m.point(["other"]);
      expect(m.recorder.loopCalls).toEqual([]);
    });

    it("should not draw while hidden", () => {
      const m = mount(false);
      m.hide();
      m.recorder.clear();
      m.point(m.path);
      m.point(null);
      expect(m.recorder.loopCalls).toEqual([]);
    });

    it("should not draw once deleted", () => {
      const m = mount(false);
      m.point(m.path);
      m.remove();
      m.recorder.clear();
      m.point(null);
      expect(m.recorder.loopCalls).toEqual([]);
    });
  });

  describe("leaving the canvas", () => {
    const KEY = `${lineplot.LinePlot.TYPE}-plot`;

    it("should leave the canvas when hidden", () => {
      const m = mount(false);
      m.recorder.clear();
      m.hide();
      expect(m.recorder.removeCalls).toEqual([KEY]);
      expect(m.recorder.loopCalls).toEqual([]);
    });

    it("should leave the canvas once deleted, after its children ask for a frame", () => {
      const m = mount(false);
      const calls: string[] = [];
      const { set, remove } = m.recorder.loop;
      m.recorder.loop.set = (req) => {
        calls.push(`set ${req.key}`);
        set(req);
      };
      m.recorder.loop.remove = (key) => {
        calls.push(`remove ${key}`);
        remove(key);
      };
      m.remove();
      expect(calls.filter((c) => c === `remove ${KEY}`)).toHaveLength(1);
      expect(calls.at(-1)).toBe(`remove ${KEY}`);
    });

    it("should sync its loading state when it hides", () => {
      const m = mount(true);
      m.pump();
      m.setLineLoading(false);
      m.hide();
      expect(m.plot.state.loading).toBe(false);
    });

    const edges = (b: box.Box) => ({
      left: box.left(b),
      top: box.top(b),
      right: box.right(b),
      bottom: box.bottom(b),
    });

    const CONTAINER = box.construct(0, 0, 100, 50);

    it("should ask the loop to draw in its container on every canvas", () => {
      const m = mount(false);
      m.setContainer(CONTAINER, xy.ZERO);
      const req = m.recorder.loopCalls.at(-1)?.args[0];
      expect(req).toMatchObject({
        key: KEY,
        canvases: ["overlay2d", "upper2d", "lower2d", "gl"],
      });
      expect(req?.overscan).toBeUndefined();
      expect(edges(req!.region)).toEqual(edges(CONTAINER));
    });

    // The axes draw in the overscan, so the loop clears and clips there too.
    it("should ask the loop to draw in its container grown by its overscan", () => {
      const m = mount(false);
      m.setContainer(CONTAINER, { x: 5, y: 10 });
      const req = m.recorder.loopCalls.at(-1)?.args[0];
      expect(req?.overscan).toBeUndefined();
      expect(edges(req!.region)).toEqual({
        left: -5,
        top: -10,
        right: 105,
        bottom: 60,
      });
    });
  });

  describe("priority", () => {
    it.each([
      ["data", "low"],
      ["layout", "high"],
      ["tool", "high"],
    ] as const)(
      "should ask for a %s render from a child at %s priority",
      (reason, priority) => {
        const m = mount(false);
        m.recorder.clear();
        m.requestFromLine(reason);
        expect(m.recorder.loopCalls.at(-1)?.args[0]).toMatchObject({
          key: `${lineplot.LinePlot.TYPE}-plot`,
          priority,
          reason,
        });
      },
    );

    it("should ask for a tool render at the low priority that a child asks for", () => {
      const m = mount(false);
      m.recorder.clear();
      m.requestFromLine("tool", "low");
      expect(m.recorder.loopCalls.at(-1)?.args[0]).toMatchObject({
        priority: "low",
        reason: "tool",
        canvases: ["overlay2d", "upper2d"],
      });
    });
  });

  describe("after the WebGL context is restored", () => {
    it("should request a render of every canvas until deleted", () => {
      const m = mount(false);
      m.recorder.clear();
      m.recorder.restore();
      expect(m.recorder.loopCalls.map((c) => c.args[0])).toEqual([
        expect.objectContaining({
          key: `${lineplot.LinePlot.TYPE}-plot`,
          priority: "high",
          canvases: ["overlay2d", "upper2d", "lower2d", "gl"],
          reason: "layout",
        }),
      ]);
      m.remove();
      m.recorder.clear();
      m.recorder.restore();
      expect(m.recorder.loopCalls).toEqual([]);
    });

    it("should not request a render while hidden", () => {
      const m = mount(false);
      m.hide();
      m.recorder.clear();
      m.recorder.restore();
      expect(m.recorder.loopCalls).toEqual([]);
    });
  });
});

const PLOT_STATE = {
  container: box.construct(0, 0, 1000, 500),
  viewport: box.DECIMAL,
};

const MINUTE = Number(TimeSpan.MINUTE.valueOf());
const DAY = Number(TimeSpan.DAY.valueOf());

type State = Record<string, unknown>;

interface GLPlot {
  plot: lineplot.LinePlot;
  /** The Aether path of the plot. */
  path: string[];
  glCalls: canvasTest.RecordingGL["calls"];
  lower2d: canvasTest.Recorder["lower2d"];
  /** @returns the message of each status that the plot reported. */
  statuses: () => string[];
  /** Sets the state of the plot over PLOT_STATE. */
  setPlot: (state?: State) => void;
  /** Sets the state of the element at path, from the plot down. */
  set: (path: string[], type: string, state: State) => void;
  /** Sets the x axis key, with a left y axis y1 inside it. */
  setAxes: (key: string, state?: State) => void;
  /** Sets a line at path, from the plot down, with x and y data. */
  setLine: (path: string[], x: number[], y: number[], state?: State) => void;
  xAxis: (key: string) => lineplot.XAxis;
  /** @returns the plot box of the last frame that drew the axes, in canvas pixels. */
  region: () => box.Box;
  /** @returns the region that the last render scissored the GL canvas to. */
  glRegion: () => box.Box | undefined;
  /** Renders the plot, and drops the 2D calls of earlier renders. */
  render: () => void;
  /** @returns the reason of each frame that the last render asked for. */
  asked: () => Array<render.RenderReason | undefined>;
  /** @returns the text that the last render drew. */
  texts: () => string[];
  /** @returns the count of 2D line segments that the last render drew. */
  lines: () => number;
  /** Moves the pointer over target, the plot by default, in canvas pixels. */
  point: (position: xy.XY, target?: string[]) => void;
}

// mountGLPlot mounts a plot whose lines draw through a recording GL context. With
// core, the plot reaches the test Core, which its range strips need.
const mountGLPlot = (teardowns: (() => void)[], core = false): GLPlot => {
  const recorder = new canvasTest.Recorder();
  const { gl, calls } = canvasTest.createGL();
  (recorder as { gl: unknown }).gl = gl;
  const stack = buildStack({
    registry: {
      [lineTest.Host.TYPE]: lineTest.Host,
      [lineplot.LinePlot.TYPE]: lineplot.LinePlot,
      [lineplot.XAxis.TYPE]: lineplot.XAxis,
      [lineplot.YAxis.TYPE]: lineplot.YAxis,
      [line.Line.TYPE]: line.Line,
      [tooltip.Tooltip.TYPE]: tooltip.Tooltip,
      [measure.Measure.TYPE]: measure.Measure,
      [rule.Rule.TYPE]: rule.Rule,
      [range.Provider.TYPE]: range.Provider,
    },
    render: recorder,
    ...(core ? { synnax: { props: testClientParams() } } : {}),
  });
  teardowns.push(() => stack.driver.delete([aetherTest.ROOT_KEY]));
  const host = [...stack.basePath, "gl"];
  stack.driver.update(host, lineTest.Host.TYPE, {});
  const base = [...host, "plot"];
  const set = (path: string[], type: string, state: State): void =>
    stack.driver.update([...base, ...path], type, state);
  set([], lineplot.LinePlot.TYPE, PLOT_STATE);
  let asked: Array<render.RenderReason | undefined> = [];
  return {
    plot: stack.driver.find<lineplot.LinePlot>(base),
    path: base,
    glCalls: calls,
    lower2d: recorder.lower2d,
    statuses: () =>
      (stack.providers.status?.state.statuses ?? []).map(({ message }) => message),
    setPlot: (state = {}) =>
      set([], lineplot.LinePlot.TYPE, { ...PLOT_STATE, ...state }),
    set,
    setAxes: (key, state = {}) => {
      const location = key === "x1" ? "bottom" : "top";
      set([key], lineplot.XAxis.TYPE, { axisKey: key, location, ...state });
      set([key, "y1"], lineplot.YAxis.TYPE, { location: "left" });
    },
    setLine: (path, x, y, state = {}) =>
      set(path, line.Line.TYPE, {
        x: telemTest.seriesSpec(x),
        y: telemTest.seriesSpec(y),
        color: "#ff0000",
        ...state,
      }),
    xAxis: (key) => stack.driver.find<lineplot.XAxis>([...base, key]),
    region: () => {
      const { tracks, container } = stack.driver.find<lineplot.LinePlot>(base).state;
      return grid.visualizationBox(tracks, container);
    },
    glRegion: () =>
      recorder.scissorCalls.find(
        ({ canvases }) => canvases.length === 1 && canvases[0] === "gl",
      )?.region,
    render: () => {
      recorder.upper2d.calls.length = 0;
      recorder.overlay2d.calls.length = 0;
      recorder.scissorCalls.length = 0;
      const before = recorder.loopCalls.length;
      recorder.renderLast(lineplot.LinePlot.TYPE);
      asked = recorder.loopCalls.slice(before).map(({ args: [r] }) => r.reason);
    },
    asked: () => asked,
    texts: () =>
      [...recorder.upper2d.calls, ...recorder.overlay2d.calls]
        .filter((c) => c.op === "fillText")
        .map((c) => String(c.args[0])),
    lines: () => recorder.upper2d.calls.filter((c) => c.op === "lineTo").length,
    point: (position, target = base) =>
      stack.providers.render?.pointer.set({ position, target }),
  };
};

describe("LinePlot with a tooltip", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  it("should list the drawn point nearest the cursor", () => {
    const p = mountGLPlot(teardowns);
    p.setAxes("x1");
    // 4000 samples at zero in [0, 4), then 10 in [100, 1000] that reduce to their
    // extremes: 10 at 300 and -10 at 800. The line draws no sample of 7.
    const dense = Array.from({ length: 4000 }, (_, i) => i / 1000);
    const sparse = Array.from({ length: 10 }, (_, i) => (i + 1) * 100);
    p.setLine(
      ["x1", "y1", "l1"],
      [...dense, ...sparse],
      [...dense.map(() => 0), 7, 7, 10, 7, 7, 7, 7, -10, 7, 7],
    );
    p.render();
    p.set(["tooltip"], tooltip.Tooltip.TYPE, {});
    p.point({ x: 500, y: 250 });
    p.render();
    expect(p.texts()).toContain("10");
    expect(p.texts()).not.toContain("7");
  });

  it("should list the points of the frame that it draws in", () => {
    const p = mountGLPlot(teardowns);
    p.setAxes("x1");
    p.setLine(["x1", "y1", "l1"], [0, 1, 2], [3.25, 3.25, 3.25]);
    p.render();
    p.set(["tooltip"], tooltip.Tooltip.TYPE, {});
    p.point({ x: 500, y: 250 });
    p.render();
    p.setLine(["x1", "y1", "l1"], [0, 1, 2], [8.75, 8.75, 8.75]);
    p.render();
    expect(p.texts()).toContain("8.75");
    expect(p.texts()).not.toContain("3.25");
  });
});

describe("LinePlot with a loading line", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  it("should report loading after the frame that draws the line", () => {
    const p = mountGLPlot(teardowns);
    p.setAxes("x1");
    const y = telemTest.source<[bounds.Bounds, MultiSeries]>([
      bounds.INVALID,
      new MultiSeries([]),
    ]);
    y.status = telem.LOADING_STATUS;
    const ySpec: telem.SeriesSourceSpec = {
      type: telemTest.TestSource.TYPE,
      props: { testId: y.id },
      variant: "source",
      valueType: "series",
    };
    p.setLine(["x1", "y1", "l1"], [0, 1], [], { y: ySpec });
    expect(p.plot.state.loading).toBe(false);
    p.render();
    expect(p.plot.state.loading).toBe(true);
  });
});

describe("LinePlot getXBounds and getXPositions", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  it("should map positions across the home view to values and back", () => {
    const p = mountGLPlot(teardowns);
    p.setPlot({ viewport: box.construct(0.5, 0, 0.5, 1) });
    p.setAxes("x1", { autoBoundPadding: 0 });
    p.setLine(["x1", "y1", "l1"], [0, 1000], [0, 1]);
    p.render();
    expect(p.plot.getXBounds({ lower: 0.25, upper: 0.5 })).toEqual({
      x1: { lower: 250, upper: 500 },
    });
    expect(p.plot.getXPositions({ lower: 250, upper: 500 })).toEqual({
      x1: { lower: 0.25, upper: 0.5 },
    });
  });
});

describe("LinePlot breaks", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  // mount mounts each x axis with two minutes a day apart. The gap of x1 collapses into
  // a break at the middle of the plot.
  const mount = (axisKeys: string[] = ["x1"]): GLPlot => {
    const p = mountGLPlot(teardowns);
    axisKeys.forEach((key) => {
      p.setAxes(key, { type: "time", autoBoundPadding: 0 });
      [0, DAY].forEach((start, i) =>
        p.setLine([key, "y1", `l${i}`], [start, start + MINUTE], [0, 1]),
      );
    });
    p.render();
    return p;
  };

  it("should count the open and closed breaks of x1", () => {
    const p = mount();
    expect(p.plot.state.breaks).toEqual({ open: 0, closed: 1 });
    const change = p.plot.getBreakChange({
      action: { variant: "all", open: true },
      viewport: box.DECIMAL,
      held: [],
      selection: box.ZERO,
    });
    p.setPlot({ openBreaks: change?.openBreaks ?? [] });
    p.render();
    expect(p.plot.state.breaks).toEqual({ open: 1, closed: 0 });
  });

  it("should count the breaks of x1 while they are hidden", () => {
    const p = mount();
    p.setPlot({ breaksHidden: true });
    p.render();
    expect(p.plot.state.breaks).toEqual({ open: 0, closed: 1 });
  });

  it("should count no hidden breaks while the x source of x1 fails", () => {
    const p = mount();
    p.setPlot({ breaksHidden: true });
    p.render();
    expect(p.plot.state.breaks).toEqual({ open: 0, closed: 1 });
    const failed = vi.spyOn(line.Line.prototype, "xBounds").mockImplementation(() => {
      throw new Error("x source failed");
    });
    teardowns.push(() => failed.mockRestore());
    p.set([], lineplot.LinePlot.TYPE, { ...p.plot.state });
    p.render();
    expect(p.plot.state.breaks).toEqual({ open: 0, closed: 0 });
  });

  it("should not count a hidden break outside the manual bounds of x1", () => {
    const p = mount();
    p.setAxes("x1", {
      type: "time",
      autoBoundPadding: 0,
      bounds: { lower: 0, upper: MINUTE * 2 },
      manualBounds: { lower: true, upper: true },
    });
    p.setPlot({ breaksHidden: true });
    p.render();
    expect(p.plot.state.breaks).toEqual({ open: 0, closed: 0 });
  });

  it("should give the seams of x1 across the home view", () => {
    const seams = mount().plot.getSeams();
    expect(seams).toHaveLength(1);
    expect(seams[0]).toBeCloseTo(0.5, 2);
  });

  it("should list the time that a break hides under the tooltip", () => {
    const p = mount();
    p.set(["tooltip"], tooltip.Tooltip.TYPE, {});
    // textsAt points at the decimal x of the plot box.
    const textsAt = (x: number): string[] => {
      const r = p.region();
      p.point({ x: box.left(r) + x * box.width(r), y: 250 });
      p.render();
      return p.texts();
    };
    expect(textsAt(0.5)).toContain("Hidden");
    expect(textsAt(0.25)).not.toContain("Hidden");
  });

  it("should not join two measured points across a closed break", () => {
    const p = mount();
    const measureAt = (two: number): number => {
      p.set(["measure"], measure.Measure.TYPE, {
        one: { x: 100, y: 250 },
        two: { x: two, y: 250 },
      });
      p.render();
      return p.lines();
    };
    expect(measureAt(900)).toEqual(measureAt(400) - 1);
  });

  it("should join two measured points of an x axis other than x1", () => {
    const p = mountGLPlot(teardowns);
    // x1 collapses the day between its two lines. The flat line of x2 spans that day,
    // so the measure finds its points at the middle of the plot.
    p.setAxes("x1", { type: "time", autoBoundPadding: 0 });
    [0, DAY].forEach((start, i) =>
      p.setLine(["x1", "y1", `l${i}`], [start, start + MINUTE], [0, 2]),
    );
    p.setAxes("x2", { type: "time", autoBoundPadding: 0 });
    p.setLine(["x2", "y1", "l"], [0, DAY + MINUTE], [1, 1], { color: "#0000ff" });
    p.render();
    const r = p.region();
    p.set(["measure"], measure.Measure.TYPE, {
      one: { x: box.left(r) + 1, y: 250 },
      two: { x: box.right(r) - 1, y: 250 },
    });
    p.render();
    expect(p.texts()).toContain("ΔX");
    expect(p.texts().filter((t) => t.endsWith(" //"))).toEqual([]);
  });

  it("should count no breaks while the x source of x1 fails", () => {
    const p = mount();
    const failed = vi.spyOn(line.Line.prototype, "xBounds").mockImplementation(() => {
      throw new Error("x source failed");
    });
    teardowns.push(() => failed.mockRestore());
    p.setPlot();
    p.render();
    expect(p.plot.state.breaks).toEqual({ open: 0, closed: 0 });
  });

  it.each([[["x1", "x2"]], [["x2", "x1"]]])(
    "should lay out every x axis other than x1 in true time, in the order %j",
    (keys) => {
      const { x1, x2 } = mount(keys).plot.getXBounds({ lower: 0.25, upper: 0.25 });
      expect(x1.lower).toBeLessThan(MINUTE);
      expect(x2.lower).toBeCloseTo((DAY + MINUTE) / 4, -6);
    },
  );
});

describe("LinePlot break hits", () => {
  const synnax = createTestClient();
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    vi.restoreAllMocks();
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });
  const X1 = `${lineplot.XAxis.TYPE}-x1`;
  const STRIP = `${range.Provider.TYPE}-ranges`;

  // mount mounts x1 with a label and two minutes a day apart from start, and draws it.
  // The range strip draws every range in its window, so start is a random day in years
  // that the ranges of other specs never reach. The specs of the strip use 1975 on, and
  // the ranges of the other specs on the Core sit within seconds of 1970 or near now.
  const mount = (core = false): { p: GLPlot; start: TimeStamp } => {
    const start = new TimeStamp([1971, 1, 1]).add(
      TimeSpan.days(Math.floor(Math.random() * 1400)),
    );
    const p = mountGLPlot(teardowns, core);
    p.setAxes("x1", { type: "time", autoBoundPadding: 0, label: "Time" });
    [0, DAY].forEach((offset, i) => {
      const lower = Number(start.valueOf()) + offset;
      p.setLine(["x1", "y1", `l${i}`], [lower, lower + MINUTE], [0, 1]);
    });
    p.render();
    return { p, start };
  };

  // gapOf returns the lower bound of the gap of x1.
  const gapOf = (p: GLPlot): number => {
    const change = p.plot.getBreakChange({
      action: { variant: "all", open: true },
      viewport: box.DECIMAL,
      held: [],
      selection: box.ZERO,
    });
    const lower = change?.openBreaks[0];
    if (lower == null) throw new Error("x1 has no gap");
    return lower;
  };

  // seamX returns the x on the canvas of the closed break of x1.
  const seamX = (p: GLPlot): number => {
    const r = p.region();
    const [seam] = p.plot.getSeams();
    return box.left(r) + seam * box.width(r);
  };

  // ticksY returns the y on the canvas of the middle of the ticks of x1, and of its
  // label.
  const ticksY = (p: GLPlot): { ticks: number; label: number } => {
    const { tracks, container } = p.plot.state;
    const { ticks, size } = tracks[X1];
    const { y } = grid.position(X1, tracks, container);
    expect(size).toBeGreaterThan(ticks);
    return { ticks: y + ticks / 2, label: y + (ticks + size) / 2 };
  };

  // pickedBreak returns the lower bound of the gap of the break that a press at
  // position picks from the last frame, or null.
  const pickedBreak = (p: GLPlot, position: xy.XY): number | null => {
    const picked = p.plot.pick(position);
    return picked?.variant === "break" ? picked.lower : null;
  };

  it("should pick the closed break whose band is under the press", () => {
    const { p } = mount();
    const { y } = box.center(p.region());
    expect(pickedBreak(p, { x: seamX(p), y })).toBe(gapOf(p));
    expect(p.plot.pick({ x: seamX(p) + 20, y })).toBeNull();
  });

  it("should pick at the press, wherever the pointer last moved", () => {
    const { p } = mount();
    const { y } = box.center(p.region());
    p.point({ x: seamX(p) + 20, y });
    p.render();
    expect(pickedBreak(p, { x: seamX(p), y })).toBe(gapOf(p));
    p.point({ x: seamX(p), y });
    p.render();
    expect(p.plot.pick({ x: seamX(p) + 20, y })).toBeNull();
  });

  it("should pick nothing before the plot draws", () => {
    const p = mountGLPlot(teardowns);
    expect(p.plot.pick(box.center(p.region()))).toBeNull();
  });

  it("should pick the break of a mark on the ticks, open or closed", () => {
    const { p } = mount();
    const gap = gapOf(p);
    const y = ticksY(p);
    expect(pickedBreak(p, { x: seamX(p), y: y.ticks })).toBe(gap);
    expect(p.plot.pick({ x: seamX(p), y: y.label })).toBeNull();
    p.setPlot({ openBreaks: [gap] });
    p.render();
    const props = { ...p.plot.state, viewport: box.DECIMAL };
    const coordinates = p.xAxis("x1").coordinates({ ...props, openBreaks: [gap] });
    const r = p.region();
    const x = box.left(r) + coordinates.mark(coordinates.gaps[0]) * box.width(r);
    expect(pickedBreak(p, { x, y: ticksY(p).ticks })).toBe(gap);
    // The band of an open break is gone, so the plot picks only closed breaks.
    expect(p.plot.pick({ x, y: box.center(r).y })).toBeNull();
  });

  it("should pick no break while the breaks are hidden", () => {
    const { p } = mount();
    const x = seamX(p);
    const y = ticksY(p);
    p.setPlot({ breaksHidden: true });
    p.render();
    expect(p.plot.pick({ x, y: box.center(p.region()).y })).toBeNull();
    expect(p.plot.pick({ x, y: y.ticks })).toBeNull();
  });

  it("should give the hit to the band of a break over a range bar that crosses it", async () => {
    const { p, start } = mount(true);
    const [created] = await synnax.ranges.create([
      {
        name: `across-${id.create()}`,
        timeRange: new TimeRange(
          start.add(TimeSpan.seconds(30)),
          start.add(TimeSpan.DAY).add(TimeSpan.seconds(30)),
        ),
        color: { type: "fixed", value: "#7C3AED" },
      },
    ]);
    teardowns.push(() => void synnax.ranges.delete([created.key]));
    const strip = [...p.path, "x1", "ranges"];
    p.set(["x1", "ranges"], range.Provider.TYPE, { hovered: null, count: 0 });
    // The first draw of the strip waits for the fetch of a new client.
    await expect
      .poll(
        () => {
          p.render();
          return p.plot.state.tracks[STRIP]?.size ?? 0;
        },
        { timeout: 10_000 },
      )
      .toBeGreaterThan(0);
    // The plot box moves down for the strip in the frame after.
    p.render();
    const afterDraw = vi.spyOn(range.Provider.prototype, "afterDraw");
    const y = box.top(p.region()) - p.plot.state.tracks[STRIP].size / 2;
    const onBar = { x: seamX(p) - 40, y };
    p.point(onBar, strip);
    p.render();
    expect(afterDraw.mock.lastCall?.[1]).not.toBeNull();
    const bar = p.plot.pick(onBar);
    expect(bar?.variant === "range" && bar.range.key).toBe(created.key);
    const onBand = { x: seamX(p), y };
    p.point(onBand, strip);
    p.render();
    expect(afterDraw.mock.lastCall?.[1]).toBeNull();
    expect(pickedBreak(p, onBand)).toBe(gapOf(p));
  });
});

describe("LinePlot trace spans", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  // mount mounts two lines of one group on x1, with samples from 0 to 10 and 20 to 30.
  const mount = (type: "time" | "relative"): lineplot.XAxis => {
    const p = mountGLPlot(teardowns);
    p.setAxes("x1", { type, autoBoundPadding: 0 });
    [0, 20].forEach((start, i) =>
      p.setLine(["x1", "y1", `l${i}`], [start, start + 10], [i, i + 1], { group: "g" }),
    );
    p.render();
    return p.xAxis("x1");
  };

  const PROPS = {
    tracks: {},
    plot: box.construct(0, 0, 1000, 500),
    container: box.construct(0, 0, 1000, 500),
    viewport: box.DECIMAL,
    resets: 0,
    open: null,
    yFrame: 0,
    hold: false,
    breaksHidden: true,
    openBreaks: [],
  };

  it("should give each line of a group its own half of a time axis", () => {
    const layout = mount("time").coordinates(PROPS);
    expect(layout.span("l0")).toEqual({ lower: -Infinity, upper: 15 });
    expect(layout.span("l1")).toEqual({ lower: 15, upper: Infinity });
  });

  it("should find a value only in the line that owns the time", () => {
    const found = mount("time")
      .layout({ ...PROPS, region: PROPS.plot, canvases: [], pointer: null })
      .yAxes.flatMap(({ element, layout }) => element.findByXValue(layout, 25))
      .filter((r) => Number.isFinite(r.value.y));
    expect(found.map((r) => r.key)).toEqual(["l1"]);
  });

  it("should give each line its window with a margin on a relative axis", () => {
    const layout = mount("relative").coordinates(PROPS);
    const second = Number(TimeSpan.SECOND.valueOf());
    expect(layout.span("l0")).toEqual({ lower: -second, upper: 10 + second });
    expect(layout.span("l1")).toEqual({ lower: 20 - second, upper: 30 + second });
  });
});

describe("LinePlot against a Core", () => {
  const synnax = createTestClient();
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  const RATE = 1000;
  const DURATION = TimeSpan.minutes(10);

  // Writes a 1 kHz sine over DURATION and returns the range it covers.
  const writeData = async () => {
    const data = await newStoredChannel(synnax, DataType.FLOAT32);
    const start = TimeStamp.seconds(2_000_000);
    const count = Number(DURATION.seconds) * RATE;
    const step = TimeSpan.milliseconds(1).valueOf();
    const times = new BigInt64Array(count);
    const values = new Float32Array(count);
    for (let i = 0; i < count; i++) {
      times[i] = start.valueOf() + BigInt(i) * step;
      values[i] = Math.sin(i / 100);
    }
    await synnax.write(start, { time: times, [data.key]: values });
    return { data, home: new TimeRange(start, start.add(DURATION)) };
  };

  // mount mounts a plot of one line that reads the test Core, or core when given.
  const mount = (
    props: telem.ChannelDataProps,
    core?: SyntheticCore,
    open: lineplot.HeldView | null = null,
  ) => {
    const stack = buildStack({
      registry: {
        ...(core == null && { [telem.PROVIDER_TYPE]: telem.Provider }),
        [lineTest.Host.TYPE]: lineTest.Host,
        [lineplot.LinePlot.TYPE]: lineplot.LinePlot,
        [lineplot.XAxis.TYPE]: lineplot.XAxis,
        [lineplot.YAxis.TYPE]: lineplot.YAxis,
        [line.Line.TYPE]: line.Line,
        [measure.Measure.TYPE]: measure.Measure,
      },
      synnax: { props: core == null ? testClientParams() : null },
      telem: { factories: core && [telemTest.createRemoteFactory(core)] },
      render: true,
    });
    const gl = [...stack.basePath, "gl"];
    stack.driver.update(gl, lineTest.Host.TYPE, {});
    const base = [...gl, "plot"];
    const setViewport = (viewport: box.Box): void =>
      stack.driver.update(base, lineplot.LinePlot.TYPE, {
        container: box.construct(0, 0, 1000, 500),
        viewport,
        open,
      });
    setViewport(box.DECIMAL);
    stack.driver.update([...base, "x1"], lineplot.XAxis.TYPE, {
      location: "bottom",
      type: "time",
    });
    stack.driver.update([...base, "x1", "y1"], lineplot.YAxis.TYPE, {
      location: "left",
    });
    stack.driver.update([...base, "x1", "y1", "l1"], line.Line.TYPE, {
      x: telem.channelData({ ...props, time: true }),
      y: telem.channelData(props),
      color: "#ff0000",
    });
    // The measure gets the find that the plot gives its tools in each frame.
    stack.driver.update([...base, "measure"], measure.Measure.TYPE, {
      one: null,
      two: null,
    });
    const layouts = vi.spyOn(measure.Measure.prototype, "layout");
    teardowns.push(() => {
      layouts.mockRestore();
      stack.driver.delete([aetherTest.ROOT_KEY]);
    });
    const { recorder } = stack;
    if (recorder == null) throw new Error("the stack has no render recorder");
    const l1 = stack.driver.find<line.Line>([...base, "x1", "y1", "l1"]);
    const render = (): void => recorder.renderLast(lineplot.LinePlot.TYPE);
    // find draws a frame and returns the value of each line at the x value x.
    const find = (x: number): line.FindResult[] => {
      render();
      const ctx = layouts.mock.lastCall?.[0];
      if (ctx == null) throw new Error("the plot laid out no measure");
      return ctx.findByXValue(x);
    };
    return {
      plot: stack.driver.find<lineplot.LinePlot>(base),
      xBounds: () => l1.xBounds().bounds,
      setViewport,
      render,
      find,
    };
  };

  // The distance from each target to the first drawn sample at or after it.
  const gaps = (find: (x: number) => line.FindResult[], targets: number[]): number[] =>
    targets.map((t) => {
      const [found] = find(t);
      const x = found?.value.x ?? NaN;
      // Past the newest sample, the find can take that sample, which is before t.
      return Number.isNaN(x) || x < t ? Infinity : x - t;
    });

  it("should draw full detail tiles after a zoom", async () => {
    const { data, home } = await writeData();
    const { find, setViewport } = mount({
      channel: data.key,
      window: staticWindow(home),
    });
    const homeSpan = Number(home.span.valueOf());
    const lower = Number(home.start.valueOf()) + homeSpan / 2;
    const targets = [0.1, 0.3, 0.5, 0.7, 0.9].map(
      (f) => lower + f * Number(TimeSpan.seconds(2).valueOf()),
    );
    // Home tiles hold one point every half second or so.
    await expect
      .poll(() => Math.max(...gaps(find, targets)), { timeout: 10_000 })
      .toBeLessThan(Number(TimeSpan.seconds(2).valueOf()));
    expect(Math.max(...gaps(find, targets))).toBeGreaterThan(
      Number(TimeSpan.milliseconds(50).valueOf()),
    );
    const zoom = Number(TimeSpan.seconds(2).valueOf()) / homeSpan;
    setViewport(box.construct(0.5, 0, zoom, 1));
    await expect
      .poll(() => Math.max(...gaps(find, targets)), { timeout: 10_000 })
      .toBeLessThan(Number(TimeSpan.milliseconds(20).valueOf()));
  });

  it("should draw samples as a live writer commits them", async () => {
    const data = await newStoredChannel(synnax, DataType.FLOAT32);
    const { plot, render, xBounds, find } = mount({
      channel: data.key,
      window: dynamicWindow(TimeSpan.seconds(10)),
    });
    // The render loop draws a plot at mount, which subscribes its lines to their
    // channels. A write before the subscription streams reaches the plot only through
    // a history read, which reduces the samples to the point budget.
    await expect
      .poll(
        () => {
          render();
          return plot.state.loading;
        },
        { timeout: 10_000 },
      )
      .toBe(false);
    const writer = await synnax.openWriter({
      start: TimeStamp.now(),
      channels: [data.key],
    });
    const step = TimeSpan.milliseconds(1).valueOf();
    let last = TimeStamp.now();
    try {
      for (let chunk = 0; chunk < 10; chunk++) {
        const start = TimeStamp.now();
        const times = new BigInt64Array(100);
        const values = new Float32Array(100);
        for (let i = 0; i < 100; i++) {
          times[i] = start.valueOf() + BigInt(i) * step;
          values[i] = Math.sin(i / 10);
        }
        await writer.write({ time: times, [data.key]: values });
        last = new TimeStamp(times[99]);
        await sleep.sleep(TimeSpan.milliseconds(100));
      }
      // The plot reduces samples to its point budget, so its line can end a sample or
      // so before the newest one.
      const tolerance = Number(TimeSpan.milliseconds(10).valueOf());
      const edge = Number(last.valueOf()) - tolerance;
      await expect
        .poll(() => gaps(find, [edge])[0], { timeout: 10_000 })
        .toBeLessThan(tolerance);
      // The live window ends at the exclusive end of the newest sample.
      expect(xBounds().upper).toBe(Number(last.valueOf() + 1n));
    } finally {
      await writer.close();
    }
  });

  it("should keep the samples of a zoom that the live window leaves", async () => {
    // The clock of this Core moves only with its samples. On a real clock, the samples
    // of a slow writer can trail the live window, which then stops.
    const now = TimeStamp.seconds(2_000_000);
    const start = now.sub(TimeSpan.seconds(10));
    const core = new SyntheticCore({ rate: RATE, start, now });
    const span = TimeSpan.milliseconds(500);
    const props = { channel: core.data[0].key, window: dynamicWindow(span) };
    const { plot, render, xBounds, find, setViewport } = mount(props, core);
    // Draws until the live window ends at the newest sample and every read landed.
    const settle = async (): Promise<void> => {
      const newest = core.now().sub(TimeSpan.milliseconds(1));
      await expect
        .poll(
          () => {
            render();
            return { loading: plot.state.loading, upper: xBounds().upper };
          },
          { interval: 1 },
        )
        .toEqual({ loading: false, upper: Number(newest.valueOf() + 1n) });
    };
    await settle();
    const zoom = { lower: 0.2, upper: 0.6 };
    const before = plot.getXBounds(zoom).x1;
    setViewport(box.construct(0.2, 0, 0.4, 1));
    await settle();
    for (let i = 0; i < 25; i++) {
      core.advance(TimeSpan.milliseconds(100));
      await settle();
    }
    expect(xBounds().lower).toBeGreaterThan(before.upper);
    const targets = [0.1, 0.4, 0.6, 0.9].map(
      (f) => before.lower + f * (before.upper - before.lower),
    );
    await expect
      .poll(() => Math.max(...gaps(find, targets)))
      .toBeLessThan(Number(TimeSpan.milliseconds(20).valueOf()));
    // The box of the zoom still holds the same times.
    expect(plot.getXBounds(zoom).x1).toEqual(before);
    // A new mount opens on the same times and loads their samples.
    const held = lineplot.heldOf(plot.getPersistedView(box.construct(0.2, 0, 0.4, 1)));
    expect(held).not.toBeNull();
    const reopened = mount(props, core, held);
    await expect
      .poll(() => Math.max(...gaps(reopened.find, targets)))
      .toBeLessThan(Number(TimeSpan.milliseconds(20).valueOf()));
    const shown = reopened.plot.getXBounds(bounds.DECIMAL).x1;
    expect(reopened.xBounds().lower).toBeGreaterThan(shown.upper);
    expect(shown.lower).toBeCloseTo(before.lower, -4);
    expect(shown.upper).toBeCloseTo(before.upper, -4);
  });
});

describe("LinePlot with raised lines", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  it("should draw a raised line over the lines of every y axis", () => {
    const RAISED = "#00ff00";
    const p = mountGLPlot(teardowns);
    p.setAxes("x1");
    p.set(["x1", "y2"], lineplot.YAxis.TYPE, { location: "right" });
    p.setLine(["x1", "y1", "raised"], [0, 10], [1, 2], { color: RAISED, raised: true });
    p.setLine(["x1", "y2", "plain"], [0, 10], [3, 4]);
    p.render();
    const colors = p.glCalls
      .filter((c) => c.op === "uniform4fv")
      .map((c) => [...(c.args[1] as Iterable<number>)]);
    expect(colors.length).toBeGreaterThan(1);
    expect(colors.at(-1)).toEqual(color.rgba1(color.construct(RAISED)));
  });

  it("should draw a raised line over the lines of every x axis", () => {
    const RAISED = "#00ff00";
    const p = mountGLPlot(teardowns);
    p.setAxes("x1");
    p.setAxes("x2");
    p.setLine(["x1", "y1", "raised"], [0, 10], [1, 2], { color: RAISED, raised: true });
    p.setLine(["x2", "y1", "plain"], [0, 10], [3, 4]);
    p.render();
    const colors = p.glCalls
      .filter((c) => c.op === "uniform4fv")
      .map((c) => [...(c.args[1] as Iterable<number>)]);
    expect(colors.length).toBeGreaterThan(1);
    expect(colors.at(-1)).toEqual(color.rgba1(color.construct(RAISED)));
  });
});

// Draws is a spy on the draw method of an element class. A draw MAY leave out its
// context, but the frame always passes it.
interface Draws {
  mock: {
    calls: ReadonlyArray<readonly unknown[]>;
    invocationCallOrder: readonly number[];
  };
}

// drawOrder returns the name of each element and the key of each pass that draws
// spied on, in the order of the draws.
const drawOrder = (draws: Record<string, Draws>): string[] =>
  Object.entries(draws)
    .flatMap(([name, { mock }]) =>
      mock.calls.map((args, i) => ({
        order: mock.invocationCallOrder[i],
        draw: `${name} ${(args[1] as render.DrawContext<unknown>).pass.key}`,
      })),
    )
    .sort((a, b) => a.order - b.order)
    .map(({ draw }) => draw);

describe("LinePlot tracks", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    vi.restoreAllMocks();
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });
  const X1 = `${lineplot.XAxis.TYPE}-x1`;
  const Y1 = `${lineplot.YAxis.TYPE}-y1`;
  const STRIP = `${range.Provider.TYPE}-ranges`;

  // mount mounts a plot with one line on x1 whose y values reach top, and draws it.
  const mount = (top = 1, core = false): GLPlot => {
    const p = mountGLPlot(teardowns, core);
    p.setAxes("x1", { label: "Time" });
    p.setLine(["x1", "y1", "l"], [0, 1], [0, top]);
    p.render();
    return p;
  };

  it("should give each axis a track of its ticks and its label", () => {
    const { tracks } = mount().plot.state;
    expect(Object.keys(tracks).sort()).toEqual([X1, Y1].sort());
    expect(tracks[X1]).toMatchObject({
      loc: "bottom",
      order: lineplot.frame.AXIS_ORDER,
      label: canvasTest.TEXT_HEIGHT * 1.3 + 12,
    });
    expect(tracks[Y1]).toMatchObject({ loc: "left", label: 0 });
    Object.values(tracks).forEach(({ size, ticks, label }) => {
      expect(ticks).toBeGreaterThan(0);
      expect(size).toBe(ticks + label);
    });
  });

  it("should move the plot box in the frame that widens the y track", () => {
    const p = mount();
    const narrow = p.region();
    p.setLine(["x1", "y1", "l"], [0, 1], [0, 1_000_000]);
    p.render();
    const wide = p.region();
    expect(box.left(wide)).toBeGreaterThan(box.left(narrow));
    expect(p.glRegion()).toEqual(wide);
  });

  it("should give each range strip a track of its height, and none while it hides", () => {
    const p = mount(1, true);
    vi.spyOn(range.Provider.prototype, "layout").mockImplementation((props) => ({
      props,
      now: TimeStamp.now(),
      bars: [],
      lanes: 1,
      height: 28,
      count: 0,
      pieces: [],
      delay: undefined,
      held: null,
    }));
    // setStrip sets the strip, draws the tool frame that it asks for, and then the
    // frame that the tool frame asks for.
    const setStrip = (visible: boolean): void => {
      p.set(["x1", "ranges"], range.Provider.TYPE, {
        hovered: null,
        count: 0,
        visible,
      });
      p.render();
      p.render();
    };
    setStrip(true);
    expect(p.plot.state.tracks[STRIP]).toMatchObject({
      loc: "top",
      order: lineplot.frame.STRIP_ORDER,
      size: 28,
    });
    setStrip(false);
    expect(p.plot.state.tracks[STRIP].size).toBe(0);
  });

  it("should ask for one more frame when the plot box it moves to moves the tracks again", () => {
    const p = mount(1, true);
    const strip = vi.spyOn(range.Provider.prototype, "layout");
    const stripOf = (height: number) => (props: range.LayoutContext) => ({
      props,
      now: TimeStamp.now(),
      bars: [],
      lanes: height > 0 ? 1 : 0,
      height,
      count: 0,
      pieces: [],
      delay: undefined,
      held: null,
    });
    strip.mockImplementation(stripOf(0));
    p.set(["x1", "ranges"], range.Provider.TYPE, {
      hovered: null,
      count: 0,
      visible: true,
    });
    p.render();
    p.render();
    // Fourteen ticks fit beside a strip of 28 pixels, so they step by 1. Fifteen fit
    // once the strip goes, so they step by 0.5, and the labels widen by two characters.
    const tickSpacing = Math.floor(box.height(p.region()) / 15);
    strip.mockImplementation(stripOf(28));
    p.plot.requestRender("layout");
    p.render();
    p.render();
    p.set(["x1", "y1"], lineplot.YAxis.TYPE, {
      location: "left",
      bounds: { lower: 100, upper: 110 },
      manualBounds: { lower: true, upper: true },
      tickSpacing,
    });
    p.render();
    p.render();
    const narrow = p.plot.state.tracks[Y1].ticks;
    expect(p.plot.state.tracks[STRIP].size).toBe(28);
    strip.mockImplementation(stripOf(0));
    p.plot.requestRender("tool");
    p.render();
    expect(p.asked()).toEqual(["layout"]);
    p.render();
    expect(p.asked()).toEqual(["layout"]);
    expect(p.plot.state.tracks[Y1].ticks).toBe(narrow);
    p.render();
    expect(p.asked()).toEqual([]);
    expect(p.plot.state.tracks[Y1].ticks).toBe(narrow + 2 * canvasTest.GLYPH_WIDTH);
    expect(p.plot.state.tracks[STRIP].size).toBe(0);
  });

  it("should keep the tracks in a frame that draws only tools", () => {
    const p = mount();
    const { tracks } = p.plot.state;
    p.setLine(["x1", "y1", "l"], [0, 1], [0, 1_000_000]);
    p.plot.requestRender("tool");
    p.render();
    expect(p.plot.state.tracks).toBe(tracks);
    p.plot.requestRender("layout");
    p.render();
    expect(p.plot.state.tracks[Y1].size).toBeGreaterThan(tracks[Y1].size);
  });

  it("should not set the tracks again in a frame that keeps them", () => {
    const p = mount();
    const { tracks } = p.plot.state;
    p.plot.requestRender("layout");
    p.render();
    expect(p.plot.state.tracks).toBe(tracks);
  });
});

describe("LinePlot frames", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    vi.restoreAllMocks();
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  // mount mounts a plot with one line on x1, draws it, and adds a tooltip.
  const mount = (core = false): GLPlot => {
    const p = mountGLPlot(teardowns, core);
    p.setAxes("x1");
    p.setLine(["x1", "y1", "l"], [0, 10], [1, 2]);
    p.render();
    p.set(["tooltip"], tooltip.Tooltip.TYPE, {});
    return p;
  };

  it("should draw its passes from the axes up to the measures", () => {
    const p = mount(true);
    p.set(["x1", "y1", "rule"], rule.Rule.TYPE, { color: "#ff0000", position: 1 });
    p.set(["x1", "ranges"], range.Provider.TYPE, { hovered: null, count: 0 });
    p.set(["measure"], measure.Measure.TYPE, { one: null, two: null });
    const draws = {
      "x axis": vi.spyOn(lineplot.XAxis.prototype, "draw"),
      "y axis": vi.spyOn(lineplot.YAxis.prototype, "draw"),
      line: vi.spyOn(line.Line.prototype, "draw"),
      rule: vi.spyOn(rule.Rule.prototype, "draw"),
      range: vi.spyOn(range.Provider.prototype, "draw"),
      tooltip: vi.spyOn(tooltip.Tooltip.prototype, "draw"),
      measure: vi.spyOn(measure.Measure.prototype, "draw"),
    };
    // A change to the plot draws every canvas.
    p.setPlot();
    p.render();
    expect(drawOrder(draws)).toEqual([
      "x axis axes",
      "y axis axes",
      "line lines",
      "rule rules",
      "range strips",
      "x axis breaks",
      "range rangeTooltip",
      "tooltip tooltipMarks",
      "measure measureMarks",
      "tooltip tooltipCards",
      "measure measureCards",
    ]);
  });

  it("should draw and lay out only for the upper canvas in a tool frame", () => {
    const p = mount();
    const laidOut = vi.spyOn(line.Line.prototype, "layout");
    p.glCalls.length = 0;
    p.lower2d.calls.length = 0;
    p.point({ x: 500, y: 250 });
    p.render();
    expect(p.texts()).not.toEqual([]);
    expect(p.glCalls).toEqual([]);
    expect(p.lower2d.calls).toEqual([]);
    expect(laidOut).not.toHaveBeenCalled();
  });

  it("should give its tools no pointer while it is over another component", () => {
    const p = mount();
    p.point({ x: 500, y: 250 });
    p.render();
    expect(p.texts()).not.toEqual([]);
    p.point({ x: 500, y: 250 }, ["other"]);
    p.render();
    expect(p.texts()).toEqual([]);
  });

  it("should give the range strip the hit while the pointer is over the strip", () => {
    const p = mount(true);
    p.set(["x1", "ranges"], range.Provider.TYPE, { hovered: null, count: 0 });
    const hit = vi.spyOn(range.Provider.prototype, "hit");
    const laidOut = vi.spyOn(tooltip.Tooltip.prototype, "layout");
    const position = { x: 500, y: 5 };
    p.point(position, [...p.path, "x1", "ranges"]);
    p.render();
    expect(hit).toHaveBeenCalledWith(expect.anything(), position, range.STRIPS);
    expect(laidOut.mock.lastCall?.[0].pointer).toBeNull();
  });

  it("should draw the ticks of an axis whose bounds fail, then report the error", () => {
    const p = mount();
    vi.spyOn(line.Line.prototype, "xBounds").mockImplementation(() => {
      throw new Error("x source failed");
    });
    p.setPlot();
    p.render();
    expect(p.lower2d.calls.some((c) => c.op === "fillText")).toBe(true);
    expect(p.statuses()).toContain("Failed to render line plot");
  });
});
