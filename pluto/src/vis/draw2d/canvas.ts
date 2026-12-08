// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  border,
  box,
  color,
  type destructor,
  dimensions,
  scale,
  xy,
} from "@synnaxlabs/x";

import { text } from "@/text/aether";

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

const scaleRadius = (s: scale.XY, r: number | DOMPointInit): number | DOMPointInit => {
  if (typeof r === "number") return s.x.dim(r);
  return { x: s.x.dim(r.x ?? 0), y: s.y.dim(r.y ?? 0) };
};

/**
 * Radii for `roundRect` in the order the canvas and CSS use: top-left, top-right,
 * bottom-right, bottom-left.
 */
export const domRadii = (radius: border.CrudeRadius): Radii => {
  const { topLeft, topRight, bottomRight, bottomLeft } = border.constructRadius(radius);
  return [topLeft, topRight, bottomRight, bottomLeft];
};

// Corner radii reach roundRect as a number, a single pair, or one entry per corner. All
// three have to scale with the box they round, or the corners keep their unscaled size.
const scaleRadii = (s: scale.XY, radii?: Radii): Radii | undefined => {
  if (radii == null) return radii;
  if (typeof radii === "number") return s.x.dim(radii);
  if (Array.isArray(radii)) return radii.map((r) => scaleRadius(s, r));
  return scaleRadius(s, radii);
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

export class SugaredOffscreenCanvasRenderingContext2D implements OffscreenCanvasRenderingContext2D {
  readonly scale_: scale.XY;
  readonly wrapped: OffscreenCanvasRenderingContext2D;
  readonly atlasRegistry: text.AtlasRegistry;
  private cachedFont: string | null = null;
  private cachedFillStyle: string | CanvasGradient | CanvasPattern | null = null;
  private cachedStrokeStyle: string | CanvasGradient | CanvasPattern | null = null;
  private cachedLineWidth: number | null = null;
  private cachedGlobalAlpha: number | null = null;
  private cachedTextAlign: CanvasTextAlign | null = null;
  private cachedTextBaseline: CanvasTextBaseline | null = null;
  private cachedLineCap: CanvasLineCap | null = null;
  private cachedLineJoin: CanvasLineJoin | null = null;
  private cachedMiterLimit: number | null = null;
  private dpr: number;
  private readonly countText?: () => void;

  /**
   * @param countText - Called once for each text draw, so render stats can count them.
   */
  constructor(
    wrap: OffscreenCanvasRenderingContext2D,
    atlasRegistry: text.AtlasRegistry,
    dpr: number,
    scale_: scale.XY = scale.XY.IDENTITY,
    countText?: () => void,
  ) {
    this.wrapped = wrap;
    this.scale_ = scale_;
    this.atlasRegistry = atlasRegistry;
    this.dpr = dpr;
    this.countText = countText;
  }

  get fontStretch(): CanvasFontStretch {
    return this.wrapped.fontStretch;
  }

  set fontStretch(value: CanvasFontStretch) {
    this.wrapped.fontStretch = value;
  }

  get fontVariantCaps(): CanvasFontVariantCaps {
    return this.wrapped.fontVariantCaps;
  }

  set fontVariantCaps(value: CanvasFontVariantCaps) {
    this.wrapped.fontVariantCaps = value;
  }

  isContextLost(): boolean {
    return this.wrapped.isContextLost();
  }

  get wordSpacing(): string {
    return this.wrapped.wordSpacing;
  }

  set wordSpacing(value: string) {
    this.wrapped.wordSpacing = value;
  }

  get letterSpacing(): string {
    return this.wrapped.letterSpacing;
  }

  set letterSpacing(value: string) {
    this.wrapped.letterSpacing = value;
  }

  get textRendering(): CanvasTextRendering {
    return this.wrapped.textRendering;
  }

  set textRendering(value: CanvasTextRendering) {
    this.wrapped.textRendering = value;
  }

  private checkAtlasFillStyle(
    useAtlas: boolean = false,
  ): [true, string] | [false, null] {
    if (useAtlas && typeof this.fillStyle === "string") return [true, this.fillStyle];
    if (useAtlas)
      console.warn(
        "attempted to use a text atlas with a gradient fill style. This is not supported. Falling back to default canvas fill.",
      );
    return [false, null];
  }

  reset(): void {
    this.wrapped.reset();
    this.cachedFont = null;
    this.cachedFillStyle = null;
    this.cachedStrokeStyle = null;
    this.cachedLineWidth = null;
    this.cachedGlobalAlpha = null;
    this.cachedTextAlign = null;
    this.cachedTextBaseline = null;
    this.cachedLineCap = null;
    this.cachedLineJoin = null;
    this.cachedMiterLimit = null;
  }

  /** The device pixels per unit drawn here, after every scale above it. */
  get deviceScale(): number {
    const own = Math.abs(this.scale_.x.dim(1));
    if (this.wrapped instanceof SugaredOffscreenCanvasRenderingContext2D)
      return own * this.wrapped.deviceScale;
    return own * this.dpr;
  }

  // The atlas for the current font and a fill color, drawn at the device scale.
  private atlas(textColor: string): text.Atlas {
    return this.atlasRegistry.get({
      font: this.font,
      textColor,
      scale: atlasScale(this.deviceScale),
    });
  }

  applyScale(scale: scale.XY): SugaredOffscreenCanvasRenderingContext2D {
    return new SugaredOffscreenCanvasRenderingContext2D(
      this,
      this.atlasRegistry,
      this.dpr,
      scale,
      this.countText,
    );
  }

  get canvas(): OffscreenCanvas {
    return this.wrapped.canvas;
  }

  get miterLimit(): number {
    return this.cachedMiterLimit ?? this.wrapped.miterLimit;
  }

  set miterLimit(value: number) {
    const scaled = this.scale_.x.dim(value);
    if (scaled === this.cachedMiterLimit) return;
    this.cachedMiterLimit = scaled;
    this.wrapped.miterLimit = scaled;
  }

  get globalAlpha(): number {
    return this.cachedGlobalAlpha ?? this.wrapped.globalAlpha;
  }

  set globalAlpha(value: number) {
    if (value === this.cachedGlobalAlpha) return;
    this.cachedGlobalAlpha = value;
    this.wrapped.globalAlpha = value;
  }

  get globalCompositeOperation(): GlobalCompositeOperation {
    return this.wrapped.globalCompositeOperation;
  }

  set globalCompositeOperation(value: GlobalCompositeOperation) {
    this.wrapped.globalCompositeOperation = value;
  }

  get fillStyle(): string | CanvasGradient | CanvasPattern {
    return this.cachedFillStyle ?? this.wrapped.fillStyle;
  }

  set fillStyle(value: string | CanvasGradient | CanvasPattern) {
    if (value === this.cachedFillStyle) return;
    this.cachedFillStyle = value;
    this.wrapped.fillStyle = value;
  }

  get strokeStyle(): string | CanvasGradient | CanvasPattern {
    return this.cachedStrokeStyle ?? this.wrapped.strokeStyle;
  }

  set strokeStyle(value: string | CanvasGradient | CanvasPattern) {
    if (value === this.cachedStrokeStyle) return;
    this.cachedStrokeStyle = value;
    this.wrapped.strokeStyle = value;
  }

  drawImage(image: CanvasImageSource, dx: number, dy: number): void;
  drawImage(
    image: CanvasImageSource,
    dx: number,
    dy: number,
    dw: number,
    dh: number,
  ): void;
  drawImage(
    image: CanvasImageSource,
    sx: number,
    sy: number,
    sw: number,
    sh: number,
    dx: number,
    dy: number,
    dw: number,
    dh: number,
  ): void;
  drawImage(
    image: CanvasImageSource,
    sx: number,
    sy?: number,
    sw?: number,
    sh?: number,
    dx?: number,
    dy?: number,
    dw?: number,
    dh?: number,
  ): void {
    this.wrapped.drawImage(
      image,
      sx,
      sy as number,
      sw as number,
      sh as number,
      (dx != null ? this.scale_.x.pos(dx) : dx) as number,
      (dy != null ? this.scale_.y.pos(dy) : dy) as number,
      (dw != null ? this.scale_.x.dim(dw) : dw) as number,
      (dh != null ? this.scale_.y.dim(dh) : dh) as number,
    );
  }

  beginPath(): void {
    this.wrapped.beginPath();
  }

  clip(fillRule?: CanvasFillRule | undefined): void;
  clip(path: Path2D, fillRule?: CanvasFillRule | undefined): void;
  clip(path?: unknown, fillRule?: unknown): void {
    // @ts-expect-error - TypeScript overloads cause issues here
    this.wrapped.clip(path, fillRule);
  }

  fill(fillRule?: CanvasFillRule | undefined): void;
  fill(path: Path2D, fillRule?: CanvasFillRule | undefined): void;
  fill(path?: unknown, fillRule?: unknown): void {
    if (path == null) return this.wrapped.fill();
    // @ts-expect-error - TypeScript overloads cause issues here
    this.wrapped.fill(path, fillRule);
  }

  isPointInPath(x: number, y: number, fillRule?: CanvasFillRule | undefined): boolean;
  isPointInPath(
    path: Path2D,
    x: number,
    y: number,
    fillRule?: CanvasFillRule | undefined,
  ): boolean;
  isPointInPath(path: unknown, x: unknown, y?: unknown, fillRule?: unknown): boolean {
    // @ts-expect-error - TypeScript overloads cause issues here
    return this.wrapped.isPointInPath(path, x, y, fillRule);
  }

  isPointInStroke(x: number, y: number): boolean;
  isPointInStroke(path: Path2D, x: number, y: number): boolean;
  isPointInStroke(path: unknown, x: unknown, y?: unknown): boolean {
    // @ts-expect-error - TypeScript overloads cause issues here
    return this.wrapped.isPointInStroke(path, x, y);
  }

  stroke(path?: Path2D): void {
    if (path == null) return this.wrapped.stroke();
    this.wrapped.stroke(path);
  }

  createConicGradient(startAngle: number, x: number, y: number): CanvasGradient {
    return this.wrapped.createConicGradient(startAngle, x, y);
  }

  createLinearGradient(x0: number, y0: number, x1: number, y1: number): CanvasGradient {
    return this.wrapped.createLinearGradient(
      this.scale_.x.pos(x0),
      this.scale_.y.pos(y0),
      this.scale_.x.pos(x1),
      this.scale_.y.pos(y1),
    );
  }

  createPattern(
    image: CanvasImageSource,
    repetition: string | null,
  ): CanvasPattern | null {
    return this.wrapped.createPattern(image, repetition);
  }

  createRadialGradient(
    x0: number,
    y0: number,
    r0: number,
    x1: number,
    y1: number,
    r1: number,
  ): CanvasGradient {
    return this.wrapped.createRadialGradient(x0, y0, r0, x1, y1, r1);
  }

  get filter(): string {
    return this.wrapped.filter;
  }

  set filter(value: string) {
    this.wrapped.filter = value;
  }

  createImageData(
    sw: number,
    sh: number,
    settings?: ImageDataSettings | undefined,
  ): ImageData;
  createImageData(imagedata: ImageData): ImageData;
  createImageData(sw: unknown, sh?: unknown, settings?: unknown): ImageData {
    // @ts-expect-error - TypeScript overloads cause issues here
    return this.wrapped.createImageData(sw, sh, settings);
  }

  getImageData(
    sx: number,
    sy: number,
    sw: number,
    sh: number,
    settings?: ImageDataSettings | undefined,
  ): ImageData {
    return this.wrapped.getImageData(sx, sy, sw, sh, settings);
  }

  putImageData(imagedata: ImageData, dx: number, dy: number): void;
  putImageData(
    imagedata: ImageData,
    dx: number,
    dy: number,
    dirtyX: number,
    dirtyY: number,
    dirtyWidth: number,
    dirtyHeight: number,
  ): void;
  putImageData(
    imagedata: unknown,
    dx: unknown,
    dy: unknown,
    dirtyX?: unknown,
    dirtyY?: unknown,
    dirtyWidth?: unknown,
    dirtyHeight?: unknown,
  ): void {
    this.wrapped.putImageData(
      // @ts-expect-error - TypeScript overloads cause issues here
      imagedata,
      dx,
      dy,
      dirtyX,
      dirtyY,
      dirtyWidth,
      dirtyHeight,
    );
  }

  get imageSmoothingEnabled(): boolean {
    return this.wrapped.imageSmoothingEnabled;
  }

  set imageSmoothingEnabled(value: boolean) {
    this.wrapped.imageSmoothingEnabled = value;
  }

  get imageSmoothingQuality(): ImageSmoothingQuality {
    return this.wrapped.imageSmoothingQuality;
  }

  set imageSmoothingQuality(value: ImageSmoothingQuality) {
    this.wrapped.imageSmoothingQuality = value;
  }

  arc(
    x: number,
    y: number,
    radius: number,
    startAngle: number,
    endAngle: number,
    counterclockwise?: boolean | undefined,
  ): void {
    this.wrapped.arc(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(radius),
      startAngle,
      endAngle,
      counterclockwise,
    );
  }

  arcTo(x1: number, y1: number, x2: number, y2: number, radius: number): void {
    this.wrapped.arcTo(
      this.scale_.x.pos(x1),
      this.scale_.y.pos(y1),
      this.scale_.x.pos(x2),
      this.scale_.y.pos(y2),
      this.scale_.x.dim(radius),
    );
  }

  bezierCurveTo(
    cp1x: number,
    cp1y: number,
    cp2x: number,
    cp2y: number,
    x: number,
    y: number,
  ): void {
    this.wrapped.bezierCurveTo(
      this.scale_.x.pos(cp1x),
      this.scale_.y.pos(cp1y),
      this.scale_.x.pos(cp2x),
      this.scale_.y.pos(cp2y),
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
    );
  }

  closePath(): void {
    this.wrapped.closePath();
  }

  ellipse(
    x: number,
    y: number,
    radiusX: number,
    radiusY: number,
    rotation: number,
    startAngle: number,
    endAngle: number,
    counterclockwise?: boolean | undefined,
  ): void {
    this.wrapped.ellipse(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(radiusX),
      this.scale_.y.dim(radiusY),
      rotation,
      startAngle,
      endAngle,
      counterclockwise,
    );
  }

  lineTo(x: number, y: number): void {
    this.wrapped.lineTo(this.scale_.x.pos(x), this.scale_.y.pos(y));
  }

  moveTo(x: number, y: number): void {
    this.wrapped.moveTo(this.scale_.x.pos(x), this.scale_.y.pos(y));
  }

  quadraticCurveTo(cpx: number, cpy: number, x: number, y: number): void {
    this.wrapped.quadraticCurveTo(
      this.scale_.x.pos(cpx),
      this.scale_.y.pos(cpy),
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
    );
  }

  rect(x: number, y: number, w: number, h: number): void {
    this.wrapped.rect(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(w),
      this.scale_.y.dim(h),
    );
  }

  roundRect(x: number, y: number, w: number, h: number, radii?: Radii): void {
    this.wrapped.roundRect(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(w),
      this.scale_.y.dim(h),
      scaleRadii(this.scale_, radii),
    );
  }

  get lineCap(): CanvasLineCap {
    return this.cachedLineCap ?? this.wrapped.lineCap;
  }

  set lineCap(value: CanvasLineCap) {
    if (value === this.cachedLineCap) return;
    this.cachedLineCap = value;
    this.wrapped.lineCap = value;
  }

  get lineDashOffset(): number {
    return this.wrapped.lineDashOffset;
  }

  set lineDashOffset(value: number) {
    this.wrapped.lineDashOffset = this.scale_.x.dim(value);
  }

  get lineJoin(): CanvasLineJoin {
    return this.cachedLineJoin ?? this.wrapped.lineJoin;
  }

  set lineJoin(value: CanvasLineJoin) {
    if (value === this.cachedLineJoin) return;
    this.cachedLineJoin = value;
    this.wrapped.lineJoin = value;
  }

  /** @returns the width in CSS pixels of a single device pixel. */
  get hairlineWidth(): number {
    return 1 / this.dpr;
  }

  get lineWidth(): number {
    return this.cachedLineWidth ?? this.wrapped.lineWidth;
  }

  set lineWidth(value: number) {
    const scaled = this.scale_.x.dim(value);
    if (scaled === this.cachedLineWidth) return;
    this.cachedLineWidth = scaled;
    this.wrapped.lineWidth = scaled;
  }

  getLineDash(): number[] {
    return this.wrapped.getLineDash();
  }

  setLineDash(segments: number[] | Iterable<number>): void {
    const scaled = Array.from(segments).map((v) => this.scale_.x.dim(v));
    this.wrapped.setLineDash(scaled);
  }

  clearRect(x: number, y: number, w: number, h: number): void {
    this.wrapped.clearRect(x, y, w, h);
  }

  fillRect(x: number, y: number, w: number, h: number): void {
    this.wrapped.fillRect(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(w),
      this.scale_.y.dim(h),
    );
  }

  strokeRect(x: number, y: number, w: number, h: number): void {
    this.wrapped.strokeRect(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(w),
      this.scale_.y.dim(h),
    );
  }

  get shadowBlur(): number {
    return this.wrapped.shadowBlur;
  }

  set shadowBlur(value: number) {
    this.wrapped.shadowBlur = value;
  }

  get shadowColor(): string {
    return this.wrapped.shadowColor;
  }

  set shadowColor(value: string) {
    this.wrapped.shadowColor = value;
  }

  get shadowOffsetX(): number {
    return this.wrapped.shadowOffsetX;
  }

  set shadowOffsetX(value: number) {
    this.wrapped.shadowOffsetX = value;
  }

  get shadowOffsetY(): number {
    return this.wrapped.shadowOffsetY;
  }

  restore(): void {
    // The restored state is unknown, so clear every cache.
    this.cachedFillStyle = null;
    this.cachedStrokeStyle = null;
    this.cachedLineWidth = null;
    this.cachedGlobalAlpha = null;
    this.cachedTextAlign = null;
    this.cachedTextBaseline = null;
    this.cachedLineCap = null;
    this.cachedLineJoin = null;
    this.cachedMiterLimit = null;
    this.cachedFont = null;
    this.wrapped.restore();
  }

  save(): void {
    this.wrapped.save();
  }

  fillText(
    text: string,
    x: number,
    y: number,
    maxWidth?: number | undefined,
    options: FillTextOptions = {},
  ): void {
    const { fade } = options;
    if (options.useAtlas === true && fade != null)
      throw new Error("A text atlas cannot fade text");
    const [useAtlas, fillStyle] = this.checkAtlasFillStyle(options.useAtlas);
    if (useAtlas) {
      const atlas = this.atlas(fillStyle);
      atlas.fillText(this, text, x, y);
      this.countText?.();
      return;
    }
    this.drawText("fill", text, xy.construct(x, y), maxWidth, xy.ONE, fade);
  }

  // Scaling a position does not scale glyphs, so each context passes its position and
  // magnification down, and the bottom one applies the magnification as a transform.
  // maxWidth and the fade are in glyph units, so the transform scales them too.
  private drawText(
    mode: "fill" | "stroke",
    text: string,
    position: xy.XY,
    maxWidth: number | undefined,
    magnification: xy.XY,
    fade?: TextFade,
  ): void {
    const pos = this.scale_.pos(position);
    const mag = this.scale_.dim(magnification);
    if (this.wrapped instanceof SugaredOffscreenCanvasRenderingContext2D) {
      this.wrapped.drawText(mode, text, pos, maxWidth, mag, fade);
      return;
    }
    this.countText?.();
    const { wrapped: w } = this;
    const draw = (x: number, y: number): void => {
      if (mode === "fill") w.fillText(text, x, y, maxWidth);
      else w.strokeText(text, x, y, maxWidth);
    };
    const magnified = !xy.equals(mag, xy.ONE);
    if (!magnified && fade == null) {
      draw(pos.x, pos.y);
      return;
    }
    w.save();
    w.translate(pos.x, pos.y);
    if (magnified) {
      // An inverted scale flips positions, but text never draws mirrored.
      const glyphScale = xy.construct(Math.abs(mag.x), Math.abs(mag.y));
      w.scale(glyphScale.x, glyphScale.y);
      if (mode === "stroke") {
        // The stroke settings hold the x scale already, so undo it under the transform.
        w.lineWidth /= glyphScale.x;
        w.setLineDash(w.getLineDash().map((segment) => segment / glyphScale.x));
        w.lineDashOffset /= glyphScale.x;
      }
    }
    if (fade != null) w.fillStyle = fadeGradient(w, fade);
    draw(0, 0);
    w.restore();
  }

  measureText(text: string): TextMetrics {
    return this.wrapped.measureText(text);
  }

  textDimensions(label: string, options: FillTextOptions = {}): dimensions.Dimensions {
    const [useAtlas, fillStyle] = this.checkAtlasFillStyle(options.useAtlas);
    if (useAtlas) {
      const atlas = this.atlas(fillStyle);
      return atlas.measureText(label);
    }
    return text.dimensionsFromMetrics(this.measureText(label));
  }

  strokeText(text: string, x: number, y: number, maxWidth?: number | undefined): void {
    this.drawText("stroke", text, xy.construct(x, y), maxWidth, xy.ONE);
  }

  get direction(): CanvasDirection {
    return this.wrapped.direction;
  }

  set direction(value: CanvasDirection) {
    this.wrapped.direction = value;
  }

  get font(): string {
    if (this.cachedFont != null) return this.cachedFont;
    return this.wrapped.font;
  }

  set font(value: string) {
    if (value === this.cachedFont) return;
    this.cachedFont = value;
    this.wrapped.font = this.cachedFont;
  }

  get fontKerning(): CanvasFontKerning {
    return this.wrapped.fontKerning;
  }

  set fontKerning(value: CanvasFontKerning) {
    this.wrapped.fontKerning = value;
  }

  get textAlign(): CanvasTextAlign {
    return this.cachedTextAlign ?? this.wrapped.textAlign;
  }

  set textAlign(value: CanvasTextAlign) {
    if (value === this.cachedTextAlign) return;
    this.cachedTextAlign = value;
    this.wrapped.textAlign = value;
  }

  get textBaseline(): CanvasTextBaseline {
    return this.cachedTextBaseline ?? this.wrapped.textBaseline;
  }

  set textBaseline(value: CanvasTextBaseline) {
    if (value === this.cachedTextBaseline) return;
    this.cachedTextBaseline = value;
    this.wrapped.textBaseline = value;
  }

  getTransform(): DOMMatrix {
    return this.wrapped.getTransform();
  }

  resetTransform(): void {
    this.wrapped.resetTransform();
  }

  rotate(angle: number): void {
    this.wrapped.rotate(angle);
  }

  scale(x: number, y: number): void {
    this.wrapped.scale(x, y);
    this.dpr = x;
  }

  scissor(
    region: box.Box,
    overScan: xy.XY = xy.ZERO,
    radius?: border.CrudeRadius,
  ): destructor.Destructor {
    const p = new ScaledPath2D(this.scale_);
    region = applyOverScan(region, overScan);
    const args = [
      ...xy.couple(box.topLeft(region)),
      ...dimensions.couple(box.dims(region)),
    ] as const;
    if (radius == null) p.rect(...args);
    else p.roundRect(...args, domRadii(radius));
    this.save();
    this.clip(p.getPath());
    return () => this.restore();
  }

  setTransform(a: number, b: number, c: number, d: number, e: number, f: number): void;
  setTransform(transform?: DOMMatrix2DInit | undefined): void;
  setTransform(
    a?: unknown,
    b?: unknown,
    c?: unknown,
    d?: unknown,
    e?: unknown,
    f?: unknown,
  ): void {
    // @ts-expect-error - canvas forwarding
    this.wrapped.setTransform(a, b, c, d, e, f);
  }

  transform(a: number, b: number, c: number, d: number, e: number, f: number): void {
    this.wrapped.transform(a, b, c, d, e, f);
  }

  translate(x: number, y: number): void {
    this.wrapped.translate(x, y);
  }
}

class ScaledPath2D {
  readonly scale_: scale.XY;
  readonly path: Path2D;

  constructor(scale_: scale.XY = scale.XY.IDENTITY, path?: Path2D | string) {
    this.scale_ = scale_;
    if (path instanceof Path2D || typeof path === "string")
      this.path = new Path2D(path);
    else this.path = new Path2D();
  }

  addPath(path: Path2D, transform?: DOMMatrix2DInit): void {
    this.path.addPath(path, transform);
  }

  arc(
    x: number,
    y: number,
    radius: number,
    startAngle: number,
    endAngle: number,
    counterclockwise?: boolean,
  ): void {
    this.path.arc(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(radius),
      startAngle,
      endAngle,
      counterclockwise,
    );
  }

  arcTo(x1: number, y1: number, x2: number, y2: number, radius: number): void {
    this.path.arcTo(
      this.scale_.x.pos(x1),
      this.scale_.y.pos(y1),
      this.scale_.x.pos(x2),
      this.scale_.y.pos(y2),
      this.scale_.x.dim(radius),
    );
  }

  bezierCurveTo(
    cp1x: number,
    cp1y: number,
    cp2x: number,
    cp2y: number,
    x: number,
    y: number,
  ): void {
    this.path.bezierCurveTo(
      this.scale_.x.pos(cp1x),
      this.scale_.y.pos(cp1y),
      this.scale_.x.pos(cp2x),
      this.scale_.y.pos(cp2y),
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
    );
  }

  closePath(): void {
    this.path.closePath();
  }

  ellipse(
    x: number,
    y: number,
    radiusX: number,
    radiusY: number,
    rotation: number,
    startAngle: number,
    endAngle: number,
    counterclockwise?: boolean,
  ): void {
    this.path.ellipse(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(radiusX),
      this.scale_.y.dim(radiusY),
      rotation,
      startAngle,
      endAngle,
      counterclockwise,
    );
  }

  lineTo(x: number, y: number): void {
    this.path.lineTo(this.scale_.x.pos(x), this.scale_.y.pos(y));
  }

  moveTo(x: number, y: number): void {
    this.path.moveTo(this.scale_.x.pos(x), this.scale_.y.pos(y));
  }

  quadraticCurveTo(cpx: number, cpy: number, x: number, y: number): void {
    this.path.quadraticCurveTo(
      this.scale_.x.pos(cpx),
      this.scale_.y.pos(cpy),
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
    );
  }

  rect(x: number, y: number, w: number, h: number): void {
    this.path.rect(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(w),
      this.scale_.y.dim(h),
    );
  }

  roundRect(x: number, y: number, w: number, h: number, radii?: Radii): void {
    this.path.roundRect(
      this.scale_.x.pos(x),
      this.scale_.y.pos(y),
      this.scale_.x.dim(w),
      this.scale_.y.dim(h),
      scaleRadii(this.scale_, radii),
    );
  }

  getPath(): Path2D {
    return this.path;
  }
}
