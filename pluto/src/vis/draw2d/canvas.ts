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
  border,
  box,
  color,
  type destructor,
  type dimensions,
  type direction,
  type location,
  type scale,
  xy,
} from "@synnaxlabs/x";

import type { text } from "@/text/aether";

/** @returns the box grown by overScan on each side. */
export const applyOverScan = (b: box.Box, overScan: xy.XY): box.Box =>
  box.construct(
    box.left(b) - overScan.x,
    box.top(b) - overScan.y,
    box.width(b) + overScan.x * 2,
    box.height(b) + overScan.y * 2,
  );

/**
 * A fade from the text's fill color to transparent, in the units of its position. Color
 * glyphs such as emoji ignore the fill color, so they do not fade.
 */
export interface TextFade {
  /** end is how far right of the text's position the text turns transparent. */
  end: number;
  /** width is the length of the fade, which finishes at end. */
  width: number;
}

export interface FillTextOptions {
  useAtlas?: boolean;
  /** fade fades out the text. An atlas cannot draw a fade, so setting both throws. */
  fade?: TextFade;
}

// Both stops share the fill's color, so the fade changes only its alpha.
const fadeGradient = (
  ctx: OffscreenCanvasRenderingContext2D,
  { end, width }: TextFade,
): CanvasGradient => {
  if (typeof ctx.fillStyle !== "string")
    throw new Error("Text can fade only from a solid fill color");
  const fill = color.construct(ctx.fillStyle);
  const gradient = ctx.createLinearGradient(end - width, 0, end, 0);
  gradient.addColorStop(0, color.hex(fill));
  gradient.addColorStop(1, color.hex(color.setOpacity(fill, 0)));
  return gradient;
};

export type Radii = number | DOMPointInit | Array<number | DOMPointInit>;

/**
 * Radii for `roundRect` in the order the canvas and CSS use: top-left, top-right,
 * bottom-right, bottom-left.
 */
const domRadii = (radius: border.CrudeRadius): Radii => {
  const { topLeft, topRight, bottomRight, bottomLeft } = border.constructRadius(radius);
  return [topLeft, topRight, bottomRight, bottomLeft];
};

const MIN_ATLAS_SCALE = 2;
const MAX_ATLAS_SCALE = 8;
// Keeps a device scale a rounding error over a power of two on that power.
const ATLAS_SCALE_EPSILON = 1e-6;

// The power of two from 2 to 8 at or above the device scale. Text from an atlas at
// this scale stays sharp, and each font and color needs at most three atlases.
const atlasScale = (deviceScale: number): number => {
  if (!Number.isFinite(deviceScale) || deviceScale <= MIN_ATLAS_SCALE)
    return MIN_ATLAS_SCALE;
  const power = Math.ceil(Math.log2(deviceScale - ATLAS_SCALE_EPSILON));
  return Math.min(MAX_ATLAS_SCALE, 2 ** power);
};

export interface LineProps {
  stroke: color.Crude;
  lineWidth: number;
  lineDash: number;
  start: xy.XY;
  end: xy.XY;
}

export interface RuleProps extends Omit<LineProps, "start" | "end"> {
  direction: direction.Direction;
  region: box.Box;
  position: number;
}

export interface CircleProps {
  fill?: color.Crude;
  stroke?: color.Crude;
  strokeWidth?: number;
  lineDash?: number;
  radius: number | { inner: number; outer: number };
  position: xy.XY;
  angle?: { lower: number; upper: number };
  lineCap?: CanvasLineCap;
}

export interface BoxProps {
  region: box.Box;
  /** fill fills the box. With no fill, the inside stays as it is. */
  fill?: color.Crude;
  /** stroke outlines the box. With no stroke, the box has no outline. */
  stroke?: color.Crude;
  /** strokeWidth is the width of the outline. Defaults to 1. */
  strokeWidth?: number;
  /** radius rounds the corners. Defaults to 0. */
  radius?: number;
  /** edges outlines only these sides, each a straight line. Defaults to all four. */
  edges?: location.Outer | location.Outer[];
}

export interface TextProps extends Pick<FillTextOptions, "useAtlas"> {
  text: string;
  position: xy.XY;
  /** font is a CSS font string. */
  font: string;
  color: color.Crude;
  justify?: CanvasTextAlign;
  /**
   * Vertical placement. The canvas baselines place the em box, which the engines
   * disagree on, so "center" centers the font's cap height instead. Texts centered on
   * one point share a baseline, whatever letters they hold.
   */
  align?: CanvasTextBaseline | "center";
  /** fade fades out text wider than its width over its length, in place of a cut. */
  fade?: { width: number; length: number };
}

interface Placement {
  x: number;
  y: number;
  align: CanvasTextAlign;
  baseline: CanvasTextBaseline;
  useAtlas: boolean;
  fade: TextFade | null;
}

// place returns where and how Canvas.text draws the text of props.
const place = (
  texts: text.Service,
  {
    text: value,
    position,
    font,
    justify = "left",
    align = "top",
    useAtlas = false,
    fade,
  }: Omit<TextProps, "color">,
): Placement => {
  const centered = align === "center";
  let { y } = position;
  if (centered) y += texts.capHeight(font) / 2;
  const fades = fade != null && texts.dimensions(value, font).width > fade.width;
  return {
    x: position.x,
    y,
    align: justify,
    baseline: centered ? "alphabetic" : align,
    useAtlas: !fades && useAtlas,
    fade: fades ? { end: fade.width, width: fade.length } : null,
  };
};

/**
 * @returns a box that holds every pixel that {@link Canvas.text} draws for props, in
 * the units that the text draws in.
 */
export const textBox = (
  texts: text.Service,
  props: Omit<TextProps, "color">,
): box.Box => {
  const { x, y, align, baseline, useAtlas } = place(texts, props);
  return texts.box(props.text, props.font, { x, y }, { align, baseline, useAtlas });
};

/** The styles that text draws with, besides its position and transform. */
export interface TextStyle {
  font: string;
  textAlign: CanvasTextAlign;
  textBaseline: CanvasTextBaseline;
  fillStyle: string;
}

// What the canvas knows of its context's state at one save depth. A null style is one
// the canvas does not know, so its next write always reaches the context.
interface State {
  /** The CSS pixels per unit of the current transform, on x. */
  zoom: number;
  font: string | null;
  fillStyle: string | CanvasGradient | CanvasPattern | null;
  strokeStyle: string | CanvasGradient | CanvasPattern | null;
  lineWidth: number | null;
  globalAlpha: number | null;
  textAlign: CanvasTextAlign | null;
  textBaseline: CanvasTextBaseline | null;
  lineCap: CanvasLineCap | null;
  lineJoin: CanvasLineJoin | null;
}

const RESET_STATE: Readonly<State> = Object.freeze({
  zoom: 1,
  font: null,
  fillStyle: null,
  strokeStyle: null,
  lineWidth: null,
  globalAlpha: null,
  textAlign: null,
  textBaseline: null,
  lineCap: null,
  lineJoin: null,
});

/**
 * Draws on one 2D canvas, in CSS pixels or in the units of a transform set with
 * {@link Canvas.setTransform}. It skips style writes that change nothing, and draws
 * text through the glyph atlases of its text service.
 */
export class Canvas {
  private readonly ctx: OffscreenCanvasRenderingContext2D;
  private readonly texts: text.Service;
  private readonly countText?: () => void;
  private dpr = 1;
  private depth = 0;
  // The state at each save depth, kept across frames so a save allocates nothing.
  private readonly states: State[] = [{ ...RESET_STATE }];
  private state: State = this.states[0];

  /**
   * @param ctx - The context of the canvas to draw on.
   * @param texts - Measures text and holds the atlases that draw it.
   * @param countText - Called once for each text draw, so render stats can count them.
   */
  constructor(
    ctx: OffscreenCanvasRenderingContext2D,
    texts: text.Service,
    countText?: () => void,
  ) {
    this.ctx = ctx;
    this.texts = texts;
    this.countText = countText;
  }

  /**
   * Resets the canvas to its blank state and scales it to dpr device pixels per CSS
   * pixel.
   */
  reset(dpr: number): void {
    this.ctx.reset();
    this.depth = 0;
    this.state = this.states[0];
    Object.assign(this.state, RESET_STATE);
    this.dpr = dpr;
    this.ctx.scale(dpr, dpr);
  }

  /**
   * Sets the transform from the units the canvas draws in to CSS pixels, in place of
   * the one before. Use it between {@link save} and {@link restore}. Text from an atlas
   * draws at the scale the transform asks for, so it stays sharp.
   */
  setTransform(s: scale.XY): void {
    const k = s.dim(xy.ONE);
    const t = s.pos(xy.ZERO);
    const { dpr } = this;
    this.ctx.setTransform(dpr * k.x, 0, 0, dpr * k.y, dpr * t.x, dpr * t.y);
    this.state.zoom = Math.abs(k.x);
  }

  save(): void {
    this.ctx.save();
    this.depth++;
    // A save keeps the context's state, so the new depth starts with the same state.
    const next = (this.states[this.depth] ??= { ...RESET_STATE });
    Object.assign(next, this.state);
    this.state = next;
  }

  restore(): void {
    this.ctx.restore();
    // With no save to match, the canvas does not know the state of the context.
    if (this.depth === 0) {
      Object.assign(this.state, RESET_STATE);
      return;
    }
    this.depth--;
    this.state = this.states[this.depth];
  }

  /** The number of saves that no restore has matched yet. */
  get saves(): number {
    return this.depth;
  }

  get font(): string {
    return this.state.font ?? this.ctx.font;
  }

  set font(value: string) {
    if (value === this.state.font) return;
    this.state.font = value;
    this.ctx.font = value;
  }

  get fillStyle(): string | CanvasGradient | CanvasPattern {
    return this.state.fillStyle ?? this.ctx.fillStyle;
  }

  set fillStyle(value: string | CanvasGradient | CanvasPattern) {
    if (value === this.state.fillStyle) return;
    this.state.fillStyle = value;
    this.ctx.fillStyle = value;
  }

  get strokeStyle(): string | CanvasGradient | CanvasPattern {
    return this.state.strokeStyle ?? this.ctx.strokeStyle;
  }

  set strokeStyle(value: string | CanvasGradient | CanvasPattern) {
    if (value === this.state.strokeStyle) return;
    this.state.strokeStyle = value;
    this.ctx.strokeStyle = value;
  }

  get lineWidth(): number {
    return this.state.lineWidth ?? this.ctx.lineWidth;
  }

  set lineWidth(value: number) {
    if (value === this.state.lineWidth) return;
    this.state.lineWidth = value;
    this.ctx.lineWidth = value;
  }

  get globalAlpha(): number {
    return this.state.globalAlpha ?? this.ctx.globalAlpha;
  }

  set globalAlpha(value: number) {
    if (value === this.state.globalAlpha) return;
    this.state.globalAlpha = value;
    this.ctx.globalAlpha = value;
  }

  get textAlign(): CanvasTextAlign {
    return this.state.textAlign ?? this.ctx.textAlign;
  }

  set textAlign(value: CanvasTextAlign) {
    if (value === this.state.textAlign) return;
    this.state.textAlign = value;
    this.ctx.textAlign = value;
  }

  get textBaseline(): CanvasTextBaseline {
    return this.state.textBaseline ?? this.ctx.textBaseline;
  }

  set textBaseline(value: CanvasTextBaseline) {
    if (value === this.state.textBaseline) return;
    this.state.textBaseline = value;
    this.ctx.textBaseline = value;
  }

  get lineCap(): CanvasLineCap {
    return this.state.lineCap ?? this.ctx.lineCap;
  }

  set lineCap(value: CanvasLineCap) {
    if (value === this.state.lineCap) return;
    this.state.lineCap = value;
    this.ctx.lineCap = value;
  }

  get lineJoin(): CanvasLineJoin {
    return this.state.lineJoin ?? this.ctx.lineJoin;
  }

  set lineJoin(value: CanvasLineJoin) {
    if (value === this.state.lineJoin) return;
    this.state.lineJoin = value;
    this.ctx.lineJoin = value;
  }

  setLineDash(segments: number[]): void {
    this.ctx.setLineDash(segments);
  }

  beginPath(): void {
    this.ctx.beginPath();
  }

  closePath(): void {
    this.ctx.closePath();
  }

  moveTo(x: number, y: number): void {
    this.ctx.moveTo(x, y);
  }

  lineTo(x: number, y: number): void {
    this.ctx.lineTo(x, y);
  }

  arc(
    x: number,
    y: number,
    radius: number,
    startAngle: number,
    endAngle: number,
    counterclockwise?: boolean,
  ): void {
    this.ctx.arc(x, y, radius, startAngle, endAngle, counterclockwise);
  }

  arcTo(x1: number, y1: number, x2: number, y2: number, radius: number): void {
    this.ctx.arcTo(x1, y1, x2, y2, radius);
  }

  rect(x: number, y: number, w: number, h: number): void {
    this.ctx.rect(x, y, w, h);
  }

  roundRect(x: number, y: number, w: number, h: number, radii?: Radii): void {
    this.ctx.roundRect(x, y, w, h, radii);
  }

  fill(): void {
    this.ctx.fill();
  }

  stroke(): void {
    this.ctx.stroke();
  }

  fillRect(x: number, y: number, w: number, h: number): void {
    this.ctx.fillRect(x, y, w, h);
  }

  clearRect(x: number, y: number, w: number, h: number): void {
    this.ctx.clearRect(x, y, w, h);
  }

  /** Draws the whole image, stretched to region. */
  image(image: CanvasImageSource, region: box.Box): void {
    const { x, y } = box.topLeft(region);
    this.ctx.drawImage(image, x, y, box.width(region), box.height(region));
  }

  createLinearGradient(x0: number, y0: number, x1: number, y1: number): CanvasGradient {
    return this.ctx.createLinearGradient(x0, y0, x1, y1);
  }

  /**
   * @returns a gradient around a point.
   * @param startAngle - Where the first stop is, clockwise from the right, in radians.
   */
  createConicGradient(startAngle: number, x: number, y: number): CanvasGradient {
    return this.ctx.createConicGradient(startAngle, x, y);
  }

  /** @returns the dimensions of value in the current font, as it would draw. */
  textDimensions(
    value: string,
    options: Pick<FillTextOptions, "useAtlas"> = {},
  ): dimensions.Dimensions {
    return this.texts.dimensions(value, this.font, options);
  }

  /**
   * Draws value in the current font and fill style. An atlas draws only a solid fill,
   * so a gradient fill falls back to the canvas.
   * @throws if options ask for both an atlas and a fade, or a fade from a fill that is
   * not a solid color.
   */
  fillText(value: string, x: number, y: number, options: FillTextOptions = {}): void {
    const { useAtlas = false, fade } = options;
    if (useAtlas && fade != null) throw new Error("A text atlas cannot fade text");
    this.countText?.();
    const fill = this.fillStyle;
    if (useAtlas && typeof fill === "string") {
      const atlasScale_ = atlasScale(this.dpr * this.state.zoom);
      this.texts.atlas(this.font, fill, atlasScale_).fillText(this.ctx, value, x, y);
      return;
    }
    if (useAtlas)
      console.warn(
        "attempted to use a text atlas with a gradient fill style. This is not supported. Falling back to default canvas fill.",
      );
    if (fade == null) {
      this.ctx.fillText(value, x, y);
      return;
    }
    // fadeGradient can throw, so it runs before a save that the canvas does not count.
    const gradient = fadeGradient(this.ctx, fade);
    this.ctx.save();
    this.ctx.translate(x, y);
    this.ctx.fillStyle = gradient;
    this.ctx.fillText(value, 0, 0);
    this.ctx.restore();
  }

  /**
   * Draws only inside region, grown by overScan, until the returned destructor runs.
   */
  scissor(
    region: box.Box,
    overScan: xy.XY = xy.ZERO,
    radius?: border.CrudeRadius,
  ): destructor.Destructor {
    region = applyOverScan(region, overScan);
    const p = new Path2D();
    const { x, y } = box.topLeft(region);
    const { width, height } = box.dims(region);
    if (radius == null) p.rect(x, y, width, height);
    else p.roundRect(x, y, width, height, domRadii(radius));
    this.save();
    this.ctx.clip(p);
    return () => this.restore();
  }

  /**
   * Draws only inside the SVG path data d, with the origin of its coordinates at
   * origin, until the returned destructor runs.
   */
  clipPath(d: string, origin: xy.XY = xy.ZERO): destructor.Destructor {
    this.save();
    this.ctx.translate(origin.x, origin.y);
    this.ctx.clip(new Path2D(d));
    this.ctx.translate(-origin.x, -origin.y);
    return () => this.restore();
  }

  /** Draws only inside boxes until the returned destructor runs. */
  clip(boxes: readonly box.Box[]): destructor.Destructor {
    const p = new Path2D();
    boxes.forEach((b) => {
      const { x, y } = box.topLeft(b);
      const { width, height } = box.dims(b);
      p.rect(x, y, width, height);
    });
    this.save();
    this.ctx.clip(p);
    return () => this.restore();
  }

  line({ stroke, lineWidth, lineDash, start, end }: LineProps): void {
    this.strokeStyle = color.hex(stroke);
    this.lineWidth = lineWidth;
    this.setLineDash([lineDash]);
    this.beginPath();
    this.moveTo(start.x, start.y);
    this.lineTo(end.x, end.y);
    this.stroke();
  }

  rule({ direction, region, position, ...rest }: RuleProps): void {
    if (direction === "x")
      return this.line({
        start: xy.construct(box.left(region), position),
        end: xy.construct(box.right(region), position),
        ...rest,
      });
    return this.line({
      start: xy.construct(position, box.top(region)),
      end: xy.construct(position, box.bottom(region)),
      ...rest,
    });
  }

  circle({
    fill,
    stroke,
    strokeWidth,
    lineDash,
    radius,
    position,
    angle,
    lineCap,
  }: CircleProps): void {
    const { x, y } = position;
    const startAngle = angle?.lower ?? 0;
    const endAngle = angle?.upper ?? 2 * Math.PI;
    this.beginPath();
    if (stroke != null) {
      // A ring strokes its middle, as wide as the ring.
      const ring = typeof radius === "object";
      const r = ring ? (radius.inner + radius.outer) / 2 : radius;
      this.arc(x, y, r, startAngle, endAngle, false);
      this.strokeStyle = color.hex(stroke);
      this.lineWidth = strokeWidth ?? (ring ? radius.outer - radius.inner : 1);
      if (lineCap != null) this.lineCap = lineCap;
      if (lineDash != null) this.setLineDash([lineDash]);
      this.stroke();
      if (lineDash != null) this.setLineDash([]);
      return;
    }
    if (fill == null) return;
    this.fillStyle = color.hex(fill);
    if (typeof radius === "number") {
      this.arc(x, y, radius, startAngle, endAngle);
      this.fill();
      return;
    }
    const { inner, outer } = radius;
    this.arc(x, y, outer, startAngle, endAngle, false);
    this.lineTo(x + inner * Math.cos(endAngle), y + inner * Math.sin(endAngle));
    this.arc(x, y, inner, endAngle, startAngle, true);
    this.closePath();
    this.fill();
  }

  box({ region, fill, stroke, strokeWidth = 1, radius = 0, edges }: BoxProps): void {
    const { x, y } = box.topLeft(region);
    const { width, height } = box.dims(region);
    const outline = (): void => {
      this.beginPath();
      if (radius > 0) this.roundRect(x, y, width, height, radius);
      else this.rect(x, y, width, height);
    };
    if (fill != null) {
      this.fillStyle = color.hex(fill);
      outline();
      this.fill();
    }
    if (stroke == null) return;
    this.strokeStyle = color.hex(stroke);
    this.lineWidth = strokeWidth;
    this.setLineDash([]);
    if (edges == null) {
      outline();
      this.stroke();
      return;
    }
    array.toArray(edges).forEach((loc) => {
      const [start, end] = box.edgePoints(region, loc);
      this.beginPath();
      this.moveTo(start.x, start.y);
      this.lineTo(end.x, end.y);
      this.stroke();
    });
  }

  text(props: TextProps): void {
    const { x, y, align, baseline, useAtlas, fade } = place(this.texts, props);
    this.font = props.font;
    this.fillStyle = color.hex(props.color);
    this.textAlign = align;
    this.textBaseline = baseline;
    if (fade != null) return this.fillText(props.text, x, y, { fade });
    this.fillText(props.text, x, y, { useAtlas });
  }
}
