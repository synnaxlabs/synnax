// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, TimeSpan, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { bands } from "@/vis/bands/aether";
import { diagram } from "@/vis/diagram/aether";
import { gauge } from "@/vis/gauge/aether";
import { canvasTest } from "@/vis/render/testutil";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);
const { gray, primary } = THEME.colors;
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });
const RED = color.construct("#ff0000");
const GREEN = color.construct("#00ff00");
const VIOLET = color.construct("#aa66ff");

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

const NO_BANDS = scaleOf();
// The good values go from 20 to 80, with no limit under them.
const LIMITS = scaleOf(
  { threshold: 20, color: GREEN, normal: true },
  { threshold: 80, color: RED },
);

type State = z.input<typeof gauge.Gauge.z>;

// A bar that lies and is 100 px long, so one unit of the default range is one px. Its
// low end is at START.
const LYING: State["track"] = { variant: "straight", direction: "x", length: 100 };
const START = 16;
const RING: State["track"] = { variant: "round", shape: "two_thirds" };

interface SetupOptions {
  value?: number;
  target?: number;
  state?: Partial<State>;
}

// Mounts a gauge in a diagram with a recording render context, and draws the first
// frame. No render loop runs in tests: `draw` draws one frame as the loop does.
const setup = ({ value = 50, target, state = {} }: SetupOptions = {}) => {
  const source = telemTest.source<number>(value);
  const clock = telemTest.source<number>(0);
  const targetSource = telemTest.source<number>(target ?? NaN);
  const recorder = canvasTest.record();
  const h = renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
    theming: { theme: THEME, fontURLs: [] },
    render: recorder,
    registry: gauge.REGISTRY,
    children: {
      g: {
        type: gauge.Gauge.TYPE,
        state: gauge.Gauge.z.parse({
          track: LYING,
          size: "medium",
          scale: NO_BANDS,
          position: xy.ZERO,
          telem: telemTest.numberSourceSpec(source),
          clock: telemTest.numberSourceSpec(clock),
          target:
            target == null
              ? telem.noopNumericSourceSpec
              : telemTest.numberSourceSpec(targetSource),
          ...state,
        }),
      },
    },
  });
  const draw = (): Shape[] => {
    recorder.clear();
    h.component.render();
    return shapesOf(recorder.upper2d.calls);
  };
  return {
    h,
    component: h.child<gauge.Gauge>("g"),
    source,
    clock,
    target: targetSource,
    recorder,
    draw,
    shapes: draw(),
    texts: () => textsOf(recorder.upper2d.calls),
  };
};

interface Shape {
  op: "fill" | "stroke";
  color: unknown;
  lineWidth: number;
  path: canvasTest.Call[];
  /** The corners and the ends of its lines. */
  points: xy.XY[];
}

const POINT_OPS = ["moveTo", "lineTo", "arcTo"];

// Reads the shapes that a frame paints, in order.
const shapesOf = (calls: canvasTest.Call[]): Shape[] => {
  const shapes: Shape[] = [];
  const styles: Record<string, unknown> = {};
  let path: canvasTest.Call[] = [];
  for (const call of calls) {
    const { op, args } = call;
    if (op === "beginPath") path = [];
    else if (op.startsWith("set:")) [styles[op.slice("set:".length)]] = args;
    else if (op === "fill" || op === "stroke")
      shapes.push({
        op,
        color: styles[`${op}Style`],
        lineWidth: styles.lineWidth as number,
        path,
        points: path
          .filter((c) => POINT_OPS.includes(c.op))
          .map(({ args: [x, y] }) => ({ x: x as number, y: y as number })),
      });
    else path.push(call);
  }
  return shapes;
};

interface DrawnText {
  text: string;
  position: xy.XY;
  color: unknown;
  useAtlas: boolean;
}

const textsOf = (calls: canvasTest.Call[]): DrawnText[] => {
  let fill: unknown;
  return calls.flatMap(({ op, args }) => {
    if (op === "set:fillStyle") [fill] = args;
    if (op !== "fillText") return [];
    const [text, x, y, options] = args as [
      string,
      number,
      number,
      { useAtlas?: boolean },
    ];
    return [{ text, position: { x, y }, color: fill, useAtlas: options.useAtlas }] as [
      DrawnText,
    ];
  });
};

// Where a shape goes along the lying bar, in units of the default range.
const along = ({ points }: Shape): [number, number] => {
  const xs = points.map(({ x }) => x - START);
  return [Math.min(...xs), Math.max(...xs)];
};

const expectAlong = (shape: Shape, [lower, upper]: [number, number]): void => {
  const [from, to] = along(shape);
  expect(from).toBeCloseTo(lower);
  expect(to).toBeCloseTo(upper);
};

const fillsIn = (shapes: Shape[], c: color.Color): Shape[] =>
  shapes.filter((s) => s.op === "fill" && s.color === color.hex(c));

const strokesIn = (shapes: Shape[], c: color.Color): Shape[] =>
  shapes.filter((s) => s.op === "stroke" && s.color === color.hex(c));

const faint = (c: color.Color): color.Color =>
  bands.weaken(c, gray.l1, bands.ZONE_OPACITY);

describe("gauge/aether/Gauge", () => {
  describe("a value with no limits and no color", () => {
    it("should fill the track from zero to the value in gray", () => {
      const { shapes } = setup({ value: 30 });
      expect(along(fillsIn(shapes, gray.l4)[0])).toEqual([0, 100]);
      const fills = fillsIn(shapes, gray.l9);
      expect(fills).toHaveLength(1);
      expect(along(fills[0])).toEqual([0, 30]);
    });

    it.each([
      [-20, [30, 50]],
      [20, [50, 70]],
    ])("should fill from a zero inside the track to %d", (value, expected) => {
      const { shapes } = setup({
        value,
        state: { bounds: { lower: -50, upper: 50 } },
      });
      expect(along(fillsIn(shapes, gray.l9)[0])).toEqual(expected);
    });

    it("should fill from the high end when the track goes from high to low", () => {
      const { shapes } = setup({
        value: 75,
        state: { bounds: { lower: 100, upper: 0 } },
      });
      expect(along(fillsIn(shapes, gray.l9)[0])).toEqual([25, 100]);
    });

    it("should draw the value on a track whose ends are equal", () => {
      const { texts, shapes } = setup({
        value: 5,
        state: { bounds: { lower: 5, upper: 5 }, numbered: true },
      });
      expect(texts()[0].text).toBe("5.00");
      for (const { points } of shapes)
        for (const { x, y } of points) expect(x + y).not.toBeNaN();
    });
  });

  describe("limits", () => {
    it("should show each zone weakly in the color of its band", () => {
      const { shapes } = setup({ state: { scale: LIMITS } });
      const [good] = fillsIn(shapes, faint(GREEN));
      const [high] = fillsIn(shapes, faint(RED));
      expectAlong(good, [21.2, 78.8]);
      expectAlong(high, [81.2, 100]);
    });

    it("should leave the values that no band covers gray", () => {
      const { shapes } = setup({ state: { scale: LIMITS } });
      expectAlong(fillsIn(shapes, gray.l4)[0], [0, 18.8]);
    });

    it("should keep a band with no color gray", () => {
      const scale = scaleOf(
        { threshold: 0, color: color.TRANSPARENT },
        { threshold: 80 },
      );
      const { shapes } = setup({ state: { scale } });
      expectAlong(fillsIn(shapes, gray.l4)[0], [0, 78.8]);
    });

    it("should take a low limit down to the low end of the track", () => {
      const scale = scaleOf(
        { threshold: 10, color: RED },
        { threshold: 20, color: GREEN, normal: true },
      );
      const { shapes } = setup({ state: { scale } });
      expectAlong(fillsIn(shapes, faint(RED))[0], [0, 18.8]);
    });

    it("should put the limits of a track from high to low at their values", () => {
      const { shapes } = setup({
        state: { scale: LIMITS, bounds: { lower: 100, upper: 0 } },
      });
      expectAlong(fillsIn(shapes, faint(RED))[0], [0, 18.8]);
    });

    it("should point at the value over the limits", () => {
      const { shapes } = setup({ value: 50, state: { scale: LIMITS } });
      const [line] = strokesIn(shapes, gray.l11);
      expect(along(line)).toEqual([50, 50]);
      const [gap] = strokesIn(shapes, gray.l1);
      expect(gap.lineWidth).toBe(line.lineWidth + 3);
    });

    it("should take the color of the band that a value off nominal is in", () => {
      const { shapes } = setup({ value: 90, state: { scale: LIMITS } });
      expectAlong(fillsIn(shapes, RED)[0], [81.2, 100]);
      const weak = bands.weaken(RED, gray.l1, bands.NOMINAL_OPACITY);
      const [under, good] = fillsIn(shapes, weak);
      expectAlong(under, [0, 18.8]);
      expectAlong(good, [21.2, 78.8]);
      expect(fillsIn(shapes, faint(GREEN))).toHaveLength(0);
    });

    it.each([
      ["low to high", { lower: 0, upper: 100 }, [GREEN, RED]],
      ["high to low", { lower: 100, upper: 0 }, [RED, GREEN]],
    ])(
      "should blend a smooth scale from %s with no gaps",
      (_, bounds, [first, last]) => {
        const { recorder, draw } = setup({
          state: { scale: { ...LIMITS, smooth: true }, bounds },
        });
        draw();
        const stops = recorder.upper2d.calls.filter(({ op }) => op === "addColorStop");
        expect(stops.map(({ args }) => args)).toEqual([
          [0, color.hex(faint(first))],
          [1, color.hex(faint(last))],
        ]);
      },
    );
  });

  describe("color", () => {
    it("should fill the track in the color of the user", () => {
      const { shapes } = setup({ value: 40, state: { color: VIOLET } });
      expect(along(fillsIn(shapes, VIOLET)[0])).toEqual([0, 40]);
      expect(fillsIn(shapes, gray.l9)).toHaveLength(0);
    });

    it("should put the limits outside the color, each on its own track", () => {
      const { shapes } = setup({
        value: 40,
        state: { color: VIOLET, scale: LIMITS },
      });
      const bottom = ({ points }: Shape) => Math.max(...points.map(({ y }) => y));
      const top = ({ points }: Shape) => Math.min(...points.map(({ y }) => y));
      const [limits] = fillsIn(shapes, faint(GREEN));
      const [fill] = fillsIn(shapes, VIOLET);
      expect(bottom(limits) - top(limits)).toBe(5);
      expect(top(fill) - bottom(limits)).toBe(2);
      expect(bottom(fill) - top(fill)).toBe(5);
    });

    it("should give the whole track to the limits with a transparent color", () => {
      const plain = setup({ state: { scale: LIMITS } });
      const clear = setup({ state: { scale: LIMITS, color: color.TRANSPARENT } });
      expect(clear.shapes).toEqual(plain.shapes);
    });

    it("should keep the track of a color that is partly transparent", () => {
      const faded = color.setOpacity(VIOLET, 0.5);
      const { shapes } = setup({
        value: 40,
        state: { color: faded, scale: LIMITS },
      });
      const c = bands.weaken(faded, gray.l4, 1);
      expect(along(fillsIn(shapes, c)[0])).toEqual([0, 40]);
    });

    it("should use the widths that the user set", () => {
      const { shapes } = setup({
        state: { color: VIOLET, scale: LIMITS, barWidth: 12, redlineWidth: 3 },
      });
      const width = ({ points }: Shape) =>
        Math.max(...points.map(({ y }) => y)) - Math.min(...points.map(({ y }) => y));
      expect(width(fillsIn(shapes, VIOLET)[0])).toBe(12);
      expect(width(fillsIn(shapes, faint(GREEN))[0])).toBe(3);
    });
  });

  describe("past an end", () => {
    it.each([
      [103, 100],
      [Infinity, 100],
      [-3, 0],
      [-Infinity, 0],
    ])("should draw an arrow at the end of the track for %d", (value, tip) => {
      const { shapes, texts } = setup({ value });
      const [arrow] = fillsIn(shapes, gray.l11);
      expect(arrow.points[0].x - START).toBe(tip);
      expect(strokesIn(shapes, gray.l11)).toHaveLength(0);
      if (Number.isFinite(value)) expect(texts()[0].text).toBe(value.toFixed(2));
    });

    it.each([102, -2, 100, 0])("should point at the end for %d", (value) => {
      const { shapes } = setup({ value });
      expect(fillsIn(shapes, gray.l11)).toHaveLength(0);
      expect(strokesIn(shapes, gray.l11)).toHaveLength(1);
    });

    it("should cut the track before the arrow", () => {
      const { shapes } = setup({ value: 200 });
      const [arrow] = fillsIn(shapes, gray.l11);
      expect(along(fillsIn(shapes, gray.l9)[0])[1]).toBe(along(arrow)[0] - 2);
    });
  });

  describe("no data", () => {
    it.each([
      ["with limits", LIMITS],
      ["with no limits", NO_BANDS],
    ])("should draw an empty track and no number %s", (_, scale) => {
      const { shapes, texts } = setup({ value: NaN, state: { scale } });
      expect(shapes.map((s) => s.color)).toEqual([color.hex(gray.l4)]);
      expect(along(shapes[0])).toEqual([0, 100]);
      expect(texts().map(({ text }) => text)).toContain("--");
    });
  });

  describe("target", () => {
    const TRIANGLE = 3;

    it("should draw a triangle at the target and a line to the pointer", () => {
      const { shapes } = setup({ value: 50, target: 80 });
      const [triangle] = fillsIn(shapes, primary.z);
      expect(triangle.points).toHaveLength(TRIANGLE);
      expect(triangle.points[0].x - START).toBe(80);
      const [line] = strokesIn(shapes, primary.z);
      expect(line.lineWidth).toBe(2.5);
      expect(along(line)).toEqual([54, 80]);
    });

    it("should draw the line on the other side of a value over its target", () => {
      const { shapes } = setup({ value: 50, target: 20 });
      expect(along(strokesIn(shapes, primary.z)[0])).toEqual([20, 46]);
    });

    it("should draw only the triangle when the value is at the target", () => {
      const { shapes } = setup({ value: 50, target: 51 });
      expect(strokesIn(shapes, primary.z)).toHaveLength(0);
      expect(fillsIn(shapes, primary.z)).toHaveLength(1);
    });

    it("should stay outside the track", () => {
      const { shapes } = setup({ target: 80 });
      const [track] = fillsIn(shapes, gray.l4);
      const top = Math.min(...track.points.map(({ y }) => y));
      for (const { y } of fillsIn(shapes, primary.z)[0].points)
        expect(y).toBeLessThan(top);
    });

    it("should stay while the value has no data", () => {
      const { shapes } = setup({ value: NaN, target: 80 });
      expect(fillsIn(shapes, primary.z)).toHaveLength(1);
      expect(strokesIn(shapes, primary.z)).toHaveLength(0);
    });

    it("should hide while it has no data", () => {
      const { shapes } = setup({ target: NaN });
      expect(fillsIn(shapes, primary.z)).toHaveLength(0);
    });

    it("should hide while its unit does not convert", () => {
      const { target, draw } = setup({ target: 80 });
      target.setShown({ unit: "°C", mismatched: true });
      expect(fillsIn(draw(), primary.z)).toHaveLength(0);
    });

    it("should hide with no source", () => {
      const { shapes } = setup();
      expect(fillsIn(shapes, primary.z)).toHaveLength(0);
    });

    it("should draw again only when it moves", () => {
      const { target, recorder } = setup({ target: 80 });
      recorder.clear();
      target.setValue(80);
      expect(recorder.loopCalls).toHaveLength(0);
      target.setValue(81);
      expect(recorder.loopCalls).toHaveLength(1);
    });
  });

  describe("numbers", () => {
    const numbersOf = ({ texts }: ReturnType<typeof setup>): string[] =>
      texts().map(({ text }) => text);

    it("should draw a round number at each tick", () => {
      const s = setup({ state: { numbered: true } });
      expect(numbersOf(s)).toEqual(["0", "20", "40", "60", "80", "100", "50.00", ""]);
    });

    it("should draw the numbers from high to low", () => {
      const s = setup({ state: { numbered: true, bounds: { lower: 10, upper: 0 } } });
      const [zero, two] = s.texts();
      expect(zero.text).toBe("0");
      expect(zero.position.x).toBeGreaterThan(two.position.x);
    });

    it("should mark a zero that is not at an end", () => {
      const s = setup({ state: { bounds: { lower: -50, upper: 50 } } });
      expect(numbersOf(s)).toEqual(["0", "50.00", ""]);
      expect(along(strokesIn(s.shapes, gray.l8)[0])).toEqual([50, 50]);
    });

    it("should mark no zero at an end", () => {
      const s = setup();
      expect(numbersOf(s)).toEqual(["50.00", ""]);
      expect(strokesIn(s.shapes, gray.l8)).toHaveLength(0);
    });

    it.each(["tiny", "small"] as const)("should have no numbers when %s", (size) => {
      const s = setup({
        state: { size, numbered: true, bounds: { lower: -50, upper: 50 } },
      });
      expect(numbersOf(s)).toEqual(["50.00", ""]);
      expect(strokesIn(s.shapes, gray.l8)).toHaveLength(1);
    });

    it("should put the two ends of its range under a ring", () => {
      const s = setup({ state: { track: RING } });
      expect(numbersOf(s).slice(0, 2)).toEqual(["0", "100"]);
    });

    it("should round an end that a unit converted", () => {
      const s = setup({
        state: {
          track: RING,
          bounds: { lower: 0, upper: 68.94757293168361 },
          units: "bar",
        },
      });
      expect(numbersOf(s)).toContain("68.948");
    });

    it("should put numbers around a ring in place of the two ends", () => {
      const s = setup({ state: { track: RING, size: "huge", numbered: true } });
      expect(numbersOf(s).filter((t) => t === "0")).toHaveLength(1);
      expect(numbersOf(s)).toContain("40");
    });
  });

  describe("value", () => {
    it("should draw the value in an atlas and its unit without one", () => {
      const { texts } = setup({ state: { units: "m/s²" } });
      const [value, unit] = texts();
      expect(value).toMatchObject({ text: "50.00", useAtlas: true });
      expect(unit.text).toBe("m/s²");
      expect(unit.useAtlas).toBeFalsy();
    });

    it("should draw the value with tabular digits", () => {
      const { recorder } = setup();
      expect(canvasTest.fontOf(recorder, "50.00")).toContain("Inter Tabular");
    });

    it("should draw the value at its precision and notation", () => {
      const { texts } = setup({ state: { precision: 1, notation: "scientific" } });
      expect(texts()[0].text).toBe("5.0\u1d071");
    });

    it("should draw no readout on a bar that hides it", () => {
      const { texts } = setup({
        state: { track: { ...LYING, readoutHidden: true }, units: "bar" },
      });
      expect(texts()).toHaveLength(0);
    });

    it("should draw the unit of its source over its own", () => {
      const { source, draw, texts } = setup({ state: { units: "bar" } });
      expect(texts()[1].text).toBe("bar");
      source.setShown({ unit: "psi", mismatched: true });
      draw();
      expect(texts()[1].text).toBe("psi");
    });

    it("should draw the number on an empty track when its unit does not convert", () => {
      const { source, draw, texts } = setup({ state: { scale: LIMITS } });
      source.setShown({ unit: "°C", mismatched: true });
      expect(draw().map((s) => s.color)).toEqual([color.hex(gray.l4)]);
      expect(texts()[0].text).toBe("50.00");
    });

    it("should keep the widest value of the range inside a ring", () => {
      const fontSize = (upper: number): number => {
        const { recorder } = setup({
          state: { track: RING, size: "huge", bounds: { lower: 0, upper } },
        });
        const font = canvasTest.fontOf(recorder, "50.00") ?? "";
        return Number(/([\d.]+)px/.exec(font)?.[1]);
      };
      expect(fontSize(1e9)).toBeLessThan(fontSize(10));
    });
  });

  describe("flash", () => {
    const FLASHING = scaleOf(
      { threshold: 0, color: GREEN, normal: true },
      { threshold: 80, color: RED, flashing: true },
    );
    const WEAK = bands.weaken(RED, gray.l1, bands.FLASH_OPACITY);

    it("should weaken the band of the value in the second half of a flash", () => {
      const { clock, draw } = setup({ value: 90, state: { scale: FLASHING } });
      clock.setValue(1);
      expect(fillsIn(draw(), WEAK)).toHaveLength(1);
      clock.setValue(2);
      expect(fillsIn(draw(), WEAK)).toHaveLength(0);
    });

    it("should draw again for the clock only while the band of the value flashes", () => {
      const { clock, source, recorder } = setup({ state: { scale: FLASHING } });
      recorder.clear();
      clock.setValue(1);
      expect(recorder.loopCalls).toHaveLength(0);
      source.setValue(90);
      recorder.clear();
      clock.setValue(2);
      expect(recorder.loopCalls).toHaveLength(1);
    });
  });

  describe("updates", () => {
    it("should tell the page nothing for a sample in the same band", () => {
      const { component, source } = setup({ state: { scale: LIMITS } });
      source.setValue(51);
      const set = vi.spyOn(component, "setState");
      source.setValue(52);
      expect(set).not.toHaveBeenCalled();
      source.setValue(90);
      expect(component.state.offNominal).toBe(true);
    });
  });

  describe("ring", () => {
    // The angle of each corner of a part of a ring, in degrees from straight down.
    const sweepOf = ({ path, points }: Shape): [number, number] => {
      const [x, y] = path.find(({ op }) => op === "arc")?.args as number[];
      const angles = points.map((p) => {
        const angle = (Math.atan2(p.y - y, p.x - x) * 180) / Math.PI;
        return (angle + 270) % 360;
      });
      return [Math.min(...angles), Math.max(...angles)];
    };

    it.each<[schematic.GaugeShape, number, number]>([
      ["half", 90, 270],
      ["two_thirds", 60, 300],
      ["three_quarters", 45, 315],
    ])("should open a %s ring at the bottom", (shape, lower, upper) => {
      const { shapes } = setup({
        value: NaN,
        state: { track: { variant: "round", shape } },
      });
      const sweep = sweepOf(shapes[0]);
      expect(sweep[0]).toBeCloseTo(lower);
      expect(sweep[1]).toBeCloseTo(upper);
    });

    it("should fill the ring clockwise to the value", () => {
      const { shapes } = setup({ value: 25, state: { track: RING } });
      const sweep = sweepOf(fillsIn(shapes, gray.l9)[0]);
      expect(sweep[0]).toBeCloseTo(60);
      expect(sweep[1]).toBeCloseTo(120);
    });

    it("should blend a smooth scale around the center", () => {
      const { recorder } = setup({
        state: { track: RING, scale: { ...LIMITS, smooth: true } },
      });
      const gradients = recorder.upper2d.calls.filter(
        ({ op }) => op === "createConicGradient",
      );
      expect(gradients).toHaveLength(1);
    });

    it("should keep a hole in a ring that a user made wide", () => {
      const { shapes } = setup({ state: { track: RING, barWidth: 500 } });
      const radii = fillsIn(shapes, gray.l4)[0]
        .path.filter(({ op }) => op === "arc")
        .map(({ args }) => args[2] as number);
      expect(Math.min(...radii)).toBeCloseTo(Math.max(...radii) * 0.4);
    });
  });

  describe("attached", () => {
    // A bar that is 200 px long, with its top beside the body at (100, 50).
    const LENGTH = 200;
    const TOP = xy.construct(100, 50);
    const SIDES = [
      ["right", 1],
      ["left", -1],
    ] as const;

    const attached = (
      side: "left" | "right",
      {
        state,
        length = LENGTH,
        covered,
        ...rest
      }: SetupOptions & {
        length?: number;
        covered?: { lower: number; upper: number }[];
      } = {},
    ) =>
      setup({
        ...rest,
        state: {
          track: { variant: "attached", side, length, covered },
          position: TOP,
          numbered: true,
          ...state,
        },
      });

    // How far the points of a shape are from the edge by the body.
    const acrossOf = ({ points }: Shape, outward: number): [number, number] => {
      const xs = points.map(({ x }) => 0 + (x - TOP.x) * outward);
      return [Math.min(...xs), Math.max(...xs)];
    };

    const heightsOf = ({ points }: Shape): [number, number] => {
      const ys = points.map(({ y }) => y - TOP.y);
      return [Math.min(...ys), Math.max(...ys)];
    };

    it.each(SIDES)("should stand on the %s of its body", (side, outward) => {
      const { shapes, texts } = attached(side, { value: 25 });
      const [track] = fillsIn(shapes, gray.l4);
      expect(acrossOf(track, outward)).toEqual([0, 3]);
      expect(heightsOf(track)).toEqual([0, LENGTH]);
      expect(heightsOf(fillsIn(shapes, gray.l9)[0])).toEqual([150, LENGTH]);
      for (const tick of strokesIn(shapes, gray.l8))
        expect(acrossOf(tick, outward)[0]).toBe(6);
      for (const { position } of texts())
        expect((position.x - TOP.x) * outward).toBe(16);
    });

    it.each(SIDES)(
      "should show the limits on the %s in its one bar",
      (side, outward) => {
        const { shapes } = attached(side, { state: { scale: LIMITS } });
        const [good] = fillsIn(shapes, faint(GREEN));
        expect(acrossOf(good, outward)).toEqual([0, 3]);
        expect(heightsOf(good)[0]).toBeCloseTo(41.2);
        expect(strokesIn(shapes, gray.l11)).toHaveLength(1);
      },
    );

    it.each(SIDES)("should put the target on the ticks on the %s", (side, outward) => {
      const { shapes } = attached(side, { value: 50, target: 80 });
      const [triangle] = fillsIn(shapes, primary.z);
      expect(acrossOf(triangle, outward)).toEqual([7.5, 12.5]);
      const [tip, ...end] = triangle.points.map(({ x }) => (x - TOP.x) * outward);
      expect(tip).toBe(7.5);
      expect(end).toEqual([12.5, 12.5]);
      const [line] = strokesIn(shapes, primary.z);
      expect(line.lineWidth).toBe(1.5);
      // The line is past the ticks, which end at 11.
      expect(acrossOf(line, outward)).toEqual([11.75, 11.75]);
    });

    it.each(SIDES)(
      "should put the target by a bar with no ticks on the %s",
      (side, out) => {
        const { shapes, texts } = attached(side, {
          target: 80,
          state: { numbered: false },
        });
        expect(acrossOf(fillsIn(shapes, primary.z)[0], out)).toEqual([5, 10]);
        expect(strokesIn(shapes, gray.l8)).toHaveLength(0);
        expect(texts()).toHaveLength(0);
      },
    );

    it("should draw no value", () => {
      const { texts } = attached("right", { value: 33, state: { units: "bar" } });
      expect(texts().map(({ text }) => text)).toEqual([
        "0",
        "20",
        "40",
        "60",
        "80",
        "100",
      ]);
    });

    it.each([
      [160, ["0", "20", "40", "60", "80", "100"]],
      [159, ["0", "50", "100"]],
      [36, ["0", "50", "100"]],
      [35, ["0", "100"]],
      [18, ["0", "100"]],
      [17, []],
      [-2, []],
    ])("should number a track of %d px with %j", (length, expected) => {
      const { texts } = attached("right", { length });
      expect(texts().map(({ text }) => text)).toEqual(expected);
    });

    it("should draw a bar with no length for a length below zero", () => {
      const { shapes } = attached("right", { length: -2, state: { numbered: false } });
      const [top, bottom] = heightsOf(fillsIn(shapes, gray.l4)[0]);
      expect(top).toBeCloseTo(0);
      expect(bottom).toBeCloseTo(0);
    });

    it("should number the ends of a short track that do not start at a round number", () => {
      const { texts } = attached("right", {
        length: 100,
        state: { bounds: { lower: 10, upper: 75 } },
      });
      expect(texts().map(({ text }) => text)).toEqual(["10", "42.5", "75"]);
    });

    it("should mark no zero between its ends with its numbers off", () => {
      const { shapes } = attached("right", {
        state: { numbered: false, bounds: { lower: -50, upper: 50 } },
      });
      expect(strokesIn(shapes, gray.l8)).toHaveLength(0);
    });

    it("should skip a number that something covers and keep its tick", () => {
      const whole = attached("right");
      const { shapes, texts } = attached("right", {
        covered: [{ lower: 115, upper: 125 }],
      });
      expect(texts().map(({ text }) => text)).toEqual(["0", "20", "60", "80", "100"]);
      expect(strokesIn(shapes, gray.l8)).toHaveLength(
        strokesIn(whole.shapes, gray.l8).length,
      );
    });

    it("should keep a number that something between two numbers leaves clear", () => {
      const { texts } = attached("right", { covered: [{ lower: 130, upper: 150 }] });
      expect(texts()).toHaveLength(6);
    });

    it("should report the width of its widest number, covered or not", () => {
      const state = { bounds: { lower: 0, upper: 100000 } };
      const { component } = attached("right", { state });
      const wide = component.state.numberWidth;
      expect(wide).toBeGreaterThan(attached("right").component.state.numberWidth);
      const covered = [{ lower: -10, upper: 10 }];
      expect(attached("right", { state, covered }).component.state.numberWidth).toBe(
        wide,
      );
    });

    it("should report no width with its numbers off", () => {
      const { component } = attached("right", { state: { numbered: false } });
      expect(component.state.numberWidth).toBe(0);
    });

    it("should take room for its numbers, or for its target alone", () => {
      expect(gauge.attachedRoom(20)).toBe(36);
      expect(gauge.attachedRoom(0)).toBe(10);
    });
  });

  describe("dimensions", () => {
    const TRACKS: [string, State["track"]][] = [
      ...schematic.GAUGE_SHAPES.map((shape): [string, State["track"]] => [
        shape,
        { variant: "round", shape },
      ]),
      ["lying", LYING],
      ["standing", { variant: "straight", direction: "y", length: 160 }],
    ];

    it.each(TRACKS)("should hold all that a %s gauge draws", (_, track) => {
      for (const size of schematic.COMPONENT_SIZES)
        for (const numbered of [true, false])
          for (const [value, target] of [
            [0, 100],
            [100, 0],
            [500, 50],
            [-500, 50],
          ]) {
            const props = { track, size, numbered, scale: LIMITS, color: VIOLET };
            const { shapes, texts } = setup({ value, target, state: props });
            const { width, height } = gauge.dimensionsOf(props);
            const points = [
              ...shapes.flatMap((s) => s.points),
              ...texts().map(({ position }) => position),
            ];
            for (const { x, y } of points) {
              expect(x, size).toBeGreaterThanOrEqual(0);
              expect(x, size).toBeLessThanOrEqual(width);
              expect(y, size).toBeGreaterThanOrEqual(0);
              // The recorder draws a text half a px lower than a canvas does.
              expect(y, size).toBeLessThanOrEqual(height + 0.5);
            }
          }
    });

    // The upgrade of stored scales places the bar of each one by these distances.
    it.each<["x" | "y", boolean, xy.XY]>([
      ["y", false, { x: 48, y: 30 }],
      ["y", true, { x: 48, y: 8 }],
      ["x", false, { x: 16, y: 40 }],
      ["x", true, { x: 16, y: 10 }],
    ])(
      "should put the bar of a medium scale along %s, hidden readout %s, at %o",
      (direction, readoutHidden, expected) => {
        const { shapes } = setup({
          value: NaN,
          state: {
            track: { variant: "straight", direction, length: 100, readoutHidden },
          },
        });
        const { points } = shapes[0];
        expect(Math.min(...points.map(({ x }) => x))).toBe(expected.x);
        expect(Math.min(...points.map(({ y }) => y))).toBe(expected.y);
      },
    );
  });

  describe("viewport scale", () => {
    it("should draw through the viewport scale, then restore it", () => {
      const { h, recorder, draw } = setup({ target: 80, state: { numbered: true } });
      h.setState((p) => ({ ...p, zoom: 2 }));
      draw();
      const { draws, depth } = canvasTest.replayTransforms(recorder.upper2d.calls);
      expect(draws.length).toBeGreaterThan(0);
      for (const { op, transform } of draws)
        expect(transform, op).toEqual([2, 0, 0, 2, 0, 0]);
      expect(depth).toBe(0);
    });

    it("should leave the canvas at identity for the next element", () => {
      const { h, recorder, draw } = setup();
      h.setState((p) => ({ ...p, zoom: 2 }));
      draw();
      recorder.upper2d.line({
        stroke: gray.l5,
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

    const STALE = { stalenessTimeout: TimeSpan.seconds(1).nanoseconds };

    it.each([
      ["in the limits", 60],
      ["out of the limits", 90],
      ["past the end", 120],
    ])("should draw an old value %s the same as a new one", (_, value) => {
      const { component, source, recorder, draw } = setup({
        state: { ...STALE, color: VIOLET, scale: LIMITS },
      });
      source.setValue(value);
      draw();
      const fresh = [...recorder.upper2d.calls];
      vi.advanceTimersByTime(1250);
      expect(component.state.stale).toBe(true);
      draw();
      expect(recorder.upper2d.calls).toEqual(fresh);
    });

    it("should not go stale for an old target", () => {
      const { component, source, target, draw } = setup({ target: 80, state: STALE });
      source.setValue(60);
      target.setValue(70);
      vi.advanceTimersByTime(900);
      source.setValue(61);
      vi.advanceTimersByTime(900);
      expect(component.state.stale).toBe(false);
      expect(fillsIn(draw(), primary.z)).toHaveLength(1);
    });
  });
});
