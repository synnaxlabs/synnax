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
import {
  bounds,
  box,
  color,
  type destructor,
  type dimensions,
  direction,
  endpoints,
  location,
  math,
  notation,
  type scale,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { bands } from "@/vis/bands/aether";
import { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { Attached } from "@/vis/gauge/aether/attached";
import { Round } from "@/vis/gauge/aether/round";
import { Straight } from "@/vis/gauge/aether/straight";
import type { Lane, Place, Tick, Track } from "@/vis/gauge/aether/track";
import { live } from "@/vis/live/aether";
import { readout } from "@/vis/readout/aether";
import { render } from "@/vis/render";

const trackZ = z.object({
  // track is the shape of the line that the value moves along.
  track: z.discriminatedUnion("variant", [
    z.object({ variant: z.literal("round"), shape: schematic.gaugeShapeZ }),
    z.object({
      variant: z.literal("straight"),
      direction: direction.directionZ,
      // length is the length of the bar, in px.
      length: z.number(),
      // readoutHidden draws no readout over the bar.
      readoutHidden: z.boolean().default(false),
    }),
    z.object({
      variant: z.literal("attached"),
      // side is the side of a body that the track stands on.
      side: location.xZ,
      length: z.number(),
      // covered holds the parts of the track that something draws over, in px down from
      // its top. No number goes there.
      covered: bounds.boundsZ().array().default([]),
    }),
  ]),
  // size sets every length of a track, but an attached one has only one size.
  size: schematic.componentSizeZ.default("medium"),
  // numbered draws numbers along the track, where it has room for them.
  numbered: z.boolean().default(false),
  // scale holds the bands, in the unit that the source of the value was asked for.
  scale: color.scaleZ,
  // color is the color that the user picked for the value.
  color: color.colorZ.optional(),
  // barWidth and redlineWidth are the widths of the color and of the bands, in px. The
  // size sets one that is absent.
  barWidth: z.number().optional(),
  redlineWidth: z.number().optional(),
});

const stateZ = live.stateZ
  .extend(bands.stateZ.shape)
  .extend(trackZ.shape)
  .extend({
    // position is the top left of the gauge. For an attached track, it is the top of
    // the edge by its body.
    position: xy.xyZ,
    telem: telem.numberSourceSpecZ,
    // target serves the value that the user asked for.
    target: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
    // bounds holds the values at the two ends of the track.
    bounds: endpoints.endpointsZ.default({ lower: 0, upper: 100 }),
    units: z.string().default(""),
    precision: z.number().default(2),
    notation: notation.notationZ.default("standard"),
    // numberWidth is the width of the widest number along the track, in px. The gauge
    // sets it.
    numberWidth: z.number().default(0),
  });

/** What sets how much room a gauge takes. */
export interface DimensionsProps extends z.input<typeof trackZ> {}

const newTrack = (
  position: xy.XY,
  { track, scale, ...rest }: z.output<typeof trackZ>,
): Track => {
  const props = { ...rest, position, banded: scale.bands.length > 0 };
  if (track.variant === "round") return new Round({ ...props, shape: track.shape });
  if (track.variant === "attached") return new Attached({ ...props, ...track });
  return new Straight({ ...props, ...track });
};

/** @returns the width and the height of a gauge, in px. */
export const dimensionsOf = (props: DimensionsProps): dimensions.Dimensions =>
  box.dims(newTrack(xy.ZERO, trackZ.parse(props)).box);

const PASSES = [render.UPPER_2D];
const WHOLE: bounds.Bounds = { lower: 0, upper: 1 };
const NO_DATA = "--";

// The round ends of a track: a part of its width, up to a limit in px.
const ROUND_RATIO = 0.45;
const MAX_ROUND = 5;
// The gap on each side of the line between two bands, in px.
const BAND_GAP = 1.2;
// How far the pointer stands out of both edges of the track, in px.
const OVERHANG = 2;
// The gap on each side of the pointer, in px.
const POINTER_GAP = 1.5;
// The arrow that replaces the pointer past an end of the track, in px.
const ARROW_GROWTH = 4;
const MIN_ARROW = 8;
const MAX_ARROW = 17.5;
const ARROW_GAP = 2;
// The half width of the triangle at the target, as a part of its height.
const TARGET_SLOPE = 0.6;
const TICK_WIDTH = 1.5;
const HALF_TICK_LENGTH = 3;
const ZERO_TICK_LENGTH = 4;
// The text size that the value is measured at to find the size that fits.
const PROBE_SIZE = 24;
const TICK_COUNT = 5;

/** A part of the track that one band covers, or no band. */
interface Zone extends bounds.Bounds {
  band: color.Band | null;
  nominal: boolean;
  /** The colors at its lower and upper ends, on a scale that blends. */
  blend?: [color.Color, color.Color];
}

/** What a view gives a gauge to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the gauge to canvas pixels. */
  viewportScale: scale.XY;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  /** Where the value is along the track, or null with no value to place. */
  at: number | null;
  /** Where the target is along the track, or null with no target. */
  target: number | null;
  /** The part of the track that no arrow takes. */
  open: bounds.Bounds;
  pastEnd: bands.End | null;
  match: color.ScaleMatch | null;
  /** The value and its unit. */
  reading: draw2d.TextProps[];
}

interface InternalState {
  live: live.Live<number>;
  bands: bands.Bands;
  target: telem.NumberSource;
  stopTarget?: destructor.Destructor;
  track: Track;
  zones: Zone[];
  ticks: Tick[];
  /** The numbers along the track. */
  numbers: draw2d.TextProps[];
  /** Holds every pixel but those of the value and its unit. */
  area: box.Box;
  valueSize: number;
  valueFont: string;
  unitFont: string;
}

/**
 * Gauge draws the latest value on a track that is bent into a ring or straight. The
 * track shows the threshold bands of the value, its color, or both side by side, and a
 * triangle outside the track shows the target.
 */
export class Gauge
  extends aether.Leaf<typeof stateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "gauge";
  static readonly z = stateZ;
  override schema = Gauge.z;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state } = this;
    i.live = new live.Live(ctx, i.live, this, {
      source: state.telem,
      onChange: () => i.bands.sync(),
    });
    i.bands = new bands.Bands(ctx, i.bands, this, i.live);
    this.followTarget(ctx);
    i.track = newTrack(state.position, state);
    i.zones = this.findZones();
    i.ticks = this.findTicks();
    this.placeTexts();
    const { box: room, target } = i.track;
    const bleed = Math.abs(target.end);
    i.area = box.bound([
      xy.translate(box.topLeft(room), { x: -bleed, y: -bleed }),
      xy.translate(box.bottomRight(room), { x: bleed, y: bleed }),
      ...i.numbers.map((n) => this.textBox(n)),
    ]);
  }

  // followTarget draws again only for a target that moved, as most of its samples
  // repeat the last one.
  private followTarget(ctx: aether.Context): void {
    const { internal: i } = this;
    i.target = telem.useSource(ctx, this.state.target, i.target);
    i.stopTarget?.();
    let last = this.target;
    i.stopTarget = i.target.onChange(() => {
      const next = this.target;
      if (Object.is(next, last)) return;
      last = next;
      i.live.requestRender("data");
    });
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopTarget?.();
    i.target.cleanup?.();
    i.bands.cleanup();
    i.live.cleanup();
  }

  // target is the value asked for, or NaN with none in the unit of the track.
  private get target(): number {
    if (this.state.target.type === telem.noopNumericSourceSpec.type) return NaN;
    const { data, mismatched } = this.internal.target.value();
    return mismatched === true ? NaN : data;
  }

  private findZones(): Zone[] {
    const { bounds: ends, scale } = this.state;
    const { sorted } = this.internal.bands;
    const isFlipped = ends.lower > ends.upper;
    const zones: Zone[] = bands.zones(sorted, ends).map((zone, i) => {
      const nominal = !color.isOffNominal(zone.band);
      const own = zone.band.color;
      const next = scale.smooth ? sorted.at(i + 1)?.color : undefined;
      if (next == null) return { ...zone, nominal };
      return { ...zone, nominal, blend: isFlipped ? [next, own] : [own, next] };
    });
    const unowned = bands.unownedZone(sorted, ends);
    if (unowned != null) zones.unshift({ ...unowned, band: null, nominal: true });
    return zones.filter(({ lower, upper }) => upper > lower);
  }

  private findTicks(): Tick[] {
    const { lower, upper } = bounds.construct(this.state.bounds);
    const { ticks: rule, tick } = this.internal.track;
    const place = (v: number): number => bands.position(this.state.bounds, v);
    if (rule.by === "none") return [];
    if (rule.by === "zero") {
      if (lower >= 0 || upper <= 0) return [];
      const text = rule.numbered ? "0" : undefined;
      return [{ at: place(0), length: ZERO_TICK_LENGTH, text }];
    }
    const span = upper - lower;
    if (!(span > 0)) return [];
    const isEven = rule.by === "parts";
    const step = isEven ? span / rule.count : stepOf(span);
    const from = isEven ? lower : 0;
    const ticks: Tick[] = [];
    const first = isEven ? 0 : Math.ceil(lower / step - 1e-6);
    for (let n = first; from + n * step <= upper + step * 1e-6; n++) {
      const v = from + n * step;
      const text = math.smartRound(v, { lower, upper }).toString();
      ticks.push({ at: place(v), length: tick.length, text });
      const half = v + step / 2;
      if (half < upper) ticks.push({ at: place(half), length: HALF_TICK_LENGTH });
    }
    return ticks;
  }

  // placeTexts sets the fonts, and lays out the texts that no sample changes.
  private placeTexts(): void {
    const { internal: i, state } = this;
    const { theme: t } = i.live;
    const { lower, upper } = state.bounds;
    const ends = bounds.construct(state.bounds);
    const { numberSize: size, reading } = i.track;
    const font = theme.fontString(t, { size, weight: 450, variant: "numeric" });
    const number = (text: string, { position, justify }: Place): draw2d.TextProps => ({
      text,
      position,
      font,
      color: t.colors.gray.l9,
      justify,
      align: "center",
      useAtlas: true,
    });
    let widest = 0;
    i.numbers = i.ticks.flatMap((tick) => {
      if (tick.text == null) return [];
      const width = this.widthOf(tick.text, font);
      widest = Math.max(widest, Math.ceil(width));
      const at = i.track.beside(tick, { width, height: size });
      return at == null ? [] : number(tick.text, at);
    });
    if (widest !== state.numberWidth)
      this.setState((s) => ({ ...s, numberWidth: widest }));
    if (i.track.ends != null)
      i.numbers.push(
        ...i.track.ends.map((place, end) =>
          number(math.smartRound([lower, upper][end], ends).toString(), place),
        ),
      );
    if (reading == null) return;
    const sign = ends.lower < 0 ? "-" : "";
    const longest = sign + readout.widestOf(state.precision, state.notation, ends);
    i.valueSize = reading.size({
      widest: this.widthOf(longest, this.fontOf(PROBE_SIZE)) / PROBE_SIZE,
      number: widest,
    });
    i.valueFont = this.fontOf(i.valueSize);
    i.unitFont = theme.fontString(t, { size: reading.unit, weight: 450 });
  }

  private fontOf(size: number): string {
    const { theme: t } = this.internal.live;
    return theme.fontString(t, { size, weight: 600, variant: "numeric" });
  }

  private widthOf(text: string, font: string): number {
    const { text: texts } = this.internal.live.renderCtx;
    return texts.dimensions(text, font, { useAtlas: true }).width;
  }

  private textBox(props: draw2d.TextProps): box.Box {
    return draw2d.textBox(this.internal.live.renderCtx.text, props);
  }

  layout({ viewportScale }: LayoutContext): Layout {
    const { internal: i, state } = this;
    i.live.fade.step();
    const { data, unit = state.units, mismatched } = i.live.source.value();
    const hasValue = !Number.isNaN(data) && mismatched !== true;
    const pastEnd = hasValue ? bands.pastEnd(state.bounds, data) : null;
    const { target } = this;
    const reading = this.layoutReading(data, unit);
    return {
      box: viewportScale.box(
        reading.length === 0
          ? i.area
          : box.bound([i.area, ...reading.map((t) => this.textBox(t))]),
      ),
      transform: viewportScale,
      at: hasValue ? bands.position(state.bounds, data) : null,
      target: Number.isNaN(target) ? null : bands.position(state.bounds, target),
      open: this.openPart(pastEnd),
      pastEnd,
      match: hasValue ? i.bands.match() : null,
      reading,
    };
  }

  private layoutReading(data: number, unit: string): draw2d.TextProps[] {
    const { internal: i, state } = this;
    const { reading } = i.track;
    if (reading == null) return [];
    const { renderCtx, theme: t } = i.live;
    const { gray } = t.colors;
    const text = Number.isNaN(data)
      ? NO_DATA
      : notation.stringifyNumber(data, state.precision, state.notation);
    const place = reading.place(
      i.valueSize,
      this.widthOf(text, i.valueFont),
      unit.length === 0 ? 0 : renderCtx.text.width(unit, i.unitFont),
    );
    return [
      {
        ...place.value,
        text,
        font: i.valueFont,
        color: gray.l11,
        align: "center",
        useAtlas: true,
      },
      // An atlas holds only some of the characters of units.
      {
        ...place.unit,
        text: unit,
        font: i.unitFont,
        color: gray.l9,
        align: "center",
      },
    ];
  }

  // arrow returns the size of the arrow past an end, in px.
  private get arrow(): { height: number; length: number } {
    const { width } = this.internal.track.lanes;
    return {
      height: Math.max(MIN_ARROW, width + ARROW_GROWTH),
      length: bounds.clamp(
        { lower: MIN_ARROW, upper: MAX_ARROW },
        width + ARROW_GROWTH,
      ),
    };
  }

  // openPart returns the part of the track that the arrow past an end leaves.
  private openPart(pastEnd: bands.End | null): bounds.Bounds {
    if (pastEnd == null) return WHOLE;
    const { lanes, path } = this.internal.track;
    const px = this.arrow.length + ARROW_GAP;
    const cut = Math.min(1, path.partOf(px, -lanes.width / 2));
    return pastEnd === "lower"
      ? { lower: cut, upper: 1 }
      : { lower: 0, upper: 1 - cut };
  }

  draw(layout: Layout): void {
    const { live, numbers } = this.internal;
    const canvas = live.renderCtx.upper2d;
    canvas.setTransform(layout.transform);
    canvas.globalAlpha = live.fade.opacity;
    this.drawLimits(layout);
    this.drawColor(layout);
    this.drawTicks();
    numbers.forEach((n) => canvas.text(n));
    this.drawTarget(layout);
    if (layout.pastEnd != null) this.drawArrow(layout.pastEnd);
    else if (layout.at != null) this.drawPointer(layout.at);
    layout.reading.forEach((t) => canvas.text(t));
  }

  // fillPart fills a part of a lane. An end of the track is round, and a cut is square.
  private fillPart(
    { open }: Layout,
    part: bounds.Bounds,
    lane: Lane,
    fill: color.Color,
    to?: color.Color,
  ): void {
    const lower = Math.max(part.lower, open.lower);
    const upper = Math.min(part.upper, open.upper);
    if (upper <= lower) return;
    const { live, track } = this.internal;
    const { path } = track;
    const { faded } = this.state;
    const canvas = live.renderCtx.upper2d;
    const round = Math.min(MAX_ROUND, (lane.to - lane.from) * ROUND_RATIO);
    canvas.fillStyle =
      to == null
        ? color.hex(fade.ink(fill, faded))
        : path.gradient(canvas, part, fade.ink(fill, faded), fade.ink(to, faded));
    canvas.beginPath();
    path.outline(canvas, { lower, upper }, lane, {
      lower: lower === 0 ? round : 0,
      upper: upper === 1 ? round : 0,
    });
    canvas.fill();
  }

  private drawLimits(layout: Layout): void {
    const { bands: b, live, track, zones } = this.internal;
    const { limits } = track.lanes;
    if (limits == null) return;
    const { gray } = live.theme.colors;
    const { match } = layout;
    if (layout.at == null) {
      this.fillPart(layout, WHOLE, limits, gray.l4);
      return;
    }
    if (match != null && color.isOffNominal(match.band)) {
      const c = b.paint(match);
      const weak = bands.weaken(c, gray.l1, bands.NOMINAL_OPACITY);
      zones.forEach((zone) =>
        this.fillPart(layout, this.parted(zone), limits, zone.nominal ? weak : c),
      );
      return;
    }
    const faint = (c: color.Color): color.Color =>
      bands.weaken(c, gray.l1, bands.ZONE_OPACITY);
    zones.forEach((zone) => {
      const { band, blend } = zone;
      if (blend != null)
        this.fillPart(layout, zone, limits, faint(blend[0]), faint(blend[1]));
      else if (band == null || color.opacity(band.color) === 0)
        this.fillPart(layout, this.parted(zone), limits, gray.l4);
      else this.fillPart(layout, this.parted(zone), limits, faint(band.color));
    });
  }

  // parted returns a zone with a gap at each end that another zone follows, so two weak
  // colors do not blend into one.
  private parted({ lower, upper }: Zone): bounds.Bounds {
    const gap = this.internal.track.path.partOf(BAND_GAP, 0);
    return {
      lower: lower === 0 ? 0 : lower + gap,
      upper: upper === 1 ? 1 : upper - gap,
    };
  }

  private drawColor(layout: Layout): void {
    const { live, track } = this.internal;
    const lane = track.lanes.color;
    if (lane == null) return;
    const { gray } = live.theme.colors;
    this.fillPart(layout, WHOLE, lane, gray.l4);
    if (layout.at == null) return;
    const c = this.state.color ?? gray.l9;
    const zero = bands.position(this.state.bounds, 0);
    const part = {
      lower: Math.min(zero, layout.at),
      upper: Math.max(zero, layout.at),
    };
    this.fillPart(layout, part, lane, color.over(c, gray.l4, color.opacity(c)));
  }

  // stroke draws a line between two points, or along a part of the track.
  private stroke(width: number, c: color.Color, trace: () => void): void {
    const canvas = this.internal.live.renderCtx.upper2d;
    canvas.beginPath();
    canvas.lineCap = "butt";
    canvas.lineWidth = width;
    canvas.strokeStyle = color.hex(fade.ink(c, this.state.faded));
    trace();
    canvas.stroke();
  }

  // trace adds the lines between points to the path.
  private trace(...[first, ...rest]: xy.XY[]): void {
    const canvas = this.internal.live.renderCtx.upper2d;
    canvas.moveTo(first.x, first.y);
    rest.forEach(({ x, y }) => canvas.lineTo(x, y));
  }

  private fillShape(c: color.Color, points: xy.XY[]): void {
    const canvas = this.internal.live.renderCtx.upper2d;
    canvas.beginPath();
    this.trace(...points);
    canvas.closePath();
    canvas.fillStyle = color.hex(fade.ink(c, this.state.faded));
    canvas.fill();
  }

  private drawTicks(): void {
    const { live, ticks, track } = this.internal;
    const { path } = track;
    const from = -track.lanes.width - track.tick.gap;
    ticks.forEach(({ at, length }) =>
      this.stroke(TICK_WIDTH, live.theme.colors.gray.l8, () =>
        this.trace(path.point(at, from), path.point(at, from - length)),
      ),
    );
  }

  private drawTarget({ at, target: to }: Layout): void {
    if (to == null) return;
    const { live, track } = this.internal;
    const { primary } = live.theme.colors;
    const { path, pointer } = track;
    const { tip, end, line } = track.target;
    const height = end - tip;
    // The line ends level with the flat end of the triangle, so the two are one shape.
    const out = end - (Math.sign(height) * line) / 2;
    const near = path.partOf(pointer / 2 + line, out);
    if (at != null && Math.abs(to - at) > near)
      this.stroke(line, primary.z, () =>
        path.line(
          live.renderCtx.upper2d,
          to < at ? { lower: to, upper: at - near } : { lower: at + near, upper: to },
          out,
        ),
      );
    const side = path.partOf(Math.abs(height) * TARGET_SLOPE, end);
    this.fillShape(primary.z, [
      path.point(to, tip),
      path.point(to - side, end),
      path.point(to + side, end),
    ]);
  }

  private drawPointer(at: number): void {
    const { live, track } = this.internal;
    const { gray } = live.theme.colors;
    const { lanes, path, pointer } = track;
    const line = (width: number, c: color.Color): void =>
      this.stroke(width, c, () =>
        this.trace(path.point(at, OVERHANG), path.point(at, -lanes.width - OVERHANG)),
      );
    line(pointer + 2 * POINTER_GAP, gray.l1);
    line(pointer, gray.l11);
  }

  private drawArrow(pastEnd: bands.End): void {
    const { live, track } = this.internal;
    const { height, length } = this.arrow;
    const { lanes, path } = track;
    const middle = -lanes.width / 2;
    const long = path.partOf(length, middle);
    const [tip, back] = pastEnd === "lower" ? [0, long] : [1, 1 - long];
    this.fillShape(live.theme.colors.gray.l11, [
      path.point(tip, middle),
      path.point(back, middle + height / 2),
      path.point(back, middle - height / 2),
    ]);
  }

  afterDraw(): void {
    this.internal.live.continueFade();
  }
}

// stepOf returns a round step that breaks a span into a few parts.
const stepOf = (span: number): number => {
  const least = span / TICK_COUNT;
  const power = 10 ** Math.floor(Math.log10(least));
  return power * ([1, 2, 5].find((k) => k * power >= least * 0.99) ?? 10);
};

export const REGISTRY: aether.ComponentRegistry = { [Gauge.TYPE]: Gauge };
