// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, scale as xScale, TimeSpan, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { diagram } from "@/vis/diagram/aether";
import { fade } from "@/vis/fade/aether";
import { canvasTest } from "@/vis/render/testutil";
import { scale } from "@/vis/scale/aether";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);

const BOX = box.construct({ x: 0, y: 0 }, { width: 60, height: 200 });
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });

const HORIZONTAL = box.construct({ x: 0, y: 0 }, { width: 200, height: 60 });

const GUTTER = scale.gutter({ showScale: true });

const ACCENT = color.construct("#00ff00");

const setup = (
  state: Record<string, unknown> = {},
  value = 50,
  seriesColors: color.Color[] = [],
) => {
  const source = telemTest.source<number>(value);
  const recorder = canvasTest.record();
  const h = renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
    theming: { theme: THEME, fontURLs: [] },
    series: { colors: seriesColors },
    render: recorder,
    registry: scale.REGISTRY,
    children: {
      s: {
        type: scale.Scale.TYPE,
        state: scale.Scale.z.parse({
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
  return { h, component: h.child<scale.Scale>("s"), recorder, source, draw };
};

const texts = (recorder: canvasTest.Recorder): string[] =>
  recorder.upper2d.calls
    .filter((c) => c.op === "fillText")
    .map((c) => c.args[0] as string);

// The along-axis coordinate of the tick that the label with the given text marks: the
// tick line drawn just before it.
const tickOf = (recorder: canvasTest.Recorder, text: string): unknown => {
  const { calls } = recorder.upper2d;
  const label = calls.findIndex((c) => c.op === "fillText" && c.args[0] === text);
  return calls.slice(0, label).findLast((c) => c.op === "moveTo")?.args[1];
};

const canvasStyles = (
  recorder: canvasTest.Recorder,
  canvas: "upper2d" | "lower2d",
  prop: string,
): string[] =>
  recorder[canvas].calls
    .filter((c) => c.op === `set:${prop}`)
    .map((c) => c.args[0] as string);

const styles = (recorder: canvasTest.Recorder, prop: string): string[] =>
  canvasStyles(recorder, "upper2d", prop);

// The rects the fill paints, so two configurations can be compared for identical
// geometry.
const fillRegions = (recorder: canvasTest.Recorder): unknown[][] =>
  recorder.lower2d.calls
    .filter((c) => c.op === "rect" || c.op === "roundRect")
    .map((c) => c.args);

// The rects stroked or filled on the upper canvas, as [x, y, width, height].
const regions = (recorder: canvasTest.Recorder): number[][] =>
  recorder.upper2d.calls
    .filter((c) => c.op === "rect" || c.op === "roundRect")
    .map((c) => c.args.slice(0, 4) as number[]);

// The color the caret triangle is filled with. Only the caret closes its path, so it is
// the first fill style set after one.
const caretFill = (recorder: canvasTest.Recorder): string | undefined => {
  const { calls } = recorder.upper2d;
  const closed = calls.findIndex((c) => c.op === "closePath");
  if (closed < 0) return undefined;
  return calls.slice(closed).find((c) => c.op === "set:fillStyle")?.args[0] as string;
};

interface Segment {
  from: xy.XY;
  to: xy.XY;
}

// Reconstructs the straight segments drawn on the canvas from their moveTo/lineTo
// pairs.
const segments = (recorder: canvasTest.Recorder): Segment[] => {
  const out: Segment[] = [];
  let from: xy.XY | null = null;
  recorder.upper2d.calls.forEach(({ op, args }) => {
    if (op !== "moveTo" && op !== "lineTo") return;
    const point = xy.construct(args[0] as number, args[1] as number);
    if (op === "moveTo") from = point;
    else if (from != null) out.push({ from, to: point });
  });
  return out;
};

const spans = (segs: Segment[]): boolean =>
  segs.some(
    ({ from, to }) => from.x === to.x && Math.abs(to.y - from.y) === box.height(BOX),
  );

const ZOOM = 2;
// The context transform a diagram zoom of ZOOM sets at a device pixel ratio of 1.
const ZOOMED = [2, 0, 0, 2, 0, 0];

const expectZoomedThenRestored = (calls: canvasTest.Call[]): void => {
  const { draws, depth } = canvasTest.replayTransforms(calls);
  draws.forEach(({ op, transform }) => expect(transform, op).toEqual(ZOOMED));
  expect(depth).toEqual(0);
};

describe("scale/aether/Scale", () => {
  it("should draw at the strength of a faded part", () => {
    const { recorder } = setup({ faded: true });
    const alphas = recorder.upper2d.calls.filter(({ op }) => op === "set:globalAlpha");
    expect(alphas.map(({ args }) => args[0])).toContain(fade.STRENGTH);
  });

  describe("caret", () => {
    it("should draw the readout without the fill", () => {
      const { recorder } = setup({ showFill: false, showScale: false });
      expect(texts(recorder)).toContain("50.00");
    });

    it("should draw the readout with tabular digits", () => {
      const { recorder } = setup({ showFill: false, showScale: false });
      expect(canvasTest.fontOf(recorder, "50.00")).toContain("Inter Tabular");
    });

    it("should draw no readout when the caret is off", () => {
      const { recorder } = setup({ showCaret: false, showScale: false });
      expect(texts(recorder)).toHaveLength(0);
    });

    it("should append the units to the readout", () => {
      const { recorder } = setup({ showScale: false, units: "psi" });
      expect(texts(recorder)).toContain("psi");
    });

    it("should draw no readout before the source has a value", () => {
      const { recorder } = setup({ showScale: false }, NaN);
      expect(texts(recorder)).toHaveLength(0);
    });
  });

  describe("notation", () => {
    it("should format the readout in the configured notation", () => {
      const { recorder } = setup({ showScale: false, notation: "scientific" });
      expect(texts(recorder)).toContain("5.00ᴇ1");
    });

    it("should honor the configured precision", () => {
      const { recorder } = setup({ showScale: false, precision: 0 });
      expect(texts(recorder)).toContain("50");
    });

    it("should place the fill from the value, not from the formatted readout", () => {
      const standard = setup({ showCaret: false, showScale: false, color: ACCENT });
      const scientific = setup({
        showCaret: false,
        showScale: false,
        color: ACCENT,
        notation: "scientific",
      });
      expect(fillRegions(scientific.recorder)).toEqual(fillRegions(standard.recorder));
      expect(fillRegions(standard.recorder).length).toBeGreaterThan(0);
    });
  });

  describe("spine", () => {
    it("should draw a spine along the bar when the fill is off", () => {
      const { recorder } = setup({ showFill: false, showCaret: false });
      expect(spans(segments(recorder))).toBe(true);
    });

    it("should leave the spine to the outline when the fill is on", () => {
      const { recorder } = setup({ showCaret: false });
      expect(spans(segments(recorder))).toBe(false);
    });
  });

  describe("fill", () => {
    it("should draw the fill on the lower canvas, under a symbol's container", () => {
      const { recorder } = setup({ color: ACCENT, showScale: false, showCaret: false });
      expect(canvasStyles(recorder, "lower2d", "fillStyle")).toContain(
        color.hex(ACCENT),
      );
      expect(canvasStyles(recorder, "upper2d", "fillStyle")).not.toContain(
        color.hex(ACCENT),
      );
    });

    it("should keep the readout above the fill on the upper canvas", () => {
      const { recorder } = setup({ color: ACCENT });
      expect(recorder.upper2d.calls.some(({ op }) => op === "fillText")).toBe(true);
      expect(recorder.lower2d.calls.some(({ op }) => op === "fillText")).toBe(false);
    });

    it("should measure the fill from a stored lower above the upper", () => {
      const reversed = setup({ bounds: { lower: 100, upper: 0 } }, 25);
      const ordered = setup({ bounds: { lower: 0, upper: 100 } }, 75);
      expect(fillRegions(reversed.recorder)).toEqual(fillRegions(ordered.recorder));
      expect(fillRegions(ordered.recorder).length).toBeGreaterThan(0);
    });

    it("should draw inverted ticks for a stored lower above the upper", () => {
      const reversed = setup({ showCaret: false, bounds: { lower: 100, upper: 0 } });
      const ordered = setup({ showCaret: false, bounds: { lower: 0, upper: 100 } });
      expect(tickOf(reversed.recorder, "100")).toEqual(tickOf(ordered.recorder, "0"));
      expect(tickOf(ordered.recorder, "0")).toEqual(200);
    });
  });

  describe("staleness", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    const STALE = color.hex(THEME.colors.warning.m1);

    it("should ask for a low frame when the source sends a new value", () => {
      const { source, recorder } = setup();
      recorder.clear();
      source.setValue(60);
      expect(recorder.loopCalls.map((c) => c.args[0])).toEqual([
        expect.objectContaining({ priority: "low", reason: "data" }),
      ]);
    });

    it("should report each staleness transition through its state", () => {
      const { component, source } = setup({
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      source.setValue(50);
      expect(component.state.stale).toBe(false);
      vi.advanceTimersByTime(2000);
      expect(component.state.stale).toBe(true);
      source.setValue(60);
      expect(component.state.stale).toBe(false);
    });

    it("should keep its own colors once the source stops sending", () => {
      const { component, recorder, source, draw } = setup({
        color: ACCENT,
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      source.setValue(50);
      vi.advanceTimersByTime(2000);
      expect(component.state.stale).toBe(true);
      draw();
      expect(canvasStyles(recorder, "lower2d", "fillStyle")).not.toContain(STALE);
      expect(canvasStyles(recorder, "upper2d", "fillStyle")).not.toContain(STALE);
    });
  });

  describe("outline", () => {
    // A symbol with a container of any shape (a tank) clips the fill to its outline, so
    // the liquid keeps the container's shape at the top and bottom of its travel.
    const OUTLINE = "M30,0A30,30 0 0 1 60,30V170L30,200L0,170V30A30,30 0 0 1 30,0Z";

    const clips = (recorder: canvasTest.Recorder): unknown[][] =>
      recorder.lower2d.calls.filter((c) => c.op === "clipPath").map((c) => c.args);

    it("should clip the fill to the outline from the top left of the bar", () => {
      const { recorder } = setup({ outline: OUTLINE, externalScale: true });
      expect(clips(recorder)).toEqual([[OUTLINE, box.topLeft(BOX)]]);
      // The fill is a plain rectangle up to the level, so its surface stays flat.
      expect(fillRegions(recorder)).toEqual([[0, 100, 60, 100]]);
    });

    it.each([
      [0, 200, 0],
      [50, 100, 112],
      [100, 0, 212],
    ])(
      "should fill submerged nozzles at %i percent without moving the scale",
      (value, top, height) => {
        const origin = { x: -1, y: -1 };
        const { recorder } = setup(
          {
            outline: OUTLINE,
            externalScale: true,
            showSurface: true,
            extent: { origin, box: box.construct(-12, -12, 84, 224) },
          },
          value,
        );
        expect(clips(recorder)).toEqual([
          [OUTLINE, origin],
          [OUTLINE, origin],
        ]);
        expect(fillRegions(recorder)).toEqual([[-12, top, 84, height]]);
      },
    );

    it("should clip the surface to the outline", () => {
      const { recorder } = setup({
        outline: OUTLINE,
        externalScale: true,
        showSurface: true,
      });
      expect(clips(recorder)).toEqual([
        [OUTLINE, box.topLeft(BOX)],
        [OUTLINE, box.topLeft(BOX)],
      ]);
      expect(recorder.lower2d.calls.filter((c) => c.op === "scissor")).toEqual([]);
    });

    it("should round the fill by the border radius without an outline", () => {
      const { recorder } = setup({ borderRadius: 4 });
      expect(clips(recorder)).toEqual([]);
      expect(fillRegions(recorder)[0][4]).toEqual(4);
    });
  });

  describe("surface", () => {
    /** surface returns the line along the top of the fill, from its lower canvas. */
    const surface = (recorder: canvasTest.Recorder): number[][] => {
      const { calls } = recorder.lower2d;
      return calls
        .filter((c) => c.op === "moveTo" || c.op === "lineTo")
        .map((c) => c.args as number[]);
    };
    // An external scale takes no gutter, so the bar is the whole box.
    const bar = BOX;

    it.each([
      ["an empty", 0, box.bottom(bar)],
      ["a half", 50, box.center(bar).y],
      ["a full", 100, box.top(bar)],
    ])("should draw the surface of %s tank at its level", (_, value, y) => {
      const { recorder } = setup({ showSurface: true, externalScale: true }, value);
      expect(surface(recorder)).toEqual([
        [box.left(bar), y],
        [box.right(bar), y],
      ]);
    });

    it("should draw the surface of a horizontal bar across it at its level", () => {
      const { recorder } = setup(
        { showSurface: true, externalScale: true, direction: "x", box: HORIZONTAL },
        50,
      );
      const { x } = box.center(HORIZONTAL);
      expect(surface(recorder)).toEqual([
        [x, box.top(HORIZONTAL)],
        [x, box.bottom(HORIZONTAL)],
      ]);
    });

    it.each([
      ["before the source has a value", {}, NaN],
      ["when the bounds have no span", { bounds: { lower: 50, upper: 50 } }, 50],
    ])("should draw no surface %s", (_, state, value) => {
      const { recorder } = setup(
        { showSurface: true, externalScale: true, ...state },
        value,
      );
      expect(surface(recorder)).toEqual([]);
    });

    it("should draw no surface once the channel is deleted", () => {
      const { recorder, source, draw } = setup(
        { showSurface: true, externalScale: true },
        50,
      );
      expect(surface(recorder)).not.toEqual([]);
      recorder.clear();
      source.status = telem.DELETED_STATUS;
      source.setValue(50);
      draw();
      expect(surface(recorder)).toEqual([]);
    });

    it("should draw no surface unless asked", () => {
      const { recorder } = setup({ externalScale: true });
      expect(surface(recorder)).toEqual([]);
    });

    it("should draw the surface lighter than a dark fill", () => {
      const fill = color.construct("#1a3a8a");
      const { recorder } = setup({ showSurface: true, color: fill });
      const [stroke] = canvasStyles(recorder, "lower2d", "strokeStyle");
      expect(color.oklch(stroke)[0]).toBeCloseTo(color.oklch(fill)[0] + 0.2, 2);
    });

    it("should draw the surface darker than a light fill", () => {
      const fill = color.construct("#e8f0ff");
      const { recorder } = setup({ showSurface: true, color: fill });
      const [stroke] = canvasStyles(recorder, "lower2d", "strokeStyle");
      expect(color.oklch(stroke)[0]).toBeCloseTo(color.oklch(fill)[0] - 0.2, 2);
    });

    it("should draw no visible surface while the fill is transparent", () => {
      // With no color and no series colors loaded, the fill is transparent.
      const { recorder } = setup({ showSurface: true }, 50, []);
      const [stroke] = canvasStyles(recorder, "lower2d", "strokeStyle");
      expect(color.opacity(stroke)).toEqual(0);
    });

    it("should draw the surface in its own color when one is set", () => {
      const { recorder } = setup({
        showSurface: true,
        color: color.construct("#1a3a8a"),
        surfaceColor: ACCENT,
      });
      expect(canvasStyles(recorder, "lower2d", "strokeStyle")).toEqual([
        color.hex(ACCENT),
      ]);
    });

    it("should draw the surface lighter than a saturated fill by the full step", () => {
      // Clipping red's lighter tone into sRGB would raise it by only 0.09.
      const fill = color.construct("#ff0000");
      const { recorder } = setup({ showSurface: true, color: fill });
      const [stroke] = canvasStyles(recorder, "lower2d", "strokeStyle");
      expect(color.oklch(stroke)[0]).toBeCloseTo(color.oklch(fill)[0] + 0.2, 1);
    });
  });

  describe("background", () => {
    const BACKGROUND = color.construct("#336699");
    const OUTLINE = "M30,0A30,30 0 0 1 60,30V170L30,200L0,170V30A30,30 0 0 1 30,0Z";

    it("should paint the whole bar in the background color under the level", () => {
      const { recorder } = setup({
        externalScale: true,
        backgroundColor: BACKGROUND,
        color: ACCENT,
      });
      expect(canvasStyles(recorder, "lower2d", "fillStyle")).toEqual([
        color.hex(BACKGROUND),
        color.hex(ACCENT),
      ]);
      expect(fillRegions(recorder).map((r) => r.slice(0, 4))).toEqual([
        [0, 0, 60, 200],
        [0, 100, 60, 100],
      ]);
    });

    it("should paint the background before the source has a value", () => {
      const { recorder } = setup(
        { externalScale: true, backgroundColor: BACKGROUND },
        NaN,
      );
      expect(fillRegions(recorder)[0].slice(0, 4)).toEqual([0, 0, 60, 200]);
    });

    it("should paint the background in the clip of the outline", () => {
      const { recorder } = setup({
        externalScale: true,
        outline: OUTLINE,
        backgroundColor: BACKGROUND,
      });
      expect(
        recorder.lower2d.calls.filter((c) => c.op === "clipPath").map((c) => c.args),
      ).toEqual([[OUTLINE, box.topLeft(BOX)]]);
      expect(fillRegions(recorder)).toEqual([
        [0, 0, 60, 200],
        [0, 100, 60, 100],
      ]);
    });

    it("should paint no background unless asked", () => {
      const { recorder } = setup({ externalScale: true });
      expect(fillRegions(recorder).map((r) => r.slice(0, 4))).toEqual([
        [0, 100, 60, 100],
      ]);
    });
  });

  describe("color", () => {
    it("should fill the level with the first series color while its color is absent", () => {
      const { recorder } = setup({ showScale: false, showCaret: false }, 50, [
        ACCENT,
        color.construct("#0000ff"),
      ]);
      expect(canvasStyles(recorder, "lower2d", "fillStyle")).toContain(
        color.hex(ACCENT),
      );
    });

    it("should stroke the ticks and the outline with the axis color", () => {
      const { recorder } = setup({ showCaret: false, axisColor: ACCENT });
      expect(styles(recorder, "strokeStyle")).toContain(color.hex(ACCENT));
    });

    it("should keep the tick labels off the axis color", () => {
      const { recorder } = setup({ showCaret: false, axisColor: ACCENT });
      expect(styles(recorder, "fillStyle")).not.toContain(color.hex(ACCENT));
    });

    it("should fill the tick labels with the text color", () => {
      const { recorder } = setup({ showCaret: false, textColor: ACCENT });
      expect(styles(recorder, "fillStyle")).toContain(color.hex(ACCENT));
    });
  });

  describe("direction", () => {
    it("should fill a vertical bar from its bottom edge", () => {
      const { recorder } = setup({ showCaret: false, showScale: false, color: ACCENT });
      expect(fillRegions(recorder)[0].slice(0, 4)).toEqual([0, 100, 60, 100]);
    });

    it("should fill a horizontal bar from its left edge", () => {
      const { recorder } = setup({
        box: HORIZONTAL,
        direction: "x",
        showCaret: false,
        showScale: false,
        color: ACCENT,
      });
      expect(fillRegions(recorder)[0].slice(0, 4)).toEqual([0, 0, 100, 60]);
    });

    it("should move a scale side running along the bar onto the other axis", () => {
      const { recorder } = setup({
        box: HORIZONTAL,
        direction: "x",
        side: "right",
        showCaret: false,
        showFill: false,
      });
      const edge = box.height(HORIZONTAL) - GUTTER;
      expect(
        segments(recorder).some(({ from, to }) => from.x === to.x && from.y === edge),
      ).toBe(true);
    });
  });

  describe("gutter", () => {
    it("should reserve room only for a scale drawn inside the box", () => {
      expect(GUTTER).toBeGreaterThan(0);
      expect(scale.gutter({ showScale: false })).toEqual(0);
      expect(scale.gutter({ showScale: true, externalScale: true })).toEqual(0);
    });

    it("should shrink the bar by the gutter beside it", () => {
      const { recorder } = setup({ showCaret: false, color: ACCENT });
      const [x, , width] = fillRegions(recorder)[0] as number[];
      expect(x).toEqual(0);
      expect(width).toEqual(box.width(BOX) - GUTTER);
    });

    it("should hold the bar clear of a scale on the left", () => {
      const { recorder } = setup({ side: "left", showCaret: false, color: ACCENT });
      const [x, , width] = fillRegions(recorder)[0] as number[];
      expect(x).toEqual(GUTTER);
      expect(width).toEqual(box.width(BOX) - GUTTER);
    });

    it("should give the bar the whole box when the scale is hidden", () => {
      const { recorder } = setup({ showScale: false, showCaret: false, color: ACCENT });
      const [, , width] = fillRegions(recorder)[0] as number[];
      expect(width).toEqual(box.width(BOX));
    });
  });

  describe("readout", () => {
    it("should place the readout beyond the bar when its side crosses it", () => {
      const { recorder } = setup({
        showFill: false,
        showScale: false,
        caretSide: "right",
      });
      expect(regions(recorder)[0][0]).toBeGreaterThanOrEqual(box.width(BOX));
    });

    it("should place the readout inside the bar when its side runs along it", () => {
      const { recorder } = setup({
        showFill: false,
        showScale: false,
        caretSide: "top",
      });
      const [x, , width] = regions(recorder)[0];
      expect(x).toBeGreaterThanOrEqual(0);
      expect(x + width).toBeLessThanOrEqual(box.width(BOX));
    });

    it("should contrast the caret against the fill it sits on", () => {
      const { recorder } = setup({
        color: ACCENT,
        showScale: false,
        caretSide: "bottom",
      });
      expect(caretFill(recorder)).toEqual(color.hex(THEME.colors.gray.l1));
    });

    it("should draw the caret in the value color when there is no fill", () => {
      const { recorder } = setup({
        color: ACCENT,
        showScale: false,
        showFill: false,
        caretSide: "bottom",
      });
      expect(caretFill(recorder)).toEqual(color.hex(ACCENT));
    });
  });

  describe("layout", () => {
    // The track strokes its outline on the bar's edge, so half the line falls outside.
    it("should hold the half of the track's outline that falls outside the bar", () => {
      const { component } = setup({ showCaret: false });
      const { box: b } = component.layout({
        region: REGION,
        canvases: ["lower2d", "upper2d"],
        pointer: null,
        viewportScale: xScale.XY.IDENTITY,
      });
      expect(box.left(b)).toEqual(box.left(BOX) - 0.5);
    });
  });

  describe("viewport scale", () => {
    it("should draw the fill through the viewport scale, then restore", () => {
      const { h, recorder, draw } = setup();
      h.setState((p) => ({ ...p, zoom: ZOOM }));
      recorder.clear();
      draw();
      expect(fillRegions(recorder)).toHaveLength(1);
      expectZoomedThenRestored(recorder.lower2d.calls);
    });

    it("should draw the track, ticks, and value through the viewport scale, then restore", () => {
      const { h, recorder, draw } = setup();
      h.setState((p) => ({ ...p, zoom: ZOOM }));
      recorder.clear();
      draw();
      expect(regions(recorder)).toContainEqual([
        0,
        0,
        box.width(BOX) - GUTTER,
        box.height(BOX),
      ]);
      expect(tickOf(recorder, "100")).toEqual(0);
      expect(texts(recorder)).toContain("50.00");
      expectZoomedThenRestored(recorder.upper2d.calls);
    });

    it.each(["lower2d", "upper2d"] as const)(
      "should leave the %s canvas at identity for the next element",
      (canvas) => {
        const { h, recorder, draw } = setup();
        h.setState((p) => ({ ...p, zoom: ZOOM }));
        draw();
        recorder[canvas].line({
          stroke: THEME.colors.gray.l5,
          lineWidth: 1,
          lineDash: 0,
          start: xy.ZERO,
          end: xy.construct(10, 10),
        });
        const { draws } = canvasTest.replayTransforms(recorder[canvas].calls);
        expect(draws.at(-1)?.transform).toEqual(canvasTest.IDENTITY_TRANSFORM);
      },
    );
  });
});
