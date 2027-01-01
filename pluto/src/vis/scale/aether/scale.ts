// Copyright 2027 Synnax Labs, Inc.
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
  type destructor,
  type dimensions,
  direction,
  endpoints,
  location,
  notation,
  scale,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { color as aetherColor } from "@/color/aether";
import { telem } from "@/telem/aether";
import { text } from "@/text/aether";
import { axis } from "@/vis/axis";
import { draw2d } from "@/vis/draw2d";
import { fade } from "@/vis/fade/aether";
import { live } from "@/vis/live/aether";
import { render } from "@/vis/render";

export const scaleStateZ = live.stateZ.extend({
  box: box.box,
  telem: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  bounds: endpoints.endpointsZ.default({ lower: 0, upper: 100 }),
  // Colors the fill. Absent uses the theme.
  color: color.colorZ.optional(),
  // Colors the inside of the vessel behind the fill. Absent paints nothing.
  backgroundColor: color.colorZ.optional(),
  // Colors the spine and the tick marks. Absent uses the theme.
  axisColor: color.colorZ.optional(),
  // Fills the vessel up to the value. Independent of the caret, so a symbol can show
  // either, both, or neither.
  showFill: z.boolean().default(true),
  // Draws a caret at the value against the scale, with a readout box beside it.
  showCaret: z.boolean().default(true),
  showScale: z.boolean().default(true),
  // The side of the box on which tick marks and labels are drawn, beyond a small gap.
  side: location.outerZ.default("right"),
  // The direction the readout is offset from the value. Above or below it has no edge
  // to clear, so the readout sits inside the box beside the fill edge.
  caretSide: location.outerZ.default("right"),
  // Appended to the readout, after the value.
  units: z.string().default(""),
  // Formatting of the readout value.
  notation: notation.notationZ.default("standard"),
  precision: z.number().default(2),
  // The outline of the vessel that holds the fill, as SVG path data from the top left
  // of the box. The fill and its surface stay inside it.
  outline: z.string(),
  // An outline can extend beyond the scale. The reading still uses the box.
  extent: z.object({ origin: xy.xyZ, box: box.box }).optional(),
  // Colors the line along the top of the fill, the surface of the liquid. Absent
  // derives it from the fill color.
  surfaceColor: color.colorZ.optional(),
  // How the tick labels and the readout draw. With no color, they use the theme.
  look: text.lookZ.default(text.UNLOADED),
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
  /** Where the value sits between the bounds, from 0 to 1. */
  ratio: number;
  /** Whether to draw a surface across the fill at the value. */
  surface: boolean;
  /** Null when the scale draws no caret. */
  readout: Readout | null;
}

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

// Width of every line the scale strokes: the spine, the ticks, and the readout box.
const LINE_WIDTH = 1;
const TICK_LENGTH = 5;
// Minor ticks are denser, unlabeled markers drawn shorter than the labeled major ticks.
const MINOR_TICK_LENGTH = 3;
const MINOR_TICK_SPACING = 14;
const TICK_LABEL_GAP = 3;
const CARET_SIZE = 5;
// Space between the value and its units in the readout.
const UNITS_GAP = 4;
// Gap between the edge of the box and the spine, so the scale reads as its own axis
// separate from the vessel.
const SCALE_GAP = 10;

interface InternalState {
  live: live.Live<number>;
  fillColor: color.Color;
  surfaceColor: color.Color;
  backgroundColor?: color.Color;
  axisColor: color.Color;
  textColor: color.Color;
  tickFactory: axis.TickFactory;
  minorTickFactory: axis.TickFactory;
  tickFont: string;
  /** The ticks, or null when the scale draws none. They do not follow the value. */
  ticks: Mark[] | null;
  /** Holds what draws at every value, in the units of the scale's box. */
  still: box.Box;
}

/** Scale draws the level in a vessel, and its value against a scale beside it. */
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
    i.live = new live.Live(ctx, i.live, this, { source: this.state.telem });
    const { theme } = i.live;
    const { axisColor, look, backgroundColor, faded } = this.state;
    const fill =
      this.state.color ?? aetherColor.useSeries(ctx).at(0) ?? color.TRANSPARENT;
    const surface = this.state.surfaceColor ?? surfaceColor(fill);
    i.fillColor = fade.ink(fill, faded);
    i.surfaceColor = fade.ink(surface, faded);
    i.axisColor = fade.ink(axisColor ?? axisColorFallback(theme), faded);
    i.textColor = fade.ink(look.color ?? textColorFallback(theme), faded);
    i.backgroundColor =
      backgroundColor == null ? undefined : fade.ink(backgroundColor, faded);
    const { size, weight } = look;
    i.tickFont = baseTheme.fontString(theme, { size, weight, variant: "numeric" });

    i.ticks = this.state.showScale ? this.ticksOf() : null;
    i.still = this.stillBox();
  }

  /** Creates the ticks along the bounds of the scale, major ones first. */
  private createTicks(): [axis.Tick[], axis.Tick[]] {
    const { internal: i } = this;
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
    const props = { decimalToDataScale, size: box.height(this.state.box) };
    return [i.tickFactory.create(props), i.minorTickFactory.create(props)];
  }

  override afterDelete(): void {
    this.internal.live.cleanup();
  }

  /** The side the ticks sit on. Above and below have no room for them. */
  private get side(): location.Outer {
    const { side } = this.state;
    return direction.construct(side) === "y" ? location.swapAxis(side) : side;
  }

  /** The axis the readout is offset on. */
  private get caretAxis(): direction.Direction {
    return direction.construct(this.state.caretSide);
  }

  /** -1 when the side points left or up, 1 when it points right or down. */
  private outwardOf(side: location.Outer): number {
    return side === "left" || side === "top" ? -1 : 1;
  }

  /** Where the ticks or the caret sit, beyond the left or the right of the box. */
  private edgeOf(side: location.Outer): number {
    const { box: b } = this.state;
    const edge = side === "left" ? box.left(b) : box.right(b);
    return edge + this.outwardOf(side) * SCALE_GAP;
  }

  layout({ viewportScale }: LayoutContext): Layout {
    const { live } = this.internal;
    live.fade.step();
    const { data: value, status, unit: units, mismatched } = live.source.value();
    const { lower, upper } = this.state.bounds;
    const range = upper - lower;
    // The bounds are in the unit that the source was asked for, so a number in another
    // unit has no level.
    const leveled = !Number.isNaN(value) && mismatched !== true;
    const ratio =
      range === 0 || !leveled
        ? 0
        : (bounds.clamp(bounds.construct(this.state.bounds), value) - lower) / range;
    // A deleted channel has no value to point at.
    const deleted = status === telem.DELETED_STATUS;
    const caret = this.state.showCaret && !deleted;
    // With no value, a deleted channel, or bounds of no span, the fill has no level,
    // and a surface at the bottom would read as an empty tank.
    const surface = range !== 0 && leveled && !deleted;
    const readout = caret
      ? this.readoutOf(ratio, this.valueText(value), units ?? this.state.units)
      : null;
    return {
      box: viewportScale.box(this.drawnBox(readout)),
      transform: viewportScale,
      ratio,
      surface,
      readout,
    };
  }

  private stillBox(): box.Box {
    const { live, ticks } = this.internal;
    const parts: Array<box.Box | xy.XY> = [this.state.box];
    if (this.state.extent != null) parts.push(this.state.extent.box);
    if (ticks != null)
      for (const {
        line: [start, end],
        label,
      } of ticks) {
        parts.push(start, end);
        if (label != null) parts.push(draw2d.textBox(live.renderCtx.text, label));
      }
    return box.bound(parts);
  }

  // drawnBox returns a box that holds every pixel that draw paints, in the units of the
  // scale's box.
  private drawnBox(readout: Readout | null): box.Box {
    const { live, still } = this.internal;
    const parts: Array<box.Box | xy.XY> = [still];
    if (readout != null) {
      parts.push(...this.caretPoints(readout.tip));
      if (readout.region != null) parts.push(readout.region);
      for (const t of readout.texts) parts.push(draw2d.textBox(live.renderCtx.text, t));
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
    { transform, ratio, surface, readout }: Layout,
    { pass }: render.DrawContext<never>,
  ): void {
    const { live, ticks } = this.internal;
    const { lower2d, upper2d } = live.renderCtx;
    if (pass === FILL) {
      if (!this.state.showFill) return;
      lower2d.setTransform(transform);
      lower2d.globalAlpha = live.fade.opacity;
      this.renderFill(lower2d, ratio);
      if (surface) this.renderSurface(lower2d, ratio);
      return;
    }
    upper2d.setTransform(transform);
    upper2d.globalAlpha = live.fade.opacity;
    if (ticks != null) this.renderTicks(upper2d, ticks);
    if (readout != null) this.renderReadout(upper2d, readout);
  }

  /** Keeps what draws inside the vessel until the returned destructor runs. */
  private clip(canvas: draw2d.Canvas): destructor.Destructor {
    const { box: b, outline, extent } = this.state;
    return canvas.clipPath(outline, extent?.origin ?? box.topLeft(b));
  }

  private renderFill(canvas: draw2d.Canvas, ratio: number): void {
    const { box: b, extent } = this.state;
    const { fillColor, backgroundColor } = this.internal;
    const area = extent?.box ?? b;
    const bottom = box.bottom(ratio > 0 ? area : b);
    const value = this.valuePosition(ratio);
    const top = xy.construct(box.left(area), Math.min(bottom, value));
    const height = Math.abs(value - bottom);
    // The filled rectangle keeps the liquid surface flat, and the outline keeps the
    // shape of the tank at its edges.
    const restore = this.clip(canvas);
    if (backgroundColor != null) canvas.box({ region: area, fill: backgroundColor });
    canvas.box({
      region: box.construct(top, { width: box.width(area), height }),
      fill: fillColor,
    });
    restore();
  }

  /**
   * Draws the surface of the fill: a line across the vessel at the value, lighter than
   * the fill, or darker where the fill is already light.
   */
  private renderSurface(canvas: draw2d.Canvas, ratio: number): void {
    const area = this.state.extent?.box ?? this.state.box;
    const value = this.valuePosition(ratio);
    const restore = this.clip(canvas);
    canvas.beginPath();
    canvas.moveTo(box.left(area), value);
    canvas.lineTo(box.right(area), value);
    canvas.strokeStyle = color.hex(this.internal.surfaceColor);
    canvas.lineWidth = SURFACE_WIDTH;
    canvas.stroke();
    restore();
  }

  /**
   * Color of the caret. A caret below the value sits on the fill, so it takes the
   * readout's background to stay legible against it.
   */
  private get caretColor(): color.Color {
    const { showFill, caretSide } = this.state;
    const onFill = showFill && caretSide === "bottom";
    return onFill ? this.internal.live.theme.colors.gray.l1 : this.internal.fillColor;
  }

  /** The caret readout. Empty when the source has no value yet. */
  private valueText(value: number): string {
    if (Number.isNaN(value)) return "";
    const { precision } = this.state;
    return notation.stringifyNumber(value, precision, this.state.notation);
  }

  /**
   * Lays out a caret at the value with an altimeter-style readout box beyond it. The
   * caret sits beyond the edge it is offset from, or on the center line of the box when
   * it is offset up or down.
   */
  private readoutOf(ratio: number, valueText: string, units: string): Readout {
    const { box: b, caretSide } = this.state;
    const x = this.caretAxis === "x" ? this.edgeOf(caretSide) : box.center(b).x;
    const tip = xy.construct(x, this.valuePosition(ratio));
    if (valueText.length === 0) return { tip, region: null, texts: [] };
    const { live, tickFont } = this.internal;
    const { theme, renderCtx } = live;
    const measure = (t: string): dimensions.Dimensions =>
      renderCtx.text.dimensions(t, tickFont, { useAtlas: true });
    const value = measure(valueText);
    const unitsWidth = units.length === 0 ? 0 : measure(units).width + UNITS_GAP;
    const region = this.valueBoxRegion(tip, {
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
    for (const { x, y } of base) canvas.lineTo(x, y);
    canvas.closePath();
    canvas.fillStyle = color.hex(this.caretColor);
    canvas.fill();
    if (region == null) return;
    const { live, fillColor } = this.internal;
    const { theme } = live;
    canvas.box({
      region,
      fill: theme.colors.gray.l1,
      stroke: fillColor,
      strokeWidth: LINE_WIDTH,
      radius: 2,
    });
    for (const t of texts) canvas.text(t);
  }

  /**
   * Places the readout just beyond the caret and centered on it. A readout above or
   * below the value is held inside the box, so a value near either end stays legible.
   */
  private valueBoxRegion(
    tip: xy.XY,
    { width, height }: dimensions.Dimensions,
  ): box.Box {
    const horizontal = this.caretAxis === "x";
    // Extents of the readout along the axis it is offset on, and across it.
    const [depth, breadth] = horizontal ? [width, height] : [height, width];
    const dir = this.outwardOf(this.state.caretSide);
    let start = (horizontal ? tip.x : tip.y) + dir * CARET_SIZE - (dir < 0 ? depth : 0);
    if (!horizontal) {
      const { box: b } = this.state;
      start = bounds.clamp(bounds.construct(box.top(b), box.bottom(b) - depth), start);
    }
    const center = (horizontal ? tip.y : tip.x) - breadth / 2;
    return box.construct(
      horizontal ? xy.construct(start, center) : xy.construct(center, start),
      { width, height },
    );
  }

  /** Screen coordinate of the value. */
  private valuePosition(ratio: number): number {
    const { box: b } = this.state;
    return box.bottom(b) - box.height(b) * ratio;
  }

  private ticksOf(): Mark[] {
    const [ticks, minorTicks] = this.createTicks();
    const { tickFont, textColor } = this.internal;
    const { box: b } = this.state;
    const { side } = this;
    const dir = this.outwardOf(side);
    const edge = this.edgeOf(side);
    const tick = (position: number, length: number): [xy.XY, xy.XY] => {
      const y = box.bottom(b) - position;
      return [xy.construct(edge, y), xy.construct(edge + dir * length, y)];
    };
    const spine: Mark = {
      line: [xy.construct(edge, box.top(b)), xy.construct(edge, box.bottom(b))],
      label: null,
    };
    const marks = [spine];
    for (const { position } of minorTicks)
      marks.push({ line: tick(position, MINOR_TICK_LENGTH), label: null });
    for (const { position, label } of ticks)
      marks.push({
        line: tick(position, TICK_LENGTH),
        label: {
          text: label,
          position: xy.construct(
            edge + dir * (TICK_LENGTH + TICK_LABEL_GAP),
            box.bottom(b) - position,
          ),
          font: tickFont,
          color: textColor,
          align: "center",
          justify: dir > 0 ? "left" : "right",
          useAtlas: true,
        },
      });
    return marks;
  }

  private renderTicks(canvas: draw2d.Canvas, ticks: Mark[]): void {
    const { axisColor } = this.internal;
    for (const {
      line: [start, end],
      label,
    } of ticks) {
      canvas.line({
        stroke: axisColor,
        lineWidth: LINE_WIDTH,
        lineDash: 0,
        start,
        end,
      });
      if (label != null) canvas.text(label);
    }
  }

  afterDraw(): void {
    this.internal.live.continueFade();
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Scale.TYPE]: Scale };
