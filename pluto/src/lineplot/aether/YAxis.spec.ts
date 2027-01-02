// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  bounds,
  box,
  color,
  DataType,
  MultiSeries,
  Series,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { afterEach, describe, expect, it, vi } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { lineplot } from "@/lineplot/aether";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { buildStack } from "@/testutil/internal";
import { theming } from "@/theming/aether";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const seriesValue = (data: number[]): [bounds.Bounds, MultiSeries] => {
  const s = new Series({
    data: new Float32Array(data),
    dataType: DataType.FLOAT32,
    timeRange: new TimeRange(0, 100),
  });
  return [s.bounds, new MultiSeries([s])];
};

const specOf = (
  source: telemTest.TestSource<[bounds.Bounds, MultiSeries]>,
): telem.SeriesSourceSpec => ({
  type: telemTest.TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "series",
});

const sourceSpec = (data: number[]): telem.SeriesSourceSpec =>
  specOf(telemTest.source(seriesValue(data)));

interface MountProps {
  lines?: Record<string, Record<string, unknown>>;
  hidden?: string[];
  axis?: Record<string, unknown>;
  xAxis?: Record<string, unknown>;
}

interface Mount {
  xAxis: lineplot.XAxis;
  axis: lineplot.YAxis;
  setVisible: (line: string, visible: boolean) => void;
  setXAxis: (state: Record<string, unknown>) => void;
  /** Sets a new theme with the same fonts, as the provider does once they load. */
  loadFonts: () => void;
  text: canvasTest.Recorder["text"];
  calls: canvasTest.RecordingGL["calls"];
  lower2d: canvasTest.Recorder["lower2d"];
  upper2d: canvasTest.Recorder["upper2d"];
  stats: canvasTest.Recorder["stats"];
}

// across returns a layout of one segment over b, so a y axis bounds its lines inside b.
const across = (b: bounds.Bounds): lineplot.Coordinates =>
  new lineplot.Coordinates([b], box.DECIMAL);

// The passes of an x axis and its children, in the order that the plot draws them.
const PASSES = [lineplot.AXES, line.LINES, line.RAISED_LINES, lineplot.BREAKS];

type FrameProps = Partial<Pick<lineplot.AxisLayoutContext, "hold" | "breaksHidden">>;

// xCtx returns the context of a frame of an x axis on canvases.
const xCtx = (
  canvases: render.CanvasVariant[],
  { hold = false, breaksHidden = false }: FrameProps = {},
): lineplot.AxisLayoutContext => {
  const region = box.construct(0, 0, 800, 600);
  return {
    tracks: {},
    plot: region,
    viewport: box.DECIMAL,
    container: region,
    hold,
    resets: 0,
    open: null,
    yFrame: 0,
    breaksHidden,
    openBreaks: [],
    region,
    canvases,
    pointer: null,
  };
};

// frame draws one frame of the x axis of m and its children on canvases, as the plot
// does.
const frame = (
  m: Mount,
  canvases: render.CanvasVariant[],
  props: FrameProps = {},
): lineplot.XAxisLayout => {
  const x = m.xAxis;
  const layout = x.layout(xCtx(canvases, props));
  const entries = [render.entry(x, layout), ...layout.children];
  expect(render.drawPasses(PASSES, entries, canvases, m)).toEqual([]);
  entries.forEach((e) => e.afterDraw());
  return layout;
};

describe("YAxis", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    vi.useRealTimers();
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  const mount = ({
    lines = {
      nominal: { x: sourceSpec([0, 5, 10]), y: sourceSpec([1, 2, 3]) },
      railed: { x: sourceSpec([0, 50]), y: sourceSpec([100, 1]) },
    },
    hidden = [],
    axis = {},
    xAxis = {},
  }: MountProps = {}): Mount => {
    const recorder = canvasTest.record();
    const { gl, calls } = canvasTest.createGL();
    (recorder as { gl: unknown }).gl = gl;
    const stack = buildStack({
      registry: {
        [lineTest.Host.TYPE]: lineTest.Host,
        [lineplot.XAxis.TYPE]: lineplot.XAxis,
        [lineplot.YAxis.TYPE]: lineplot.YAxis,
        [line.Line.TYPE]: line.Line,
      },
      render: recorder,
    });
    const xPath = [...stack.basePath, "host", "x1"];
    const path = [...xPath, "y1"];
    stack.driver.update(xPath.slice(0, -1), lineTest.Host.TYPE, {});
    const setXAxis = (state: Record<string, unknown>): void =>
      stack.driver.update(xPath, lineplot.XAxis.TYPE, {
        location: "bottom",
        autoBoundPadding: 0,
        ...xAxis,
        ...state,
      });
    setXAxis({});
    stack.driver.update(path, lineplot.YAxis.TYPE, {
      location: "left",
      autoBoundPadding: 0,
      ...axis,
    });
    const setVisible = (key: string, visible: boolean): void =>
      stack.driver.update([...path, key], line.Line.TYPE, {
        color: color.construct("#ff0000"),
        ...lines[key],
        visible,
      });
    Object.keys(lines).forEach((key) => setVisible(key, !hidden.includes(key)));
    teardowns.push(() => stack.driver.delete([aetherTest.ROOT_KEY]));
    return {
      xAxis: stack.driver.find<lineplot.XAxis>(xPath),
      axis: stack.driver.find<lineplot.YAxis>(path),
      setVisible,
      setXAxis,
      loadFonts: () => {
        const provider = stack.providers.theming!;
        provider._updateState({
          path: [provider.key],
          type: theming.Provider.TYPE,
          state: {
            ...provider.state,
            theme: { ...provider.state.theme, key: "loaded" },
          },
          create: () => {
            throw new Error("should not create");
          },
        });
      },
      text: recorder.text,
      calls,
      lower2d: recorder.lower2d,
      upper2d: recorder.upper2d,
      stats: recorder.stats,
    };
  };

  describe("layout", () => {
    const REGION = box.construct(0, 0, 800, 600);
    const ctx = (canvases: render.CanvasVariant[]): lineplot.YAxisLayoutContext => ({
      tracks: {},
      plot: REGION,
      viewport: box.DECIMAL,
      container: REGION,
      hold: false,
      resets: 0,
      open: null,
      yFrame: 0,
      breaksHidden: false,
      openBreaks: [],
      region: REGION,
      canvases,
      pointer: null,
      coordinates: across({ lower: 0, upper: 50 }),
      held: false,
      wasHeld: false,
    });

    it("should lay out ticks only in a frame of the lower canvas", () => {
      const m = mount();
      expect(m.axis.layout(ctx(["lower2d"])).axis?.ticks).not.toHaveLength(0);
      expect(m.axis.layout(ctx(["gl"])).axis).toBeNull();
    });

    it("should lay out its lines only in a frame of the GL canvas", () => {
      const m = mount();
      expect(m.axis.layout(ctx(["gl"])).children).toHaveLength(2);
      expect(m.axis.layout(ctx(["upper2d"])).children).toHaveLength(0);
    });

    it("should size its track from the ticks it lays out and its label", () => {
      const m = mount({ axis: { label: "Pressure" } });
      const sizes = m.axis.sizes(m.axis.layout(ctx(["lower2d"])).axis);
      expect(sizes).toEqual({
        key: `${lineplot.YAxis.TYPE}-y1`,
        loc: "left",
        ticks: expect.any(Number),
        label: canvasTest.TEXT_HEIGHT + 9,
      });
      expect(sizes?.ticks).toBeGreaterThan(0);
      expect(m.axis.sizes(m.axis.layout(ctx(["gl"])).axis)).toBeNull();
    });

    it("should measure its label again once the fonts load", () => {
      const m = mount({ axis: { label: "Pressure" } });
      const lower = () => m.axis.sizes(m.axis.layout(ctx(["lower2d"])).axis);
      expect(lower()?.label).toEqual(canvasTest.TEXT_HEIGHT + 9);
      vi.spyOn(m.text, "dimensions").mockReturnValue({ width: 60, height: 20 });
      expect(lower()?.label).toEqual(canvasTest.TEXT_HEIGHT + 9);
      m.loadFonts();
      expect(lower()?.label).toEqual(29);
    });

    it("should measure its label at the size and weight that the label draws in", () => {
      const m = mount({
        axis: { label: "Pressure", labelLook: { size: 27, weight: 600 } },
      });
      const dimensions = vi.spyOn(m.text, "dimensions");
      m.axis.sizes(m.axis.layout(ctx(["lower2d"])).axis);
      expect(dimensions).toHaveBeenCalledWith(
        "Pressure",
        expect.stringMatching(/^ ?600 27(\.0)?px /),
      );
    });

    it("should lay out each y axis on its x axis, and only the lines that draw", () => {
      const m = mount();
      const { coordinates: _, ...props } = ctx(["upper2d"]);
      const layout = m.xAxis.layout(props);
      expect(layout.yAxes.map(({ element }) => element)).toEqual([m.axis]);
      expect(layout.children).toHaveLength(1);
      expect(m.xAxis.layout({ ...props, canvases: ["gl"] }).children).toHaveLength(3);
    });
    describe("tick rounding", () => {
      const ramp = (y: number[]): MountProps["lines"] => ({
        ramp: { x: sourceSpec([0, 50]), y: sourceSpec(y) },
      });

      // ends returns the bounds of the axis in a frame of layout.
      const ends = (layout: lineplot.YAxisLayout): bounds.Bounds => {
        const toData = layout.scale.reverse();
        return { lower: toData.pos(0), upper: toData.pos(1) };
      };

      it("should round the padded bounds out to the ticks it draws", () => {
        const m = mount({ lines: ramp([3, 97]), axis: { autoBoundPadding: 0.1 } });
        const layout = m.axis.layout(ctx(["lower2d"]));
        expect(ends(layout).lower).toBeCloseTo(-20);
        expect(ends(layout).upper).toBeCloseTo(120);
        const ticks = layout.axis?.ticks ?? [];
        expect(ticks.map((t) => t.label)).toEqual(
          expect.arrayContaining(["-20", "120"]),
        );
        const positions = ticks.map((t) => t.position).sort((a, b) => a - b);
        expect(positions[0]).toBeCloseTo(0);
        expect(positions.at(-1)).toBeCloseTo(box.height(REGION));
      });

      it("should keep the bounds of a flat line on ticks", () => {
        const m = mount({ lines: ramp([5, 5]) });
        const layout = m.axis.layout(ctx(["lower2d"]));
        expect(ends(layout).lower).toBeCloseTo(4);
        expect(ends(layout).upper).toBeCloseTo(6);
      });

      it("should round the bounds of a flat line at a value between ticks", () => {
        const m = mount({ lines: ramp([0.5, 0.5]) });
        const layout = m.axis.layout(ctx(["lower2d"]));
        expect(ends(layout).lower).toBeCloseTo(-0.6);
        expect(ends(layout).upper).toBeCloseTo(1.6);
      });

      it("should keep the rounded bounds of a hold when the plot resizes", () => {
        const m = mount({ lines: ramp([3, 97]), axis: { autoBoundPadding: 0.1 } });
        const held = m.axis.layout(ctx(["lower2d"]));
        m.axis.afterDraw(held);
        const short = box.construct(0, 0, 800, 300);
        const layout = m.axis.layout({ ...ctx(["lower2d"]), hold: true, plot: short });
        expect(ends(layout).lower).toBeCloseTo(-20);
        expect(ends(layout).upper).toBeCloseTo(120);
      });

      it("should keep a manual bound and round only the automatic one", () => {
        const m = mount({
          lines: ramp([3, 97]),
          axis: { bounds: { lower: -3, upper: 500 }, manualBounds: { lower: true } },
        });
        const layout = m.axis.layout(ctx(["lower2d"]));
        expect(ends(layout).lower).toBeCloseTo(-3);
        expect(ends(layout).upper).toBeCloseTo(100);
      });

      it("should not round an axis with both bounds manual", () => {
        const m = mount({
          lines: ramp([3, 97]),
          axis: {
            bounds: { lower: -3.3, upper: 97.7 },
            manualBounds: { lower: true, upper: true },
          },
        });
        const layout = m.axis.layout(ctx(["lower2d"]));
        expect(ends(layout).lower).toBeCloseTo(-3.3);
        expect(ends(layout).upper).toBeCloseTo(97.7);
      });

      it("should not change the bounds it reports", () => {
        const m = mount({ lines: ramp([3, 97]), axis: { autoBoundPadding: 0.1 } });
        const b = m.axis.bounds(false, across(bounds.INFINITE));
        expect(b.lower).toBeCloseTo(-6.4);
        expect(b.upper).toBeCloseTo(106.4);
      });
    });
  });

  describe("frame", () => {
    it("should draw a raised line over the other lines", () => {
      const RAISED = color.construct("#00ff00");
      const m = mount({
        lines: {
          raised: {
            x: sourceSpec([0, 50]),
            y: sourceSpec([1, 2]),
            color: RAISED,
            raised: true,
          },
          plain: { x: sourceSpec([0, 50]), y: sourceSpec([3, 4]) },
        },
      });
      frame(m, ["gl"]);
      const colors = m.calls
        .filter((c) => c.op === "uniform4fv")
        .map((c) => [...(c.args[1] as Iterable<number>)]);
      expect(colors.length).toBeGreaterThan(1);
      expect(colors.at(-1)).toEqual(color.rgba1(RAISED));
      expect(colors[0]).not.toEqual(color.rgba1(RAISED));
    });

    it("should draw tick labels with tabular digits", () => {
      const m = mount();
      frame(m, ["lower2d"]);
      const fonts = m.lower2d.calls
        .filter((c) => c.op === "set:font")
        .map((c) => String(c.args[0]));
      expect(fonts).not.toHaveLength(0);
      for (const font of fonts) expect(font).toContain("Inter Tabular");
    });

    it("should lay out the error of an x source and still draw the x axis", () => {
      const m = mount();
      const failed = vi.spyOn(line.Line.prototype, "xBounds").mockImplementation(() => {
        throw new Error("x source failed");
      });
      teardowns.push(() => failed.mockRestore());
      expect(frame(m, ["lower2d"]).error?.message).toBe("x source failed");
      expect(m.lower2d.calls.length).toBeGreaterThan(0);
    });
  });

  describe("autoBoundPadding", () => {
    it("should default to 10% on a y axis and 1% on an x axis", () => {
      const m = mount({
        lines: { line: { x: sourceSpec([0, 100]), y: sourceSpec([0, 10]) } },
        axis: { autoBoundPadding: undefined },
        xAxis: { autoBoundPadding: undefined },
      });
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: -1,
        upper: 11,
      });
      expect(m.xAxis.bounds(false)).toEqual({ lower: -1, upper: 101 });
      expect(m.axis.state.autoBoundPadding).toBeUndefined();
    });
  });

  describe("bounds", () => {
    it("should cover every visible line", () => {
      const m = mount();
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: 1,
        upper: 100,
      });
    });

    it("should exclude a hidden line", () => {
      const m = mount();
      m.setVisible("railed", false);
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: 1,
        upper: 3,
      });
    });

    it("should bound each line over its own span", () => {
      const m = mount();
      const spans = new Map([["railed", { lower: 20, upper: 60 }]]);
      const layout = new lineplot.Coordinates(
        [{ lower: 0, upper: 100 }],
        box.DECIMAL,
        spans,
      );
      expect(m.axis.bounds(false, layout)).toEqual({ lower: 1, upper: 3 });
    });

    it("should give no bounds for a line whose span holds no time", () => {
      const m = mount();
      const spans = new Map([["railed", { lower: 30, upper: 30 }]]);
      const layout = new lineplot.Coordinates(
        [{ lower: 0, upper: 100 }],
        box.DECIMAL,
        spans,
      );
      expect(m.axis.bounds(false, layout)).toEqual({ lower: 1, upper: 3 });
    });

    it("should exclude a hidden line inside a finite x window", () => {
      const m = mount();
      const xWindow = { lower: 0, upper: 5 };
      expect(m.axis.bounds(false, across(xWindow))).toEqual({ lower: 1, upper: 100 });
      m.setVisible("railed", false);
      expect(m.axis.bounds(false, across(xWindow))).toEqual({ lower: 1, upper: 2 });
    });

    it("should exclude a hidden line when the x window clips out every sample", () => {
      const m = mount();
      const xWindow = { lower: 20, upper: 30 };
      expect(m.axis.bounds(false, across(xWindow))).toEqual({ lower: 1, upper: 100 });
      m.setVisible("railed", false);
      expect(m.axis.bounds(false, across(xWindow))).toEqual({ lower: 1, upper: 3 });
    });

    it("should use the x axis bounds of the visible lines as its window", () => {
      const m = mount();
      m.setVisible("railed", false);
      const xBounds = m.xAxis.bounds(false);
      expect(xBounds).toEqual({ lower: 0, upper: 10 });
      expect(m.axis.bounds(false, across(xBounds))).toEqual({ lower: 1, upper: 3 });
    });

    it("should include a line again when it is shown", () => {
      const m = mount();
      m.setVisible("railed", false);
      m.setVisible("railed", true);
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: 1,
        upper: 100,
      });
    });

    it("should fall back to decimal bounds when every line is hidden", () => {
      const m = mount();
      m.setVisible("nominal", false);
      m.setVisible("railed", false);
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual(bounds.DECIMAL);
    });

    it("should pad the data bounds by the auto bound padding", () => {
      const m = mount({
        lines: { line: { x: sourceSpec([0, 1]), y: sourceSpec([0, 10]) } },
        axis: { autoBoundPadding: 0.1 },
      });
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: -1,
        upper: 11,
      });
    });

    it("should expand equal data bounds by one", () => {
      const m = mount({
        lines: { line: { x: sourceSpec([0, 1]), y: sourceSpec([5, 5]) } },
      });
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: 4,
        upper: 6,
      });
    });

    it("should ignore a line without data", () => {
      const m = mount({
        lines: {
          empty: { x: sourceSpec([]), y: sourceSpec([]) },
          line: { x: sourceSpec([0, 1]), y: sourceSpec([0, 10]) },
        },
      });
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: 0,
        upper: 10,
      });
    });

    it("should fall back to an hour from now on an empty time axis", () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date("2030-01-02T03:04:05Z"));
      const m = mount({ axis: { type: "time" }, hidden: ["nominal", "railed"] });
      const now = TimeStamp.now();
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: Number(now.valueOf()),
        upper: Number(now.add(TimeSpan.HOUR).valueOf()),
      });
    });

    it("should move the empty time axis with the clock", () => {
      vi.useFakeTimers();
      vi.setSystemTime(new Date("2030-01-02T03:04:05Z"));
      const m = mount({ axis: { type: "time" }, hidden: ["nominal", "railed"] });
      const first = m.axis.bounds(false, across(bounds.INFINITE));
      vi.setSystemTime(new Date("2030-01-02T04:04:05Z"));
      const second = m.axis.bounds(false, across(bounds.INFINITE));
      expect(second.lower).toBeGreaterThan(first.lower);
      expect(second.lower).toBe(Number(TimeStamp.now().valueOf()));
    });

    it("should exclude a line that is hidden when it mounts", () => {
      const m = mount({ hidden: ["railed"] });
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: 1,
        upper: 3,
      });
    });

    it("should keep the held bounds when a line is hidden during a hold", () => {
      const m = mount();
      frame(m, ["lower2d"]);
      m.setVisible("railed", false);
      expect(m.axis.bounds(true, across(bounds.INFINITE))).toEqual({
        lower: 0,
        upper: 100,
      });
    });

    it("should keep the bounds of the frame that it drew, not of a query", () => {
      const m = mount();
      frame(m, ["lower2d"]);
      m.setVisible("railed", false);
      m.axis.bounds(false, across(bounds.INFINITE));
      expect(m.axis.bounds(true, across(bounds.INFINITE))).toEqual({
        lower: 0,
        upper: 100,
      });
    });

    it("should keep no bounds from a layout that the frame does not draw", () => {
      const m = mount();
      frame(m, ["lower2d"]);
      m.setVisible("railed", false);
      m.xAxis.layout(xCtx(["lower2d"]));
      expect(m.axis.bounds(true, across(bounds.INFINITE))).toEqual({
        lower: 0,
        upper: 100,
      });
    });

    it("should keep no bounds from a frame that draws only the tools", () => {
      const m = mount();
      frame(m, ["lower2d"]);
      m.setVisible("railed", false);
      frame(m, ["upper2d"]);
      expect(m.axis.bounds(true, across(bounds.INFINITE))).toEqual({
        lower: 0,
        upper: 100,
      });
    });

    it("should drop the held x bounds when the x axis changes tick type", () => {
      const m = mount({ xAxis: { type: "time" } });
      // With its breaks hidden, a time axis keeps the one segment that bounds reads.
      frame(m, ["lower2d"], { breaksHidden: true });
      m.setVisible("railed", false);
      m.setXAxis({ type: "relative" });
      expect(m.xAxis.bounds(true)).toEqual({ lower: 0, upper: 10 });
    });

    it("should exclude a hidden line when the hold ends", () => {
      const m = mount();
      frame(m, ["lower2d"]);
      m.setVisible("railed", false);
      m.axis.bounds(true, across(bounds.INFINITE));
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: 1,
        upper: 3,
      });
    });

    it("should hold bounds only once its lines load", () => {
      const y = telemTest.source(seriesValue([1, 2, 3]));
      y.status = telem.LOADING_STATUS;
      const m = mount({
        lines: { loading: { x: sourceSpec([0, 5, 10]), y: specOf(y) } },
      });
      frame(m, ["lower2d"], { hold: true });
      expect(m.axis.bounds(true, across(bounds.INFINITE))).toEqual({
        lower: 1,
        upper: 3,
      });
      y.status = telem.SUCCESS_STATUS;
      y.setValue(seriesValue([1, 200]));
      frame(m, ["lower2d"], { hold: true });
      expect(m.axis.bounds(true, across(bounds.INFINITE))).toEqual({
        lower: 0,
        upper: 200,
      });
      y.setValue(seriesValue([1, 2]));
      expect(m.axis.bounds(true, across(bounds.INFINITE))).toEqual({
        lower: 0,
        upper: 200,
      });
    });

    it("should change only the automatic bound of a partly manual axis", () => {
      const m = mount({
        axis: { bounds: { lower: -5, upper: 500 }, manualBounds: { lower: true } },
      });
      m.setVisible("railed", false);
      expect(m.axis.bounds(false, across(bounds.INFINITE))).toEqual({
        lower: -5,
        upper: 3,
      });
    });

    const MANUAL = { lower: 200, upper: 200 };
    const past = (axis: Record<string, unknown>) =>
      mount({ axis: { bounds: MANUAL, ...axis } }).axis.bounds(
        false,
        across(bounds.INFINITE),
      );

    it("should start at a manual lower bound above the data", () => {
      expect(past({ manualBounds: { lower: true } })).toEqual({
        lower: 200,
        upper: 299,
      });
    });

    it("should end at a manual upper bound below the data", () => {
      expect(
        past({ bounds: { lower: -50, upper: -50 }, manualBounds: { upper: true } }),
      ).toEqual({ lower: -149, upper: -50 });
    });

    it("should keep a span when a manual bound equals the far end of the data", () => {
      expect(
        past({ bounds: { lower: 100, upper: 100 }, manualBounds: { lower: true } }),
      ).toEqual({ lower: 100, upper: 199 });
    });
  });

  describe("xBounds", () => {
    it("should return the x bounds of every visible line", () => {
      const m = mount();
      expect(m.axis.traces().map((b) => b.bounds)).toEqual([
        { lower: 0, upper: 10 },
        { lower: 0, upper: 50 },
      ]);
    });

    it("should exclude a hidden line", () => {
      const m = mount();
      m.setVisible("railed", false);
      expect(m.axis.traces().map((b) => b.bounds)).toEqual([{ lower: 0, upper: 10 }]);
    });

    it("should return no bounds when every line is hidden", () => {
      const m = mount({ hidden: ["nominal", "railed"] });
      expect(m.axis.traces()).toEqual([]);
    });

    it("should report loading while a visible line's x source loads", () => {
      const x = telemTest.source(seriesValue([0, 5, 10]));
      x.status = telem.LOADING_STATUS;
      const m = mount({ lines: { loading: { x: specOf(x), y: sourceSpec([1, 2]) } } });
      expect(m.axis.traces()[0].loading).toBe(true);
    });
  });
});

describe("XAxis", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  type XSource = telemTest.TestSource<[bounds.Bounds, MultiSeries]>;

  // Mounts an x axis with a y axis per entry, each holding lines of the given x bounds.
  // A line given a source reads its x bounds from it.
  const mount = (
    yAxes: Record<
      string,
      Array<{ x: bounds.Bounds; edge?: telem.Edge; source?: XSource }>
    >,
    xState: Record<string, unknown> = {},
    recorder: canvasTest.Recorder = canvasTest.record(),
  ): lineplot.XAxis => {
    (recorder as { gl: unknown }).gl = canvasTest.createGL().gl;
    const stack = buildStack({
      registry: {
        [lineTest.Host.TYPE]: lineTest.Host,
        [lineplot.XAxis.TYPE]: lineplot.XAxis,
        [lineplot.YAxis.TYPE]: lineplot.YAxis,
        [line.Line.TYPE]: line.Line,
      },
      render: recorder,
    });
    const xPath = [...stack.basePath, "host", "x1"];
    stack.driver.update(xPath.slice(0, -1), lineTest.Host.TYPE, {});
    stack.driver.update(xPath, lineplot.XAxis.TYPE, {
      location: "bottom",
      autoBoundPadding: 0,
      ...xState,
    });
    Object.entries(yAxes).forEach(([yKey, lines]) => {
      const yPath = [...xPath, yKey];
      stack.driver.update(yPath, lineplot.YAxis.TYPE, {
        location: "left",
        autoBoundPadding: 0,
      });
      lines.forEach(({ x: b, edge, source }, i) => {
        const x: XSource = source ?? telemTest.source([b, new MultiSeries()]);
        x.edge = edge;
        stack.driver.update([...yPath, `line${i}`], line.Line.TYPE, {
          x: specOf(x),
          y: sourceSpec([1, 2]),
          color: color.construct("#ff0000"),
          visible: true,
        });
      });
    });
    teardowns.push(() => stack.driver.delete([aetherTest.ROOT_KEY]));
    return stack.driver.find<lineplot.XAxis>(xPath);
  };

  describe("bounds", () => {
    it("should cover the x bounds of every line", () => {
      const x = mount({
        y1: [{ x: { lower: 0, upper: 10 } }],
        y2: [{ x: { lower: 5, upper: 50 } }],
      });
      expect(x.bounds(false)).toEqual({ lower: 0, upper: 50 });
    });

    it("should keep the span of the data from a manual bound past it", () => {
      const lines = { y1: [{ x: { lower: 0, upper: 10 } }] };
      const later = { lower: 50, upper: 50 };
      const lower = { bounds: later, manualBounds: { lower: true } };
      expect(mount(lines, lower).bounds(false)).toEqual({ lower: 50, upper: 60 });
      const earlier = { lower: -50, upper: -50 };
      const upper = { bounds: earlier, manualBounds: { upper: true } };
      expect(mount(lines, upper).bounds(false)).toEqual({ lower: -60, upper: -50 });
    });

    it("should end every rolling line at the newest edge across y axes", () => {
      const x = mount({
        y1: [{ x: { lower: 0, upper: 30 }, edge: "rolling" }],
        y2: [{ x: { lower: 3570, upper: 3600 }, edge: "rolling" }],
      });
      expect(x.bounds(false)).toEqual({ lower: 3570, upper: 3600 });
    });

    it("should keep the longest span of the rolling lines", () => {
      const x = mount({
        y1: [
          { x: { lower: 0, upper: 300 }, edge: "rolling" },
          { x: { lower: 970, upper: 1000 }, edge: "rolling" },
        ],
      });
      expect(x.bounds(false)).toEqual({ lower: 700, upper: 1000 });
    });

    it("should leave the bounds of a line that does not roll in place", () => {
      const x = mount({
        y1: [
          { x: { lower: 0, upper: 30 }, edge: "rolling" },
          { x: { lower: 1000, upper: 1030 }, edge: "rolling" },
          { x: { lower: 10, upper: 20 } },
        ],
      });
      expect(x.bounds(false)).toEqual({ lower: 10, upper: 1030 });
    });

    it("should end a growing line at the newest edge and keep its start", () => {
      const x = mount({
        y1: [
          { x: { lower: 100, upper: 900 }, edge: "growing" },
          { x: { lower: 970, upper: 1000 }, edge: "rolling" },
        ],
      });
      expect(x.bounds(false)).toEqual({ lower: 100, upper: 1000 });
    });

    it("should end a rolling line at the edge of a growing line", () => {
      const x = mount({
        y1: [{ x: { lower: 0, upper: 30 }, edge: "rolling" }],
        y2: [{ x: { lower: 100, upper: 2000 }, edge: "growing" }],
      });
      expect(x.bounds(false)).toEqual({ lower: 100, upper: 2000 });
    });

    it("should ignore a rolling line with no bounds", () => {
      const x = mount({
        y1: [
          { x: bounds.INVALID, edge: "rolling" },
          { x: { lower: 970, upper: 1000 }, edge: "rolling" },
        ],
      });
      expect(x.bounds(false)).toEqual({ lower: 970, upper: 1000 });
    });
  });

  describe("collapsed gaps", () => {
    const S = Number(TimeSpan.SECOND.valueOf());
    const DAY = Number(TimeSpan.DAY.valueOf());
    // Two windows of a minute, a day apart, on one y axis.
    const WINDOWS = {
      y1: [
        { x: { lower: 0, upper: 60 * S } },
        { x: { lower: DAY, upper: DAY + 60 * S } },
      ],
    };
    const props = (openBreaks: number[] = []) => ({
      hold: false,
      breaksHidden: false,
      viewport: box.DECIMAL,
      resets: 0,
      open: null,
      yFrame: 0,
      openBreaks,
    });
    const segmentBounds = (x: lineplot.XAxis) =>
      x.coordinates(props()).segments.map((s) => s.bounds);
    const plot = box.construct(0, 0, 800, 600);
    const ctx = {
      ...props(),
      tracks: {},
      plot,
      container: plot,
      region: plot,
      canvases: ["lower2d", "upper2d"] as render.CanvasVariant[],
      pointer: null,
    };

    it("should give each window far from the others its own segment", () => {
      const x = mount(WINDOWS, { type: "time" });
      expect(segmentBounds(x)).toEqual([
        { lower: 0, upper: 63 * S },
        { lower: DAY - 3 * S, upper: DAY + 60 * S },
      ]);
    });

    it("should lay out one segment while its breaks are hidden", () => {
      const x = mount(WINDOWS, { type: "time" });
      const layout = x.coordinates({ ...props(), breaksHidden: true });
      expect(layout.segments.map((s) => s.bounds)).toEqual([
        { lower: 0, upper: DAY + 60 * S },
      ]);
    });

    it("should lay out one segment on an axis that is not a time axis", () => {
      const x = mount(WINDOWS, { type: "linear" });
      expect(segmentBounds(x)).toHaveLength(1);
    });

    it("should draw each line with the scale of the segment of its window", () => {
      const x = mount(WINDOWS, { type: "time" });
      const layout = x.coordinates(props());
      expect(layout.segment("line0")).toBe(layout.segments[0]);
      expect(layout.segment("line1")).toBe(layout.segments[1]);
    });

    it("should report the outer edges of its segments as its bounds", () => {
      const x = mount(WINDOWS, { type: "time" });
      expect(x.coordinates(props()).bounds).toEqual({ lower: 0, upper: DAY + 60 * S });
    });

    it("should move the outer edge of a segment to a manual bound", () => {
      const x = mount(WINDOWS, {
        type: "time",
        manualBounds: { lower: true, upper: false },
        bounds: { lower: 30 * S, upper: DAY + 60 * S },
      });
      expect(segmentBounds(x)[0]).toEqual({ lower: 30 * S, upper: 63 * S });
    });

    it("should drop the segments outside a manual bound", () => {
      const x = mount(WINDOWS, {
        type: "time",
        manualBounds: { lower: true, upper: false },
        bounds: { lower: DAY - S, upper: DAY + 60 * S },
      });
      expect(segmentBounds(x)).toEqual([{ lower: DAY - S, upper: DAY + 60 * S }]);
    });

    it("should start a manual lower bound in a gap at the segment past the gap", () => {
      const x = mount(WINDOWS, {
        type: "time",
        manualBounds: { lower: true, upper: false },
        bounds: { lower: 3600 * S, upper: DAY + 60 * S },
      });
      expect(segmentBounds(x)).toEqual([{ lower: DAY - 3 * S, upper: DAY + 60 * S }]);
    });

    it("should end a manual upper bound in a gap at the segment before the gap", () => {
      const x = mount(WINDOWS, {
        type: "time",
        manualBounds: { lower: false, upper: true },
        bounds: { lower: 0, upper: DAY - 3600 * S },
      });
      expect(segmentBounds(x)).toEqual([{ lower: 0, upper: 63 * S }]);
    });

    it("should keep a manual window inside one gap as set", () => {
      const x = mount(WINDOWS, {
        type: "time",
        manualBounds: { lower: true, upper: true },
        bounds: { lower: 3600 * S, upper: 7200 * S },
      });
      expect(segmentBounds(x)).toEqual([{ lower: 3600 * S, upper: 7200 * S }]);
    });

    it("should keep a manual lower bound before the first segment", () => {
      const x = mount(WINDOWS, {
        type: "time",
        manualBounds: { lower: true, upper: false },
        bounds: { lower: -60 * S, upper: DAY + 60 * S },
      });
      expect(segmentBounds(x)[0]).toEqual({ lower: -60 * S, upper: 63 * S });
    });

    it("should keep its segments while it holds", () => {
      const moved: XSource = telemTest.source([WINDOWS.y1[1].x, new MultiSeries()]);
      const x = mount(
        { y1: [WINDOWS.y1[0], { ...WINDOWS.y1[1], source: moved }] },
        { type: "time" },
      );
      canvasTest.frame(x, ctx);
      const before = segmentBounds(x);
      expect(before).toHaveLength(2);
      moved.setValue([{ lower: 2 * DAY, upper: 2 * DAY + 60 * S }, new MultiSeries()]);
      const held = x
        .coordinates({ ...props(), hold: true })
        .segments.map((s) => s.bounds);
      expect(held).toEqual(before);
      expect(segmentBounds(x)).not.toEqual(before);
    });

    it("should keep no segments from a layout that the frame does not draw", () => {
      const moved: XSource = telemTest.source([WINDOWS.y1[1].x, new MultiSeries()]);
      const x = mount(
        { y1: [WINDOWS.y1[0], { ...WINDOWS.y1[1], source: moved }] },
        { type: "time" },
      );
      canvasTest.frame(x, ctx);
      const before = segmentBounds(x);
      moved.setValue([{ lower: 2 * DAY, upper: 2 * DAY + 60 * S }, new MultiSeries()]);
      x.layout(ctx);
      const held = x
        .coordinates({ ...props(), hold: true })
        .segments.map((s) => s.bounds);
      expect(held).toEqual(before);
    });

    it("should keep no segments from a frame that draws only the tools", () => {
      const moved: XSource = telemTest.source([WINDOWS.y1[1].x, new MultiSeries()]);
      const x = mount(
        { y1: [WINDOWS.y1[0], { ...WINDOWS.y1[1], source: moved }] },
        { type: "time" },
      );
      canvasTest.frame(x, ctx);
      const before = segmentBounds(x);
      moved.setValue([{ lower: 2 * DAY, upper: 2 * DAY + 60 * S }, new MultiSeries()]);
      canvasTest.frame(x, { ...ctx, canvases: ["upper2d"] });
      const held = x
        .coordinates({ ...props(), hold: true })
        .segments.map((s) => s.bounds);
      expect(held).toEqual(before);
    });

    it("should hide and show its breaks while it holds", () => {
      const x = mount(WINDOWS, { type: "time" });
      canvasTest.frame(x, ctx);
      expect(segmentBounds(x)).toHaveLength(2);
      const held = (breaksHidden: boolean) =>
        x.coordinates({ ...props(), hold: true, breaksHidden }).segments;
      expect(held(true)).toHaveLength(1);
      expect(held(false)).toHaveLength(2);
    });

    it("should draw a band over each seam in view", () => {
      const recorder = canvasTest.record();
      const x = mount(WINDOWS, { type: "time" }, recorder);
      canvasTest.frame(x, ctx);
      // The two segments hold 63 and 63 seconds, so the seam is at the middle.
      const lines = recorder.upper2d.calls
        .filter((c) => c.op === "moveTo")
        .map((c) => c.args[0]);
      expect(lines).toEqual([394.5, 406.5]);
      // The band ends short of the mark on the axis at the bottom of the plot.
      const ends = recorder.upper2d.calls
        .filter((c) => c.op === "lineTo")
        .map((c) => c.args[1]);
      expect(ends).toEqual([592, 592]);
    });
  });

  describe("breaks", () => {
    const S = Number(TimeSpan.SECOND.valueOf());
    const DAY = Number(TimeSpan.DAY.valueOf());
    const WINDOWS = {
      y1: [
        { x: { lower: 0, upper: 60 * S } },
        { x: { lower: DAY, upper: DAY + 60 * S } },
      ],
    };
    // Each segment holds 63 seconds, so the gap starts 63 seconds in.
    const GAP = 63 * S;
    const props = (openBreaks: number[] = []) => ({
      hold: false,
      breaksHidden: false,
      viewport: box.DECIMAL,
      resets: 0,
      open: null,
      yFrame: 0,
      openBreaks,
    });
    const view = (lower: number, upper: number): box.Box =>
      box.construct({ x: lower, y: 0 }, { x: upper, y: 1 }, 0, 0, box.DECIMAL.root);
    const request = (
      action: lineplot.BreakAction,
      viewport = box.DECIMAL,
      selection = box.ZERO,
    ): lineplot.BreaksRequest => ({ action, viewport, held: [], selection });
    const toggle = (lower: number): lineplot.BreakAction => ({
      variant: "toggle",
      lower,
    });
    // shown returns the values at the x edges of a view, with openBreaks open.
    const shown = (x: lineplot.XAxis, openBreaks: number[], viewport: box.Box) => {
      const layout = x.coordinates({ ...props(openBreaks), viewport });
      return [layout.reverse(0), layout.reverse(1)];
    };

    it("should open the closed break that a toggle names", () => {
      const x = mount(WINDOWS, { type: "time" });
      const change = x.breaks(props(), request(toggle(GAP)));
      expect(change?.openBreaks).toEqual([GAP]);
    });

    it("should close the open break that a toggle names", () => {
      const x = mount(WINDOWS, { type: "time" });
      const change = x.breaks(props([GAP]), request(toggle(GAP)));
      expect(change?.openBreaks).toEqual([]);
    });

    it("should open a closed break that an open names, and never close one", () => {
      const x = mount(WINDOWS, { type: "time" });
      const open: lineplot.BreakAction = { variant: "open", lower: GAP };
      expect(x.breaks(props(), request(open))?.openBreaks).toEqual([GAP]);
      expect(x.breaks(props([GAP]), request(open))).toBeNull();
    });

    it("should change nothing for a toggle of a bound that holds no break", () => {
      const x = mount(WINDOWS, { type: "time" });
      expect(x.breaks(props(), request(toggle(GAP + S)))).toBeNull();
    });

    it("should keep the values at the edges of the view in view", () => {
      const x = mount(WINDOWS, { type: "time" });
      const zoomed = view(0.25, 0.75);
      const before = shown(x, [], zoomed);
      const change = x.breaks(props(), request(toggle(GAP), zoomed));
      expect(change).not.toBeNull();
      const after = shown(x, change!.openBreaks, change!.viewport);
      expect(after[0]).toBeCloseTo(before[0], -3);
      expect(after[1]).toBeCloseTo(before[1], -3);
    });

    it("should keep a selection that ends at a seam on its side of the break", () => {
      const x = mount(WINDOWS, { type: "time" });
      const before = x.coordinates(props());
      const selection = view(0.25, before.segments[1].position.lower);
      const req = { ...request(toggle(GAP)), selection };
      const change = x.breaks(props(), req);
      expect(change).not.toBeNull();
      const after = x.coordinates(props(change!.openBreaks));
      const upper = after.reverseHome(box.right(change!.selection));
      expect(upper).toBeCloseTo(before.segments[0].bounds.upper, -3);
    });

    it("should map the selection and the held views through time", () => {
      const x = mount(WINDOWS, { type: "time" });
      const selection = view(0.1, 0.2);
      const req = { ...request(toggle(GAP)), selection, held: [view(0.6, 0.9)] };
      const change = x.breaks(props(), req);
      expect(change).not.toBeNull();
      const before = x.coordinates(props());
      const after = x.coordinates(props(change!.openBreaks));
      const values = (l: lineplot.Coordinates, b: box.Box) => {
        const { lower, upper } = box.xBounds(b);
        return [l.reverseHome(lower), l.reverseHome(upper)];
      };
      values(after, change!.selection).forEach((v, i) =>
        expect(v).toBeCloseTo(values(before, selection)[i], -3),
      );
      values(after, change!.held[0]).forEach((v, i) =>
        expect(v).toBeCloseTo(values(before, req.held[0])[i], -3),
      );
    });

    it("should open and close every break", () => {
      const x = mount(WINDOWS, { type: "time" });
      const all = (open: boolean): lineplot.BreakAction => ({ variant: "all", open });
      expect(x.breaks(props(), request(all(true)))?.openBreaks).toEqual([GAP]);
      expect(x.breaks(props([GAP]), request(all(false)))?.openBreaks).toEqual([]);
      expect(x.breaks(props(), request(all(false)))).toBeNull();
    });

    it("should open the breaks that a set names", () => {
      const x = mount(WINDOWS, { type: "time" });
      const set: lineplot.BreakAction = { variant: "set", open: [GAP] };
      expect(x.breaks(props(), request(set))?.openBreaks).toEqual([GAP]);
      expect(x.breaks(props([GAP]), request(set))).toBeNull();
    });

    it("should keep the width of a view inside a gap that closes", () => {
      const x = mount(WINDOWS, { type: "time" });
      const inGap = view(0.4, 0.6);
      const action: lineplot.BreakAction = { variant: "all", open: false };
      const change = x.breaks(props([GAP]), request(action, inGap));
      const { lower, upper } = box.xBounds(change!.viewport);
      expect(upper - lower).toBeCloseTo(0.2);
      expect((lower + upper) / 2).toBeCloseTo(0.5);
    });

    it("should drop open breaks whose gaps the axis no longer has", () => {
      const x = mount(WINDOWS, { type: "time" });
      const close: lineplot.BreakAction = { variant: "all", open: false };
      expect(x.breaks(props([12345]), request(close))?.openBreaks).toEqual([]);
    });
  });
});
