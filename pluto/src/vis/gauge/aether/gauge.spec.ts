// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, TimeSpan, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { diagram } from "@/vis/diagram/aether";
import { gauge } from "@/vis/gauge/aether";
import { canvasTest } from "@/vis/render/testutil";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);

const BOX = box.construct({ x: 0, y: 0 }, { width: 200, height: 200 });
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });

interface SetupOptions {
  value?: number;
  state?: Record<string, unknown>;
  seriesColors?: color.Color[];
}

// Mounts a Gauge in a Diagram under the real provider stack with a recording render
// context, and draws the first frame. No render loop runs in tests: `draw` runs one
// Diagram frame, the way the loop would. Call `recorder.clear()` before `draw()` to
// isolate that frame's calls.
const setup = ({ value = 50, state = {}, seriesColors = [] }: SetupOptions = {}) => {
  const source = telemTest.source<number>(value);
  const recorder = canvasTest.record();
  const h = renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
    theming: { theme: THEME, fontURLs: [] },
    series: { colors: seriesColors },
    render: recorder,
    registry: gauge.REGISTRY,
    children: {
      g: {
        type: gauge.Gauge.TYPE,
        state: gauge.Gauge.z.parse({
          box: BOX,
          telem: telemTest.numberSourceSpec(source),
          ...state,
        }),
      },
    },
  });
  const draw = (): void => {
    h.component.render();
  };
  draw();
  return { h, component: h.child<gauge.Gauge>("g"), source, recorder, draw };
};

// The gauge draws on the upper canvas.
const styles = (recorder: canvasTest.Recorder, prop: string): string[] =>
  recorder.upper2d.calls
    .filter((c) => c.op === `set:${prop}`)
    .map((c) => c.args[0] as string);

// The end angle of the value arc, the last arc the gauge draws.
const valueEnd = (recorder: canvasTest.Recorder): number =>
  recorder.upper2d.calls.filter((c) => c.op === "arc").at(-1)?.args[4] as number;

const ZOOM = 2;
// The context transform a diagram zoom of ZOOM sets at a device pixel ratio of 1.
const ZOOMED = [2, 0, 0, 2, 0, 0];

describe("gauge/aether/Gauge", () => {
  describe("color", () => {
    it("should stroke the arc with the first series color while its color is absent", () => {
      const first = color.construct("#20a4f3");
      const { recorder } = setup({ seriesColors: [first, color.construct("#ff0000")] });
      expect(styles(recorder, "strokeStyle")).toContain(color.hex(first));
    });
  });

  describe("text", () => {
    it("should draw the value with tabular digits", () => {
      const { recorder } = setup({ value: 50 });
      expect(canvasTest.fontOf(recorder, "50.00")).toContain("Inter Tabular");
    });

    it("should draw the value at its precision and notation", () => {
      const { recorder } = setup({
        value: 50,
        state: { precision: 1, notation: "scientific" },
      });
      const texts = recorder.upper2d.calls
        .filter(({ op }) => op === "fillText")
        .map(({ args }) => args[0]);
      expect(texts).toContain("5.0\u1d071");
    });
  });

  describe("units", () => {
    const textsOf = (recorder: canvasTest.Recorder) =>
      recorder.upper2d.calls
        .filter(({ op }) => op === "fillText")
        .map(({ args }) => args[0]);

    it("should draw the unit of its source over its own", () => {
      const { recorder, source, draw } = setup({ state: { units: "bar" } });
      expect(textsOf(recorder)).toContain("bar");
      recorder.clear();
      source.setShown({ unit: "psi", mismatched: true });
      draw();
      expect(textsOf(recorder)).toContain("psi");
      expect(textsOf(recorder)).not.toContain("bar");
    });

    it("should draw the number, and no level, when its unit does not convert", () => {
      const empty = setup({ value: NaN });
      const { recorder, source, draw } = setup({ value: 50 });
      expect(valueEnd(recorder)).not.toBe(valueEnd(empty.recorder));
      recorder.clear();
      source.setShown({ unit: "°C", mismatched: true });
      draw();
      expect(valueEnd(recorder)).toBe(valueEnd(empty.recorder));
      expect(textsOf(recorder)).toContain("50.00");
    });

    it("should round the bounds that a unit converted", () => {
      const { recorder } = setup({
        state: { bounds: { lower: 0, upper: 68.94757293168361 }, units: "bar" },
      });
      expect(textsOf(recorder)).toContain("0");
      expect(textsOf(recorder)).toContain("68.948");
    });
  });

  describe("value arc", () => {
    it("should measure the arc from a stored lower above the upper", () => {
      const reversed = setup({
        value: 25,
        state: { bounds: { lower: 100, upper: 0 } },
      });
      const ordered = setup({
        value: 75,
        state: { bounds: { lower: 0, upper: 100 } },
      });
      expect(valueEnd(reversed.recorder)).toBeCloseTo(valueEnd(ordered.recorder));
    });

    it("should leave the arc empty with no data", () => {
      const state = { bounds: { lower: -50, upper: 50 } };
      const none = setup({ value: NaN, state });
      const lower = setup({ value: -50, state });
      expect(valueEnd(none.recorder)).toBe(valueEnd(lower.recorder));
    });

    it("should fill the arc for an infinite value", () => {
      const infinite = setup({ value: Infinity });
      const upper = setup({ value: 100 });
      expect(valueEnd(infinite.recorder)).toBeCloseTo(valueEnd(upper.recorder));
    });
  });

  describe("viewport scale", () => {
    it("should draw its text and arcs through the viewport scale, then restore", () => {
      const { h, recorder, draw } = setup();
      h.setState((p) => ({ ...p, zoom: ZOOM }));
      recorder.clear();
      draw();
      const { draws, depth } = canvasTest.replayTransforms(recorder.upper2d.calls);
      expect(draws.filter(({ op }) => op === "fillText")).toHaveLength(4);
      expect(draws.filter(({ op }) => op === "arc")).toHaveLength(2);
      for (const { op, transform } of draws) expect(transform, op).toEqual(ZOOMED);
      expect(depth).toEqual(0);
    });

    it("should leave the canvas at identity for the next element", () => {
      const { h, recorder, draw } = setup();
      h.setState((p) => ({ ...p, zoom: ZOOM }));
      draw();
      recorder.upper2d.line({
        stroke: THEME.colors.gray.l5,
        lineWidth: 1,
        lineDash: 0,
        start: xy.ZERO,
        end: xy.construct(10, 10),
      });
      const { draws } = canvasTest.replayTransforms(recorder.upper2d.calls);
      expect(draws.at(-1)?.transform).toEqual(canvasTest.IDENTITY_TRANSFORM);
    });
  });

  describe("staleness", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it("should keep its own colors once the source goes quiet", () => {
      const { component, source, recorder, draw } = setup({
        state: { stalenessTimeout: TimeSpan.seconds(1).nanoseconds },
      });
      source.setValue(60);
      vi.advanceTimersByTime(1250);
      expect(component.state.stale).toBe(true);
      recorder.clear();
      draw();
      const warning = color.hex(THEME.colors.warning.m1);
      expect(styles(recorder, "fillStyle")).not.toContain(warning);
      expect(styles(recorder, "strokeStyle")).not.toContain(warning);
    });
  });
});
