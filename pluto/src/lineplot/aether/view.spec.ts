// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, box, MultiSeries, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { afterEach, describe, expect, it, vi } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { lineplot } from "@/lineplot/aether";
import { lineplotTest } from "@/lineplot/aether/testutil";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { buildStack } from "@/testutil/internal";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

const S = Number(TimeSpan.SECOND.valueOf());
const START = Number(TimeStamp.seconds(1_750_000_000).valueOf());

interface Window {
  /** The first and last second of the window, from START. */
  lower: number;
  upper: number;
  edge?: telem.Edge;
  /** Set while the data of the window loads. */
  loading?: boolean;
  /** The values of the line. Defaults to 0 to 1. */
  y?: bounds.Bounds;
  /** The y axis of the line. Defaults to y1. */
  yAxis?: string;
}

const LOADING = { ...telem.SUCCESS_STATUS, variant: "loading" } as const;

const view = (
  lower: number,
  upper: number,
  y: bounds.Bounds = { lower: 0, upper: 1 },
) =>
  box.construct(
    { x: lower, y: y.lower },
    { x: upper, y: y.upper },
    0,
    0,
    box.DECIMAL.root,
  );

describe("the view of a live plot", () => {
  const teardowns: (() => void)[] = [];
  afterEach(() => {
    for (const teardown of teardowns) teardown();
    teardowns.length = 0;
  });

  // mount mounts a plot of one line for each window on each x axis, with no padding, so
  // a live home view ends at the newest sample.
  const mount = (
    axes: Record<string, Window[]>,
    { type = "time", ...plotState }: Record<string, unknown> = {},
  ) => {
    const recorder = canvasTest.record();
    (recorder as { gl: unknown }).gl = canvasTest.createGL().gl;
    const stack = buildStack({
      registry: { [lineTest.Host.TYPE]: lineTest.Host, ...lineplotTest.REGISTRY },
      render: recorder,
    });
    teardowns.push(() => stack.driver.delete([aetherTest.ROOT_KEY]));
    const host = [...stack.basePath, "gl"];
    stack.driver.update(host, lineTest.Host.TYPE, {});
    const base = [...host, "plot"];
    let state: Record<string, unknown> = {
      container: box.construct(0, 0, 1000, 500),
      viewport: box.DECIMAL,
      resets: 0,
      ...plotState,
    };
    const set = (next: Record<string, unknown>): void => {
      state = { ...state, ...next };
      stack.driver.update(base, lineplot.LinePlot.TYPE, state);
    };
    set({});
    const absolute = ({ lower, upper }: Window): bounds.Bounds => ({
      lower: START + lower * S,
      upper: START + upper * S,
    });
    type Source = telemTest.TestSource<[bounds.Bounds, MultiSeries]>;
    const sources: Record<string, { x: Source; y: Source }[]> = {};
    const spec = ({ id: testId }: Source) => ({
      type: telemTest.TestSource.TYPE,
      props: { testId },
      variant: "source",
      valueType: "series",
    });
    const valuesOf = (w: Window): [bounds.Bounds, MultiSeries] => {
      const { lower, upper } = w.y ?? bounds.DECIMAL;
      return [{ lower, upper }, new MultiSeries()];
    };
    const yLayout = vi.spyOn(lineplot.YAxis.prototype, "layout");
    teardowns.push(() => yLayout.mockRestore());
    const lastYLayout = (axis = "y1"): lineplot.YAxisLayout => {
      const i = (yLayout.mock.contexts as lineplot.YAxis[]).findLastIndex(
        ({ key }) => key === axis,
      );
      const { type: outcome, value } = yLayout.mock.results[i];
      if (outcome === "throw") throw value as Error;
      return value as lineplot.YAxisLayout;
    };
    const setYAxis = (path: string[], axisState: Record<string, unknown> = {}): void =>
      stack.driver.update([...base, ...path], lineplot.YAxis.TYPE, {
        axisKey: path.at(-1),
        location: "left",
        autoBoundPadding: 0,
        ...axisState,
      });
    const addLine = (path: string[], w: Window): { x: Source; y: Source } => {
      const x = telemTest.source<[bounds.Bounds, MultiSeries]>([
        absolute(w),
        new MultiSeries(),
      ]);
      const y = telemTest.source(valuesOf(w));
      x.edge = w.edge;
      x.status = w.loading === true ? LOADING : telem.SUCCESS_STATUS;
      stack.driver.update([...base, ...path], line.Line.TYPE, {
        x: spec(x),
        y: spec(y),
        color: "#ff0000",
      });
      return { x, y };
    };
    const setXAxis = (key: string, axisState: Record<string, unknown> = {}): void =>
      stack.driver.update([...base, key], lineplot.XAxis.TYPE, {
        axisKey: key,
        location: key === "x1" ? "bottom" : "top",
        type,
        autoBoundPadding: 0,
        ...axisState,
      });
    Object.entries(axes).forEach(([key, windows]) => {
      setXAxis(key);
      new Set(["y1", ...windows.map((w) => w.yAxis ?? "y1")]).forEach((y) =>
        setYAxis([key, y]),
      );
      sources[key] = windows.map((w, i) => addLine([key, w.yAxis ?? "y1", `l${i}`], w));
    });
    const plot = stack.driver.find<lineplot.LinePlot>(base);
    const frame = (): void => recorder.renderLast(lineplot.LinePlot.TYPE);
    const xAxis = (key: string) => stack.driver.find<lineplot.XAxis>([...base, key]);
    frame();
    return {
      plot,
      setXAxis,
      setYAxis,
      /** Adds a line of w at a path below the plot, and draws a frame. */
      add: (path: string[], w: Window): void => {
        addLine(path, w);
        frame();
      },
      /** Removes the component at a path below the plot. */
      remove: (path: string[]): void => stack.driver.delete([...base, ...path]),
      yLayout: lastYLayout,
      /** @returns the values at the bottom and top of a y axis in the last frame. */
      shownY: (axis = "y1"): [number, number] => {
        const s = lastYLayout(axis).scale.reverse();
        return [s.pos(0), s.pos(1)];
      },
      /** Sets the state of the plot, and draws a frame. */
      set: (next: Record<string, unknown>): void => {
        set(next);
        frame();
      },
      /** Sets the state of the plot, and draws no frame. */
      setOnly: set,
      /** Moves window i of an axis, and draws a frame. */
      move: (w: Window, i = 0, key = "x1"): void => {
        const { x, y } = sources[key][i];
        x.edge = w.edge;
        x.status = w.loading === true ? LOADING : telem.SUCCESS_STATUS;
        x.setValue([absolute(w), new MultiSeries()]);
        y.setValue(valuesOf(w));
        frame();
      },
      /** @returns the seconds from START at the edges of the view. */
      shown: (key = "x1"): [number, number] => {
        const c = xAxis(key).coordinates(plot.state);
        return [(c.reverse(0) - START) / S, (c.reverse(1) - START) / S];
      },
      /** @returns the seconds from START of the home view that the y axes fit. */
      home: (): [number, number] => {
        const { lower, upper } = xAxis("x1").coordinates(plot.state).bounds;
        return [(lower - START) / S, (upper - START) / S];
      },
    };
  };

  const rolling = (upper: number, span = 100): Window => ({
    lower: upper - span,
    upper,
    edge: "rolling",
  });
  const growing = (upper: number, lower = 0): Window => ({
    lower,
    upper,
    edge: "growing",
  });

  const expectShown = (shown: [number, number], [lower, upper]: [number, number]) => {
    expect(shown[0]).toBeCloseTo(lower, 3);
    expect(shown[1]).toBeCloseTo(upper, 3);
  };

  describe("of a rolling window", () => {
    it("should move the home view with the newest sample", () => {
      const p = mount({ x1: [rolling(100)] });
      p.move(rolling(130));
      expectShown(p.shown(), [30, 130]);
    });

    it("should keep the times of a zoom that ends before the newest sample", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(rolling(130));
      p.move(rolling(1000));
      expectShown(p.shown(), [20, 40]);
    });

    it("should follow with a zoom that holds the newest sample", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.8, 1) });
      p.move(rolling(130));
      expectShown(p.shown(), [110, 130]);
    });

    it("should follow when rounding cuts the zoom at the newest sample", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.333333, 1 - 5e-7) });
      p.move(rolling(130));
      expect(p.shown()[1]).toBeCloseTo(130, 2);
    });

    it("should give no allowance to a zoom that ends a pixel before the newest", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.5, 0.999) });
      p.move(rolling(130));
      expectShown(p.shown(), [50, 99.9]);
    });

    it("should keep the space after the newest sample in a view that follows", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.9, 1.1) });
      p.move(rolling(130));
      expectShown(p.shown(), [120, 140]);
    });

    it("should wait in a view of the future until the data fills it", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(1.1, 1.3) });
      p.move(rolling(120));
      expectShown(p.shown(), [110, 130]);
      p.move(rolling(150));
      expectShown(p.shown(), [130, 150]);
    });

    it("should count a zoom against the samples that the user saw", () => {
      const p = mount({ x1: [rolling(100)] });
      p.setOnly({ viewport: view(0.8, 1) });
      p.move(rolling(130));
      expectShown(p.shown(), [110, 130]);
    });

    it("should keep following in a zoom of y only", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0, 1, { lower: 0.2, upper: 0.4 }) });
      p.move(rolling(130));
      expectShown(p.shown(), [30, 130]);
    });

    it("should pan from the times that a view kept", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(rolling(130));
      p.set({ viewport: view(0.1, 0.3) });
      p.move(rolling(200));
      expectShown(p.shown(), [10, 30]);
    });

    it("should follow again after a pan back to the newest sample", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(rolling(130));
      p.set({ viewport: view(1.2, 1.4) });
      expectShown(p.shown(), [120, 140]);
      p.move(rolling(150));
      expectShown(p.shown(), [140, 160]);
    });

    it("should stay after a pan back to where the home view was", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(-0.2, 0.8) });
      p.move(rolling(130));
      p.set({ viewport: box.DECIMAL });
      p.move(rolling(200));
      expectShown(p.shown(), [0, 100]);
    });

    it("should go back to the live home view on a reset", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(rolling(130));
      p.set({ viewport: box.DECIMAL, resets: 1 });
      expectShown(p.shown(), [30, 130]);
      p.move(rolling(150));
      expectShown(p.shown(), [50, 150]);
    });

    it("should keep the home view that y fits while the view stays", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(rolling(500));
      expectShown(p.home(), [0, 100]);
    });

    it("should follow again once the newest sample moves back into the view", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(rolling(130));
      expectShown(p.shown(), [20, 40]);
      // The newest sample moves back when the line that holds it leaves the plot.
      p.move(rolling(30));
      expectShown(p.shown(), [20, 40]);
      p.move(rolling(50));
      expectShown(p.shown(), [40, 60]);
    });

    it("should keep its times when the newest line leaves the plot", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.8, 1) });
      p.move(rolling(60));
      expectShown(p.shown(), [80, 100]);
      p.move(rolling(120));
      expectShown(p.shown(), [100, 120]);
    });
  });

  describe("under a pause", () => {
    it("should not move a view that follows", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.8, 1) });
      p.set({ hold: true });
      p.move(rolling(130));
      expectShown(p.shown(), [80, 100]);
    });

    it("should follow again when a zoom to a range returns to its view", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.8, 1) });
      p.set({ viewport: view(0.1, 0.3), hold: true });
      p.move(rolling(130));
      expectShown(p.shown(), [10, 30]);
      p.set({ viewport: view(0.8, 1), hold: false });
      expectShown(p.shown(), [110, 130]);
    });

    it("should return to the live home view after a zoom to a range", () => {
      const p = mount({ x1: [growing(100)] });
      p.set({ viewport: view(0.1, 0.3), hold: true });
      p.move(growing(200));
      p.set({ viewport: box.DECIMAL, hold: false });
      expectShown(p.shown(), [0, 200]);
    });

    it.each([
      { motion: "stays", viewport: view(0.2, 0.4), times: [20, 40] as const },
      { motion: "follows", viewport: view(0.8, 1), times: [80, 100] as const },
    ])(
      "should fit a view that $motion to bounds set in the pause once it ends",
      ({ viewport, times }) => {
        const p = mount({ x1: [rolling(100)] });
        p.set({ hold: true });
        p.setXAxis("x1", {
          bounds: { lower: START - 50 * S, upper: 0 },
          manualBounds: { lower: true, upper: false },
        });
        p.set({});
        p.set({ viewport });
        expectShown(p.home(), [0, 100]);
        expectShown(p.shown(), [...times]);
        p.set({ hold: false });
        expectShown(p.home(), [-50, 100]);
        expectShown(p.shown(), [...times]);
      },
    );

    it("should show the gap of a view that stays once the breaks hide", () => {
      const DAY = 86_400;
      const p = mount({ x1: [{ lower: 0, upper: 100 }, rolling(DAY)] });
      p.set({ viewport: view(0.6, 0.8) });
      const before = p.shown();
      // The part of the plot between the first and the last sample.
      const width = (): number => {
        const { x1 } = p.plot.getXPositions({ lower: START, upper: START + DAY * S });
        return x1.upper - x1.lower;
      };
      expect(width()).toBeCloseTo(1);
      p.set({ hold: true });
      p.set({ breaksHidden: true });
      expect(width()).toBeGreaterThan(100);
      expectShown(p.shown(), before);
      p.set({ hold: false });
      expect(width()).toBeGreaterThan(100);
      expectShown(p.shown(), before);
    });

    it("should return to the times of a view that stayed", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.4, 0.5) });
      p.move(rolling(130));
      p.set({ viewport: view(0.1, 0.3), hold: true });
      p.move(rolling(200));
      p.set({ viewport: view(0.4, 0.5), hold: false });
      expectShown(p.shown(), [40, 50]);
    });
  });

  describe("of a running range", () => {
    it("should keep the span of a view that follows as the range grows", () => {
      const p = mount({ x1: [growing(100)] });
      p.set({ viewport: view(0.8, 1) });
      p.move(growing(400));
      expectShown(p.shown(), [380, 400]);
    });

    it("should keep the times of a view that stays as the range grows", () => {
      const p = mount({ x1: [growing(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(growing(400));
      expectShown(p.shown(), [20, 40]);
    });

    it("should show the whole range in a view zoomed out past it", () => {
      const p = mount({ x1: [growing(100)] });
      p.set({ viewport: view(-0.1, 1.1) });
      p.move(growing(200));
      expectShown(p.shown(), [-20, 220]);
    });

    it("should keep the times of the view once the range ends", () => {
      const p = mount({ x1: [growing(100)] });
      p.set({ viewport: view(0.8, 1) });
      p.move(growing(200));
      p.move({ lower: 0, upper: 210 });
      expectShown(p.shown(), [180, 200]);
    });

    it("should follow on a relative axis", () => {
      const p = mount({ x1: [growing(100)] }, { type: "relative" });
      p.set({ viewport: view(0.8, 1) });
      p.move(growing(400));
      expectShown(p.shown(), [380, 400]);
    });
  });

  it("should not change a plot with no live window", () => {
    const p = mount({ x1: [{ lower: 0, upper: 100 }] });
    p.set({ viewport: view(0.2, 0.4) });
    p.move({ lower: 0, upper: 200 });
    expectShown(p.shown(), [40, 80]);
  });

  it("should count each x axis against its own newest sample", () => {
    const p = mount({ x1: [rolling(100)], x2: [rolling(100, 200)] });
    p.set({ viewport: view(0.6, 1) });
    p.move(rolling(130));
    expectShown(p.shown("x1"), [90, 130]);
    expectShown(p.shown("x2"), [20, 100]);
  });

  it("should fit a view that stays to new manual bounds with its times kept", () => {
    const p = mount({ x1: [rolling(100)] });
    p.set({ viewport: view(0.2, 0.4) });
    p.setXAxis("x1", {
      bounds: { lower: START, upper: 0 },
      manualBounds: { lower: true, upper: false },
    });
    p.move(rolling(200));
    expectShown(p.shown(), [20, 40]);
    expectShown(p.home(), [0, 200]);
  });

  describe("with breaks", () => {
    const EARLY: Window = { lower: 0, upper: 100 };
    const live = (upper: number): Window => rolling(upper, 100);
    // Each window fills about half of the home view.
    const DAY = 86_400;

    it("should keep the times of a view that the live window leaves", () => {
      const p = mount({ x1: [EARLY, live(DAY)] });
      p.set({ viewport: view(0.6, 0.8) });
      const before = p.shown();
      expect(before[0]).toBeGreaterThan(DAY - 100);
      p.move(live(DAY + 3000), 1);
      expectShown(p.shown(), before);
    });

    it("should keep an earlier window still in a view that follows across a break", () => {
      const p = mount({ x1: [EARLY, live(DAY)] });
      p.set({ viewport: view(0.2, 1) });
      const [lower] = p.shown();
      p.move(live(DAY + 30), 1);
      expectShown(p.shown(), [lower, DAY + 30]);
    });

    it("should keep the times of a view that stays when a break opens", () => {
      const p = mount({ x1: [EARLY, live(DAY)] });
      p.set({ viewport: view(0.6, 0.8) });
      const before = p.shown();
      p.move(live(DAY + 3000), 1);
      const { viewport } = p.plot.state;
      const change = p.plot.getBreakChange({
        action: { variant: "all", open: true },
        viewport,
        held: [],
        selection: box.ZERO,
      });
      expect(change).not.toBeNull();
      p.set({ viewport: change!.viewport, openBreaks: change!.openBreaks });
      expectShown(p.shown(), before);
      p.move(live(DAY + 6000), 1);
      expectShown(p.shown(), before);
    });

    it("should keep following when a break opens", () => {
      const p = mount({ x1: [EARLY, live(DAY)] });
      p.set({ viewport: view(0.8, 1) });
      const [lower, upper] = p.shown();
      const change = p.plot.getBreakChange({
        action: { variant: "all", open: true },
        viewport: p.plot.state.viewport,
        held: [],
        selection: box.ZERO,
      });
      p.set({ viewport: change!.viewport, openBreaks: change!.openBreaks });
      p.move(live(DAY + 30), 1);
      const [nextLower, nextUpper] = p.shown();
      // A view of a day rounds to about 2 ms.
      expect(nextLower).toBeCloseTo(lower + 30, 1);
      expect(nextUpper).toBeCloseTo(upper + 30, 1);
    });
  });

  describe("positions", () => {
    it("should read the times of a selection in a view that stays", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(rolling(500));
      const { lower, upper } = p.plot.getXBounds({ lower: 0.25, upper: 0.3 }).x1;
      expectShown([(lower - START) / S, (upper - START) / S], [25, 30]);
    });

    it("should give a viewport that shows the values of its positions", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ viewport: view(0.2, 0.4) });
      p.move(rolling(500));
      const positions = p.plot.getXPositions({
        lower: START + 450 * S,
        upper: START + 460 * S,
      });
      p.set({ viewport: view(positions.x1.lower, positions.x1.upper), hold: true });
      expectShown(p.shown(), [450, 460]);
    });
  });

  // The held view on x1 between two seconds from START.
  const times = (
    lower: number,
    upper: number,
    y: Record<string, lineplot.HeldY> = {},
  ): lineplot.HeldView => ({
    variant: "time",
    timeRange: { start: START + lower * S, end: START + upper * S },
    y,
  });

  describe("persisted", () => {
    const y = { lower: 0.2, upper: 0.7 };
    const secondsOf = (v: lineplot.PersistedView): [number, number] => {
      if (v.variant !== "time") throw new Error(`expected times, got ${v.variant}`);
      return [(v.timeRange.start - START) / S, (v.timeRange.end - START) / S];
    };

    it("should give the times and the values of a view that stays", () => {
      const p = mount({ x1: [rolling(100)] });
      const stays = view(0.2, 0.4, y);
      p.set({ viewport: stays });
      p.move(rolling(130));
      const persisted = p.plot.getPersistedView(stays);
      expectShown(secondsOf(persisted), [20, 40]);
      expect(persisted.y).toEqual({ y1: { ...y, lines: ["l0"], units: "" } });
    });

    it("should give ordered y bounds for a box drawn from its top", () => {
      const p = mount({ x1: [rolling(100)] });
      const drawn = view(0.2, 0.4, { lower: y.upper, upper: y.lower });
      p.set({ viewport: drawn });
      expect(p.plot.getPersistedView(drawn).y).toEqual({
        y1: { ...y, lines: ["l0"], units: "" },
      });
    });

    it("should give the position of a view that follows", () => {
      const p = mount({ x1: [growing(100)] });
      const follows = view(0.8, 1, y);
      p.set({ viewport: follows });
      p.move(growing(200));
      const persisted = p.plot.getPersistedView(follows);
      if (persisted.variant !== "position") throw new Error("expected a position");
      expect(persisted.x.lower).toBeCloseTo(0.9);
      expect(persisted.x.upper).toBeCloseTo(1);
      expect(persisted.y).toEqual(y);
    });

    it("should give the position of the live home view", () => {
      const p = mount({ x1: [rolling(100)] });
      p.move(rolling(130));
      expect(p.plot.getPersistedView(box.DECIMAL)).toEqual(lineplot.HOME_VIEW);
    });

    it("should give the times of a zoom in a pause", () => {
      const p = mount({ x1: [rolling(100)] });
      p.set({ hold: true });
      p.move(rolling(130));
      p.set({ viewport: view(0.8, 1) });
      expectShown(secondsOf(p.plot.getPersistedView(view(0.8, 1))), [80, 100]);
    });

    it("should give the span from zero of a view that stays on a relative axis", () => {
      const p = mount({ x1: [growing(100)] }, { type: "relative" });
      const stays = view(0.2, 0.4);
      p.set({ viewport: stays });
      p.move(growing(200));
      const persisted = p.plot.getPersistedView(stays);
      if (persisted.variant !== "relative") throw new Error("expected a span");
      const { x } = persisted;
      expectShown([(x.lower - START) / S, (x.upper - START) / S], [20, 40]);
    });

    it("should give the position of a view that stays on a linear axis", () => {
      const p = mount({ x1: [growing(100)] }, { type: "linear" });
      const stays = view(0.2, 0.4);
      p.set({ viewport: stays });
      p.move(growing(200));
      const persisted = p.plot.getPersistedView(stays);
      if (persisted.variant !== "position") throw new Error("expected a position");
      expect(persisted.x.lower).toBeCloseTo(0.1);
      expect(persisted.x.upper).toBeCloseTo(0.2);
    });

    it("should give the position of a plot with no live window", () => {
      const p = mount({ x1: [{ lower: 0, upper: 100 }] });
      p.set({ viewport: view(0.2, 0.4) });
      expect(p.plot.getPersistedView(view(0.2, 0.4))).toEqual({
        variant: "position",
        x: { lower: 0.2, upper: 0.4 },
        y: { lower: 0, upper: 1 },
      });
    });

    it("should give the times it opened on while the data loads", () => {
      const p = mount(
        { x1: [{ ...rolling(500), loading: true }] },
        { resets: 1, open: times(20, 40) },
      );
      expectShown(secondsOf(p.plot.getPersistedView(box.DECIMAL)), [20, 40]);
    });
  });

  describe("opened on times", () => {
    const open = (windows: Window[], state: Record<string, unknown> = {}) =>
      mount({ x1: windows }, { resets: 1, open: times(20, 40), ...state });

    it("should show times outside the live window, and keep them", () => {
      const p = open([rolling(500)]);
      expectShown(p.shown(), [20, 40]);
      p.move(rolling(1000));
      expectShown(p.shown(), [20, 40]);
    });

    it("should follow when the newest sample is in the times", () => {
      const p = open([rolling(35)]);
      expectShown(p.shown(), [20, 40]);
      p.move(rolling(100));
      expectShown(p.shown(), [85, 105]);
    });

    it("should keep the times while the data loads", () => {
      const loading = { lower: -Infinity, upper: Infinity, loading: true };
      const p = open([loading]);
      expectShown(p.shown(), [20, 40]);
      p.move({ ...rolling(35), loading: true });
      p.move({ ...rolling(300), loading: true });
      expectShown(p.shown(), [20, 40]);
      p.move(rolling(500));
      expectShown(p.shown(), [20, 40]);
      expectShown(p.home(), [400, 500]);
      p.move(rolling(600));
      expectShown(p.shown(), [20, 40]);
    });

    it("should keep a zoom made while the data loads", () => {
      const p = open([{ ...rolling(500), loading: true }]);
      p.set({ viewport: view(0.5, 1) });
      expectShown(p.shown(), [30, 40]);
      p.move(rolling(600));
      expectShown(p.shown(), [30, 40]);
    });

    it("should pan and zoom from the times", () => {
      const p = open([rolling(500)]);
      p.set({ viewport: view(-0.5, 0.5) });
      expectShown(p.shown(), [10, 30]);
    });

    it("should go live on a reset", () => {
      const p = open([rolling(500)]);
      p.set({ viewport: box.DECIMAL, resets: 2, open: null });
      expectShown(p.shown(), [400, 500]);
      p.move(rolling(600));
      expectShown(p.shown(), [500, 600]);
    });

    it("should show the times on a range that ended", () => {
      const p = open([{ lower: 0, upper: 900 }]);
      expectShown(p.shown(), [20, 40]);
      expectShown(p.home(), [0, 900]);
    });

    it("should show the times when the lines hold no data", () => {
      const p = open([{ lower: Infinity, upper: -Infinity }]);
      expectShown(p.shown(), [20, 40]);
      p.set({});
      expectShown(p.shown(), [20, 40]);
    });

    it("should show the times in a pause, then go live on a release", () => {
      const p = open([rolling(500)], { hold: true });
      p.move(rolling(600));
      expectShown(p.shown(), [20, 40]);
      p.set({ hold: false, viewport: box.DECIMAL, resets: 2, open: null });
      expectShown(p.shown(), [500, 600]);
    });

    it("should return to the times after a zoom to a range", () => {
      const p = open([rolling(500)]);
      p.set({ viewport: view(2, 3), hold: true });
      p.move(rolling(600));
      p.set({ viewport: box.DECIMAL, hold: false });
      expectShown(p.shown(), [20, 40]);
    });

    it("should show a span from zero on a relative axis", () => {
      const held: lineplot.HeldView = {
        variant: "relative",
        x: { lower: START + 20 * S, upper: START + 40 * S },
        y: {},
      };
      const p = open([growing(500)], { type: "relative", open: held });
      expectShown(p.shown(), [20, 40]);
      p.move(growing(600));
      expectShown(p.shown(), [20, 40]);
    });

    it.each(["relative", "linear"])(
      "should show the home view of a %s axis, which has no such times",
      (type) => {
        const p = open([growing(500)], { type });
        expectShown(p.shown(), [0, 500]);
      },
    );

    it("should show the live home view of any other x axis", () => {
      const p = mount(
        { x1: [rolling(500)], x2: [rolling(500, 200)] },
        { resets: 1, open: times(20, 40) },
      );
      expectShown(p.shown("x1"), [20, 40]);
      expectShown(p.shown("x2"), [300, 500]);
    });

    describe("with breaks", () => {
      const DAY = 86_400;
      const windows: Window[] = [{ lower: 0, upper: 100 }, rolling(DAY)];

      it("should show times in an earlier window", () => {
        const p = open(windows);
        expectShown(p.shown(), [20, 40]);
      });

      it("should show times in an open break", () => {
        const p = open(windows, {
          openBreaks: [START + 105 * S],
          open: times(1000, 2000),
        });
        expect(p.plot.state.breaks).toEqual({ open: 1, closed: 0 });
        expectShown(p.shown(), [1000, 2000]);
      });

      it("should show times in a gap whose break is hidden", () => {
        const p = open(windows, { breaksHidden: true, open: times(1000, 2000) });
        expectShown(p.shown(), [1000, 2000]);
      });

      it("should go live when a closed break hides the times", () => {
        const p = open(windows, { open: times(1000, 2000) });
        expect(p.shown()[1]).toBeCloseTo(DAY, 3);
        p.move(rolling(DAY + 30), 1);
        expect(p.shown()[1]).toBeCloseTo(DAY + 30, 3);
      });
    });
  });

  describe("the values of the y axes", () => {
    const Y = { lower: 0, upper: 10 };
    const RISEN = { lower: 1000, upper: 1010 };
    const held = (
      lower: number,
      upper: number,
      lines = ["l0"],
      units = "",
    ): lineplot.HeldY => ({ lower, upper, lines, units });
    const zoomed = (extra: Window[] = []) => {
      const p = mount({ x1: [{ ...rolling(100), y: Y }, ...extra] });
      p.set({ viewport: view(0.2, 0.4, { lower: 0.2, upper: 0.4 }) });
      return p;
    };

    it("should keep the values of a view that stays when the signal rises", () => {
      const p = zoomed();
      expectShown(p.shownY(), [2, 4]);
      p.move({ ...rolling(130), y: RISEN });
      p.move({ ...rolling(500), y: RISEN });
      expectShown(p.shownY(), [2, 4]);
    });

    it("should fit a view that follows to the live values", () => {
      const p = mount({ x1: [{ ...rolling(100), y: Y }] });
      p.set({ viewport: view(0.8, 1) });
      p.move({ ...rolling(130), y: RISEN });
      expectShown(p.shownY(), [1000, 1010]);
    });

    it("should pan and zoom from the kept values", () => {
      const p = zoomed();
      p.move({ ...rolling(500), y: RISEN });
      p.set({ viewport: view(0.2, 0.4, { lower: 0.5, upper: 0.6 }) });
      expectShown(p.shownY(), [5, 6]);
    });

    it("should keep the values of each axis", () => {
      const other = { lower: 100, upper: 200 };
      const p = zoomed([{ ...rolling(100), y: other, yAxis: "y2" }]);
      p.move({ ...rolling(500), y: RISEN });
      p.move({ ...rolling(500), y: RISEN, yAxis: "y2" }, 1);
      expectShown(p.shownY("y1"), [2, 4]);
      expectShown(p.shownY("y2"), [120, 140]);
      const { viewport } = p.plot.state;
      const { y } = p.plot.getPersistedView(viewport);
      expect(y).toEqual({
        y1: held(expect.closeTo(2), expect.closeTo(4)),
        y2: held(expect.closeTo(120), expect.closeTo(140), ["l1"]),
      });
    });

    it("should keep the values when the manual bounds change, until a reset", () => {
      const p = zoomed();
      p.setYAxis(["x1", "y1"], {
        bounds: { lower: -50, upper: 50 },
        manualBounds: { lower: true, upper: true },
      });
      p.set({});
      expectShown(p.shownY(), [2, 4]);
      p.set({ viewport: box.DECIMAL, resets: 1 });
      expectShown(p.shownY(), [-50, 50]);
    });

    describe("of an axis whose unit changes", () => {
      const inBar = () => {
        const p = zoomed();
        p.setYAxis(["x1", "y1"], { units: "bar" });
        p.set({});
        return p;
      };

      it("should convert the values", () => {
        const p = inBar();
        expectShown(p.shownY(), [2, 4]);
        p.setYAxis(["x1", "y1"], { units: "kPa" });
        p.set({});
        expectShown(p.shownY(), [200, 400]);
        p.setYAxis(["x1", "y1"], { units: "bar" });
        p.set({});
        expectShown(p.shownY(), [2, 4]);
      });

      it("should store the values with their unit", () => {
        const p = inBar();
        const { y } = p.plot.getPersistedView(p.plot.state.viewport);
        expect(y).toEqual({
          y1: held(expect.closeTo(2), expect.closeTo(4), ["l0"], "bar"),
        });
      });

      it("should fit the data when the new unit measures something else", () => {
        const p = inBar();
        p.setYAxis(["x1", "y1"], { units: "°C" });
        p.set({});
        expectShown(p.shownY(), [0, 10]);
      });

      it("should convert the values of a pause", () => {
        const p = mount({ x1: [{ ...rolling(100), y: Y }] });
        p.setYAxis(["x1", "y1"], { units: "bar" });
        p.set({ hold: true });
        p.move({ ...rolling(500), y: RISEN });
        expectShown(p.shownY(), [0, 10]);
        p.setYAxis(["x1", "y1"], { units: "kPa" });
        p.set({});
        expectShown(p.shownY(), [0, 1000]);
      });
    });

    it("should show the normal bounds of an axis that joins", () => {
      const p = zoomed();
      p.setYAxis(["x1", "y2"]);
      p.add(["x1", "y2", "l1"], { ...rolling(100), y: { lower: 100, upper: 200 } });
      expectShown(p.shownY("y1"), [2, 4]);
      expectShown(p.shownY("y2"), [100, 200]);
    });

    it("should show the normal bounds of an axis whose lines change", () => {
      const p = zoomed();
      p.remove(["x1", "y1", "l0"]);
      p.add(["x1", "y1", "l1"], { ...rolling(100), y: { lower: 100, upper: 200 } });
      expectShown(p.shownY(), [100, 200]);
      p.set({});
      expectShown(p.shownY(), [100, 200]);
    });

    it("should keep the values when a line leaves the axis", () => {
      const p = zoomed([{ ...rolling(100), y: Y }]);
      p.remove(["x1", "y1", "l1"]);
      p.move({ ...rolling(500), y: RISEN });
      expectShown(p.shownY(), [2, 4]);
    });

    it("should fit the live values again when the view follows again", () => {
      const p = zoomed();
      p.move({ ...rolling(130), y: RISEN });
      p.set({ viewport: view(0.8, 1.4) });
      expectShown(p.shownY(), [1000, 1010]);
    });

    it("should return to the values after a zoom to a range", () => {
      const p = zoomed();
      const { viewport } = p.plot.state;
      p.move({ ...rolling(130), y: RISEN });
      p.set({ viewport: view(0.5, 0.6), hold: true, yFrame: 1 });
      expectShown(p.shownY(), [1000, 1010]);
      p.set({ viewport, hold: false, yFrame: 0 });
      expectShown(p.shownY(), [2, 4]);
    });

    it("should keep the values of a zoom in a pause", () => {
      const p = mount({ x1: [{ ...rolling(100), y: Y }] });
      p.set({ hold: true });
      p.set({ viewport: view(0.8, 1, { lower: 0.2, upper: 0.4 }) });
      p.move({ ...rolling(500), y: RISEN });
      expectShown(p.shownY(), [2, 4]);
    });

    describe("of a plot that opens on a held view", () => {
      const reopen = (window: Partial<Window>, y: Record<string, lineplot.HeldY>) =>
        mount(
          { x1: [{ ...rolling(500), y: RISEN, ...window }] },
          { resets: 1, open: times(20, 40, y) },
        );

      it("should show the stored values", () => {
        const p = reopen({}, { y1: held(2, 4) });
        expectShown(p.shownY(), [2, 4]);
        p.move({ ...rolling(600), y: RISEN });
        expectShown(p.shownY(), [2, 4]);
      });

      it("should keep the stored values when the lines mount one by one", () => {
        const p = reopen({}, { y1: held(2, 4, ["l0", "l1"]) });
        expectShown(p.shownY(), [2, 4]);
        p.add(["x1", "y1", "l1"], { ...rolling(500), y: RISEN });
        expectShown(p.shownY(), [2, 4]);
      });

      it("should store what it opened on again", () => {
        const y = { y1: held(2, 4) };
        const p = reopen({}, y);
        expect(p.plot.getPersistedView(box.DECIMAL).y).toEqual(y);
      });

      it("should keep the unit of the values until the axis has one", () => {
        const p = reopen({}, { y1: held(2, 4, ["l0"], "psi") });
        p.setYAxis(["x1", "y1"], { units: "bar" });
        p.set({});
        expectShown(p.shownY(), [0.138, 0.276]);
      });

      it("should show the stored values while the data loads", () => {
        const p = reopen({ loading: true }, { y1: held(2, 4) });
        expectShown(p.shownY(), [2, 4]);
      });

      it("should show the stored values of an axis with no data", () => {
        const none = { lower: Infinity, upper: -Infinity };
        const p = reopen({ ...none, y: none }, { y1: held(2, 4) });
        expectShown(p.shownY(), [2, 4]);
      });

      it.each([
        ["with no stored values", {}],
        ["whose lines changed", { y1: held(2, 4, ["old"]) }],
      ])("should show the normal bounds of an axis %s", (_, y) => {
        const p = reopen({}, y);
        expectShown(p.shownY(), [1000, 1010]);
      });

      it("should show an axis whose source fails until the source reads again", () => {
        const failed = vi.spyOn(line.Line.prototype, "yBounds");
        teardowns.push(() => failed.mockRestore());
        failed.mockImplementation(() => {
          throw new Error("y source failed");
        });
        const p = reopen({}, {});
        expect(p.yLayout().error?.message).toBe("y source failed");
        expectShown(p.shownY(), [0, 1]);
        failed.mockRestore();
        p.move({ ...rolling(500), y: RISEN });
        expect(p.yLayout().error).toBeNull();
        expectShown(p.shownY(), [1000, 1010]);
      });

      it("should keep the manual bounds of an axis when the view moves", () => {
        const p = reopen({}, {});
        p.setYAxis(["x1", "y2"], {
          bounds: { lower: 0, upper: 10 },
          manualBounds: { lower: true, upper: true },
        });
        p.add(["x1", "y2", "l1"], { ...rolling(500), y: RISEN });
        expectShown(p.shownY("y2"), [0, 10]);
        p.set({ viewport: view(0, 1, { lower: 0.2, upper: 0.4 }) });
        expectShown(p.shownY("y2"), [2, 4]);
      });

      it("should show the normal bounds after a reset", () => {
        const p = reopen({}, { y1: held(2, 4) });
        p.set({ viewport: box.DECIMAL, resets: 2, open: null });
        expectShown(p.shownY(), [1000, 1010]);
      });
    });

    describe("with bounds that round to ticks", () => {
      // The normal bounds of these values round out to -20 and 120 on a tall plot.
      const OFF_TICKS = { lower: -6.4, upper: 106.4 };
      const TALL = { container: box.construct(0, 0, 1000, 600) };
      const SHORT = { container: box.construct(0, 0, 1000, 300) };

      it("should keep the values that the user saw when the view stays", () => {
        const p = mount({ x1: [{ ...rolling(100), y: OFF_TICKS }] }, TALL);
        expectShown(p.shownY(), [-20, 120]);
        p.set({ viewport: view(0.2, 0.4) });
        expectShown(p.shownY(), [-20, 120]);
        p.move({ ...rolling(500), y: RISEN });
        p.set(SHORT);
        expectShown(p.shownY(), [-20, 120]);
      });

      it("should not round the values of a zoom that stays", () => {
        const p = mount({ x1: [{ ...rolling(100), y: OFF_TICKS }] }, TALL);
        p.set({ viewport: view(0.2, 0.4, { lower: 0.13, upper: 0.42 }) });
        expectShown(p.shownY(), [-1.8, 38.8]);
        p.set(SHORT);
        expectShown(p.shownY(), [-1.8, 38.8]);
      });

      it("should not round the stored values that it opens on", () => {
        const y = { y1: held(-1.8, 38.8) };
        const open = times(20, 40, y);
        const p = mount(
          { x1: [{ ...rolling(500), y: OFF_TICKS }] },
          { ...TALL, resets: 1, open },
        );
        expectShown(p.shownY(), [-1.8, 38.8]);
        p.set(SHORT);
        expectShown(p.shownY(), [-1.8, 38.8]);
        expect(p.plot.getPersistedView(box.DECIMAL).y).toEqual(y);
      });

      it("should keep the bounds it fits to an axis with no stored values", () => {
        const p = mount(
          { x1: [{ ...rolling(500), y: OFF_TICKS }] },
          { ...TALL, resets: 1, open: times(420, 440, {}) },
        );
        expectShown(p.shownY(), [-20, 120]);
        p.set(SHORT);
        expectShown(p.shownY(), [-20, 120]);
      });
    });

    it("should count a stored position from the normal bounds", () => {
      const viewport = view(0.2, 0.4, { lower: 0.2, upper: 0.4 });
      const p = mount({ x1: [{ ...rolling(100), y: Y }] }, { resets: 1, viewport });
      expectShown(p.shownY(), [2, 4]);
    });
  });
});
