// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  array,
  bounds,
  type scale,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { type ScaleLinear, scaleLinear, type ScaleTime, scaleTime } from "d3-scale";
import { type TimeInterval, timeTickInterval } from "d3-time";
import * as z from "zod";

import { precise } from "@/vis/axis/precise";
import { formatRelativeTime, RELATIVE_STEPS } from "@/vis/axis/relative";

export interface Tick {
  position: number;
  label: string;
  /** The index of the segment that holds the tick, on an axis with breaks. */
  segment?: number;
  /**
   * The label of the tick when it anchors its segment: the full date and time. The
   * first tick of each segment whose anchor label fits is the anchor.
   */
  anchorLabel?: string;
}

/** A segment of an axis with breaks, which maps values with its own scale. */
export interface TickSegment {
  /** The decimal positions across the axis that the segment fills. */
  position: bounds.Bounds;
  /** Takes a decimal position across the axis and returns the value there. */
  decimalToDataScale: scale.Transform;
}

export interface TickFactory {
  create: (params: TickFactoryRenderParams) => Tick[];
}

export const tickType = z.enum(["linear", "time", "relative"]);

export type TickType = z.infer<typeof tickType>;

export const tickFactoryProps = z.object({
  tickSpacing: z.number().default(75),
  type: tickType.default("linear"),
});

export type TickFactoryProps = z.input<typeof tickFactoryProps>;
type ParsedTickFactoryProps = z.infer<typeof tickFactoryProps>;

export interface TickFactoryRenderParams {
  /** Scale takes a value in decimal space and returns the corresponding data value. */
  decimalToDataScale: scale.Transform;
  /** Size is the length of the axis in pixels. */
  size: number;
  /**
   * The segments of an axis with breaks, in order. Only a time axis takes more than
   * one. The segments share one tick interval, and each tick has an anchor label.
   */
  segments?: TickSegment[];
}

export const newTickFactory = (props: TickFactoryProps): TickFactory => {
  const parsed = tickFactoryProps.parse(props);
  return TICK_FACTORIES[parsed.type](parsed);
};

class TimeTickFactory implements TickFactory {
  private readonly props: ParsedTickFactoryProps;

  private prevScaleSize: number;
  private prevDomain: TimeRange;
  private currTicks: Tick[];

  private readonly normalScale: ScaleTime<number, number>;
  private readonly preciseScale: precise.TimeScale;

  private prevSegmentKey: number[] = [];
  private segmentTickCache: Tick[] = [];

  private stepSpan = 0;
  private stepCount = 0;
  private step: TimeInterval | null = null;

  constructor(props: ParsedTickFactoryProps) {
    this.props = props;
    this.normalScale = scaleTime();
    this.preciseScale = precise.timeScale();
    this.prevScaleSize = 0;
    this.prevDomain = new TimeRange(new TimeStamp(0), new TimeStamp(0));
    this.currTicks = [];
  }

  create({
    decimalToDataScale: scale,
    size,
    segments = [],
  }: TickFactoryRenderParams): Tick[] {
    const visible = segments.filter(
      ({ position: { lower, upper } }) => Math.max(lower, 0) < Math.min(upper, 1),
    );
    // With one segment in view, no seam is in view, so the axis ticks as one with no
    // breaks.
    if (visible.length > 1) return this.segmentTicks(visible, size);
    if (visible.length === 1) scale = visible[0].decimalToDataScale;
    const domain = new TimeRange(
      new TimeStamp(scale.pos(0)),
      new TimeStamp(scale.pos(1)),
    );
    if (this.prevDomain.equals(domain) && this.prevScaleSize === size)
      return this.currTicks;
    this.prevDomain = domain;

    if (this.prevScaleSize !== size) {
      const range: [number, number] = [0, size];
      this.preciseScale.range(range);
      this.normalScale.range(range);
      this.prevScaleSize = size;
    }

    if (domain.span.milliseconds < 5) {
      this.preciseScale.domain([domain.start, domain.end]);
      const count = calcTickCount(size, this.props.tickSpacing) / 2;
      const ticks = this.preciseScale.ticks(count);
      this.currTicks = ticks.map((tick) => ({
        label: this.preciseScale.formatTick(tick),
        position: this.preciseScale.scale(tick),
      }));
    } else {
      const start = domain.start.date();
      const end = domain.end.date();
      this.normalScale.domain([start, end]);
      const count = calcTickCount(size, this.props.tickSpacing);
      const step = this.stepOf(end.getTime() - start.getTime(), count);
      const ticks = step?.range(start, new Date(end.getTime() + 1)) ?? [];
      this.currTicks = evenlySpaceTwoDayTicks(ticks, domain).map((tick) => ({
        label: this.normalTickLabel(tick),
        position: this.normalScale(tick),
      }));
    }
    return this.currTicks;
  }

  private stepOf(span: number, count: number): TimeInterval | null {
    if (span !== this.stepSpan || count !== this.stepCount) {
      this.stepSpan = span;
      this.stepCount = count;
      this.step = timeStep(span, count);
    }
    return this.step;
  }

  // segmentTicks places ticks in the visible part of each segment at one interval,
  // which the visible time of all segments and the size of the axis pick.
  private segmentTicks(segments: TickSegment[], size: number): Tick[] {
    const visible = segments.map(({ position, decimalToDataScale: s }) => {
      const lower = Math.max(position.lower, 0);
      const upper = Math.min(position.upper, 1);
      return { lower, upper, start: s.pos(lower), end: s.pos(upper), scale: s };
    });
    const key = [size, ...visible.flatMap((v) => [v.lower, v.upper, v.start, v.end])];
    if (array.equal(key, this.prevSegmentKey)) return this.segmentTickCache;
    this.prevSegmentKey = key;
    const total = visible.reduce((sum, { start, end }) => sum + end - start, 0);
    const count = calcTickCount(size, this.props.tickSpacing);
    const interval = timeTickInterval(new Date(0), new Date(total / NS_PER_MS), count);
    this.segmentTickCache =
      interval == null
        ? []
        : visible.flatMap(({ start, end, scale: s }, segment) => {
            const domain = new TimeRange(new TimeStamp(start), new TimeStamp(end));
            const range = interval.range(domain.start.date(), domain.end.date());
            const toDecimal = s.reverse();
            return evenlySpaceTwoDayTicks(range, domain).map((tick) => ({
              label: this.normalTickLabel(tick),
              anchorLabel: anchorLabel(tick),
              segment,
              position: toDecimal.pos(Number(new TimeStamp(tick).valueOf())) * size,
            }));
          });
    return this.segmentTickCache;
  }

  normalTickLabel(date: Date): string {
    const ms = date.getMilliseconds();
    if (date.getSeconds() !== 0 || ms !== 0)
      return `${date.getSeconds()}${ms !== 0 ? `.${fraction(ms)}` : ""}s`;
    // A tick on the minute shows the hour and minute in military time.
    if (date.getHours() !== 0 || date.getMinutes() !== 0) return hourMinute(date);
    // Midnight ticks label the finest calendar unit that changed instead.
    const month = MONTH_FORMAT.format(date);
    if (date.getDate() !== 1) return `${month} ${date.getDate()}`;
    if (date.getMonth() !== 0) return month;
    return `${date.getFullYear()}`;
  }
}

class LinearTickFactory implements TickFactory {
  private readonly props: ParsedTickFactoryProps;
  private prevDomain: bounds.Bounds;
  private prevScaleSize: number;
  private currTicks: Tick[];
  private d3Scale: ScaleLinear<number, number>;

  constructor(props: ParsedTickFactoryProps) {
    this.props = props;
    this.prevDomain = bounds.construct(0, 0);
    this.prevScaleSize = 0;
    this.currTicks = [];
    this.d3Scale = scaleLinear();
  }

  create({ decimalToDataScale: scale, size }: TickFactoryRenderParams): Tick[] {
    const domain = { lower: scale.pos(0), upper: scale.pos(1) };
    if (bounds.equals(this.prevDomain, domain) && this.prevScaleSize === size)
      return this.currTicks;
    if (!bounds.equals(this.prevDomain, domain))
      this.d3Scale = this.d3Scale.domain([domain.lower, domain.upper]);
    if (this.prevScaleSize !== size) this.d3Scale = this.d3Scale.range([0, size]);
    this.prevDomain = domain;
    this.prevScaleSize = size;

    const count = calcTickCount(size, this.props.tickSpacing);
    const ticks = this.d3Scale.ticks(count);
    const step = Math.abs(domain.upper - domain.lower) / count;
    this.currTicks = ticks.map((tick) => ({
      label: linearTickLabel(tick, step),
      position: this.d3Scale(tick),
    }));
    return this.currTicks;
  }
}

// RelativeTickFactory labels a span in nanoseconds from a zero, such as the time since
// the start of a range: T-5 s, T0, T+5 s.
class RelativeTickFactory implements TickFactory {
  private readonly props: ParsedTickFactoryProps;

  constructor(props: ParsedTickFactoryProps) {
    this.props = props;
  }

  create({ decimalToDataScale: scale, size }: TickFactoryRenderParams): Tick[] {
    const lower = scale.pos(0);
    const upper = scale.pos(1);
    const span = upper - lower;
    if (!(span > 0) || size <= 0) return [];
    const target = span / calcTickCount(size, this.props.tickSpacing);
    const step =
      RELATIVE_STEPS.find((s) => s >= target) ??
      RELATIVE_STEPS[RELATIVE_STEPS.length - 1];
    const magnitude = Math.max(Math.abs(lower), Math.abs(upper));
    const ticks: Tick[] = [];
    const first = Math.ceil(lower / step) * step;
    // Far from zero, first + step can round back to first, so the loop counts the
    // steps from first.
    for (let k = 0; k * step <= upper - first; k++) {
      const v = first + k * step;
      ticks.push({
        label: formatRelativeTime(v, step, magnitude),
        position: ((v - lower) / span) * size,
      });
    }
    return ticks;
  }
}

// The most significant digits that tell two float64 values apart.
const MAX_DIGITS = 17;

// linearTickLabel labels value to the digits that a multiple of step needs, which drops
// float noise: "5e-31" for 4.9999999999999995e-31. d3 can halve the step it is asked
// for, so the label keeps one digit past the first digit of step.
const linearTickLabel = (value: number, step: number): string => {
  if (value === 0) return "0";
  const digits = exponentOf(value) - exponentOf(step) + 2;
  const precision = Math.min(Math.max(digits, 1), MAX_DIGITS);
  return Number(value.toPrecision(precision)).toString();
};

// exponentOf returns the power of ten of the first digit of value.
const exponentOf = (value: number): number => Math.floor(Math.log10(Math.abs(value)));

// anchorLabel labels a date with its day and its time, to the finest unit that is not
// zero: "Nov 18 10:00", "Nov 18 10:00:30", "Nov 18 10:00:30.25".
const anchorLabel = (date: Date): string => {
  const ms = date.getMilliseconds();
  let seconds = "";
  if (date.getSeconds() !== 0 || ms !== 0)
    seconds = `:${date.getSeconds().toString().padStart(2, "0")}`;
  if (ms !== 0) seconds += `.${fraction(ms)}`;
  return `${MONTH_FORMAT.format(date)} ${date.getDate()} ${hourMinute(date)}${seconds}`;
};

// hourMinute labels the hour and minute of a date in 24-hour time: "9:05".
const hourMinute = (date: Date): string =>
  `${date.getHours()}:${date.getMinutes().toString().padStart(2, "0")}`;

// fraction returns milliseconds as the digits after a decimal point of seconds, with no
// trailing zeros: "25" for 250.
const fraction = (ms: number): string =>
  Math.round(ms).toString().padStart(3, "0").replace(/0+$/, "");

/**
 * @returns b with each end moved out to a tick of a linear axis of size pixels, so
 * both ends of the axis show a tick. An axis with room for fewer than three ticks keeps
 * b, as rounding to so coarse a step would squeeze the data.
 */
export const niceBounds = (
  b: bounds.Bounds,
  size: number,
  tickSpacing: number,
): bounds.Bounds => {
  const count = calcTickCount(size, tickSpacing);
  if (!bounds.isFinite(b) || b.lower >= b.upper || count < MIN_NICE_TICKS) return b;
  const [lower, upper] = scaleLinear().domain([b.lower, b.upper]).nice(count).domain();
  return { lower, upper };
};

const MIN_NICE_TICKS = 3;

const calcTickCount = (size: number, pixelsPerTick: number): number => {
  const tickCount = Math.floor(size / pixelsPerTick);
  return tickCount > 0 ? tickCount : 1;
};

// timeStep returns the interval between the ticks of a span of time in milliseconds on
// an axis that fits count ticks. It reads only the span and the count, so the step
// holds while a window of one span slides. When d3's step gives more ticks than the
// count, it asks d3 again for fewer, so the labels do not crowd. The tick count is the
// one that a sliding window shows most often: the span over the gap, rounded.
const timeStep = (span: number, count: number): TimeInterval | null => {
  const step = timeTickInterval(EPOCH, new Date(span), count);
  if (step == null) return null;
  const tickCount = Math.round(span / gapOf(step));
  if (tickCount <= count) return step;
  return timeTickInterval(EPOCH, new Date(span), Math.ceil(count ** 2 / tickCount));
};

// gapOf returns the wall-clock time from one tick of an interval to the next. A month
// or a year has no one length, so it measures the gap at a fixed date.
const gapOf = (step: TimeInterval): number => {
  const tick = step.ceil(GAP_DATE);
  const next = step.offset(tick, 1);
  const shift = next.getTimezoneOffset() - tick.getTimezoneOffset();
  return next.getTime() - tick.getTime() - shift * MINUTE_MS;
};

const EPOCH = new Date(0);

const GAP_DATE = new Date(2001, 0, 1);

const MINUTE_MS = TimeSpan.MINUTE.milliseconds;

const DAY_MS = TimeSpan.DAY.milliseconds;

const NS_PER_MS = Number(TimeSpan.MILLISECOND.valueOf());

const MONTH_FORMAT = new Intl.DateTimeFormat("default", { month: "short" });

const isLocalMidnight = (date: Date): boolean =>
  date.getHours() === 0 &&
  date.getMinutes() === 0 &&
  date.getSeconds() === 0 &&
  date.getMilliseconds() === 0;

const localEpochDay = (date: Date): number =>
  Math.floor((date.getTime() - date.getTimezoneOffset() * 60_000) / DAY_MS);

// d3's two-day tick interval restarts on the first of each month, so ticks at a month
// boundary can sit one day apart. Rebuild them on a two-day grid anchored to the epoch.
const evenlySpaceTwoDayTicks = (ticks: Date[], domain: TimeRange): Date[] => {
  if (ticks.length < 2 || !ticks.every(isLocalMidnight)) return ticks;
  const gapDays = ticks
    .slice(1)
    .map((tick, i) => Math.round((tick.getTime() - ticks[i].getTime()) / DAY_MS));
  if (!gapDays.every((gap) => gap === 1 || gap === 2) || !gapDays.includes(2))
    return ticks;
  const cursor = new Date(domain.start.milliseconds);
  cursor.setHours(0, 0, 0, 0);
  if (cursor.getTime() < domain.start.milliseconds)
    cursor.setDate(cursor.getDate() + 1);
  if (localEpochDay(cursor) % 2 !== 0) cursor.setDate(cursor.getDate() + 1);
  const end = domain.end.milliseconds;
  const rebuilt: Date[] = [];
  while (cursor.getTime() <= end) {
    rebuilt.push(new Date(cursor));
    cursor.setDate(cursor.getDate() + 2);
  }
  return rebuilt;
};

const TICK_FACTORIES: Record<TickType, (props: ParsedTickFactoryProps) => TickFactory> =
  {
    linear: (p) => new LinearTickFactory(p),
    time: (p) => new TimeTickFactory(p),
    relative: (p) => new RelativeTickFactory(p),
  };
