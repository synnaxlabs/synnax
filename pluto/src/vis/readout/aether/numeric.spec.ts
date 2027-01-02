// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import {
  bounds,
  box,
  color,
  DataType,
  location,
  MultiSeries,
  type notation,
  scale,
  Series,
  type text,
  TimeRange,
  TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { type ProviderOptions, renderAether } from "@/testutil/internal";
import { diagram } from "@/vis/diagram/aether";
import { fade } from "@/vis/fade/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);

const BOX = box.construct({ x: 0, y: 0 }, { width: 200, height: 50 });
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });

interface SetupOptions {
  value?: number;
  state?: Record<string, unknown>;
  theme?: theme.Theme;
  render?: ProviderOptions["render"];
}

const decimals = (v: number): number => String(v).split(".")[1]?.length ?? 0;

// Mounts a Value in a Diagram under the real provider stack with a recording render
// context. It shows as many decimals as its first value has. The telem source is
// registered before mount so the telem TestFactory resolves it on the first
// afterUpdate. No render loop runs in tests: `draw` runs one Diagram frame, the way the
// loop would. Call `recorder.clear()` before `draw()` to isolate that frame's calls.
const setup = ({
  value: initialValue = NaN,
  state = {},
  theme = THEME,
  render,
}: SetupOptions = {}) => {
  const source = telemTest.source<number>(initialValue);
  const recorder = canvasTest.record();
  const parsed = readout.Numeric.z.parse({
    box: BOX,
    telem: telemTest.numberSourceSpec(source),
    precision: decimals(initialValue),
    ...state,
  });
  const h = renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
    theming: { theme, fontURLs: [] },
    render: render ?? recorder,
    registry: readout.REGISTRY,
    children: { v: { type: readout.Numeric.TYPE, state: parsed } },
  });
  return {
    h,
    component: h.child<readout.Numeric>("v"),
    source,
    recorder,
    draw: (): void => {
      h.component.render();
    },
  };
};

const drawCalls = (recorder: canvasTest.Recorder, op: string) =>
  recorder.upper2d.calls.filter((c) => c.op === op);

const fillTexts = (recorder: canvasTest.Recorder): string[] =>
  drawCalls(recorder, "fillText").map((c) => c.args[0] as string);

const fillStyles = (recorder: canvasTest.Recorder): string[] =>
  drawCalls(recorder, "set:fillStyle").map((c) => c.args[0] as string);

const { GLYPH_WIDTH, TEXT_HEIGHT } = canvasTest;
const BASE = THEME.sizes.base;
// The look of a value that sets none.
const LOOK = { size: 14, weight: 400 };
const LARGE = { size: 27, weight: 600 };
const FONT_HEIGHT = LOOK.size;

const fillTextAt = (
  recorder: canvasTest.Recorder,
  text: string,
): { x: number; y: number } | undefined => {
  const call = drawCalls(recorder, "fillText").find((c) => c.args[0] === text);
  if (call == null) return undefined;
  return { x: call.args[1] as number, y: call.args[2] as number };
};

const TELEM = telem.streamChannelValue({ channel: 0 });

const LAYOUT_CTX: Parameters<readout.Numeric["layout"]>[0] = {
  region: REGION,
  canvases: ["upper2d"],
  pointer: null,
  viewportScale: scale.XY.IDENTITY,
};

describe("readout/aether/Numeric", () => {
  describe("schema", () => {
    it("should apply defaults for unspecified fields", () => {
      const parsed = readout.Numeric.z.parse({ box: BOX, telem: TELEM });
      expect(parsed.precision).toBe(2);
      expect(parsed.stalenessTimeout).toBe(TimeSpan.seconds(30).nanoseconds);
      expect(parsed.minWidth).toBe(60);
      expect(parsed.notation).toBe("standard");
      expect(parsed.look).toEqual({ size: 14, weight: 400 });
      expect(parsed.location).toEqual({ x: "left", y: "center" });
      expect(parsed.clip).toBe(false);
    });

    it("should accept explicit overrides", () => {
      const parsed = readout.Numeric.z.parse({
        box: BOX,
        telem: TELEM,
        precision: 4,
        look: { size: 27, weight: 600 },
        clip: true,
        notation: "scientific",
      });
      expect(parsed.precision).toBe(4);
      expect(parsed.look).toEqual({ size: 27, weight: 600 });
      expect(parsed.clip).toBe(true);
      expect(parsed.notation).toBe("scientific");
    });
  });

  describe("telem", () => {
    it("should draw the current source value", () => {
      const { recorder, draw } = setup({ value: 42.5 });
      recorder.clear();
      draw();
      expect(fillTexts(recorder)).toContain("42.5");
    });

    it.each<[notation.Notation, number, number, string]>([
      ["standard", 2, 1234.5, "1234.50"],
      ["scientific", 1, 1234.5, "1.2\u1d073"],
      ["engineering", 0, 12345, "12\u1d073"],
    ])("should format a number in %s notation", (n, precision, sample, text) => {
      const { recorder, draw } = setup({
        value: sample,
        state: { notation: n, precision },
      });
      recorder.clear();
      draw();
      expect(fillTexts(recorder)).toEqual([text]);
    });

    it("should draw the value with tabular digits in the configured look", () => {
      const { recorder, draw } = setup({ value: 42.5, state: { look: LARGE } });
      recorder.clear();
      draw();
      expect(drawCalls(recorder, "set:font").at(-1)?.args[0]).toBe(
        theme.fontString(THEME, { ...LARGE, variant: "numeric" }),
      );
    });

    it("should ask the diagram for a frame when the source emits", () => {
      const { source, recorder } = setup({ value: 1 });
      recorder.clear();
      source.setValue(2);
      recorder.renderLast(diagram.Diagram.TYPE);
      expect(fillTexts(recorder)).toContain("2");
    });

    it("should ask for no frame while its text stays the same", () => {
      const { source, recorder } = setup({ value: 1, state: { precision: 2 } });
      source.setValue(1.001);
      recorder.clear();
      source.setValue(1.002);
      expect(recorder.loopCalls).toEqual([]);
      source.setValue(1.01);
      expect(recorder.loopCalls).toHaveLength(1);
    });

    it("should reflect a new value on the next explicit render", () => {
      const { source, recorder, draw } = setup({ value: 1 });
      source.setValue(999);
      recorder.clear();
      draw();
      expect(fillTexts(recorder)).toContain("999");
    });
  });

  describe("render", () => {
    it("should return early for a zero-area box", () => {
      const zero = box.construct({ x: 0, y: 0 }, { width: 0, height: 0 });
      const { recorder, draw } = setup({ value: 5, state: { box: zero } });
      recorder.clear();
      draw();
      expect(fillTexts(recorder)).toHaveLength(0);
    });

    it("should draw a negative sign as a separate call so digits stay aligned", () => {
      const { recorder, draw } = setup({ value: -5 });
      recorder.clear();
      draw();
      const texts = fillTexts(recorder);
      expect(texts).toContain("-");
      expect(texts).toContain("5");
      expect(texts).not.toContain("-5");
    });

    it("should scale the upper canvas before drawing", () => {
      const { recorder, draw } = setup({ value: 7 });
      recorder.clear();
      draw();
      const ops = recorder.upper2d.calls.map((c) => c.op);
      expect(ops.filter((op) => op === "setTransform")).toHaveLength(1);
      expect(ops.indexOf("setTransform")).toBeLessThan(ops.indexOf("fillText"));
    });

    it("should draw nothing on the lower canvas", () => {
      const { recorder, draw } = setup({ value: 1 });
      recorder.clear();
      draw();
      expect(recorder.lower2d.calls).toHaveLength(0);
    });
  });

  describe("geometry", () => {
    it("should position the value using the left label offset", () => {
      const { recorder, draw } = setup({ value: 5 });
      recorder.clear();
      draw();
      const at = fillTextAt(recorder, "5");
      expect(at?.x).toBeCloseTo(6 + FONT_HEIGHT * 0.75);
      expect(at?.y).toBeCloseTo(box.height(BOX) / 2 + TEXT_HEIGHT / 2);
    });

    it("should center the value horizontally when location.x is center", () => {
      const { recorder, draw } = setup({
        value: 5,
        state: { location: { x: "center", y: "center" } },
      });
      recorder.clear();
      draw();
      expect(fillTextAt(recorder, "5")?.x).toBeCloseTo(
        box.width(BOX) / 2 - GLYPH_WIDTH / 2,
      );
    });

    // The room of a text above and below its digits, and its distance from an edge.
    const ROOM = FONT_HEIGHT + BASE * 2;
    const INSET = 5;
    const SIDE = 6 + FONT_HEIGHT * 0.75;
    const right = box.width(BOX) - GLYPH_WIDTH - SIDE;
    const middle = box.width(BOX) / 2 - GLYPH_WIDTH / 2;
    const top = INSET + ROOM / 2 + TEXT_HEIGHT / 2;
    const center = box.height(BOX) / 2 + TEXT_HEIGHT / 2;
    const bottom = box.height(BOX) - INSET - ROOM / 2 + TEXT_HEIGHT / 2;

    const positionOf = (
      at: location.XY,
      b: box.Box = BOX,
    ): { x: number; y: number } | undefined => {
      const { recorder, draw } = setup({ value: 5, state: { location: at, box: b } });
      recorder.clear();
      draw();
      return fillTextAt(recorder, "5");
    };

    it.each<[string, location.XY, xy.XY]>([
      ["top left", location.TOP_LEFT, { x: SIDE, y: top }],
      ["top", location.TOP_CENTER, { x: middle, y: top }],
      ["top right", location.TOP_RIGHT, { x: right, y: top }],
      ["left", location.CENTER_LEFT, { x: SIDE, y: center }],
      ["center", location.CENTER, { x: middle, y: center }],
      ["right", location.CENTER_RIGHT, { x: right, y: center }],
      ["bottom left", location.BOTTOM_LEFT, { x: SIDE, y: bottom }],
      ["bottom", location.BOTTOM_CENTER, { x: middle, y: bottom }],
      ["bottom right", location.BOTTOM_RIGHT, { x: right, y: bottom }],
    ])("should place the value at the %s", (_, at, expected) => {
      const position = positionOf(at);
      expect(position?.x).toBeCloseTo(expected.x);
      expect(position?.y).toBeCloseTo(expected.y);
    });

    it("should center a value at the top of a box with no room to move it", () => {
      const short = box.construct({ x: 0, y: 0 }, { width: 200, height: ROOM - 4 });
      expect(positionOf(location.TOP_LEFT, short)?.y).toBeCloseTo(
        box.height(short) / 2 + TEXT_HEIGHT / 2,
      );
    });

    it("should draw the negative sign to the left of the first digit", () => {
      const { recorder, draw } = setup({ value: -5 });
      recorder.clear();
      draw();
      const sign = fillTextAt(recorder, "-");
      const digit = fillTextAt(recorder, "5");
      expect(sign?.x).toBeCloseTo((digit?.x ?? 0) - FONT_HEIGHT * 0.6);
      expect(sign?.y).toBeCloseTo(digit?.y ?? 0);
      expect(sign?.x ?? 0).toBeLessThan(digit?.x ?? 0);
    });
  });

  describe("sparkline", () => {
    // Serves three points, one second apart.
    const createPoints = (): telemTest.TestSource<[bounds.Bounds, MultiSeries]> => {
      const series = new Series({
        data: new Float64Array([1, 2, 3]),
        timeRange: new TimeRange(0, 1),
      });
      const source = telemTest.source<[bounds.Bounds, MultiSeries]>([
        series.bounds,
        new MultiSeries([series]),
      ]);
      const stamps = [1, 2, 3].map((s) => TimeStamp.seconds(s).valueOf());
      source.time = new MultiSeries([
        new Series({ data: new BigInt64Array(stamps), dataType: DataType.TIMESTAMP }),
      ]);
      return source;
    };

    const points = (): telem.SeriesSourceSpec =>
      telemTest.seriesSourceSpec(createPoints());

    const sparkline = (): Record<string, unknown> => ({
      average: points(),
      extremes: points(),
      timeSpan: TimeSpan.seconds(3).nanoseconds,
    });

    it("should draw the line, then the number", () => {
      const { recorder, draw } = setup({
        value: 5,
        state: { sparkline: sparkline() },
      });
      recorder.clear();
      draw();
      const ops = recorder.upper2d.calls.map(({ op }) => op);
      expect(ops).toContain("stroke");
      expect(ops.indexOf("fillText")).toBeGreaterThan(ops.lastIndexOf("stroke"));
    });

    it("should draw the line at the opacity of a faded value", () => {
      const { recorder, draw } = setup({
        value: 5,
        state: { sparkline: sparkline(), faded: true },
      });
      recorder.clear();
      draw();
      const calls = recorder.upper2d.calls.filter(
        ({ op }) => op === "set:globalAlpha" || op === "stroke",
      );
      expect(calls[0]).toEqual({ op: "set:globalAlpha", args: [fade.STRENGTH] });
      expect(calls.slice(1).map(({ op }) => op)).toEqual(["stroke"]);
    });

    it("should keep the area under the line clear of a footer", () => {
      const footer = 8;
      const { recorder, draw } = setup({
        value: 5,
        state: { footer, sparkline: { ...sparkline(), overlaid: true, filled: true } },
      });
      recorder.clear();
      draw();
      const ys = drawCalls(recorder, "lineTo").map(({ args }) => args[1] as number);
      expect(Math.max(...ys)).toBe(box.bottom(BOX) - footer);
    });

    it("should read no points before it draws", () => {
      const average = createPoints();
      const read = vi.spyOn(average, "value");
      const { draw } = setup({
        value: 5,
        state: {
          sparkline: { ...sparkline(), average: telemTest.seriesSourceSpec(average) },
        },
      });
      expect(read).not.toHaveBeenCalled();
      draw();
      expect(read).toHaveBeenCalled();
    });

    it("should keep the number in place", () => {
      const plain = setup({ value: 5 });
      plain.draw();
      const lined = setup({ value: 5, state: { sparkline: sparkline() } });
      lined.draw();
      expect(fillTextAt(lined.recorder, "5")).toEqual(fillTextAt(plain.recorder, "5"));
    });

    it("should draw the number in its own font after marks in another", () => {
      const { recorder, draw } = setup({
        value: 5,
        state: { sparkline: { ...sparkline(), region: BOX, marked: true } },
      });
      recorder.clear();
      draw();
      expect(fillTexts(recorder)).toEqual(["3", "1", "5"]);
      const fonts = drawCalls(recorder, "set:font").map(({ args }) => args[0]);
      expect(new Set(fonts).size).toBe(2);
    });

    it("should report the room that the marks take", () => {
      const { component, draw, h } = setup({
        value: 5,
        state: { sparkline: { ...sparkline(), region: BOX, marked: true } },
      });
      draw();
      expect(component.state.gutter).toBeGreaterThan(0);
      h.setChildState("v", readout.Numeric.TYPE, {
        ...component.state,
        sparkline: undefined,
      });
      draw();
      expect(component.state.gutter).toBe(0);
    });

    describe("missing", () => {
      const setupEmpty = () => {
        const average = createPoints();
        const full = average.value().data;
        average.setValue([bounds.INVALID, new MultiSeries()]);
        const { component, draw, source } = setup({
          state: {
            sparkline: { ...sparkline(), average: telemTest.seriesSourceSpec(average) },
          },
        });
        return { component, draw, source, fill: () => average.setValue(full) };
      };

      it("should report that a channel has no samples, until one arrives", () => {
        const { component, draw, fill } = setupEmpty();
        expect(component.state.missing).toBeUndefined();
        draw();
        expect(component.state.missing).toBe("samples");
        fill();
        draw();
        expect(component.state.missing).toBeUndefined();
      });

      it("should report that a channel with a sample has no numbers", () => {
        const { component, draw, source } = setupEmpty();
        source.setValue(NaN);
        draw();
        expect(component.state.missing).toBe("numbers");
      });
    });

    it("should draw nothing once its state drops the sparkline", () => {
      const { h, recorder, draw } = setup({
        value: 5,
        state: { sparkline: sparkline() },
      });
      draw();
      expect(drawCalls(recorder, "stroke")).not.toHaveLength(0);
      const { state } = h.child<readout.Numeric>("v");
      h.setChildState("v", readout.Numeric.TYPE, { ...state, sparkline: undefined });
      recorder.clear();
      draw();
      expect(drawCalls(recorder, "stroke")).toHaveLength(0);
      expect(fillTexts(recorder)).toContain("5");
    });
  });

  describe("ambient canvas text state", () => {
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    // The text alignment and baseline that a gauge or a scale symbol can leave on the
    // shared canvas.
    const glyphsAfter = (
      align: CanvasTextAlign,
      baseline: CanvasTextBaseline = "alphabetic",
    ): xy.XY[] => {
      const surface = canvasTest.atlasSurface();
      const { draw } = setup({ value: 72.55, render: surface.context });
      surface.canvas.textAlign = align;
      surface.canvas.textBaseline = baseline;
      surface.clear();
      draw();
      return surface.glyphs();
    };

    it("should draw the value in the same place whatever text state the canvas holds", () => {
      const pinned = glyphsAfter("start");
      expect(pinned).toHaveLength("72.55".length);
      expect(glyphsAfter("center", "middle")).toEqual(pinned);
      expect(glyphsAfter("right", "top")).toEqual(pinned);
    });

    it("should draw the value from the left label offset", () => {
      const [first] = glyphsAfter("center", "middle");
      expect(first.x).toBeCloseTo(6 + FONT_HEIGHT * 0.75);
    });

    it("should center the value's ink on the box", () => {
      const [first] = glyphsAfter("start");
      const baseline = first.y + canvasTest.ATLAS_BASELINE_OFFSET;
      expect(baseline - canvasTest.ATLAS_INK_HEIGHT / 2).toBeCloseTo(
        box.height(BOX) / 2,
      );
    });
  });

  describe("width", () => {
    it("should grow width to at least minWidth on first render", () => {
      const { component, draw } = setup({ value: 1 });
      draw();
      expect(component.state.width).toBeGreaterThanOrEqual(60);
    });

    it("should grow width beyond minWidth for a long value", () => {
      const { component, draw } = setup({ value: 1e18 });
      draw();
      expect(component.state.width).toBeGreaterThan(60);
    });

    it("should grow width when the value gets longer", () => {
      const { component, source, draw } = setup({ value: 1 });
      draw();
      const before = component.state.width ?? 0;
      source.setValue(1e18);
      draw();
      expect(component.state.width ?? 0).toBeGreaterThan(before);
    });

    it("should shrink width when the value gets much shorter", () => {
      const { component, source, draw } = setup({ value: 1e18 });
      draw();
      const before = component.state.width ?? 0;
      source.setValue(1);
      draw();
      expect(component.state.width ?? 0).toBeLessThan(before);
    });

    it("should leave width unchanged when the value is stable", () => {
      const { component, source, draw } = setup({ value: 12345 });
      draw();
      const before = component.state.width;
      source.setValue(12345);
      draw();
      expect(component.state.width).toBe(before);
    });
  });

  describe("placeholder", () => {
    it("should draw no text for an empty value with no placeholder", () => {
      const { recorder, draw } = setup({ value: NaN });
      recorder.clear();
      draw();
      expect(fillTexts(recorder).join("")).toBe("");
    });

    it("should draw the placeholder in the rest gray while the value is empty", () => {
      const { recorder, draw } = setup({ value: NaN, state: { placeholder: "--" } });
      recorder.clear();
      draw();
      expect(fillTexts(recorder)).toContain("--");
      const styles = fillStyles(recorder);
      expect(styles).toContain(color.hex(THEME.colors.gray.l9));
      expect(styles).not.toContain(color.hex(THEME.colors.gray.l11));
    });

    it("should draw the placeholder in the quiet color of a dark fill", () => {
      const fill = color.construct("#1a1a1a");
      const { recorder, draw } = setup({
        value: NaN,
        state: { placeholder: "--", fill },
      });
      recorder.clear();
      draw();
      expect(fillStyles(recorder)).toContain(color.hex(theme.mutedTextOn(THEME, fill)));
    });

    it("should draw the value in its own color once the source sends one", () => {
      const { source, recorder, draw } = setup({
        value: NaN,
        state: { placeholder: "--", precision: 1 },
      });
      source.setValue(-4.2);
      recorder.clear();
      draw();
      const texts = fillTexts(recorder);
      expect(texts).not.toContain("--");
      expect(texts).toContain("4.2");
      expect(fillStyles(recorder)).toContain(color.hex(THEME.colors.gray.l11));
    });
  });

  describe("text color", () => {
    it("should use the high-contrast gray when no color is set", () => {
      const { recorder, draw } = setup({ value: 1 });
      recorder.clear();
      draw();
      expect(fillStyles(recorder)).toContain(color.hex(THEME.colors.gray.l11));
    });

    it("should honor a legible custom color", () => {
      const custom = color.construct("#ffffff");
      const { recorder, draw } = setup({
        value: 1,
        state: { look: { ...LOOK, color: custom } },
      });
      recorder.clear();
      draw();
      expect(fillStyles(recorder)).toContain(color.hex(custom));
    });

    it("should swap an illegible custom color for the high-contrast gray", () => {
      const illegible = THEME.colors.gray.l0;
      const { recorder, draw } = setup({
        value: 1,
        state: { look: { ...LOOK, color: illegible } },
      });
      recorder.clear();
      draw();
      const styles = fillStyles(recorder);
      expect(styles).toContain(color.hex(THEME.colors.gray.l11));
      expect(styles).not.toContain(color.hex(illegible));
    });

    it("should swap a custom color below a 1.5 contrast ratio", () => {
      const low = THEME.colors.gray.l4;
      expect(color.contrast(THEME.colors.gray.l0, low)).toBeLessThan(1.5);
      const { recorder, draw } = setup({
        value: 1,
        state: { look: { ...LOOK, color: low } },
      });
      recorder.clear();
      draw();
      const styles = fillStyles(recorder);
      expect(styles).toContain(color.hex(THEME.colors.gray.l11));
      expect(styles).not.toContain(color.hex(low));
    });

    it("should honor a custom color above a 1.5 contrast ratio", () => {
      const high = THEME.colors.gray.l6;
      expect(color.contrast(THEME.colors.gray.l0, high)).toBeGreaterThan(1.5);
      const { recorder, draw } = setup({
        value: 1,
        state: { look: { ...LOOK, color: high } },
      });
      recorder.clear();
      draw();
      expect(fillStyles(recorder)).toContain(color.hex(high));
    });

    const { l0, l11 } = THEME.colors.gray;

    it.each([
      ["keep a color that reads on the fill", l0, l11, l0],
      ["swap a color that only reads on the background", l11, l11, l0],
      ["read a clear fill as the background", l0, color.setOpacity(l11, 0.02), l11],
      ["swap a color the theme hides", l0, color.setOpacity(l11, 0.3), l11],
      ["turn light on a dark fill with no color", undefined, l11, l0],
      ["keep the theme's gray on a light fill with no color", undefined, l0, l11],
    ])("should %s", (_, textColor, fill, expected) => {
      const { recorder, draw } = setup({
        value: 1,
        state: { look: { ...LOOK, color: textColor }, fill },
      });
      recorder.clear();
      draw();
      expect(fillStyles(recorder)).toContain(color.hex(expected));
    });

    it("should follow the fill when it changes", () => {
      const { h, component, recorder, draw } = setup({ value: 1 });
      h.setChildState("v", readout.Numeric.TYPE, { ...component.state, fill: l11 });
      recorder.clear();
      draw();
      expect(fillStyles(recorder)).toContain(color.hex(l0));
    });
  });

  describe("group", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    const EDGE = 2 * BASE;

    // Shows a number the way a readout does, and returns where each text draws.
    const show = (
      initial: number,
      group: Record<string, unknown> = { width: 200 },
      {
        notation: n = "standard",
        precision = 2,
        level = "p",
        x: at = "center",
        side,
      }: {
        notation?: notation.Notation;
        precision?: number;
        level?: text.Level;
        x?: location.XY["x"];
        side?: number;
      } = {},
    ) => {
      const s = setup({
        value: initial,
        state: {
          notation: n,
          precision,
          level,
          group,
          location: { x: at, y: "center" },
          side,
        },
      });
      const frame = () => {
        s.recorder.clear();
        s.draw();
        const texts = fillTexts(s.recorder);
        const shown = texts.at(-1) ?? "";
        const x = fillTextAt(s.recorder, shown)?.x ?? NaN;
        const point = x + shown.search(/[.\u1d07]|$/) * GLYPH_WIDTH;
        return { texts, shown, x, point, state: s.component.state };
      };
      const set = (v: number) => {
        s.source.setValue(v);
        return frame();
      };
      return { frame, set, source: s.source, recorder: s.recorder };
    };

    it("should draw the number in the middle of its host", () => {
      const { x, state } = show(1.5).frame();
      expect(x).toBe((200 - 4 * GLYPH_WIDTH) / 2);
      expect(state.width).toBe(200);
      expect(state.groupWidth).toBe(200);
    });

    it("should center the number and its units as one", () => {
      const units = 3 * GLYPH_WIDTH + BASE;
      const { x, state } = show(1.5, { width: 200, units: "psi" }).frame();
      expect(x).toBe((200 - 4 * GLYPH_WIDTH - units) / 2);
      expect(state.width).toBe(Math.ceil(x + 4 * GLYPH_WIDTH));
      expect(state.groupWidth).toBe(200);
    });

    it("should leave the negative sign out of the centering", () => {
      const plain = show(1.5).frame();
      const { texts, x } = show(-1.5).frame();
      expect(texts).toEqual(["-", "1.50"]);
      expect(x).toBe(plain.x);
    });

    it("should hold the decimal point still as the number gets shorter", () => {
      const { frame, set } = show(100);
      const { point } = frame();
      expect(set(99.99).point).toBe(point);
      expect(set(1).point).toBe(point);
      expect(set(-10).point).toBe(point);
    });

    it("should center again ten seconds after the last longer number", () => {
      const { frame, set } = show(100);
      const { point } = frame();
      vi.advanceTimersByTime(9_900);
      expect(set(1.5).point).toBe(point);
      vi.advanceTimersByTime(200);
      expect(set(1.5).x).toBe(show(1.5).frame().x);
    });

    it("should hold the place of a number that kept arriving, frames or not", () => {
      const { frame, set, source, recorder } = show(100);
      const { point } = frame();
      source.setValue(100);
      recorder.clear();
      for (let i = 0; i < 12; i++) {
        vi.advanceTimersByTime(1_000);
        source.setValue(100);
      }
      expect(recorder.loopCalls).toEqual([]);
      expect(set(1.5).point).toBe(point);
    });

    it("should let the place of a number go while only NaN arrives", () => {
      const { frame, set, source } = show(100);
      frame();
      set(NaN);
      for (let i = 0; i < 12; i++) {
        vi.advanceTimersByTime(1_000);
        source.setValue(NaN);
      }
      expect(set(1.5).x).toBe(show(1.5).frame().x);
    });

    it("should ask for a frame to center again when no more numbers arrive", () => {
      const { frame, set, recorder } = show(100);
      frame();
      vi.advanceTimersByTime(1_000);
      set(1.5);
      vi.advanceTimersByTime(8_500);
      recorder.clear();
      vi.advanceTimersByTime(400);
      expect(recorder.loopCalls).toHaveLength(0);
      vi.advanceTimersByTime(200);
      expect(recorder.loopCalls).toHaveLength(1);
      expect(frame().x).toBe(show(1.5).frame().x);
      recorder.clear();
      vi.advanceTimersByTime(20_000);
      expect(recorder.loopCalls).toHaveLength(0);
    });

    it("should ask for a frame when the room of an exponent expires first", () => {
      const { frame, set, recorder } = show(
        1e-12,
        { width: 400 },
        {
          notation: "engineering",
        },
      );
      frame();
      vi.advanceTimersByTime(2_000);
      set(1e-6);
      vi.advanceTimersByTime(3_000);
      set(100e3);
      vi.advanceTimersByTime(1_000);
      set(1e3);
      vi.advanceTimersByTime(4_000);
      expect(recorder.loopCalls).toHaveLength(1);
      frame();
      // Passes the frame that the readout asks for when it goes stale.
      vi.advanceTimersByTime(1_500);
      recorder.clear();
      vi.advanceTimersByTime(600);
      expect(recorder.loopCalls).toHaveLength(1);
    });

    it("should hold the number still as its exponent gets shorter", () => {
      const { frame, set } = show(0.997, undefined, { notation: "scientific" });
      const { x, shown } = frame();
      expect(shown).toBe("9.97\u1d07-1");
      const next = set(1);
      expect(next.shown).toBe("1.00\u1d070");
      expect(next.x).toBe(x);
    });

    it("should center the placeholder", () => {
      const { recorder, draw } = setup({
        value: NaN,
        state: {
          placeholder: "--",
          group: { width: 200 },
          location: location.CENTER,
        },
      });
      recorder.clear();
      draw();
      expect(fillTextAt(recorder, "--")?.x).toBe(100 - GLYPH_WIDTH);
    });

    describe("units", () => {
      it("should report the unit of its source, and when it must show", () => {
        const { frame, source } = show(1.5, { width: 200, units: "bar" });
        expect(frame().state).toMatchObject({ unitsRequired: false });
        expect(frame().state.units).toBeUndefined();
        source.setShown({ unit: "psi", converted: true, mismatched: false });
        expect(frame().state).toMatchObject({ units: "psi", unitsRequired: true });
        source.setShown({ unit: "°C", converted: false, mismatched: true });
        expect(frame().state).toMatchObject({ units: "°C", unitsRequired: true });
        source.setShown({ unit: "bar", converted: false, mismatched: false });
        expect(frame().state).toMatchObject({ units: "bar", unitsRequired: false });
      });

      it.each([
        { name: "no unit while it draws no text", placeholder: "", units: undefined },
        { name: "its unit beside a placeholder", placeholder: "--", units: "psi" },
      ])("should report $name", ({ placeholder, units }) => {
        const { source, component, draw } = setup({
          value: 1.5,
          state: { placeholder, group: { width: 200 } },
        });
        source.setShown({ unit: "psi" });
        draw();
        expect(component.state.units).toBe("psi");
        source.setValue(NaN);
        draw();
        expect(component.state.units).toBe(units);
      });

      it("should keep room for the unit of its source, not for the one it was given", () => {
        const { frame, source } = show(1.5, { width: 200, units: "m" });
        const { x } = frame();
        source.setShown({ unit: "psi", converted: true });
        expect(frame().x).toBe(x - GLYPH_WIDTH);
      });

      it("should center again at once when the unit changes", () => {
        const { set, frame, source } = show(1000, { width: 200, units: "psi" });
        source.setShown({ unit: "psi" });
        frame();
        source.setShown({ unit: "bar", converted: true });
        const fresh = show(68.95, { width: 200, units: "bar" }).frame();
        expect(set(68.95).x).toBe(fresh.x);
      });

      it("should draw an optional group only while its units must show", () => {
        const group = { width: 200, units: "psi", optional: true };
        const { frame, source } = show(1.5, group);
        const alone = show(1.5, undefined).frame();
        expect(frame().state.groupWidth).toBeUndefined();
        source.setShown({ unit: "psi", converted: true });
        expect(frame().state.groupWidth).toBe(200);
        expect(frame().x).toBeLessThan(alone.x);
        source.setShown({ unit: "psi", converted: false });
        expect(frame().state.groupWidth).toBeUndefined();
      });
    });

    describe("at a side", () => {
      const UNITS = 3 * GLYPH_WIDTH + BASE;
      const group = { width: 200, units: "psi" };

      it("should end the units that far from the right", () => {
        const { x, state } = show(1.5, group, { x: "right", side: 9 }).frame();
        expect(x + 4 * GLYPH_WIDTH + UNITS).toBe(200 - 9);
        expect(state.width).toBe(Math.ceil(x + 4 * GLYPH_WIDTH));
        expect(state.groupWidth).toBe(200);
      });

      it("should end every number at one place on the right", () => {
        const { frame, set } = show(1.5, group, { x: "right", side: 9 });
        const { x } = frame();
        expect(set(-123.45).x).toBe(x - 2 * GLYPH_WIDTH);
        expect(set(1.5).x).toBe(x);
      });

      it("should start the number that far from the left", () => {
        const { x } = show(1.5, group, { x: "left", side: 18 }).frame();
        expect(x).toBe(18);
      });

      it("should start a number with units where one with none starts", () => {
        const { recorder, draw } = setup({ value: 1.5 });
        draw();
        const alone = fillTextAt(recorder, "1.5")?.x;
        expect(show(1.5, group, { x: "left", precision: 1 }).frame().x).toBe(alone);
      });

      it.each([
        { name: "with units in a set width", shape: group },
        { name: "with no units and no width", shape: {} },
      ])("should hold the decimal point still on the left $name", ({ shape }) => {
        const { frame, set } = show(100, shape, { x: "left" });
        const { point } = frame();
        expect(set(1).point).toBe(point);
      });

      it.each(["left", "right"] as const)(
        "should drop the decimals that do not fit on the %s",
        (x) => {
          // Holds five characters between its side and the far edge.
          const width = 5 * GLYPH_WIDTH + EDGE + 9;
          const { frame, set } = show(12.34, { width }, { x, side: 9 });
          expect(frame().shown).toBe("12.34");
          const { shown, state } = set(123.45);
          expect(shown).toBe("123.5");
          expect(state.groupWidth).toBe(width);
        },
      );
    });

    describe("a set width", () => {
      // Holds five characters.
      const group = { width: 5 * GLYPH_WIDTH + 2 * EDGE };

      it("should drop the decimals that do not fit", () => {
        const { frame, set } = show(12.34, group);
        expect(frame().shown).toBe("12.34");
        expect(set(123.45).shown).toBe("123.5");
        const { shown, state } = set(12345.6);
        expect(shown).toBe("12346");
        expect(state.groupWidth).toBe(group.width);
      });

      it("should round the sample, not the text it replaces", () => {
        // At two decimals the sample shows as 100.25, which rounds to 100.3.
        expect(show(100.249, group).frame().shown).toBe("100.2");
      });

      it("should follow a sample whose uncut text stays the same", () => {
        // Both show as 100.25 at two decimals, and as 100.2 and 100.3 at one.
        const { frame, set, recorder } = show(100.2499, group);
        frame();
        set(100.2499);
        recorder.clear();
        set(100.2501);
        expect(frame().shown).toBe("100.3");
      });

      it("should drop the sign of a number that rounds to zero", () => {
        const narrow = { width: GLYPH_WIDTH + 2 * EDGE };
        expect(show(-0.04, narrow).frame().texts).toEqual(["0"]);
      });

      it("should bring the decimals back ten seconds after the long number", () => {
        const { frame, set } = show(12345.6, group);
        expect(frame().shown).toBe("12346");
        expect(set(12.34).shown).toBe("12");
        vi.advanceTimersByTime(10_100);
        expect(set(12.34).shown).toBe("12.34");
      });

      it("should widen its host for whole digits that do not fit", () => {
        const { shown, state } = show(1234567.8, group).frame();
        expect(shown).toBe("1234568");
        expect(state.groupWidth).toBe(7 * GLYPH_WIDTH + 2 * EDGE);
      });
    });

    describe("no width", () => {
      it.each<[notation.Notation, number, number]>([
        ["standard", 0, 4],
        ["standard", 1, 5],
        ["standard", 2, 5],
        ["standard", 4, 6],
        ["scientific", 2, 8],
        ["engineering", 1, 9],
      ])("should fit the format %s with %d decimals", (n, precision, characters) => {
        const { state } = show(1, {}, { notation: n, precision }).frame();
        expect(state.groupWidth).toBe(characters * GLYPH_WIDTH + 2 * EDGE);
      });

      it("should keep the decimals of a longer number and widen its host", () => {
        const { frame, set } = show(1, {});
        const { groupWidth = NaN } = frame().state;
        const { shown, state } = set(1234567.89);
        expect(shown).toBe("1234567.89");
        expect(state.groupWidth).toBe(groupWidth + 5 * GLYPH_WIDTH);
      });

      it.each<[string, bounds.Bounds, number, number]>([
        ["the upper end", { lower: 0, upper: 100 }, 1, 5],
        ["the lower end", { lower: -1000, upper: 10 }, 0, 4],
        ["one digit", { lower: 0, upper: 1 }, 2, 4],
      ])("should fit %s of a range", (_, range, precision, characters) => {
        const { state } = show(0.5, { range }, { precision }).frame();
        const edge = range.lower < 0 ? EDGE : 1.5 * BASE;
        expect(state.groupWidth).toBe(characters * GLYPH_WIDTH + 2 * edge);
      });

      it("should hold an exponent that the ends of its range do not have", () => {
        const range = { lower: 0, upper: 100 };
        const { frame, set } = show(100, { range }, { notation: "scientific" });
        const { groupWidth } = frame().state;
        expect(set(0.001).state.groupWidth).toBe(groupWidth);
      });

      it.each<[text.Level, string, bounds.Bounds | undefined]>([
        ["h1", "no range", undefined],
        ["h4", "no range", undefined],
        ["h1", "a range with negative numbers", { lower: -100, upper: 100 }],
        ["h1", "a range with no negative number", { lower: 0, upper: 100 }],
        ["h4", "a range with no negative number", { lower: 0, upper: 100 }],
      ])(
        "should keep the sign of a number in an %s host with %s",
        (level, _, range) => {
          const { frame, recorder } = show(-100, { range }, { level });
          expect(frame().texts).toEqual(["-", "100.00"]);
          // The glyph of the sign starts at least a pixel after its origin.
          expect(fillTextAt(recorder, "-")?.x).toBeGreaterThan(-1);
        },
      );

      it("should widen its host for a number outside its range", () => {
        const { frame, set } = show(50, { range: { lower: 0, upper: 100 } });
        const { groupWidth = NaN } = frame().state;
        expect(set(12345).state.groupWidth).toBe(groupWidth + 2 * GLYPH_WIDTH);
      });
    });
  });

  describe("staleness", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it("should use the staleness color once the source goes quiet", () => {
      const stale = color.construct("#ff0000");
      const { source, recorder, draw } = setup({
        state: {
          stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
          stalenessColor: stale,
        },
      });
      source.setValue(1);
      vi.advanceTimersByTime(1250);
      recorder.clear();
      draw();
      expect(fillStyles(recorder)).toContain(color.hex(stale));
    });

    it("should keep its own color when no staleness color is set", () => {
      const { component, source, recorder, draw } = setup({
        state: { stalenessTimeout: TimeSpan.seconds(1).nanoseconds },
      });
      source.setValue(1);
      vi.advanceTimersByTime(1250);
      expect(component.state.stale).toBe(true);
      recorder.clear();
      draw();
      expect(fillStyles(recorder)).not.toContain(color.hex(THEME.colors.warning.m1));
    });
  });

  describe("side", () => {
    it.each([
      ["left", box.left(BOX) + 18],
      ["right", box.right(BOX) - 18 - GLYPH_WIDTH],
    ] as const)("should put a number on the %s that far from its side", (x, at) => {
      const { recorder, draw } = setup({
        value: 5,
        state: { side: 18, location: { x, y: "center" } },
      });
      draw();
      expect(fillTextAt(recorder, "5")?.x).toBeCloseTo(at);
    });
  });

  describe("footer", () => {
    // The bottom of the number, which draws from its baseline.
    const bottomOf = (height: number, state: Record<string, unknown>): number => {
      const { recorder, draw } = setup({
        value: 1,
        state: { box: box.construct(xy.ZERO, 200, height), ...state },
      });
      recorder.clear();
      draw();
      const at = fillTextAt(recorder, "1");
      if (at == null) throw new Error("expected a number");
      return at.y;
    };

    it.each([
      ["center", 50],
      ["top", 50],
      ["top", 36],
    ])("should keep a number at the %s of %d px level with no footer", (y, height) => {
      const state = { location: { x: "left", y } };
      expect(bottomOf(height, { ...state, footer: 8 })).toBe(bottomOf(height, state));
    });

    it("should raise a number that would touch the footer", () => {
      const height = TEXT_HEIGHT + 10;
      expect(bottomOf(height, { footer: 8 })).toBe(height - 8 - 2);
      expect(bottomOf(height, {})).toBe(height - 5);
    });

    it("should never raise a number past the top of the box", () => {
      expect(bottomOf(TEXT_HEIGHT + 4, { footer: 8 })).toBe(TEXT_HEIGHT);
    });

    it("should measure a number at the bottom from the footer", () => {
      const state = { location: { x: "left", y: "bottom" } };
      expect(bottomOf(50, { ...state, footer: 8 })).toBe(bottomOf(50, state) - 8);
    });
  });

  describe("asked", () => {
    interface AskedOptions {
      asked?: { value: number; sends: number };
      state?: Record<string, unknown>;
      reported: number;
    }

    const setupAsked = ({ asked, state, reported }: AskedOptions) => {
      const s = setup({ value: reported, state: { asked, precision: 1, ...state } });
      const setState = (next: Record<string, unknown>): void =>
        s.h.setChildState("v", readout.Numeric.TYPE, { ...s.component.state, ...next });
      const layout = () => s.component.layout(LAYOUT_CTX);
      return { ...s, setState, layout, hasCheck: () => layout()?.check != null };
    };

    it("should draw no check without a request", () => {
      expect(setupAsked({ reported: 70 }).hasCheck()).toBe(false);
    });

    it("should draw a check after a number that is what was asked", () => {
      const { layout, recorder, draw } = setupAsked({
        reported: 70,
        asked: { value: 70, sends: 0 },
      });
      const l = layout();
      if (l?.check == null) throw new Error("expected a check");
      const text = l.position.x + l.text.length * GLYPH_WIDTH;
      expect(box.left(l.check)).toBeCloseTo(text + 5);
      expect(box.right(l.box)).toBe(box.right(l.check));
      recorder.clear();
      draw();
      expect(drawCalls(recorder, "stroke")).toHaveLength(1);
      expect(drawCalls(recorder, "set:strokeStyle")[0].args[0]).toBe(
        color.hex(THEME.colors.gray.l8),
      );
    });

    it("should compare what shows for a request that was there before it", () => {
      const s = setupAsked({ reported: 70, asked: { value: 70, sends: 0 } });
      s.source.setValue(70.04);
      expect(s.hasCheck()).toBe(true);
      s.source.setValue(70.2);
      expect(s.hasCheck()).toBe(false);
    });

    it("should come within 5% of a change that it saw begin", () => {
      const s = setupAsked({ reported: 0, asked: { value: 0, sends: 0 } });
      s.setState({ asked: { value: 100, sends: 1 } });
      s.source.setValue(94);
      expect(s.hasCheck()).toBe(false);
      s.source.setValue(96);
      expect(s.hasCheck()).toBe(true);
    });

    it("should measure a second request for the same value from its own start", () => {
      const s = setupAsked({ reported: 0, asked: { value: 0, sends: 0 } });
      s.setState({ asked: { value: 100, sends: 1 } });
      s.source.setValue(90);
      s.setState({ asked: { value: 100, sends: 2 } });
      s.source.setValue(96);
      expect(s.hasCheck()).toBe(false);
      s.source.setValue(99.6);
      expect(s.hasCheck()).toBe(true);
    });

    it("should keep where the change began while a person types another value", () => {
      const s = setupAsked({ reported: 0, asked: { value: 0, sends: 0 } });
      s.setState({ asked: { value: 100, sends: 1 } });
      s.source.setValue(96);
      s.setState({ asked: undefined });
      expect(s.hasCheck()).toBe(false);
      s.setState({ asked: { value: 100, sends: 1 } });
      expect(s.hasCheck()).toBe(true);
    });

    it("should draw no check after a stale number", () => {
      const s = setupAsked({ reported: 70, asked: { value: 70, sends: 0 } });
      s.setState({ stale: true });
      expect(s.hasCheck()).toBe(false);
    });
  });

  describe("sent", () => {
    const NOTHING = { value: null, sends: 0, waits: false };

    beforeEach(() => {
      vi.useFakeTimers();
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    const setupSent = (reported: number, state: Record<string, unknown> = {}) => {
      const s = setup({ value: reported, state: { sent: NOTHING, ...state } });
      const setState = (next: Record<string, unknown>): void =>
        s.h.setChildState("v", readout.Numeric.TYPE, { ...s.component.state, ...next });
      return {
        ...s,
        setState,
        send: (value: number, sends = 1) =>
          setState({ sent: { value, sends, waits: true } }),
        wait: () => s.component.state.wait,
      };
    };

    it("should report the wait for its number until the number arrives", () => {
      const s = setupSent(0);
      s.send(100);
      expect(s.wait()).toBe("idle");
      vi.advanceTimersByTime(200);
      expect(s.wait()).toBe("waiting");
      s.source.setValue(50);
      expect(s.wait()).toBe("waiting");
      s.source.setValue(97);
      expect(s.wait()).toBe("idle");
    });

    it("should report a number that did not move after 5 seconds", () => {
      const s = setupSent(0);
      s.send(100);
      vi.advanceTimersByTime(5000);
      expect(s.wait()).toBe("unapplied");
      s.source.setValue(100);
      expect(s.wait()).toBe("idle");
    });

    it("should keep its own phase over an old one that main sends back", () => {
      const s = setupSent(0);
      s.send(100);
      vi.advanceTimersByTime(200);
      s.setState({ wait: "idle" });
      expect(s.wait()).toBe("waiting");
    });

    it("should wait for nothing once its control takes no answer", () => {
      const s = setupSent(0);
      s.send(100);
      vi.advanceTimersByTime(200);
      s.setState({ sent: undefined });
      expect(s.wait()).toBe("idle");
      vi.advanceTimersByTime(10_000);
      expect(s.wait()).toBe("idle");
    });

    it("should end for a number that shows the same as the one sent", () => {
      const s = setupSent(0, { precision: 0 });
      s.send(0.6);
      vi.advanceTimersByTime(200);
      s.source.setValue(0.51);
      expect(s.wait()).toBe("idle");
    });

    it("should read a number that looks the same as the last one", () => {
      const s = setupSent(0, { precision: 0 });
      s.send(100);
      vi.advanceTimersByTime(200);
      s.source.setValue(94.6);
      expect(s.wait()).toBe("waiting");
      s.source.setValue(95.4);
      expect(s.wait()).toBe("idle");
    });

    it("should not wait on a number of another kind of unit", () => {
      const source = telemTest.source<number>(0);
      const reading = { ...source.value(), mismatched: true } as const;
      vi.spyOn(source, "value").mockReturnValue(reading);
      const s = setupSent(0, { telem: telemTest.numberSourceSpec(source) });
      s.send(100);
      vi.advanceTimersByTime(10_000);
      expect(s.wait()).toBe("idle");
    });

    it("should leave no timer after it is deleted", () => {
      const s = setupSent(0);
      s.send(100);
      expect(vi.getTimerCount()).toBeGreaterThan(0);
      s.h.deleteChild("v");
      expect(vi.getTimerCount()).toBe(0);
    });
  });

  describe("clip", () => {
    it("should restrict drawing to the box when clip is set", () => {
      const { recorder, draw } = setup({ value: 1, state: { clip: true } });
      recorder.clear();
      draw();
      expect(drawCalls(recorder, "scissor")).toHaveLength(1);
    });

    it("should not clip by default", () => {
      const { recorder, draw } = setup({ value: 1 });
      recorder.clear();
      draw();
      expect(drawCalls(recorder, "scissor")).toHaveLength(0);
    });

    it("should leave the clip region square by default", () => {
      const { recorder, draw } = setup({ value: 1, state: { clip: true } });
      recorder.clear();
      draw();
      expect(drawCalls(recorder, "scissor")[0].args[2]).toBeUndefined();
    });

    it("should round the clip region by borderRadius", () => {
      const radius = { topLeft: 0, topRight: 0, bottomRight: 6, bottomLeft: 0 };
      const { recorder, draw } = setup({
        value: 1,
        state: { clip: true, borderRadius: radius },
      });
      recorder.clear();
      draw();
      expect(drawCalls(recorder, "scissor")[0].args[2]).toEqual(radius);
    });
  });
});
