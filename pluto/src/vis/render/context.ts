// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { theme } from "@synnaxlabs/lyra/theme";
import { box, type destructor, dimensions, scale, xy } from "@synnaxlabs/x";

import { aether } from "@/aether/aether";
import { CSS } from "@/css";
import { status } from "@/status/aether";
import { text } from "@/text/aether";
import { theming } from "@/theming/aether";
import { draw2d } from "@/vis/draw2d";
import { Loop } from "@/vis/render/loop";
import { Stats } from "@/vis/render/stats";

export type Canvas2DVariant = "overlay2d" | "upper2d" | "lower2d";
export type CanvasGLVariant = "gl";
export type CanvasVariant = Canvas2DVariant | CanvasGLVariant;

/** A frame of bitmaps, holding only the canvases that changed since the last frame. */
export type Frame = Partial<Record<CanvasVariant, ImageBitmap>>;

const CANVAS_2D_VARIANTS: Canvas2DVariant[] = ["lower2d", "upper2d", "overlay2d"];

const createMeasureContext = (): OffscreenCanvasRenderingContext2D => {
  const ctx = new OffscreenCanvas(1, 1).getContext("2d");
  if (ctx == null) throw new Error("Could not get 2D context");
  return ctx;
};

interface Frames {
  port: MessagePort;
  /** A transfer also clears a 2D canvas, so frames copy each one here to transfer. */
  copy: OffscreenCanvasRenderingContext2D;
  /** The canvases that changed since the last frame. */
  dirty: Set<CanvasVariant>;
  /** True from a post until the page acknowledges it, so frames never queue. */
  inFlight: boolean;
}

export interface ContextProps {
  lower2dCanvas: OffscreenCanvas;
  upper2dCanvas: OffscreenCanvas;
  overlay2dCanvas: OffscreenCanvas;
  /**
   * When set, the context posts each frame to it as a {@link Frame} instead of drawing
   * on canvases shown on the page.
   */
  framePort?: MessagePort;
}

/**
 * A rendering context that draws on three 2D canvases, one above the other. Implements
 * several utility methods for correctly scaling the canvases, restricting drawing to a
 * region, and erasing portions of them. A {@link GLContext} also draws on a WebGL
 * canvas between the lower two.
 */
export class Context {
  /** The canvas of the overlay 2D context. */
  readonly overlay2dCanvas: OffscreenCanvas;
  /** The canvas of the upper 2D context. */
  readonly upper2dCanvas: OffscreenCanvas;
  /** The canvas of the lower 2D context. */
  readonly lower2dCanvas: OffscreenCanvas;
  /** Draws on the lower 2D canvas. */
  readonly lower2d: draw2d.Canvas;
  /** Draws on the upper 2D canvas. */
  readonly upper2d: draw2d.Canvas;
  /**
   * Draws on the overlay 2D canvas, which is above the parts of a view that the page
   * draws, such as the legend of a plot.
   */
  readonly overlay2d: draw2d.Canvas;
  /** Measures text, and holds the glyph atlases that the 2D canvases draw with. */
  readonly text = new text.Service(createMeasureContext);
  /** The region the canvas occupies in pixel space */
  region: box.Box = box.ZERO;
  /** The device pixel ratio of the canvas */
  dpr = 1;
  /** Runs render requests on each animation frame. */
  readonly loop: Loop;
  /** Records what each frame draws while on. See {@link enableStats}. */
  readonly stats = new Stats();
  private static readonly CONTEXT_KEY = aether.createContextKey<Context>(
    CSS.B("render-context"),
  );
  private readonly restore2DHandlers = new Set<() => void>();
  private theme?: theme.Theme;
  private frames?: Frames;

  constructor(
    ctx: aether.Context,
    { lower2dCanvas, upper2dCanvas, overlay2dCanvas, framePort }: ContextProps,
  ) {
    this.upper2dCanvas = upper2dCanvas;
    this.lower2dCanvas = lower2dCanvas;
    this.overlay2dCanvas = overlay2dCanvas;

    const countText = (): void => this.stats.addText();
    const lowerCtx = this.lower2dCanvas.getContext("2d");
    if (lowerCtx == null) throw new Error("Could not get 2D context");
    this.lower2d = new draw2d.Canvas(lowerCtx, this.text, countText);
    const upperCtx = this.upper2dCanvas.getContext("2d");
    if (upperCtx == null) throw new Error("Could not get 2D context");
    this.upper2d = new draw2d.Canvas(upperCtx, this.text, countText);
    const overlayCtx = this.overlay2dCanvas.getContext("2d");
    if (overlayCtx == null) throw new Error("Could not get 2D context");
    this.overlay2d = new draw2d.Canvas(overlayCtx, this.text, countText);

    if (framePort != null) {
      const copy = new OffscreenCanvas(0, 0).getContext("2d");
      if (copy == null) throw new Error("Could not get 2D context");
      const frames: Frames = {
        port: framePort,
        copy,
        dirty: new Set(),
        inFlight: false,
      };
      framePort.onmessage = () => {
        frames.inFlight = false;
        if (frames.dirty.size > 0) this.loop.wake();
      };
      this.frames = frames;
    }

    this.loop = new Loop({
      afterRender: () => this.afterRender(),
      present: framePort == null ? undefined : (drawn) => this.present(drawn),
      stats: this.stats,
      handleError: status.useErrorHandler(ctx),
      clear: (region, canvases) => this.clearRegion(region, canvases),
      clip: (boxes, canvases) => this.clip(boxes, canvases),
    });
  }

  static useOptional(ctx: aether.Context): Context | null {
    return ctx.getOptional(Context.CONTEXT_KEY);
  }

  static use(ctx: aether.Context): Context {
    return ctx.get(Context.CONTEXT_KEY);
  }

  /** Sets the context on ctx, for the components below it. */
  update(ctx: aether.Context): void {
    // A new theme can bring fonts that loaded after the atlases drew their glyphs.
    const next = theming.use(ctx);
    if (next !== this.theme) this.text.clear();
    this.theme = next;
    ctx.set(Context.CONTEXT_KEY, this);
  }

  /**
   * Calls f each time a restore rebuilds the 2D canvases, which clears them.
   * @returns a function that stops the calls.
   */
  on2DRestore(f: () => void): destructor.Destructor {
    this.restore2DHandlers.add(f);
    return () => {
      this.restore2DHandlers.delete(f);
    };
  }

  /** Turns render stats on or off. */
  enableStats(enabled: boolean): void {
    this.stats.enabled = enabled;
  }

  /**
   * Rebuilds the 2D canvases after a loss of the GPU. WebKit fires no event for them
   * when its GPU process dies. Their pixels and draw state are gone while getTransform
   * still reports the old values. Only a new bitmap repairs them, and WebKit keeps the
   * bitmap unless the size really changes.
   */
  restore2D(): void {
    this.text.clear();
    this.upper2dCanvas.width = 0;
    this.lower2dCanvas.width = 0;
    this.overlay2dCanvas.width = 0;
    if (this.frames != null) this.frames.copy.canvas.width = 0;
    this.reset2D();
    this.markDirty(CANVAS_2D_VARIANTS);
    this.restore2DHandlers.forEach((f) => f());
  }

  private reset2D(): void {
    this.resizeCanvas(this.upper2dCanvas);
    this.resizeCanvas(this.lower2dCanvas);
    this.resizeCanvas(this.overlay2dCanvas);
    // A size change clears a canvas's state, but not the state its wrapper caches.
    this.lower2d.reset(this.dpr);
    this.upper2d.reset(this.dpr);
    this.overlay2d.reset(this.dpr);
  }

  /**
   * Resizes the canvases to the given region and device pixel ratio, so that drawing
   * and viewports scale with them.
   */
  resize(region: box.Box, dpr: number): void {
    if (box.equals(this.region, region) && this.dpr === dpr) return;
    this.region = region;
    this.dpr = dpr;
    this.resizeCanvases();
  }

  /** Sizes each canvas to the region, which clears it. */
  protected resizeCanvases(): void {
    this.reset2D();
    this.markDirty(CANVAS_2D_VARIANTS);
  }

  protected resizeCanvas(canvas: OffscreenCanvas): void {
    canvas.width = box.width(this.region) * this.dpr;
    canvas.height = box.height(this.region) * this.dpr;
  }

  /** Marks canvases as changed, so the next frame posts them. */
  protected markDirty(canvases: CanvasVariant[]): void {
    const { frames } = this;
    if (frames == null) return;
    canvases.forEach((c) => frames.dirty.add(c));
    this.loop.wake();
  }

  /** Runs after each frame that drew. */
  protected afterRender(): void {}

  /** Posts a bitmap of each changed canvas. The page keeps showing the others. */
  private present(drawn: Set<CanvasVariant>): void {
    const { frames, upper2dCanvas } = this;
    if (frames == null) return;
    const { dirty } = frames;
    drawn.forEach((c) => dirty.add(c));
    const { width, height } = upper2dCanvas;
    if (frames.inFlight || dirty.size === 0 || width === 0 || height === 0) return;
    const frame: Frame = {};
    dirty.forEach((c) => {
      const bitmap = this.toBitmap(c);
      if (bitmap == null) return;
      frame[c] = bitmap;
      dirty.delete(c);
    });
    const bitmaps = Object.values(frame);
    if (bitmaps.length === 0) return;
    frames.inFlight = true;
    frames.port.postMessage(frame, bitmaps);
  }

  /** @returns the pixels of a canvas, or null when it has none to post yet. */
  protected toBitmap(variant: CanvasVariant): ImageBitmap | null {
    if (this.frames == null || variant === "gl") return null;
    const { copy } = this.frames;
    const canvas = this[`${variant}Canvas`];
    const { width, height } = canvas;
    if (copy.canvas.width !== width || copy.canvas.height !== height) {
      copy.canvas.width = width;
      copy.canvas.height = height;
    }
    copy.globalCompositeOperation = "copy";
    copy.drawImage(canvas, 0, 0);
    return copy.canvas.transferToImageBitmap();
  }

  /** Closes the frame port, after which the context posts no more frames. */
  close(): void {
    this.frames?.port.close();
    this.frames = undefined;
  }

  /** @returns the aspect ratio of the canvas. */
  get aspect(): number {
    return box.aspect(this.region);
  }

  /**
   * Takes the given box in PIXEL space and produces a transform
   * in CLIP space representing the sub-region represented by the box
   * in the canvas.
   */
  scaleRegion(b: box.Box): scale.XY {
    return new scale.XY(
      scale.Transform.scale<number>(0, 1)
        .scale(box.width(b))
        .translate(box.left(b))
        .reBound(box.width(this.region))
        .scale(-1, 1),
      scale.Transform.scale<number>(0, 1)
        .scale(box.height(b))
        // Invert the scale since we read pixels from the top.
        .invert()
        .translate(box.top(b))
        .reBound(box.height(this.region))
        .scale(-1, 1)
        // Invert the scale since we read clip space from the bottom.
        .invert(),
    );
  }

  scissor(
    region: box.Box,
    overScan: xy.XY = xy.ZERO,
    canvases: CanvasVariant[],
  ): destructor.Destructor {
    const destructor: destructor.Destructor[] = [];
    for (const c of CANVAS_2D_VARIANTS)
      if (canvases.includes(c)) destructor.push(this[c].scissor(region, overScan));
    return () => destructor.forEach((d) => d());
  }

  /** Draws on each of canvases only inside boxes until the returned destructor runs. */
  clip(boxes: readonly box.Box[], canvases: CanvasVariant[]): destructor.Destructor {
    const destructor: destructor.Destructor[] = [];
    for (const c of CANVAS_2D_VARIANTS)
      if (canvases.includes(c)) destructor.push(this[c].clip(boxes));
    return () => destructor.forEach((d) => d());
  }

  protected clearRegion(region: box.Box, canvases: CanvasVariant[]): void {
    for (const c of CANVAS_2D_VARIANTS)
      if (canvases.includes(c)) this.clearCanvas(this[c], region);
    this.markDirty(canvases);
  }

  private clearCanvas(c: draw2d.Canvas, region: box.Box): void {
    c.clearRect(
      ...xy.couple(box.topLeft(region)),
      ...dimensions.couple(box.dims(region)),
    );
  }
}
