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
  box,
  color,
  type destructor,
  type dimensions,
  type location,
  type MultiSeries,
  notation,
  type TimeStamp,
} from "@synnaxlabs/x";
import * as z from "zod";

import type { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import type { draw2d } from "@/vis/draw2d";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export const stateZ = z.object({
  /** The average of the channel, which the line draws. */
  average: telem.seriesSourceSpecZ,
  /** The least and greatest samples of the channel, which the band behind it draws. */
  extremes: telem.seriesSourceSpecZ,
  /** The averages of the channels that draw as gray lines on the same scale. */
  others: telem.seriesSourceSpecZ.array().default([]),
  /** The span of time that the lines cover, in nanoseconds. */
  timeSpan: z.number().positive(),
  /** True when the lines draw behind the number, though a side of it is free. */
  overlaid: z.boolean().default(false),
  /** True when the area under the line fills. */
  filled: z.boolean().default(false),
  /** The bands that tint the background of the lines. */
  redline: color.scaleZ.optional(),
  /**
   * The part of the box of the host that the lines fill, up to its left edge. With
   * none, the lines find a place beside the number or behind it.
   */
  region: box.box.optional(),
  /** True when the greatest and least samples show at the right of the lines. */
  marked: z.boolean().default(false),
});

export type State = z.infer<typeof stateZ>;

// How many pixels one point of a line covers, and the counts of points a line can have.
// A count changes only at a step, so a resize seldom reads again.
const POINT_WIDTH = 1.5;
const COUNTS = [64, 128, 256, 512];
// The least room beside or above the number in which a line draws.
const MIN_WIDTH = 40;
const MIN_HEIGHT = 24;
// The noise of a signal fills at most one part in this many of the height, so a quiet
// signal looks quiet.
const NOISE_PARTS = 4;
// The least height as a part of the value. A float64 rounds a smaller one to zero.
const LEAST_PART = Number.EPSILON * 8;
// A line breaks where it has no samples for this many points, or for this many of the
// usual distances between the samples of a slow channel.
const GAP_POINTS = 3;
const SLOW_GAP = 8;
// How far past the lines the scale goes to reach a band, as a part of their height.
const REACH = 1.5;
const REACH_PAD = 0.15;
const BAND_OPACITY = 0.22;
// How far a band draws past the lines, so a line at its edge sits on it whole.
const BAND_BLEED = 3;
const LINE_WIDTH = 1.25;
const DOT_RADIUS = 2;
// The room between the lines and the bottom of a set region, which the area fills.
const REGION_PAD = 8;
// The space from the lines to the text of a mark, and how far into it the rule goes.
const MARK_GAP = 10;
const MARK_BLEED = 4;
// The gutter grows by whole steps, so a digit that changes seldom moves the lines.
const GUTTER_STEP = 8;
// The least distance between the texts of two marks, and from the middle of a text to
// its baseline.
const MARK_HEIGHT = 14;
const MARK_BASELINE = 4;
const MARK_TEXT: draw2d.FillTextOptions = { useAtlas: true };

/** What the host of a sparkline gives it to lay out. */
export interface LayoutProps {
  /** The box of the host. */
  box: box.Box;
  /** The room that the number takes. */
  number: dimensions.Dimensions;
  /** Where the number sits in the box. */
  location: location.XY;
  /** How the number shows. A move below its last digit never fills the height. */
  precision: number;
  notation: notation.Notation;
  /** The size of a device pixel. The lines move by whole ones. */
  pixel: number;
}

interface Placement {
  plot: box.Box;
  /** The bottom of the area under the line. */
  base: number;
  /** True when the lines draw behind the number. */
  behind: boolean;
  /** True when the line meets the edges of the box, so its end needs no dot. */
  bleeds: boolean;
}

// A point of a line. low and high bound the samples that its mean averages.
interface Point {
  t: number;
  mean: number;
  low: number;
  high: number;
}

interface Vertex {
  x: number;
  mean: number;
  low: number;
  high: number;
}

interface Band {
  top: number;
  bottom: number;
  fill: string;
  /** Where the color of the band turns into the next one, on a smooth redline. */
  blend?: { from: number; to: number; fill: string };
}

/** The stretches of a line between its breaks. */
type Line = Vertex[][];

/** The greatest or the least sample of a line, and how it shows. */
interface End {
  value: number;
  text: string;
}

/** Marks the greatest or the least sample of the line. */
interface Mark {
  text: string;
  /** Where the line reaches the sample. */
  y: number;
  /** The middle of the text, which keeps clear of the other mark. */
  textY: number;
}

export interface Layout extends Placement {
  /** The line of the channel, or null while it has no samples. */
  line: Line | null;
  others: Line[];
  bands: Band[];
  marks: Mark[];
  /** The width at the right of the lines that the marks take. */
  gutter: number;
}

interface Styles {
  /** The strokes and the band of a line beside the number, and behind it. */
  stroke: string;
  strokeBehind: string;
  band: string;
  bandBehind: string;
  areaTop: string;
  areaBottom: string;
  other: string;
  mark: string;
  rule: string;
  markFont: string;
}

// place finds where the lines draw. The number never moves: a box with no room for the
// lines outside the number draws them behind it.
const place = (
  { box: b, number, location: { x, y } }: LayoutProps,
  { overlaid, filled, region }: State,
): Placement => {
  if (region != null)
    return {
      plot: box.construct(
        box.topLeft(region),
        box.width(region),
        Math.max(0, box.height(region) - REGION_PAD),
      ),
      base: box.bottom(region),
      behind: false,
      bleeds: false,
    };
  const { width, height } = box.dims(b);
  const { x: left, y: top } = box.topLeft(b);
  if (!overlaid && y !== "center" && height >= number.height + MIN_HEIGHT + 12) {
    const inset = filled ? 0 : 16;
    const from = y === "top" ? number.height + 10 : 10;
    const plot = box.construct(
      { x: left + inset, y: top + from },
      Math.max(0, width - inset * 2),
      height - number.height - 20,
    );
    return {
      plot,
      base: filled ? box.bottom(b) : box.bottom(plot) + DOT_RADIUS,
      behind: false,
      bleeds: filled,
    };
  }
  if (!overlaid && x !== "center" && width >= number.width + MIN_WIDTH + 18) {
    const pad = Math.max(5, height * 0.2);
    const plot = box.construct(
      { x: left + (x === "right" ? 12 : number.width + 6), y: top + pad },
      width - number.width - 18,
      Math.max(0, height - pad * 2),
    );
    return {
      plot,
      base: box.bottom(plot) + DOT_RADIUS,
      behind: false,
      bleeds: false,
    };
  }
  return {
    plot: box.construct({ x: left, y: top + height * 0.22 }, width, height * 0.66),
    base: box.bottom(b),
    behind: true,
    bleeds: true,
  };
};

const countOf = (width: number): number =>
  COUNTS.find((c) => c * POINT_WIDTH >= width) ?? COUNTS[COUNTS.length - 1];

// usualOf returns the median of a distance between neighbor points.
const usualOf = (points: Point[], distance: (a: Point, b: Point) => number): number => {
  if (points.length < 2) return 0;
  const values = new Float64Array(points.length - 1);
  for (let i = 0; i < values.length; i++)
    values[i] = distance(points[i], points[i + 1]);
  return values.sort()[values.length >> 1];
};

// noiseOf returns the usual distance between the samples of neighbor points.
const noiseOf = (points: Point[]): number =>
  usualOf(points, (a, b) => Math.max(a.high, b.high) - Math.min(a.low, b.low));

// gapOf returns the time with no samples that breaks a line whose points cover span
// each.
const gapOf = (points: Point[], span: number): number => {
  const usual = usualOf(points, (a, b) => b.t - a.t);
  return usual > span * 1.5 ? usual * SLOW_GAP : span * GAP_POINTS;
};

// niceCeil returns the next 1, 2, or 5 times a power of ten, so the scale holds still.
const niceCeil = (v: number): number => {
  if (v <= 0) return 0;
  const power = 10 ** Math.floor(Math.log10(v));
  return ([1, 2, 5].find((m) => m * power >= v) ?? 10) * power;
};

// lastDigit returns the step of the last digit that a number near v shows.
const lastDigit = (
  v: number,
  { precision, notation }: Pick<LayoutProps, "precision" | "notation">,
): number => {
  if (notation === "standard") return 10 ** -precision;
  const exp = Math.floor(Math.log10(Math.abs(v) || 1));
  // An engineering number puts up to three digits before its point.
  const first = notation === "engineering" ? Math.floor(exp / 3) * 3 : exp;
  return 10 ** (first - precision);
};

// extremesOf returns the least and greatest samples of the lines.
const extremesOf = (lines: Point[][]): [number, number] => {
  let least = Infinity;
  let greatest = -Infinity;
  lines.forEach((points) =>
    points.forEach(({ low, high }) => {
      least = Math.min(least, low);
      greatest = Math.max(greatest, high);
    }),
  );
  return [least, greatest];
};

// marksOf returns the marks of ends, whose greatest sample comes first.
const marksOf = (ends: End[], yOf: (v: number) => number): Mark[] => {
  const marks = ends.map(({ text, value }) => {
    const y = yOf(value);
    return { text, y, textY: y };
  });
  if (marks.length < 2) return marks;
  const [greatest, least] = marks;
  const shift = Math.max(0, MARK_HEIGHT - (least.y - greatest.y)) / 2;
  greatest.textY -= shift;
  least.textY += shift;
  return marks;
};

const isFinitePoint = ({ mean, low, high }: Point): boolean =>
  Number.isFinite(mean) && Number.isFinite(low) && Number.isFinite(high);

/** Reads the points of one channel. */
class Reader {
  private average: telem.SeriesSource | undefined;
  private extremes: telem.SeriesSource | undefined;
  private stops: destructor.Destructor[] = [];
  // held serves while a source loads, so a line never mixes points of two requests.
  private held: Point[] = [];
  private loaded = false;

  /** True once a read ended and found no samples. */
  get empty(): boolean {
    return this.loaded && this.held.length === 0;
  }

  update(
    ctx: aether.Context,
    average: telem.SeriesSourceSpec,
    extremes: telem.SeriesSourceSpec | undefined,
    onChange: () => void,
  ): void {
    this.stop();
    const prev = this.average;
    this.average = telem.useSource(ctx, average, prev);
    // A new source serves another channel, so the points held are not its own.
    if (this.average !== prev) {
      this.held = [];
      this.loaded = false;
    }
    this.stops.push(this.average.onChange(onChange));
    if (extremes == null) {
      this.extremes?.cleanup?.();
      this.extremes = undefined;
      return;
    }
    this.extremes = telem.useSource(ctx, extremes, this.extremes);
    this.stops.push(this.extremes.onChange(onChange));
  }

  read(count: number): Point[] {
    const average = this.average?.value({ points: count });
    // Each point of the band is a pair of samples.
    const extremes = this.extremes?.value({ points: count * 2 });
    if (average == null) return [];
    if (average.status.variant === "loading") return this.held;
    if (extremes?.status.variant === "loading") return this.held;
    this.held = this.merge(average, extremes);
    // A source with no Core to read from succeeds too, but gives no times.
    this.loaded = average.status.variant === "success" && average.time != null;
    return this.held;
  }

  cleanup(): void {
    this.stop();
    this.average?.cleanup?.();
    this.extremes?.cleanup?.();
  }

  private stop(): void {
    this.stops.forEach((s) => s());
    this.stops = [];
  }

  // Joins each average with the pair whose stamps hold its own.
  private merge(
    average: ReturnType<telem.SeriesSource["value"]>,
    extremes: ReturnType<telem.SeriesSource["value"]> | undefined,
  ): Point[] {
    const points: Point[] = [];
    const means = samplesOf(average.data[1]);
    const stamps = samplesOf(average.time);
    if (means == null || stamps == null) return points;
    const pairs = samplesOf(extremes?.data[1]);
    const pairStamps = samplesOf(extremes?.time);
    for (let i = 0, j = 0; i < means.length; i++) {
      const stamp = stamps[i];
      const mean = Number(means[i]);
      const point: Point = { t: Number(stamp), mean, low: mean, high: mean };
      if (pairs != null && pairStamps != null) {
        while (j + 1 < pairs.length && pairStamps[j + 1] < stamp) j += 2;
        if (j + 1 < pairs.length && pairStamps[j] <= stamp) {
          point.low = Number(pairs[j]);
          point.high = Number(pairs[j + 1]);
          point.mean = Math.min(Math.max(mean, point.low), point.high);
        }
      }
      if (isFinitePoint(point)) points.push(point);
    }
    // The line reaches the newest sample, not the middle of the point that holds it.
    const last = points.at(-1);
    if (last != null && average.end != null) last.t = endOf(average.end);
    return points;
  }
}

// Returns every sample in time order. Points in two units come as two series.
const samplesOf = (
  m: MultiSeries | undefined,
): ArrayLike<number | bigint> | undefined =>
  m == null || m.series.length < 2
    ? m?.series.at(0)?.data
    : m.series.flatMap((s) => Array.from(s.data as ArrayLike<number | bigint>));

const endOf = (end: TimeStamp): number => Number(end.valueOf());

/**
 * Draws the recent samples of a channel in the box of a number, without an axis. It
 * finds its own scale, and ends at the newest sample.
 */
export class Sparkline {
  private state: State | null = null;
  private readonly line = new Reader();
  private others: Reader[] = [];
  private styles: Styles | null = null;
  private renderCtx: render.Context | null = null;
  // bands are the bands of the redline that paint, by threshold. An open one has no low
  // end.
  private bands: {
    from: number;
    to: number;
    isOpen: boolean;
    fill: string;
    next?: string;
  }[] = [];

  /** Takes a new state. onChange runs when the lines need to draw again. */
  update(ctx: aether.Context, state: State, onChange: () => void): void {
    this.state = state;
    this.line.update(ctx, state.average, state.extremes, onChange);
    this.others.slice(state.others.length).forEach((r) => r.cleanup());
    this.others = state.others.map((spec, i) => {
      const reader = this.others[i] ?? new Reader();
      reader.update(ctx, spec, undefined, onChange);
      return reader;
    });
    this.renderCtx = render.Context.use(ctx);
    const t = theming.use(ctx);
    const { colors } = t;
    const tint = (opacity: number): string =>
      color.hex(color.setOpacity(colors.primary.z, opacity));
    this.styles = {
      stroke: tint(1),
      strokeBehind: tint(0.65),
      band: tint(0.42),
      bandBehind: tint(0.2),
      areaTop: tint(0.28),
      areaBottom: tint(0.03),
      other: color.hex(colors.gray.l8),
      mark: color.hex(colors.gray.l9),
      rule: color.hex(colors.gray.l5),
      markFont: theme.fontString(t, { level: "small", variant: "numeric" }),
    };
    const { bands, smooth } = state.redline ?? { bands: [], smooth: false };
    const fillOf = (c: color.Color): string =>
      color.hex(color.setOpacity(c, color.opacity(c) * BAND_OPACITY));
    this.bands = color.sortBands(bands).map((band, i, sorted) => {
      const next = sorted.at(i + 1);
      return {
        from: band.threshold,
        to: next?.threshold ?? Infinity,
        isOpen: i === 0 && color.isOpenBelow(sorted),
        fill: fillOf(band.color),
        next: smooth && next != null ? fillOf(next.color) : undefined,
      };
    });
  }

  /** True once the read of the channel ended and found no samples. */
  get empty(): boolean {
    return this.line.empty;
  }

  cleanup(): void {
    this.line.cleanup();
    this.others.forEach((r) => r.cleanup());
  }

  /** @returns null when there is nothing to draw. */
  layout(props: LayoutProps): Layout | null {
    const { state } = this;
    if (state == null) return null;
    const placement = place(props, state);
    if (box.areaIsZero(placement.plot)) return null;
    // The count comes before the gutter, so a mark that changes width reads nothing.
    const count = countOf(box.width(placement.plot));
    const { timeSpan } = state;
    let line = this.line.read(count);
    let others = this.others.map((r) => r.read(count));
    const newest = Math.max(...[line, ...others].map((p) => p.at(-1)?.t ?? -Infinity));
    if (newest === -Infinity) return null;
    const span = timeSpan / count;
    const start = newest - timeSpan - span;
    line = line.filter(({ t }) => t >= start);
    others = others.map((points) => points.filter(({ t }) => t >= start));
    const ends = this.endsOf(line, props);
    const gutter = this.gutterOf(ends, box.width(placement.plot));
    const plot = box.construct(
      box.topLeft(placement.plot),
      Math.max(0, box.width(placement.plot) - gutter),
      box.height(placement.plot),
    );
    if (box.areaIsZero(plot)) return null;
    const width = box.width(plot);
    const pixelTime = (timeSpan / width) * props.pixel;
    const end = Math.ceil(newest / pixelTime) * pixelTime;
    const [lower, upper] = this.scale([line, ...others], props);
    const [right, bottom] = [box.right(plot), box.bottom(plot)];
    const xOf = (t: number): number => right - ((end - t) / timeSpan) * width;
    const factor = box.height(plot) / (upper - lower);
    const yOf = (v: number): number => bottom - (v - lower) * factor;
    const project = (points: Point[]): Line => {
      const gap = gapOf(points, span);
      const out: Line = [];
      points.forEach(({ t, mean, low, high }, i) => {
        if (i === 0 || t - points[i - 1].t > gap) out.push([]);
        out[out.length - 1].push({
          x: xOf(t),
          mean: yOf(mean),
          low: yOf(low),
          high: yOf(high),
        });
      });
      return out;
    };
    const top = box.top(plot);
    return {
      ...placement,
      plot,
      gutter,
      marks: gutter === 0 ? [] : marksOf(ends, yOf),
      line: line.length === 0 ? null : project(line),
      others: others.map(project),
      bands: this.bands
        .map(({ from, to, isOpen, fill, next }) => ({
          top: Math.max(top - BAND_BLEED, yOf(to)),
          bottom: Math.min(bottom + BAND_BLEED, isOpen ? Infinity : yOf(from)),
          fill,
          blend:
            next == null ? undefined : { from: yOf(from), to: yOf(to), fill: next },
        }))
        .filter((b) => b.bottom > b.top),
    };
  }

  /** Draws the lines at opacity. */
  draw(
    canvas: draw2d.Canvas,
    { plot, behind, bleeds, base, line, others, bands, marks }: Layout,
    opacity: number,
    stale: boolean,
  ): void {
    const { styles, state } = this;
    if (styles == null || state == null) return;
    canvas.globalAlpha = opacity;
    this.drawMarks(canvas, plot, marks, styles);
    canvas.globalAlpha = stale ? opacity * staleness.OPACITY : opacity;
    const [left, width] = [box.left(plot), box.width(plot)];
    bands.forEach(({ top, bottom, fill, blend }) => {
      if (blend == null) canvas.fillStyle = fill;
      else {
        const gradient = canvas.createLinearGradient(0, blend.from, 0, blend.to);
        gradient.addColorStop(0, fill);
        gradient.addColorStop(1, blend.fill);
        canvas.fillStyle = gradient;
      }
      canvas.fillRect(left, top, width, bottom - top);
    });
    canvas.lineWidth = LINE_WIDTH;
    canvas.lineJoin = "round";
    canvas.lineCap = "round";
    const stroke = (l: Line): void => {
      canvas.beginPath();
      l.forEach((stretch) =>
        stretch.forEach(({ x, mean }, i) =>
          i === 0 ? canvas.moveTo(x, mean) : canvas.lineTo(x, mean),
        ),
      );
      canvas.stroke();
    };
    canvas.strokeStyle = styles.other;
    others.forEach(stroke);
    if (line != null) {
      if (state.filled) {
        const area = canvas.createLinearGradient(0, box.top(plot), 0, base);
        area.addColorStop(0, styles.areaTop);
        area.addColorStop(1, styles.areaBottom);
        canvas.fillStyle = area;
        canvas.beginPath();
        line.forEach((stretch) => {
          canvas.moveTo(stretch[0].x, base);
          stretch.forEach(({ x, mean }) => canvas.lineTo(x, mean));
          canvas.lineTo(stretch[stretch.length - 1].x, base);
          canvas.closePath();
        });
        canvas.fill();
      }
      canvas.fillStyle = behind ? styles.bandBehind : styles.band;
      canvas.beginPath();
      line.forEach((stretch) => {
        stretch.forEach(({ x, high }, i) =>
          i === 0 ? canvas.moveTo(x, high) : canvas.lineTo(x, high),
        );
        for (let i = stretch.length - 1; i >= 0; i--)
          canvas.lineTo(stretch[i].x, stretch[i].low);
        canvas.closePath();
      });
      canvas.fill();
      canvas.strokeStyle = behind ? styles.strokeBehind : styles.stroke;
      stroke(line);
      if (!bleeds) {
        const { x, mean } = line[line.length - 1].at(-1)!;
        const size = DOT_RADIUS * 2;
        canvas.fillStyle = styles.stroke;
        canvas.beginPath();
        canvas.roundRect(x - DOT_RADIUS, mean - DOT_RADIUS, size, size, DOT_RADIUS);
        canvas.fill();
      }
    }
    canvas.globalAlpha = opacity;
  }

  private drawMarks(
    canvas: draw2d.Canvas,
    plot: box.Box,
    marks: Mark[],
    { mark, rule, markFont }: Styles,
  ): void {
    if (marks.length === 0) return;
    canvas.font = markFont;
    canvas.textAlign = "left";
    canvas.textBaseline = "alphabetic";
    const [left, width] = [box.left(plot), box.width(plot)];
    marks.forEach(({ text, y, textY }) => {
      // One mark names the whole of a flat line, which needs no rule.
      if (marks.length > 1) {
        canvas.fillStyle = rule;
        canvas.fillRect(left, Math.round(y), width + MARK_BLEED, 0.5);
      }
      canvas.fillStyle = mark;
      const x = left + width + MARK_GAP;
      canvas.fillText(text, x, textY + MARK_BASELINE, MARK_TEXT);
    });
  }

  // endsOf returns the greatest and least samples of the line to mark. A line whose
  // samples all show as one number has one.
  private endsOf(line: Point[], { precision, notation: n }: LayoutProps): End[] {
    if (!this.state?.marked || line.length === 0) return [];
    const show = (v: number): string => notation.stringifyNumber(v, precision, n);
    const [least, greatest] = extremesOf([line]);
    const ends = [greatest, least].map((value) => ({ value, text: show(value) }));
    if (ends[0].text !== ends[1].text) return ends;
    return [{ value: (greatest + least) / 2, text: ends[0].text }];
  }

  // gutterOf returns the width that ends take beside lines in a width of room. Numbers
  // that would take most of it get none, so the lines keep it.
  private gutterOf(ends: End[], room: number): number {
    const { renderCtx, styles } = this;
    if (renderCtx == null || styles == null || ends.length === 0) return 0;
    const widths = ends.map(
      ({ text }) => renderCtx.text.dimensions(text, styles.markFont, MARK_TEXT).width,
    );
    const steps = Math.ceil(Math.max(...widths) / GUTTER_STEP);
    const gutter = steps * GUTTER_STEP + MARK_GAP;
    return gutter > room / 2 ? 0 : gutter;
  }

  // scale returns the least and greatest value of the height.
  private scale(
    lines: Point[][],
    props: Pick<LayoutProps, "precision" | "notation">,
  ): [number, number] {
    let [lower, upper] = extremesOf(lines);
    const middle = (upper + lower) / 2;
    const least = Math.max(
      lastDigit(middle, props),
      niceCeil(NOISE_PARTS * Math.max(...lines.map(noiseOf))),
      Math.abs(middle) * LEAST_PART,
    );
    if (upper - lower < least)
      [lower, upper] = [middle - least / 2, middle + least / 2];
    const height = upper - lower;
    this.bands.forEach(({ from, isOpen }) => {
      // An open band shows no edge at its threshold.
      if (isOpen) return;
      if (from > upper && from - upper < height * REACH)
        upper = from + height * REACH_PAD;
      if (from < lower && lower - from < height * REACH)
        lower = from - height * REACH_PAD;
    });
    return [lower, upper];
  }
}
