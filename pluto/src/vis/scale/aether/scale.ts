// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme as baseTheme } from "@synnaxlabs/lyra/theme";
import {
  bounds,
  box,
  color,
  type dimensions,
  direction,
  endpoints,
  location,
  notation,
  scale,
  text,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { color as aetherColor } from "@/color/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { axis } from "@/vis/axis";
import { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export const scaleStateZ = staleness.stateZ.extend({
  ...fade.stateZ.shape,
  box: box.box,
  telem: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  bounds: endpoints.endpointsZ.default({ lower: 0, upper: 100 }),
  // Colors the fill. Absent uses the theme.
  color: color.colorZ.optional(),
  // Colors the bar under the fill, the empty part of a vessel. Absent paints nothing.
  backgroundColor: color.colorZ.optional(),
  // Colors the bar outline, the spine, and the tick marks. Absent uses the theme.
  axisColor: color.colorZ.optional(),
  // Colors the tick labels. Absent uses the theme.
  textColor: color.colorZ.optional(),
  direction: direction.directionZ.default("y"),
  // Fills the bar up to the value. Independent of the caret, so a symbol can show
  // either, both, or neither.
  showFill: z.boolean().default(true),
  // Draws a caret at the value against the scale, with a readout box beside it.
  showCaret: z.boolean().default(true),
  showScale: z.boolean().default(true),
  // The side of the bar on which tick marks and labels are drawn.
  side: location.outerZ.default("right"),
  // The direction the readout is offset from the value. A side along the bar has no
  // edge to clear, so the readout sits inside the bar beside the fill edge.
  caretSide: location.outerZ.default("right"),
  // Appended to the readout, after the value.
  units: z.string().default(""),
  // Formatting of the readout value.
  notation: notation.notationZ.default("standard"),
  precision: z.number().default(2),
  // When true the scale is drawn outside box, beyond a small gap (used by symbols that
  // provide their own container, like a tank). When false a gutter is reserved inside
  // box alongside the bar for the scale.
  externalScale: z.boolean().default(false),
  borderRadius: z.number().default(2),
  // The outline of the container that holds the fill (a tank), as SVG path data from
  // the top left of the bar. The fill and its surface stay inside it. When unset the
  // fill uses the uniform borderRadius above.
  outline: z.string().optional(),
  // An outline can extend beyond the scale. The reading still uses the original bar.
  extent: z.object({ origin: xy.xyZ, box: box.box }).optional(),
  // Draws a line along the top of the fill, as the surface of a liquid in a vessel.
  showSurface: z.boolean().default(false),
  // Colors the surface line. Absent derives it from the fill color.
  surfaceColor: color.colorZ.optional(),
  level: text.levelZ.default("small"),
});

// The fill goes on the lower canvas so a symbol's own container paints over it. Both
// edges then quantize independently without opening a seam, which is only visible at a
// device pixel ratio of 1.
const FILL = render.LOWER_2D;
const PASSES = [FILL, render.UPPER_2D];

/** What a view gives a scale to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the scale's box to canvas pixels. */
  viewportScale: scale.XY;
}

/** A line of the ticks, in draw order: the spine, then each tick and its label. */
interface Mark {
  /** The start and end of the line. */
  line: [xy.XY, xy.XY];
  label: draw2d.TextProps | null;
}

/** The caret at the value, and the readout beyond it. */
interface Readout {
  /** The point of the caret, at the value. */
  tip: xy.XY;
  /** The box around the value and its units, or null while there is no value. */
  region: box.Box | null;
  /** The value, then its units. */
  texts: draw2d.TextProps[];
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
  bar: box.Box;
  /** Where the value sits between the bounds, from 0 to 1. */
  ratio: number;
  /** Whether to draw a surface across the fill at the value. */
  surface: boolean;
  /** Null when the scale draws no ticks. */
  ticks: Mark[] | null;
  /** Null when the scale draws no caret. */
  readout: Readout | null;
}

const GUTTER = 26;

/**
 * Pixels reserved alongside the bar for the ticks and their labels. A symbol sizing
 * itself around a scale takes this on top of the bar it wants.
 */
export const gutter = ({
  showScale,
  externalScale = false,
}: {
  showScale: boolean;
  externalScale?: boolean;
}): number => (showScale && !externalScale ? GUTTER : 0);

/**
 * @returns the level color a scale paints while its color is absent: the first series
 * color, or transparent while the series colors load.
 */
export const levelColorFallback = (
  _theme: baseTheme.Theme,
  colors: color.Color[],
): color.Color => colors.at(0) ?? color.TRANSPARENT;

/** @returns the axis and tick color a scale paints while its axis color is absent. */
export const axisColorFallback = (theme: baseTheme.Theme): color.Color =>
  theme.colors.gray.l8;

/** @returns the tick label color a scale paints while its text color is absent. */
export const textColorFallback = (theme: baseTheme.Theme): color.Color =>
  theme.colors.gray.l10;

// Width of the line along the top of the fill.
const SURFACE_WIDTH = 1.5;
// How far the surface line's lightness sits from the fill's, in OKLCH.
const SURFACE_LIGHTNESS = 0.2;
// The largest OKLab distance that clipping into sRGB may add before the chroma is
// lowered instead: the just noticeable difference of CSS Color 4 gamut mapping.
const JND = 0.02;

/** @returns how far clipping into sRGB moves the color, in OKLab. */
const clipDistance = ([l, c, h, a]: color.OKLCH): number => {
  const rad = (h * Math.PI) / 180;
  const [cl, ca, cb] = color.oklab(color.fromOKLCH([l, c, h, a]));
  return Math.hypot(cl - l, ca - c * Math.cos(rad), cb - c * Math.sin(rad));
};

/**
 * @returns the color for an OKLCH tuple, with its chroma lowered until sRGB holds it,
 * so its lightness and hue stay. Clipping alone shifts both on a saturated color.
 */
const fitOKLCH = ([l, c, h, a]: color.OKLCH): color.Color => {
  let [lo, hi] = [0, c];
  for (let i = 0; i < 16; i++) {
    const mid = (lo + hi) / 2;
    if (clipDistance([l, mid, h, a]) < JND) lo = mid;
    else hi = mid;
  }
  return color.fromOKLCH([l, lo, h, a]);
};

/**
 * @returns the color of the line along the top of a fill of the given color, with the
 * fill's opacity, so a fill that is still transparent draws no line.
 */
const surfaceColor = (fill: color.Color): color.Color => {
  const [l, c, h, a] = color.oklch(fill);
  const lighter = l + SURFACE_LIGHTNESS <= 1;
  return fitOKLCH([lighter ? l + SURFACE_LIGHTNESS : l - SURFACE_LIGHTNESS, c, h, a]);
};

// Width of every line the scale strokes: the track, the ticks, and the readout box.
const LINE_WIDTH = 1;
const TICK_LENGTH = 5;
// Minor ticks are denser, unlabeled markers drawn shorter than the labeled major ticks.
const MINOR_TICK_LENGTH = 3;
const MINOR_TICK_SPACING = 14;
const TICK_LABEL_GAP = 3;
const CARET_SIZE = 5;
// Space between the value and its units in the readout.
const UNITS_GAP = 4;
// Gap between the outer box edge and the external scale's spine (a tank), so the scale
// reads as its own axis separate from the container.
const EXTERNAL_GAP = 10;

interface InternalState {
  fade: fade.Fade;
  theme: baseTheme.Theme;
  render: render.Context;
  telem: telem.NumberSource;
  staleness: staleness.Registration;
  stopListening?: () => void;
  requestRender: render.Requestor;
  fillColor: color.Color;
  surfaceColor: color.Color;
  backgroundColor?: color.Color;
  axisColor: color.Color;
  textColor: color.Color;
  tickFactory: axis.TickFactory;
  minorTickFactory: axis.TickFactory;
  ticks: axis.Tick[];
  minorTicks: axis.Tick[];
  tickFont: string;
}

export class Scale
  extends aether.Leaf<typeof scaleStateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "scale";
  static readonly z = scaleStateZ;
  override schema = Scale.z;
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    this.internal.fade ??= new fade.Fade();
    this.internal.fade.update(this.state.faded);
    i.render = render.Context.use(ctx);
    i.theme = theming.use(ctx);
    i.requestRender = render.useRequestor(ctx, this.key);
    i.telem = telem.useSource(ctx, this.state.telem, i.telem);
    i.staleness = staleness.useStateRegistration(ctx, i.staleness, this, i.telem);
    i.stopListening?.();
    i.stopListening = i.telem.onChange(() => {
      i.staleness.received();
      i.requestRender("data");
    });

    const { axisColor, textColor, backgroundColor, faded } = this.state;
    const fill =
      this.state.color ?? levelColorFallback(i.theme, aetherColor.useSeries(ctx));
    const surface = this.state.surfaceColor ?? surfaceColor(fill);
    i.fillColor = fade.ink(fill, faded);
    i.surfaceColor = fade.ink(surface, faded);
    i.axisColor = fade.ink(axisColor ?? axisColorFallback(i.theme), faded);
    i.textColor = fade.ink(textColor ?? textColorFallback(i.theme), faded);
    i.backgroundColor =
      backgroundColor == null ? undefined : fade.ink(backgroundColor, faded);
    i.tickFont = baseTheme.fontString(i.theme, {
      level: this.state.level,
      variant: "numeric",
    });

    const { lower, upper } = this.state.bounds;
    const decimal = scale.Transform.scale<number>(0, 1);
    // Transform.scale orders its bounds, so an inverted scale flips the decimal first.
    const decimalToDataScale = (lower > upper ? decimal.invert() : decimal).scale(
      lower,
      upper,
    );
    i.tickFactory ??= axis.newTickFactory({ type: "linear" });
    i.minorTickFactory ??= axis.newTickFactory({
      type: "linear",
      tickSpacing: MINOR_TICK_SPACING,
    });
    i.ticks = i.tickFactory.create({ decimalToDataScale, size: this.alongLength });
    i.minorTicks = i.minorTickFactory.create({
      decimalToDataScale,
      size: this.alongLength,
    });

    i.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListening?.();
    i.staleness?.cleanup();
    i.telem.cleanup?.();
    i.requestRender("layout");
  }

  /** Length of the bar along the value axis in pixels. */
  private get alongLength(): number {
    const b = this.state.box;
    return this.state.direction === "y" ? box.height(b) : box.width(b);
  }

  /**
   * The side the ticks sit on. A side parallel to the bar has no room for them, so it
   * moves to the matching side of the other axis.
   */
  private get side(): location.Outer {
    const { side, direction: d } = this.state;
    return direction.construct(side) === d ? location.swapAxis(side) : side;
  }

  /** The axis the readout is offset on. */
  private get caretAxis(): direction.Direction {
    return direction.construct(this.state.caretSide);
  }

  /** True when the readout is offset along the bar rather than across it. */
  private get caretAlongBar(): boolean {
    return this.caretAxis === this.state.direction;
  }

  /** -1 when the fill grows up the screen, 1 when it grows right. */
  private get fillGrowth(): number {
    return this.state.direction === "y" ? -1 : 1;
  }

  /** Screen coordinate of the bar edge the fill grows from. */
  private zeroEdge(bar: box.Box): number {
    return this.state.direction === "y" ? box.bottom(bar) : box.left(bar);
  }

  /** Screen coordinate a pixel distance along the value axis from the zero edge. */
  private alongCoord(bar: box.Box, distance: number): number {
    return this.zeroEdge(bar) + this.fillGrowth * distance;
  }

  /** Maps a point in bar space (along the value axis, then across) to the screen. */
  private point(along: number, across: number): xy.XY {
    return this.state.direction === "y"
      ? xy.construct(across, along)
      : xy.construct(along, across);
  }

  /** True when the bar is outlined. A caller drawing its own container passes false. */
  private get showTrack(): boolean {
    return this.state.showFill && !this.state.externalScale;
  }

  /** -1 when the side points left or up of the bar, 1 when it points right or down. */
  private outwardOf(side: location.Outer): number {
    return side === "left" || side === "top" ? -1 : 1;
  }

  /** The region occupied by the bar (fill + track), excluding the scale gutter. */
  private get barRegion(): box.Box {
    const { box: b } = this.state;
    const { side } = this;
    // The bar stops at zero rather than going negative, which would mirror it onto the
    // gutter and read as a scale on the wrong side.
    const shrink = (size: number): number => Math.max(0, size - gutter(this.state));
    if (direction.construct(side) === "x") {
      const width = shrink(box.width(b));
      const left = box.left(b) + (side === "left" ? box.width(b) - width : 0);
      return box.construct(xy.construct(left, box.top(b)), {
        width,
        height: box.height(b),
      });
    }
    const height = shrink(box.height(b));
    const top = box.top(b) + (side === "top" ? box.height(b) - height : 0);
    return box.construct(xy.construct(box.left(b), top), {
      width: box.width(b),
      height,
    });
  }

  /**
   * Coordinate of the given side of the bar, where the ticks or the caret sit. In
   * external mode it is anchored to the outer box edge plus a gap so the scale reads as
   * its own axis clear of the container; otherwise it sits at the bar edge.
   */
  private edgeOf(bar: box.Box, side: location.Outer): number {
    const { externalScale } = this.state;
    const region = externalScale ? this.state.box : bar;
    const edge =
      direction.construct(side) === "x"
        ? side === "left"
          ? box.left(region)
          : box.right(region)
        : side === "top"
          ? box.top(region)
          : box.bottom(region);
    return externalScale ? edge + this.outwardOf(side) * EXTERNAL_GAP : edge;
  }

  layout({ viewportScale }: LayoutContext): Layout {
    this.internal.fade.step();
    const { data: value, status } = this.internal.telem.value();
    const { lower, upper } = this.state.bounds;
    const range = upper - lower;
    const ratio =
      range === 0 || Number.isNaN(value)
        ? 0
        : (bounds.clamp(bounds.construct(this.state.bounds), value) - lower) / range;
    // A deleted channel has no value to point at.
    const deleted = status === telem.DELETED_STATUS;
    const caret = this.state.showCaret && !deleted;
    // With no value, a deleted channel, or bounds of no span, the fill has no level,
    // and a surface at the bottom would read as an empty tank.
    const surface =
      this.state.showSurface && range !== 0 && !Number.isNaN(value) && !deleted;
    const bar = this.barRegion;
    const ticks = this.state.showScale ? this.ticksOf(bar) : null;
    const readout = caret ? this.readoutOf(bar, ratio, this.valueText(value)) : null;
    return {
      box: viewportScale.box(this.drawnBox(bar, ticks, readout)),
      transform: viewportScale,
      bar,
      ratio,
      surface,
      ticks,
      readout,
    };
  }

  // drawnBox returns a box that holds every pixel that draw paints, in the units of the
  // scale's box.
  private drawnBox(
    bar: box.Box,
    ticks: Mark[] | null,
    readout: Readout | null,
  ): box.Box {
    const { text } = this.internal.render;
    const parts: Array<box.Box | xy.XY> = [bar];
    if (this.state.extent != null) parts.push(this.state.extent.box);
    if (ticks != null)
      ticks.forEach(({ line: [start, end], label }) => {
        parts.push(start, end);
        if (label != null) parts.push(draw2d.textBox(text, label));
      });

    if (readout != null) {
      parts.push(...this.caretPoints(readout.tip));
      if (readout.region != null) parts.push(readout.region);
      readout.texts.forEach((t) => parts.push(draw2d.textBox(text, t)));
    }
    // Each stroke is centered on its path, so half of it falls outside the parts.
    const b = box.bound(parts);
    return box.construct(
      box.left(b) - LINE_WIDTH / 2,
      box.top(b) - LINE_WIDTH / 2,
      box.width(b) + LINE_WIDTH,
      box.height(b) + LINE_WIDTH,
    );
  }

  draw(
    { transform, bar, ratio, surface, ticks, readout }: Layout,
    { pass }: render.DrawContext<never>,
  ): void {
    const { internal: i } = this;
    if (pass === FILL) {
      if (!this.state.showFill) return;
      i.render.lower2d.setTransform(transform);
      i.render.lower2d.globalAlpha = this.internal.fade.opacity;
      this.renderFill(i.render.lower2d, bar, ratio);
      if (surface) this.renderSurface(i.render.lower2d, bar, ratio);
      return;
    }
    const { upper2d } = i.render;
    upper2d.setTransform(transform);
    upper2d.globalAlpha = this.internal.fade.opacity;
    if (this.showTrack)
      upper2d.box({
        region: bar,
        stroke: i.axisColor,
        strokeWidth: LINE_WIDTH,
        radius: this.state.borderRadius,
      });
    if (ticks != null) this.renderTicks(upper2d, ticks);
    if (readout != null) this.renderReadout(upper2d, readout);
  }

  private renderFill(canvas: draw2d.Canvas, bar: box.Box, ratio: number): void {
    const { borderRadius } = this.state;
    const { fillColor, backgroundColor } = this.internal;
    const area = this.state.extent?.box ?? bar;
    const zero = this.zeroEdge(ratio > 0 ? area : bar);
    const value = this.valuePosition(bar, ratio);
    const start = Math.min(zero, value);
    const length = Math.abs(value - zero);
    const region =
      this.state.direction === "y"
        ? box.construct(xy.construct(box.left(area), start), {
            width: box.width(area),
            height: length,
          })
        : box.construct(xy.construct(start, box.top(bar)), {
            width: length,
            height: box.height(bar),
          });
    const { outline } = this.state;
    if (outline != null) {
      // The filled rectangle keeps the liquid surface flat, and the outline keeps the
      // shape of the tank at its edges.
      const restore = canvas.clipPath(
        outline,
        this.state.extent?.origin ?? box.topLeft(bar),
      );
      if (backgroundColor != null) canvas.box({ region: area, fill: backgroundColor });
      canvas.box({ region, fill: fillColor });
      restore();
      return;
    }
    if (backgroundColor != null)
      canvas.box({ region: bar, fill: backgroundColor, radius: borderRadius });
    canvas.box({ region, fill: fillColor, radius: borderRadius });
  }

  /**
   * Draws the surface of the fill: a line across the bar at the value, inside the
   * bar's corners, lighter than the fill, or darker where the fill is already light.
   */
  private renderSurface(canvas: draw2d.Canvas, bar: box.Box, ratio: number): void {
    const { outline, borderRadius } = this.state;
    const value = this.valuePosition(bar, ratio);
    const restore =
      outline != null
        ? canvas.clipPath(outline, this.state.extent?.origin ?? box.topLeft(bar))
        : canvas.scissor(bar, xy.ZERO, borderRadius);
    canvas.beginPath();
    if (this.state.direction === "y") {
      const area = this.state.extent?.box ?? bar;
      canvas.moveTo(box.left(area), value);
      canvas.lineTo(box.right(area), value);
    } else {
      canvas.moveTo(value, box.top(bar));
      canvas.lineTo(value, box.bottom(bar));
    }
    canvas.strokeStyle = color.hex(this.internal.surfaceColor);
    canvas.lineWidth = SURFACE_WIDTH;
    canvas.stroke();
    restore();
  }

  /**
   * Color of the caret. A caret offset toward the origin sits on the fill, so it takes
   * the readout's background to stay legible against it.
   */
  private get caretColor(): color.Color {
    const { showFill, caretSide } = this.state;
    const onFill =
      showFill && this.caretAlongBar && this.outwardOf(caretSide) === -this.fillGrowth;
    return onFill ? this.internal.theme.colors.gray.l1 : this.internal.fillColor;
  }

  /** The caret readout. Empty when the source has no value yet. */
  private valueText(value: number): string {
    if (Number.isNaN(value)) return "";
    const { precision } = this.state;
    return notation.stringifyNumber(value, precision, this.state.notation);
  }

  /**
   * Lays out a caret at the value with an altimeter-style readout box beyond it. The
   * caret sits against the bar edge it is offset from, or on the bar's center line when
   * it is offset along the bar and so has no edge to sit against.
   */
  private readoutOf(bar: box.Box, ratio: number, valueText: string): Readout {
    const { x, y } = box.center(bar);
    const acrossCenter = this.state.direction === "y" ? x : y;
    const across = this.caretAlongBar
      ? acrossCenter
      : this.edgeOf(bar, this.state.caretSide);
    const tip = this.point(this.valuePosition(bar, ratio), across);
    if (valueText.length === 0) return { tip, region: null, texts: [] };
    const { units } = this.state;
    const { theme, tickFont, render: r } = this.internal;
    const measure = (t: string): dimensions.Dimensions =>
      r.text.dimensions(t, tickFont, { useAtlas: true });
    const value = measure(valueText);
    const unitsWidth = units.length === 0 ? 0 : measure(units).width + UNITS_GAP;
    const region = this.valueBoxRegion(bar, tip, {
      width: value.width + unitsWidth + 8,
      height: value.height + 8,
    });
    const center = box.center(region);
    const left = center.x - (value.width + unitsWidth) / 2;
    // One baseline for both texts, centering the value's ink on the box. Canvas
    // centers the em box on a "middle" baseline, which the engines place differently.
    const baseline = center.y + value.height / 2;
    const text = (content: string, at: number): draw2d.TextProps => ({
      text: content,
      position: xy.construct(at, baseline),
      font: tickFont,
      color: theme.colors.gray.l11,
      justify: "left",
      align: "alphabetic",
      useAtlas: true,
    });
    const texts = [text(valueText, left)];
    if (units.length > 0) texts.push(text(units, left + value.width + UNITS_GAP));
    return { tip, region, texts };
  }

  /**
   * @returns the corners of a triangle with its point at tip, opening away from it
   * along the axis the readout is offset on, so the caret always aims back at the
   * value.
   */
  private caretPoints(tip: xy.XY): [xy.XY, xy.XY, xy.XY] {
    const dir = this.outwardOf(this.state.caretSide);
    const base = (this.caretAxis === "x" ? tip.x : tip.y) + dir * CARET_SIZE;
    if (this.caretAxis === "x")
      return [
        tip,
        xy.construct(base, tip.y - CARET_SIZE),
        xy.construct(base, tip.y + CARET_SIZE),
      ];
    return [
      tip,
      xy.construct(tip.x - CARET_SIZE, base),
      xy.construct(tip.x + CARET_SIZE, base),
    ];
  }

  private renderReadout(canvas: draw2d.Canvas, { tip, region, texts }: Readout): void {
    const [point, ...base] = this.caretPoints(tip);
    canvas.beginPath();
    canvas.moveTo(point.x, point.y);
    base.forEach(({ x, y }) => canvas.lineTo(x, y));
    canvas.closePath();
    canvas.fillStyle = color.hex(this.caretColor);
    canvas.fill();
    if (region == null) return;
    const { theme, fillColor } = this.internal;
    canvas.box({
      region,
      fill: theme.colors.gray.l1,
      stroke: fillColor,
      strokeWidth: LINE_WIDTH,
      radius: 2,
    });
    texts.forEach((t) => canvas.text(t));
  }

  /**
   * Places the readout just beyond the caret and centered on it. A readout offset along
   * the bar is held inside it so a value near either end stays legible.
   */
  private valueBoxRegion(
    bar: box.Box,
    tip: xy.XY,
    { width, height }: dimensions.Dimensions,
  ): box.Box {
    const horizontal = this.caretAxis === "x";
    // Extents of the readout along the axis it is offset on, and across it.
    const [depth, breadth] = horizontal ? [width, height] : [height, width];
    const dir = this.outwardOf(this.state.caretSide);
    let start = (horizontal ? tip.x : tip.y) + dir * CARET_SIZE - (dir < 0 ? depth : 0);
    if (this.caretAlongBar) {
      const limit = horizontal
        ? bounds.construct(box.left(bar), box.right(bar) - depth)
        : bounds.construct(box.top(bar), box.bottom(bar) - depth);
      start = bounds.clamp(limit, start);
    }
    const center = (horizontal ? tip.y : tip.x) - breadth / 2;
    return box.construct(
      horizontal ? xy.construct(start, center) : xy.construct(center, start),
      { width, height },
    );
  }

  /** Screen coordinate of the value along the value axis. */
  private valuePosition(bar: box.Box, ratio: number): number {
    const length = this.state.direction === "y" ? box.height(bar) : box.width(bar);
    return this.alongCoord(bar, length * ratio);
  }

  private ticksOf(bar: box.Box): Mark[] {
    const { ticks, minorTicks, tickFont, textColor } = this.internal;
    const { direction: d } = this.state;
    const { side } = this;
    const dir = this.outwardOf(side);
    const edge = this.edgeOf(bar, side);
    const vertical = d === "y";
    const marks: Mark[] = [];
    const tick = (position: number, length: number): [xy.XY, xy.XY] => {
      const along = this.alongCoord(bar, position);
      return [this.point(along, edge), this.point(along, edge + dir * length)];
    };
    // Without a track, the ticks need a spine of their own to sit against.
    if (!this.showTrack)
      marks.push({
        line: [
          this.point(vertical ? box.top(bar) : box.left(bar), edge),
          this.point(vertical ? box.bottom(bar) : box.right(bar), edge),
        ],
        label: null,
      });
    minorTicks.forEach(({ position }) =>
      marks.push({ line: tick(position, MINOR_TICK_LENGTH), label: null }),
    );
    ticks.forEach(({ position, label }) =>
      marks.push({
        line: tick(position, TICK_LENGTH),
        label: {
          text: label,
          position: this.point(
            this.alongCoord(bar, position),
            edge + dir * (TICK_LENGTH + TICK_LABEL_GAP),
          ),
          font: tickFont,
          color: textColor,
          align: vertical ? "center" : dir > 0 ? "top" : "bottom",
          justify: vertical ? (dir > 0 ? "left" : "right") : "center",
          useAtlas: true,
        },
      }),
    );
    return marks;
  }

  private renderTicks(canvas: draw2d.Canvas, ticks: Mark[]): void {
    const { axisColor } = this.internal;
    ticks.forEach(({ line: [start, end], label }) => {
      canvas.line({
        stroke: axisColor,
        lineWidth: LINE_WIDTH,
        lineDash: 0,
        start,
        end,
      });
      if (label != null) canvas.text(label);
    });
  }

  afterDraw(): void {
    if (this.internal.fade.easing) this.internal.requestRender("tool");
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Scale.TYPE]: Scale };
