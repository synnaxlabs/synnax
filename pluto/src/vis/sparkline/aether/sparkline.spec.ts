// Copyright 2026 Synnax Labs, Inc.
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
  Series,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { canvasTest } from "@/vis/render/testutil";
import { sparkline } from "@/vis/sparkline/aether";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);
const BOX = box.construct({ x: 100, y: 50 }, { width: 240, height: 40 });
const NUMBER = { width: 80, height: 26 };
const SPAN = TimeSpan.minutes(2);
// The points a line of BOX has beside NUMBER: its 142 pixels take 128 of 1.5 each.
const POINTS = 128;
const PERIOD = SPAN.nanoseconds / POINTS;
const START = TimeStamp.seconds(1_000);

type Data = [bounds.Bounds, MultiSeries];

interface Points {
  source: telemTest.TestSource<Data>;
  /** Replaces the points. */
  set: (values: number[], indices?: number[]) => void;
}

const stampAt = (index: number): bigint =>
  START.valueOf() + BigInt(Math.round(index * PERIOD));

// Serves one value per index, where an index is one point of the line. The newest
// sample is the end of the last point.
const createPoints = (values: number[], indices?: number[]): Points => {
  const source = telemTest.source<Data>([bounds.INVALID, new MultiSeries()]);
  const set = (values: number[], indices = values.map((_, i) => i)): void => {
    const series = new Series({ data: values, dataType: DataType.FLOAT64 });
    source.time = new MultiSeries([
      new Series({
        data: new BigInt64Array(indices.map(stampAt)),
        dataType: DataType.TIMESTAMP,
      }),
    ]);
    source.end =
      indices.length === 0
        ? undefined
        : new TimeStamp(stampAt(indices[indices.length - 1]));
    source.setValue([series.bounds, new MultiSeries([series])]);
  };
  set(values, indices);
  return { source, set };
};

interface SetupProps {
  average: Points;
  extremes?: Points;
  others?: Points[];
  state?: Partial<z.input<typeof sparkline.stateZ>>;
}

const hostStateZ = z.object({ sparkline: sparkline.stateZ });

// Holds a sparkline as a component does.
class Host extends aether.Leaf<typeof hostStateZ> {
  static readonly TYPE = "sparkline-host";
  static readonly z = hostStateZ;
  override schema = Host.z;
  readonly line = new sparkline.Sparkline();
  readonly onChange = vi.fn();

  override afterUpdate(ctx: aether.Context): void {
    this.line.update(ctx, this.state.sparkline, this.onChange);
  }

  override afterDelete(): void {
    this.line.cleanup();
  }
}

const setup = ({ average, extremes, others = [], state = {} }: SetupProps) => {
  const spec = ({ source }: Points): telem.SeriesSourceSpec =>
    telemTest.seriesSourceSpec(source);
  // A source with no pairs leaves each point with no band.
  const pairs = extremes ?? createPoints([]);
  const h = renderAether(Host, {
    state: {
      sparkline: {
        average: spec(average),
        extremes: spec(pairs),
        others: others.map(spec),
        timeSpan: SPAN.nanoseconds,
        ...state,
      },
    },
    theming: { theme: THEME, fontURLs: [] },
    render: canvasTest.record(),
  });
  const { line, onChange } = h.component;
  const layout = (
    props: Partial<sparkline.LayoutProps> = {},
  ): sparkline.Layout | null =>
    line.layout({
      box: BOX,
      number: NUMBER,
      location: location.CENTER_LEFT,
      precision: 2,
      notation: "standard",
      pixel: 1,
      ...props,
    });
  const draw = (
    props: Partial<sparkline.LayoutProps> = {},
    { opacity = 1, stale = false }: { opacity?: number; stale?: boolean } = {},
  ): canvasTest.RecordingCanvas => {
    const { upper2d } = canvasTest.record();
    const next = layout(props);
    if (next != null) line.draw(upper2d, next, opacity, stale);
    return upper2d;
  };
  return { h, line, layout, draw, onChange };
};

const layoutOf = (
  props: SetupProps,
  layoutProps?: Partial<sparkline.LayoutProps>,
): sparkline.Layout => {
  const layout = setup(props).layout(layoutProps);
  if (layout == null) throw new Error("expected the sparkline to draw");
  return layout;
};

// A line of n points that rises across its whole height.
const ramp = (n = POINTS): Points =>
  createPoints(Array.from({ length: n }, (_, i) => i));

const callsOf = (canvas: canvasTest.RecordingCanvas, op: string): unknown[][] =>
  canvas.calls.filter((c) => c.op === op).map(({ args }) => args);

// The lines move by whole pixels, so an edge is exact to one.
const expectWithinPixel = (actual: number | undefined, expected: number): void =>
  expect(Math.abs((actual ?? NaN) - expected)).toBeLessThanOrEqual(1);

const PRIMARY = THEME.colors.primary.z;

describe("sparkline", () => {
  describe("placement", () => {
    it.each<[string, location.XY, number, number]>([
      ["right of a number on the left", location.CENTER_LEFT, 186, 142],
      ["left of a number on the right", location.CENTER_RIGHT, 112, 142],
    ])("should draw %s", (_, at, left, width) => {
      const { plot, behind } = layoutOf({ average: ramp() }, { location: at });
      expect(box.left(plot)).toBeCloseTo(left);
      expect(box.width(plot)).toBeCloseTo(width);
      expect(behind).toBe(false);
    });

    it.each<[string, location.XY, number]>([
      ["under a number at the top", location.TOP_LEFT, 50 + NUMBER.height + 10],
      ["over a number at the bottom", location.BOTTOM_RIGHT, 50 + 10],
    ])("should draw %s of a tall box", (_, at, top) => {
      const tall = box.construct({ x: 100, y: 50 }, { width: 240, height: 100 });
      const { plot, behind } = layoutOf(
        { average: ramp() },
        { location: at, box: tall },
      );
      expect(box.top(plot)).toBeCloseTo(top);
      expect(box.height(plot)).toBeCloseTo(100 - NUMBER.height - 20);
      expect(behind).toBe(false);
    });

    it("should draw behind a centered number, across the box", () => {
      const { plot, behind } = layoutOf(
        { average: ramp() },
        { location: location.CENTER },
      );
      expect(box.left(plot)).toBeCloseTo(box.left(BOX));
      expect(box.right(plot)).toBeCloseTo(box.right(BOX));
      expect(behind).toBe(true);
    });

    it("should draw behind a number on a side when overlaid", () => {
      const { plot, behind } = layoutOf({ average: ramp(), state: { overlaid: true } });
      expect(box.width(plot)).toBeCloseTo(box.width(BOX));
      expect(behind).toBe(true);
    });

    it("should draw behind a number that leaves no room beside it", () => {
      const narrow = box.construct({ x: 0, y: 0 }, { width: 120, height: 40 });
      expect(layoutOf({ average: ramp() }, { box: narrow }).behind).toBe(true);
    });

    it("should draw inside its box at every place of the number and size", () => {
      const { layout } = setup({ average: ramp() });
      [10, 27, 60, 200].forEach((height) =>
        [20, 100, 400].forEach((width) =>
          [...location.Y_LOCATIONS, "center" as const].forEach((y) =>
            [...location.X_LOCATIONS, "center" as const].forEach((x) => {
              const b = box.construct({ x: 5, y: 7 }, { width, height });
              const plot = layout({ box: b, location: { x, y } })?.plot;
              expect(plot == null || box.contains(b, plot)).toBe(true);
            }),
          ),
        ),
      );
    });

    it("should draw nothing in a box with no area", () => {
      const { layout } = setup({ average: ramp() });
      expect(layout({ box: box.ZERO })).toBeNull();
    });
  });

  describe("points", () => {
    it("should end at the newest sample and cover its time span", () => {
      const { plot, line } = layoutOf({ average: ramp(POINTS + 1) });
      const [stretch] = line ?? [];
      expectWithinPixel(stretch.at(-1)?.x, box.right(plot));
      expectWithinPixel(stretch[1].x, box.left(plot) + box.width(plot) / POINTS);
    });

    it("should start where its samples start when they cover less time", () => {
      const { plot, line } = layoutOf({ average: ramp(POINTS / 2 + 1) });
      expectWithinPixel(line?.[0][0].x, box.center(plot).x);
    });

    it("should draw nothing with no samples", () => {
      expect(setup({ average: createPoints([]) }).layout()).toBeNull();
    });

    it("should skip a point that is not a finite number", () => {
      const { line } = layoutOf({ average: createPoints([1, NaN, 3, Infinity, 5]) });
      expect(line?.flat()).toHaveLength(3);
    });

    it("should bound each average by the pair whose stamps hold it", () => {
      const average = createPoints([10, 20, 30]);
      const extremes = createPoints([5, 15, 12, 28, 25, 40], [0, 0, 1, 1, 2, 2]);
      const { line } = layoutOf({ average, extremes });
      const [stretch] = line ?? [];
      // The pixels of a value grow as the value falls.
      stretch.forEach(({ low, mean, high }) => {
        expect(high).toBeLessThan(mean);
        expect(low).toBeGreaterThan(mean);
      });
    });

    it("should draw one line through points that come as two series", () => {
      const values = Array.from({ length: 10 }, (_, i) => i);
      const whole = layoutOf({ average: createPoints(values) }).line;
      const average = createPoints(values);
      const split = ({ series: [s] }: MultiSeries): MultiSeries =>
        new MultiSeries([s.slice(0, 4), s.slice(4)]);
      const { source } = average;
      source.time = split(source.time ?? new MultiSeries());
      const [range, points] = source.value().data;
      source.setValue([range, split(points)]);
      expect(layoutOf({ average }).line).toEqual(whole);
    });

    it("should keep an average that rounds past its pair inside the band", () => {
      const average = createPoints([10.0001]);
      const extremes = createPoints([9, 10], [0, 0]);
      const [[{ mean, high }]] = layoutOf({ average, extremes }).line ?? [];
      expect(mean).toBeCloseTo(high);
    });

    it("should keep its last points while new ones load", () => {
      const average = ramp(10);
      const { layout } = setup({ average });
      const before = layout()?.line;
      average.source.status = { ...average.source.status, variant: "loading" };
      average.set([]);
      expect(layout()?.line).toEqual(before);
    });

    describe("empty", () => {
      const setLoading = ({ source }: Points, loading: boolean): void => {
        const variant = loading ? "loading" : "success";
        source.status = { ...source.status, variant };
      };

      it("should be true once a read ends and finds no samples", () => {
        const average = createPoints([]);
        setLoading(average, true);
        const { layout, line } = setup({ average });
        layout();
        expect(line.empty).toBe(false);
        setLoading(average, false);
        layout();
        expect(line.empty).toBe(true);
      });

      it("should be false once samples arrive", () => {
        const average = createPoints([]);
        const { layout, line } = setup({ average });
        layout();
        average.set([1, 2, 3]);
        layout();
        expect(line.empty).toBe(false);
      });

      it("should be false when the read fails", () => {
        const average = createPoints([]);
        average.source.status = { ...average.source.status, variant: "error" };
        const { layout, line } = setup({ average });
        layout();
        expect(line.empty).toBe(false);
      });

      it("should be false when there is no Core to read from", () => {
        const average = createPoints([]);
        average.source.time = undefined;
        const { layout, line } = setup({ average });
        layout();
        expect(line.empty).toBe(false);
      });

      it("should be false while the read of another channel runs", () => {
        const { h, layout, line } = setup({ average: createPoints([]) });
        layout();
        expect(line.empty).toBe(true);
        const next = createPoints([]);
        setLoading(next, true);
        const { state } = h.component;
        const average = telemTest.seriesSourceSpec(next.source);
        h.setState({ ...state, sparkline: { ...state.sparkline, average } });
        layout();
        expect(line.empty).toBe(false);
      });
    });

    it("should ask for new points only when a resize crosses a step", () => {
      const average = ramp();
      const value = vi.spyOn(average.source, "value");
      const { layout } = setup({ average });
      const askedAt = (width: number): number | undefined => {
        layout({ box: box.construct(box.topLeft(BOX), { width, height: 40 }) });
        return value.mock.lastCall?.[0]?.points;
      };
      expect([240, 260, 285].map(askedAt)).toEqual([128, 128, 128]);
      expect(askedAt(400)).toBe(256);
    });

    it("should ask to draw again when a source changes", () => {
      const average = ramp(10);
      const { onChange } = setup({ average });
      average.set([1, 2, 3]);
      expect(onChange).toHaveBeenCalledTimes(1);
    });
  });

  describe("gaps", () => {
    it("should break where a fast channel has no samples", () => {
      const indices = [0, 1, 2, 3, 4, 20, 21, 22, 23];
      const average = createPoints(
        indices.map((i) => i),
        indices,
      );
      expect(layoutOf({ average }).line?.map((s) => s.length)).toEqual([5, 4]);
    });

    it("should join the samples of a slow channel", () => {
      const indices = [0, 10, 20, 31, 40, 50];
      const average = createPoints(
        indices.map((i) => i),
        indices,
      );
      expect(layoutOf({ average }).line).toHaveLength(1);
    });

    it("should break where a slow channel stops", () => {
      const indices = [0, 4, 8, 12, 16, 70, 74, 78];
      const average = createPoints(
        indices.map((i) => i),
        indices,
      );
      expect(layoutOf({ average }).line?.map((s) => s.length)).toEqual([5, 3]);
    });
  });

  describe("scale", () => {
    const heightOf = ({ plot, line }: sparkline.Layout): number => {
      const points = line?.flat() ?? [];
      const highest = Math.min(...points.map(({ high }) => high));
      const lowest = Math.max(...points.map(({ low }) => low));
      return (lowest - highest) / box.height(plot);
    };

    it("should fill its height with a signal that moves", () => {
      expect(heightOf(layoutOf({ average: ramp() }))).toBeCloseTo(1);
    });

    it("should center a flat line", () => {
      const { plot, line } = layoutOf({ average: createPoints([5, 5, 5, 5]) });
      line?.flat().forEach(({ mean }) => expect(mean).toBeCloseTo(box.center(plot).y));
    });

    it("should center a flat line whose value cannot hold the last digit", () => {
      const average = createPoints([101325, 101325, 101325]);
      const { plot, line } = layoutOf({ average }, { precision: 17 });
      const { y } = box.center(plot);
      line
        ?.flat()
        .forEach(({ low, mean, high }) =>
          [low, mean, high].forEach((v) => expect(v).toBeCloseTo(y)),
        );
    });

    it("should keep noise to a part of the height", () => {
      const noisy = Array.from({ length: 100 }, (_, i) => 100 + (i % 2));
      expect(heightOf(layoutOf({ average: createPoints(noisy) }))).toBeLessThan(0.3);
    });

    it("should not magnify a move below the last digit of the number", () => {
      const drift = Array.from({ length: 100 }, (_, i) => 20 + i * 1e-6);
      const average = createPoints(drift);
      expect(heightOf(layoutOf({ average }, { precision: 2 }))).toBeLessThan(0.02);
    });

    it("should take the last digit of a scientific number from its size", () => {
      const small = Array.from({ length: 100 }, (_, i) => 1e-9 + i * 1e-11);
      const average = createPoints(small);
      expect(
        heightOf(layoutOf({ average }, { precision: 2, notation: "scientific" })),
      ).toBeCloseTo(1);
    });

    it("should take the last digit of an engineering number from its mantissa", () => {
      // 12.00ᴇ3 to 12.05ᴇ3 moves by five of its last digits.
      const thousands = Array.from({ length: 100 }, (_, i) => 12_000 + i * 0.5);
      const average = createPoints(thousands);
      expect(
        heightOf(layoutOf({ average }, { precision: 2, notation: "engineering" })),
      ).toBeCloseTo(1);
    });

    it("should fit every line on one scale", () => {
      const others = [createPoints([100, 100, 100])];
      const layout = layoutOf({ average: createPoints([0, 1, 2]), others });
      const { plot } = layout;
      expect(layout.others[0][0][0].mean).toBeCloseTo(box.top(plot));
      expect(layout.line?.[0][0].mean).toBeCloseTo(box.bottom(plot));
    });
  });

  describe("redline", () => {
    const redline: color.Scale = {
      bands: [
        {
          key: "high",
          threshold: 150,
          color: color.construct("#ff0000"),
          flashing: false,
          normal: false,
        },
      ],
      smooth: false,
    };

    it("should reach a threshold near the line", () => {
      const { bands, plot } = layoutOf({ average: ramp(), state: { redline } });
      expect(bands).toHaveLength(1);
      expect(bands[0].top).toBeLessThan(bands[0].bottom);
      expect(bands[0].bottom).toBeLessThan(box.bottom(plot));
    });

    it("should leave out a threshold far from the line", () => {
      const average = createPoints([1, 2, 3, 4]);
      expect(layoutOf({ average, state: { redline } }).bands).toHaveLength(0);
    });

    it.each([
      ["to the bottom under a normal one", true],
      ["from its threshold up with no normal one", false],
    ])("should tint the lowest band %s", (_, normal) => {
      const [low] = redline.bands;
      const good = { ...low, key: "good", threshold: 170, normal };
      const limits = { bands: [low, good], smooth: false };
      const average = createPoints([140, 150, 160]);
      const { bands, plot } = layoutOf({ average, state: { redline: limits } });
      expect(bands[0].bottom >= box.bottom(plot)).toBe(normal);
    });

    it("should not reach the threshold of a band with no low end", () => {
      const [high] = redline.bands;
      const low = { ...high, key: "low", threshold: -50 };
      const limits = { bands: [low, { ...high, normal: true }], smooth: false };
      const { line, plot } = layoutOf({ average: ramp(), state: { redline: limits } });
      expect(line?.[0][0].mean).toBeCloseTo(box.bottom(plot));
    });

    it("should blend the bands of a smooth redline from threshold to threshold", () => {
      const [high] = redline.bands;
      const low = { ...high, key: "low", threshold: 0, color: color.construct("#0f0") };
      const smooth = { bands: [high, low], smooth: true };
      const average = ramp();
      const { bands, plot } = layoutOf({ average, state: { redline: smooth } });
      expect(bands[0].blend?.from).toBeCloseTo(box.bottom(plot));
      expect(bands[0].blend?.to).toBeCloseTo(bands[1].bottom);
      expect(bands[0].blend?.fill).toBe(bands[1].fill);
      expect(bands[1].blend).toBeUndefined();
      const canvas = setup({ average, state: { redline: smooth } }).draw();
      expect(callsOf(canvas, "createLinearGradient")).toHaveLength(1);
    });

    it("should tint its bands under the line", () => {
      const canvas = setup({ average: ramp(), state: { redline } }).draw();
      const ops = canvas.calls.map(({ op }) => op);
      expect(ops.indexOf("fillRect")).toBeLessThan(ops.indexOf("stroke"));
    });
  });

  describe("draw", () => {
    const strokes = (canvas: canvasTest.RecordingCanvas): unknown[] =>
      callsOf(canvas, "set:strokeStyle").map(([style]) => style);

    it("should draw the line of the value over the other lines", () => {
      const others = [createPoints([3, 2, 1]), createPoints([1, 1, 1])];
      const canvas = setup({ average: createPoints([1, 2, 3]), others }).draw();
      expect(callsOf(canvas, "stroke")).toHaveLength(3);
      expect(strokes(canvas).at(-1)).toBe(color.hex(PRIMARY));
      expect(strokes(canvas)[0]).toBe(color.hex(THEME.colors.gray.l8));
    });

    it("should draw a fainter line behind the number", () => {
      const canvas = setup({ average: ramp(), state: { overlaid: true } }).draw();
      expect(strokes(canvas).at(-1)).toBe(color.hex(color.setOpacity(PRIMARY, 0.65)));
    });

    it("should mark the newest sample of a line that ends inside its box", () => {
      const beside = setup({ average: ramp() }).draw();
      expect(callsOf(beside, "roundRect")).toHaveLength(1);
      const behind = setup({ average: ramp(), state: { overlaid: true } }).draw();
      expect(callsOf(behind, "roundRect")).toHaveLength(0);
    });

    it("should fill under the line only when filled", () => {
      const plain = setup({ average: ramp() }).draw();
      expect(callsOf(plain, "createLinearGradient")).toHaveLength(0);
      const filled = setup({ average: ramp(), state: { filled: true } }).draw();
      expect(callsOf(filled, "createLinearGradient")).toHaveLength(1);
    });

    it("should fade a stale line and put the opacity back", () => {
      const canvas = setup({ average: ramp() }).draw({}, { opacity: 0.5, stale: true });
      expect(callsOf(canvas, "set:globalAlpha").map(([a]) => a)).toEqual([
        0.5, 0.2, 0.5,
      ]);
    });

    it("should draw the other lines while the value has no samples", () => {
      const others = [createPoints([1, 2, 3])];
      const canvas = setup({ average: createPoints([]), others }).draw();
      expect(callsOf(canvas, "stroke")).toHaveLength(1);
    });
  });

  describe("region", () => {
    const tall = box.construct({ x: 100, y: 50 }, { width: 240, height: 120 });
    const region = box.construct({ x: 100, y: 90 }, { width: 220, height: 60 });

    it("should fill its region from edge to edge, whatever the number", () => {
      [location.TOP_LEFT, location.CENTER].forEach((at) => {
        const { plot, base, behind, bleeds } = layoutOf(
          { average: ramp(), state: { region, filled: true } },
          { box: tall, location: at },
        );
        expect(box.left(plot)).toBe(box.left(region));
        expect(box.right(plot)).toBe(box.right(region));
        expect(box.top(plot)).toBe(box.top(region));
        expect(box.bottom(plot)).toBeLessThan(box.bottom(region));
        expect(base).toBe(box.bottom(region));
        expect(behind).toBe(false);
        expect(bleeds).toBe(false);
      });
    });

    it("should draw nothing in a region with no height", () => {
      const flat = box.construct(box.topLeft(region), { width: 220, height: 0 });
      const { layout } = setup({ average: ramp(), state: { region: flat } });
      expect(layout({ box: tall })).toBeNull();
    });
  });

  describe("marks", () => {
    const wide = box.construct(box.topLeft(BOX), { width: 400, height: 80 });
    const region = wide;
    const marked = { region, marked: true };

    it("should mark the greatest and the least sample where the line has them", () => {
      const { marks, line } = layoutOf({ average: ramp(), state: marked });
      const [stretch] = line ?? [];
      expect(marks.map(({ text }) => text)).toEqual(["127.00", "0.00"]);
      expect(marks[0].y).toBeCloseTo(stretch.at(-1)?.high ?? NaN);
      expect(marks[1].y).toBeCloseTo(stretch[0].low);
      expect(marks.map(({ y, textY }) => textY - y)).toEqual([0, 0]);
    });

    it("should mark the samples of the band, not of the average", () => {
      const extremes = createPoints([-5, 9], [0, 0]);
      const { marks } = layoutOf({ average: ramp(2), extremes, state: marked });
      expect(marks.map(({ text }) => text)).toEqual(["9.00", "-5.00"]);
    });

    it("should end the lines where the room of the marks starts", () => {
      const { plot, gutter } = layoutOf({ average: ramp(), state: marked });
      expect(gutter).toBeGreaterThan(0);
      expect(box.right(plot)).toBeCloseTo(box.right(region) - gutter);
    });

    it("should mark a flat line once", () => {
      const average = createPoints([5, 5, 5, 5]);
      const { marks } = layoutOf({ average, state: marked });
      expect(marks.map(({ text }) => text)).toEqual(["5.00"]);
    });

    it("should keep the texts of two close samples apart", () => {
      const noisy = Array.from({ length: 100 }, (_, i) => 100 + (i % 2));
      const short = box.construct(box.topLeft(BOX), { width: 400, height: 40 });
      const { marks } = layoutOf({
        average: createPoints(noisy),
        state: { region: short, marked: true },
      });
      const [greatest, least] = marks;
      const between = least.y - greatest.y;
      const textBetween = least.textY - greatest.textY;
      expect(textBetween).toBeGreaterThan(between);
      expect((greatest.textY + least.textY) / 2).toBeCloseTo(
        (greatest.y + least.y) / 2,
      );
    });

    it("should leave the marks out when they would take most of the room", () => {
      const narrow = box.construct(box.topLeft(BOX), { width: 80, height: 80 });
      const average = createPoints([-123456789, 123456789]);
      const { marks, gutter, plot } = layoutOf({
        average,
        state: { region: narrow, marked: true },
      });
      expect(marks).toEqual([]);
      expect(gutter).toBe(0);
      expect(box.width(plot)).toBe(80);
    });

    it("should read no new points when a mark gets wider", () => {
      const average = ramp();
      const value = vi.spyOn(average.source, "value");
      const { layout } = setup({ average, state: marked });
      const before = layout()?.gutter;
      const points = value.mock.lastCall?.[0]?.points;
      average.set([0, 123456789]);
      expect(layout()?.gutter).toBeGreaterThan(before ?? NaN);
      expect(value.mock.lastCall?.[0]?.points).toBe(points);
    });

    it("should draw the marks of a stale line at full opacity", () => {
      const canvas = setup({ average: ramp(), state: marked }).draw(
        {},
        { stale: true },
      );
      const ops = canvas.calls.map(({ op }) => op);
      expect(callsOf(canvas, "fillText").map(([text]) => text)).toEqual([
        "127.00",
        "0.00",
      ]);
      const alphas = callsOf(canvas, "set:globalAlpha").map(([a]) => a);
      expect(alphas).toEqual([1, 0.4, 1]);
      expect(ops.lastIndexOf("fillText")).toBeLessThan(
        canvas.calls.findIndex(
          ({ op, args }) => op === "set:globalAlpha" && args[0] !== 1,
        ),
      );
    });

    it("should draw no marks unless asked", () => {
      const canvas = setup({ average: ramp(), state: { region } }).draw();
      expect(callsOf(canvas, "fillText")).toEqual([]);
    });
  });

  describe("sources", () => {
    // Serves no points, as a source does until its first read lands.
    const loading = (): telem.SeriesSourceSpec => {
      const { source } = createPoints([]);
      source.status = { ...source.status, variant: "loading" };
      return telemTest.seriesSourceSpec(source);
    };

    it("should drop the line of a channel it no longer draws", () => {
      const { h, layout } = setup({ average: ramp() });
      expect(layout()).not.toBeNull();
      h.setState(({ sparkline }) => ({
        sparkline: { ...sparkline, average: loading() },
      }));
      expect(layout()).toBeNull();
    });

    it("should not draw a removed line in place of the one after it", () => {
      const { h, layout } = setup({
        average: ramp(),
        others: [createPoints([1, 2, 3]), createPoints([4, 5, 6])],
      });
      expect(layout()?.others.map((l) => l.length)).toEqual([1, 1]);
      h.setState(({ sparkline }) => ({
        sparkline: { ...sparkline, others: [loading()] },
      }));
      expect(layout()?.others).toEqual([[]]);
    });

    it("should stop listening to a channel it no longer draws", () => {
      const other = createPoints([1, 2, 3]);
      const { h, onChange } = setup({ average: ramp(), others: [other] });
      h.setState(({ sparkline }) => ({ sparkline: { ...sparkline, others: [] } }));
      other.set([4, 5, 6]);
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should stop listening once deleted", () => {
      const average = ramp();
      const { h, onChange } = setup({ average });
      h.unmount();
      average.set([1]);
      expect(onChange).not.toHaveBeenCalled();
    });
  });
});
