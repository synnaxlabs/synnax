// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, scale, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { bands } from "@/vis/bands/aether";
import { bandStrip } from "@/vis/bandStrip/aether";
import { diagram } from "@/vis/diagram/aether";
import { fade } from "@/vis/fade/aether";
import { canvasTest } from "@/vis/render/testutil";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);
const { gray } = THEME.colors;
// The strip of LIMITS is one pixel for each unit on this track.
const TRACK = box.construct({ x: 10, y: 20 }, { width: 170, height: 9 });
const SLIM_TRACK = box.construct({ x: 10, y: 20 }, { width: 170, height: 3 });
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });
const YELLOW = color.construct("#ffff00");
const GREEN = color.construct("#00ff00");
const RED = color.construct("#ff0000");

const scaleOf = (...overrides: Partial<color.Band>[]): color.Scale => ({
  bands: overrides.map((band, i) => ({
    key: `${i}`,
    threshold: 0,
    color: RED,
    flashing: false,
    normal: false,
    ...band,
  })),
  smooth: false,
});

const LOW = { threshold: 0, color: YELLOW };
const GOOD = { threshold: 35, color: GREEN, normal: true };
const HIGH = { threshold: 135, color: RED };
// Covers 0 to 170, with the good values from 35 to 135.
const LIMITS = scaleOf(HIGH, GOOD, LOW);
// Covers 0 to 170 as well, with the good values below 136.
const HIGH_ONLY = scaleOf({ threshold: 136 });
// Covers 0 to 170. No band is normal, and one starts the strip.
const UNMARKED = scaleOf({ threshold: 0, color: GREEN }, { threshold: 136 });

interface Shape {
  color: string;
  left: number;
  right: number;
  top: number;
  bottom: number;
  isArrow: boolean;
  // scissors is how many scissors the shape paints inside.
  scissors: number;
}

// Reads the shapes that a recorded frame paints, in order.
const shapesOf = (calls: canvasTest.Call[]): Shape[] => {
  const shapes: Shape[] = [];
  let fill = "";
  let points: number[][] = [];
  let scissors = 0;
  for (const { op, args } of calls)
    if (op === "set:fillStyle") fill = args[0] as string;
    else if (op === "scissor") scissors++;
    else if (op === "release") scissors--;
    else if (op === "beginPath") points = [];
    else if (op === "moveTo" || op === "lineTo") points.push(args as number[]);
    else if (op === "fillRect") {
      const [x, y, width, height] = args as number[];
      if (width <= 0) continue;
      const edges = { left: x, right: x + width, top: y, bottom: y + height };
      shapes.push({ color: fill, ...edges, isArrow: false, scissors });
    } else if (op === "fill") {
      const xs = points.map(([x]) => x);
      const ys = points.map(([, y]) => y);
      shapes.push({
        color: fill,
        left: Math.min(...xs),
        right: Math.max(...xs),
        top: Math.min(...ys),
        bottom: Math.max(...ys),
        isArrow: true,
        scissors,
      });
    }
  return shapes;
};

const setup = (
  initial: number,
  state: Partial<z.input<typeof bandStrip.stateZ>> = {},
) => {
  const source = telemTest.source<number>(initial);
  const clock = telemTest.source<number>(0);
  const recorder = canvasTest.record();
  const { calls } = recorder.upper2d;
  // The recorder does not record the end of a scissor.
  vi.spyOn(recorder.upper2d, "scissor").mockImplementation((...args) => {
    calls.push({ op: "scissor", args });
    return () => calls.push({ op: "release", args: [] });
  });
  const h = renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
    theming: { theme: THEME, fontURLs: [] },
    render: recorder,
    registry: bandStrip.REGISTRY,
    children: {
      s: {
        type: bandStrip.BandStrip.TYPE,
        state: bandStrip.stateZ.parse({
          box: TRACK,
          source: telemTest.numberSourceSpec(source),
          clock: telemTest.numberSourceSpec(clock),
          scale: LIMITS,
          ...state,
        }),
      },
    },
  });
  // Draws one frame, and splits what it paints into the colors on the track and the
  // pointer, which draws last, over its gap.
  const draw = (): { fills: Shape[]; gap?: Shape; pointer?: Shape } => {
    recorder.clear();
    h.component.render();
    const shapes = shapesOf(recorder.upper2d.calls);
    const at = shapes.findLastIndex(({ color: c }) => c === color.hex(gray.l1));
    if (at === -1) return { fills: shapes };
    return { fills: shapes.slice(0, at), gap: shapes[at], pointer: shapes[at + 1] };
  };
  return { source, clock, recorder, draw, strip: h.child<bandStrip.BandStrip>("s") };
};

const center = (shape?: Shape): number =>
  shape == null ? NaN : (shape.left + shape.right) / 2;

// How a strip shows the good values under a color.
const weak = (c: color.Color): string =>
  color.hex(color.over(c, gray.l1, color.opacity(c) * 0.6));

describe("BandStrip", () => {
  describe("in its good values", () => {
    it.each<[string, color.Scale, number]>([
      ["in a normal band", LIMITS, 85],
      ["below a high limit", HIGH_ONLY, 100],
      ["in a band with no color", scaleOf({ color: color.TRANSPARENT }, HIGH), 60],
    ])("should show only a pointer %s", (_, scale, value) => {
      const { extent } = bandStrip;
      const { fills, gap, pointer } = setup(value, { scale }).draw();
      expect(fills).toHaveLength(0);
      const ends = extent(color.sortBands(scale.bands));
      const at = 10 + bands.position(ends, value) * 170;
      expect(center(pointer)).toBeCloseTo(at);
      expect(center(gap)).toBeCloseTo(at);
      expect(pointer).toMatchObject({
        color: color.hex(gray.l11),
        top: 20,
        bottom: 29,
      });
      expect(gap?.left).toBeLessThan(pointer?.left ?? NaN);
      expect(gap?.right).toBeGreaterThan(pointer?.right ?? NaN);
    });
  });

  describe("off nominal", () => {
    it.each<[string, color.Scale, number, color.Color, [number, number]]>([
      ["over a high limit", LIMITS, 150, RED, [35, 135]],
      ["under a low limit", LIMITS, 20, YELLOW, [35, 135]],
      ["below the threshold of the lowest band", LIMITS, -100, YELLOW, [35, 135]],
      ["over the only limit", HIGH_ONLY, 150, RED, [0, 136]],
    ])(
      "should fill the track and keep the good values visible %s",
      (_, scale, value, expected, [lower, upper]) => {
        const { fills, pointer } = setup(value, { scale }).draw();
        expect(fills).toHaveLength(2);
        const [track, good] = fills;
        expect(track).toMatchObject({
          color: color.hex(expected),
          left: 10,
          right: 180,
        });
        expect(track).toMatchObject({ top: 20, bottom: 29 });
        expect(good.color).toBe(weak(expected));
        expect(good.left).toBeCloseTo(10 + lower);
        expect(good.right).toBeCloseTo(10 + upper);
        expect(pointer?.color).toBe(color.hex(gray.l11));
      },
    );

    it("should use the color of the band on a smooth scale", () => {
      const scale = { ...LIMITS, smooth: true };
      expect(setup(20, { scale }).draw().fills[0].color).toBe(color.hex(YELLOW));
    });
  });

  describe("at the ends of the track", () => {
    it.each<[string, number, number]>([
      ["the low end", 0, 13],
      ["just past the low end", -2, 13],
      ["the high end", 170, 177],
    ])("should keep the pointer on the track at %s", (_, value, at) => {
      const { pointer } = setup(value).draw();
      expect(pointer?.isArrow).toBe(false);
      expect(center(pointer)).toBeCloseTo(at);
    });

    it.each<[string, number, "left" | "right"]>([
      ["low", -100, "left"],
      ["high", 500, "right"],
      ["high", Infinity, "right"],
    ])("should show an arrow at the %s end for %d", (_, value, side) => {
      const { pointer, gap } = setup(value).draw();
      expect(pointer?.isArrow).toBe(true);
      expect(pointer?.[side]).toBe(side === "left" ? 13 : 177);
      expect(gap?.left).toBeGreaterThanOrEqual(10);
      expect(gap?.right).toBeLessThanOrEqual(180);
    });
  });

  it.each([150, 500])("should keep the pointer in the round corners at %d", (value) => {
    const { fills, gap, pointer } = setup(value).draw();
    expect(gap?.scissors).toBe(fills[0].scissors);
    expect(pointer?.scissors).toBe(fills[0].scissors);
  });

  describe("on a slim track", () => {
    it("should let the pointer stand out past both edges", () => {
      const { fills, gap, pointer } = setup(150, { box: SLIM_TRACK }).draw();
      expect(fills[0]).toMatchObject({ top: 20, bottom: 23 });
      expect(pointer).toMatchObject({ top: 18, bottom: 25 });
      expect(gap?.scissors).toBe(fills[0].scissors - 1);
      expect(pointer?.scissors).toBe(fills[0].scissors - 1);
    });

    it.each([85, 500, -100])(
      "should lay out room for everything it paints at %d",
      (v) => {
        const { strip, draw } = setup(v, { box: SLIM_TRACK });
        const { fills, gap, pointer } = draw();
        const layout = strip.layout({
          viewportScale: scale.XY.IDENTITY,
          region: REGION,
          canvases: ["upper2d"],
          pointer: null,
        });
        if (layout == null || gap == null || pointer == null)
          throw new Error("expected a layout and a pointer");
        for (const shape of [...fills, gap, pointer]) {
          expect(shape.left).toBeGreaterThanOrEqual(box.left(layout.box));
          expect(shape.right).toBeLessThanOrEqual(box.right(layout.box));
          expect(shape.top).toBeGreaterThanOrEqual(box.top(layout.box) - 1e-6);
          expect(shape.bottom).toBeLessThanOrEqual(box.bottom(layout.box) + 1e-6);
        }
      },
    );
  });

  describe("with no normal band", () => {
    it.each<[number, color.Color]>([
      [0, GREEN],
      [68, GREEN],
      [136, RED],
    ])("should fill the track in the color of any band at %d", (value, expected) => {
      const { fills, pointer } = setup(value, { scale: UNMARKED }).draw();
      expect(fills).toHaveLength(1);
      expect(fills[0]).toMatchObject({
        color: color.hex(expected),
        left: 10,
        right: 180,
      });
      expect(pointer?.color).toBe(color.hex(gray.l11));
    });

    it("should keep a band with no color visible as the good values", () => {
      const clear = { threshold: 34, color: color.TRANSPARENT };
      const scale = scaleOf(LOW, clear, { threshold: 136 });
      const { fills } = setup(5, { scale }).draw();
      expect(fills.map(({ color: c }) => c)).toEqual([color.hex(YELLOW), weak(YELLOW)]);
      expect(fills[1].left).toBeCloseTo(10 + 34);
      expect(fills[1].right).toBeCloseTo(10 + 136);
    });

    it("should show only the pointer below every band", () => {
      const { fills, pointer } = setup(-1, { scale: UNMARKED }).draw();
      expect(fills).toHaveLength(0);
      expect(pointer?.color).toBe(color.hex(gray.l11));
    });
  });

  it.each<[string, number, Partial<z.input<typeof bandStrip.stateZ>>]>([
    ["with no sample", NaN, {}],
    ["before its track is measured", 75, { box: box.ZERO }],
  ])("should paint nothing %s", (_, value, state) => {
    expect(setup(value, state).draw()).toEqual({ fills: [] });
  });

  it("should paint nothing, and report no limit, for a unit that does not convert", () => {
    const { strip, source, draw } = setup(85);
    source.setShown({ unit: "°C", mismatched: true });
    source.setValue(150);
    expect(draw()).toEqual({ fills: [] });
    expect(strip.state.offNominal).toBe(false);
  });

  it("should follow its source", () => {
    const { source, recorder, draw } = setup(85);
    recorder.clear();
    source.setValue(150);
    expect(recorder.loopCalls).toHaveLength(1);
    expect(draw().fills[0].color).toBe(color.hex(RED));
  });

  describe("offNominal", () => {
    it.each<[string, number, color.Scale, boolean]>([
      ["over a high limit", 150, LIMITS, true],
      ["under a low limit", 20, LIMITS, true],
      ["below the threshold of the band under a low limit", -100, LIMITS, true],
      ["in a normal band", 85, LIMITS, false],
      ["below every band with no low limit", -100, HIGH_ONLY, false],
      ["in a band with no color", 150, scaleOf({ color: color.TRANSPARENT }), false],
      ["with no sample", NaN, LIMITS, false],
    ])("should tell whether a value is off nominal %s", (_, value, scale, expected) => {
      const { strip, draw } = setup(value, { scale });
      draw();
      expect(strip.state.offNominal).toBe(expected);
    });

    it("should follow its source", () => {
      const { strip, source } = setup(85);
      source.setValue(20);
      expect(strip.state.offNominal).toBe(true);
      source.setValue(85);
      expect(strip.state.offNominal).toBe(false);
    });
  });

  it("should draw its colors and its pointer weaker and less saturated when faded", () => {
    const { recorder, draw } = setup(150, { faded: true });
    const { fills, pointer } = draw();
    expect(fills[0].color).toBe(color.hex(color.saturate(RED, fade.SATURATION)));
    expect(pointer?.color).toBe(color.hex(color.saturate(gray.l11, fade.SATURATION)));
    const alpha = recorder.upper2d.calls.find(({ op }) => op === "set:globalAlpha");
    expect(alpha?.args[0]).toBe(fade.STRENGTH);
  });

  describe("flash", () => {
    const FLASHING = scaleOf({ ...LOW, flashing: true }, GOOD, {
      ...HIGH,
      flashing: true,
    });

    it.each<[string, number, color.Color]>([
      ["low", 20, YELLOW],
      ["high", 150, RED],
    ])("should dim the track on each odd tick at a %s value", (_, value, expected) => {
      const { clock, draw } = setup(value, { scale: FLASHING });
      const full = draw();
      expect(full.fills[0].color).toBe(color.hex(expected));
      clock.setValue(1);
      const dimmed = color.over(expected, gray.l1, 0.25);
      const low = draw();
      expect(low.fills.map(({ color: c }) => c)).toEqual([
        color.hex(dimmed),
        weak(dimmed),
      ]);
      expect(low.pointer).toEqual(full.pointer);
      clock.setValue(2);
      expect(draw()).toEqual(full);
    });

    it("should dim and fade a translucent band from its own strength", () => {
      const translucent = color.setOpacity(RED, 0.5);
      const scale = scaleOf({ threshold: 136, color: translucent, flashing: true });
      const { clock, draw } = setup(150, { scale });
      expect(draw().fills[0].color).toBe(color.hex(translucent));
      const strength = color.opacity(translucent);
      clock.setValue(1);
      expect(draw().fills[0].color).toBe(
        color.hex(color.over(RED, gray.l1, strength * bands.FLASH_OPACITY)),
      );
      const { strip, draw: drawStale } = setup(150, { scale });
      strip.setState((p) => ({ ...p, stale: true }));
      expect(drawStale().fills[0].color).toBe(
        color.hex(color.over(RED, gray.l1, strength * 0.4)),
      );
    });

    it("should ask for a frame on a tick only while its band flashes", () => {
      const { source, clock, recorder } = setup(85, { scale: FLASHING });
      recorder.clear();
      clock.setValue(1);
      expect(recorder.loopCalls).toHaveLength(0);
      source.setValue(150);
      recorder.clear();
      clock.setValue(2);
      expect(recorder.loopCalls).toHaveLength(1);
    });

    it("should hold still and fade with its pointer while stale", () => {
      const { clock, recorder, draw, strip } = setup(150, { scale: FLASHING });
      strip.setState((p) => ({ ...p, stale: true }));
      const faded = draw();
      expect(faded.fills[0].color).toBe(color.hex(color.over(RED, gray.l1, 0.4)));
      expect(faded.pointer?.color).toBe(color.hex(color.over(gray.l11, gray.l1, 0.4)));
      recorder.clear();
      clock.setValue(1);
      expect(recorder.loopCalls).toHaveLength(0);
      expect(draw()).toEqual(faded);
    });
  });
});
