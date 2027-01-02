// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, TimeSpan, xy } from "@synnaxlabs/x";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { diagram } from "@/vis/diagram/aether";
import { level } from "@/vis/level/aether";
import { canvasTest } from "@/vis/render/testutil";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);

const BOX = box.construct({ x: 0, y: 0 }, { width: 60, height: 200 });
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });

// A vessel of any shape, such as a tank, clips the fill to its outline, so the liquid
// keeps the shape of the vessel at the top and bottom of its travel.
const OUTLINE = "M30,0A30,30 0 0 1 60,30V170L30,200L0,170V30A30,30 0 0 1 30,0Z";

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
    registry: level.REGISTRY,
    children: {
      s: {
        type: level.Level.TYPE,
        state: level.Level.z.parse({
          box: BOX,
          outline: OUTLINE,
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
  return { h, component: h.child<level.Level>("s"), recorder, source, draw };
};

const styles = (recorder: canvasTest.Recorder, prop: string): string[] =>
  recorder.lower2d.calls
    .filter((c) => c.op === `set:${prop}`)
    .map((c) => c.args[0] as string);

// The rects that the liquid and the ground behind it paint, as [x, y, width, height].
const regions = (recorder: canvasTest.Recorder): unknown[][] =>
  recorder.lower2d.calls
    .filter((c) => c.op === "rect" || c.op === "roundRect")
    .map((c) => c.args.slice(0, 4));

const ZOOM = 2;
// The context transform a diagram zoom of ZOOM sets at a device pixel ratio of 1.
const ZOOMED = [2, 0, 0, 2, 0, 0];

describe("level/aether/Level", () => {
  describe("liquid", () => {
    it("should draw on the lower canvas alone, under a symbol's container", () => {
      const { recorder } = setup({ color: ACCENT });
      expect(styles(recorder, "fillStyle")).toContain(color.hex(ACCENT));
      const { draws } = canvasTest.replayTransforms(recorder.upper2d.calls);
      expect(draws).toHaveLength(0);
    });

    it("should measure from a stored lower above the upper", () => {
      const reversed = setup({ bounds: { lower: 100, upper: 0 } }, 25);
      const ordered = setup({ bounds: { lower: 0, upper: 100 } }, 75);
      expect(regions(reversed.recorder)).toEqual(regions(ordered.recorder));
      expect(regions(ordered.recorder)).toEqual([[0, 50, 60, 150]]);
    });

    it.each([
      ["under", -20, 200, 0],
      ["over", 120, 0, 200],
    ])("should stop at the end for a value %s the bounds", (_, value, top, height) => {
      expect(regions(setup({}, value).recorder)).toEqual([[0, top, 60, height]]);
    });

    it("should be empty for a number whose unit does not convert", () => {
      const { recorder, source, draw } = setup({});
      recorder.clear();
      source.setShown({ unit: "°C", mismatched: true });
      draw();
      expect(regions(recorder)).toEqual([[0, 200, 60, 0]]);
    });

    it("should draw nothing while it is hidden, and still go stale", () => {
      vi.useFakeTimers();
      onTestFinished(() => void vi.useRealTimers());
      const { component, recorder, source } = setup({
        hidden: true,
        backgroundColor: ACCENT,
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      source.setValue(50);
      vi.advanceTimersByTime(2000);
      expect(component.state.stale).toBe(true);
      expect(regions(recorder)).toEqual([]);
    });
  });

  describe("staleness", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    const STALE = color.hex(THEME.colors.warning.m1);

    it("should keep its own colors once the source stops sending", () => {
      const { component, recorder, source, draw } = setup({
        color: ACCENT,
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      source.setValue(50);
      vi.advanceTimersByTime(2000);
      expect(component.state.stale).toBe(true);
      draw();
      expect(styles(recorder, "fillStyle")).not.toContain(STALE);
    });
  });

  describe("outline", () => {
    const clips = (recorder: canvasTest.Recorder): unknown[][] =>
      recorder.lower2d.calls.filter((c) => c.op === "clipPath").map((c) => c.args);

    it("should clip the fill and its surface from the top left of the box", () => {
      const { recorder } = setup();
      expect(clips(recorder)).toEqual([
        [OUTLINE, box.topLeft(BOX)],
        [OUTLINE, box.topLeft(BOX)],
      ]);
      // The fill is a plain rectangle up to the level, so its surface stays flat.
      expect(regions(recorder)).toEqual([[0, 100, 60, 100]]);
    });

    it.each([
      [0, 200, 0],
      [50, 100, 112],
      [100, 0, 212],
    ])(
      "should fill submerged nozzles at %i percent without moving the level",
      (value, top, height) => {
        const origin = { x: -1, y: -1 };
        const { recorder } = setup(
          { extent: { origin, box: box.construct(-12, -12, 84, 224) } },
          value,
        );
        expect(clips(recorder)).toEqual([
          [OUTLINE, origin],
          [OUTLINE, origin],
        ]);
        expect(regions(recorder)).toEqual([[-12, top, 84, height]]);
      },
    );
  });

  describe("surface", () => {
    /** surface returns the line along the top of the fill, from its lower canvas. */
    const surface = (recorder: canvasTest.Recorder): number[][] => {
      const { calls } = recorder.lower2d;
      return calls
        .filter((c) => c.op === "moveTo" || c.op === "lineTo")
        .map((c) => c.args as number[]);
    };

    it.each([
      ["an empty", 0, box.bottom(BOX)],
      ["a half", 50, box.center(BOX).y],
      ["a full", 100, box.top(BOX)],
    ])("should draw the surface of %s tank at its level", (_, value, y) => {
      const { recorder } = setup({}, value);
      expect(surface(recorder)).toEqual([
        [box.left(BOX), y],
        [box.right(BOX), y],
      ]);
    });

    it.each([
      ["before the source has a value", {}, NaN],
      ["when the bounds have no span", { bounds: { lower: 50, upper: 50 } }, 50],
    ])("should draw no surface %s", (_, state, value) => {
      const { recorder } = setup(state, value);
      expect(surface(recorder)).toEqual([]);
    });

    it("should draw no surface once the channel is deleted", () => {
      const { recorder, source, draw } = setup();
      expect(surface(recorder)).not.toEqual([]);
      recorder.clear();
      source.status = telem.DELETED_STATUS;
      source.setValue(50);
      draw();
      expect(surface(recorder)).toEqual([]);
    });

    it("should draw the surface lighter than a dark fill", () => {
      const fill = color.construct("#1a3a8a");
      const { recorder } = setup({ color: fill });
      const [stroke] = styles(recorder, "strokeStyle");
      expect(color.oklch(stroke)[0]).toBeCloseTo(color.oklch(fill)[0] + 0.2, 2);
    });

    it("should draw the surface darker than a light fill", () => {
      const fill = color.construct("#e8f0ff");
      const { recorder } = setup({ color: fill });
      const [stroke] = styles(recorder, "strokeStyle");
      expect(color.oklch(stroke)[0]).toBeCloseTo(color.oklch(fill)[0] - 0.2, 2);
    });

    it("should draw no visible surface while the fill is transparent", () => {
      // With no color and no series colors loaded, the fill is transparent.
      const { recorder } = setup({}, 50, []);
      const [stroke] = styles(recorder, "strokeStyle");
      expect(color.opacity(stroke)).toEqual(0);
    });

    it("should draw the surface in its own color when one is set", () => {
      const { recorder } = setup({
        color: color.construct("#1a3a8a"),
        surfaceColor: ACCENT,
      });
      expect(styles(recorder, "strokeStyle")).toEqual([color.hex(ACCENT)]);
    });

    it("should draw the surface lighter than a saturated fill by the full step", () => {
      // Clipping red's lighter tone into sRGB would raise it by only 0.09.
      const fill = color.construct("#ff0000");
      const { recorder } = setup({ color: fill });
      const [stroke] = styles(recorder, "strokeStyle");
      expect(color.oklch(stroke)[0]).toBeCloseTo(color.oklch(fill)[0] + 0.2, 1);
    });
  });

  describe("background", () => {
    const BACKGROUND = color.construct("#336699");

    it("should paint the whole vessel in the background color under the level", () => {
      const { recorder } = setup({ backgroundColor: BACKGROUND, color: ACCENT });
      expect(styles(recorder, "fillStyle")).toEqual([
        color.hex(BACKGROUND),
        color.hex(ACCENT),
      ]);
      expect(regions(recorder)).toEqual([
        [0, 0, 60, 200],
        [0, 100, 60, 100],
      ]);
    });

    it("should paint the background before the source has a value", () => {
      const { recorder } = setup({ backgroundColor: BACKGROUND }, NaN);
      expect(regions(recorder)[0]).toEqual([0, 0, 60, 200]);
    });

    it("should paint no background unless asked", () => {
      const { recorder } = setup();
      expect(regions(recorder)).toEqual([[0, 100, 60, 100]]);
    });
  });

  describe("color", () => {
    it("should draw in the first series color while its color is absent", () => {
      const { recorder } = setup({}, 50, [ACCENT, color.construct("#0000ff")]);
      expect(styles(recorder, "fillStyle")).toContain(color.hex(ACCENT));
    });
  });

  describe("viewport scale", () => {
    it("should draw through the viewport scale, then restore", () => {
      const { h, recorder, draw } = setup();
      h.setState((p) => ({ ...p, zoom: ZOOM }));
      recorder.clear();
      draw();
      expect(regions(recorder)).toHaveLength(1);
      const { draws, depth } = canvasTest.replayTransforms(recorder.lower2d.calls);
      for (const { op, transform } of draws) expect(transform, op).toEqual(ZOOMED);
      expect(depth).toEqual(0);
    });

    it("should leave the canvas at identity for the next element", () => {
      const { h, recorder, draw } = setup();
      h.setState((p) => ({ ...p, zoom: ZOOM }));
      draw();
      recorder.lower2d.line({
        stroke: THEME.colors.gray.l5,
        lineWidth: 1,
        lineDash: 0,
        start: xy.ZERO,
        end: xy.construct(10, 10),
      });
      const { draws } = canvasTest.replayTransforms(recorder.lower2d.calls);
      expect(draws.at(-1)?.transform).toEqual(canvasTest.IDENTITY_TRANSFORM);
    });
  });
});
