// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, box, MultiSeries, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { afterEach, describe, expect, it } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { lineplot } from "@/lineplot/aether";
import { lineplotTest } from "@/lineplot/aether/testutil";
import type { telem } from "@/telem/aether";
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
}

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
    const sources: Record<
      string,
      telemTest.TestSource<[bounds.Bounds, MultiSeries]>[]
    > = {};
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
      stack.driver.update([...base, key, "y1"], lineplot.YAxis.TYPE, {
        location: "left",
      });
      sources[key] = windows.map((w, i) => {
        const x = telemTest.source<[bounds.Bounds, MultiSeries]>([
          absolute(w),
          new MultiSeries(),
        ]);
        x.edge = w.edge;
        stack.driver.update([...base, key, "y1", `l${i}`], line.Line.TYPE, {
          x: {
            type: telemTest.TestSource.TYPE,
            props: { testId: x.id },
            variant: "source",
            valueType: "series",
          },
          y: telemTest.seriesSpec([0, 1]),
          color: "#ff0000",
        });
        return x;
      });
    });
    const plot = stack.driver.find<lineplot.LinePlot>(base);
    const frame = (): void => recorder.renderLast(lineplot.LinePlot.TYPE);
    const xAxis = (key: string) => stack.driver.find<lineplot.XAxis>([...base, key]);
    frame();
    return {
      plot,
      setXAxis,
      /** Sets the state of the plot, and draws a frame. */
      set: (next: Record<string, unknown>): void => {
        set(next);
        frame();
      },
      /** Sets the state of the plot, and draws no frame. */
      setOnly: set,
      /** Moves window i of an axis, and draws a frame. */
      move: (w: Window, i = 0, key = "x1"): void => {
        sources[key][i].edge = w.edge;
        sources[key][i].setValue([absolute(w), new MultiSeries()]);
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

    it("should give the box of a view across the current home view", () => {
      const p = mount({ x1: [rolling(100)] });
      const stays = view(0.2, 0.4);
      p.set({ viewport: stays });
      p.move(rolling(130));
      const home = box.xBounds(p.plot.getHomeViewport(stays));
      expect(home.lower).toBeCloseTo(-0.1);
      expect(home.upper).toBeCloseTo(0.1);
    });

    it("should give the same box for a plot with no live window", () => {
      const p = mount({ x1: [{ lower: 0, upper: 100 }] });
      const zoomed = view(0.2, 0.4);
      p.set({ viewport: zoomed });
      expect(p.plot.getHomeViewport(zoomed)).toEqual(zoomed);
    });
  });
});
