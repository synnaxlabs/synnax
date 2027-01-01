// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, color, type destructor, id, type runtime, xy } from "@synnaxlabs/x";

import type { aether } from "@/aether/aether";
import { status } from "@/status/aether";
import { draw2d } from "@/vis/draw2d";
import { Buffers, GLData } from "@/vis/render/buffers";
import { clear } from "@/vis/render/clear";
import { type CanvasVariant, Context, type ContextProps } from "@/vis/render/context";
import { createPrograms } from "@/vis/render/GLProgram";
import { GPUTimer } from "@/vis/render/gpu";
import { createCountedGL } from "@/vis/render/stats";

const MAX_MSAA_SAMPLES = 4;

const WEBGL_OPTS: WebGLContextAttributes = {
  preserveDrawingBuffer: true,
  powerPreference: "high-performance",
  stencil: false,
  depth: false,
};

// A transfer to a bitmap clears the drawing buffer, so the GL draws go to a back buffer
// that keeps its pixels and resolves the multisampling.
const BITMAP_WEBGL_OPTS: WebGLContextAttributes = {
  ...WEBGL_OPTS,
  preserveDrawingBuffer: false,
  antialias: false,
};

interface BackBuffer {
  framebuffer: WebGLFramebuffer;
  renderbuffer: WebGLRenderbuffer;
}

export interface GLContextProps extends ContextProps {
  glCanvas: OffscreenCanvas;
  os: runtime.OS;
}

const isGL = (ctx: Context): ctx is GLContext => "gl" in ctx;

/** A {@link Context} that also draws on a WebGL canvas between its 2D canvases. */
export class GLContext extends Context {
  /** The canvas of the WebGL context. */
  readonly glCanvas: OffscreenCanvas;
  /** The WebGL rendering context.  */
  readonly gl: WebGL2RenderingContext;
  /** The GL data of each series, shared by its buffer and the reduction of lines. */
  readonly glData = new GLData();
  /** Buffers series data on the GL context, and counts each buffer in the stats. */
  readonly buffers: Buffers;
  /** See the @link{clear.Program} for why this is necessary. */
  private clearProgram?: clear.Program;
  private readonly os: runtime.OS;
  private readonly addStatus: status.Adder;
  /** One key for the lost and restored statuses, so the restore replaces the loss. */
  private readonly statusKey = id.create();
  private _generation = 0;
  private readonly restoreHandlers = new Set<() => void>();
  /** Set when the context posts its frames, which draw here. */
  private backBuffer?: BackBuffer;
  // glScissors holds the box of each GL scissor in place, outermost first.
  private readonly glScissors: box.Box[] = [];

  /** @returns null when the canvas gives no WebGL2 context. */
  static create(ctx: aether.Context, props: GLContextProps): GLContext | null {
    const opts = props.framePort == null ? WEBGL_OPTS : BITMAP_WEBGL_OPTS;
    const gl = props.glCanvas.getContext("webgl2", opts);
    return gl == null ? null : new GLContext(ctx, gl, props);
  }

  private constructor(
    ctx: aether.Context,
    gl: WebGL2RenderingContext,
    { glCanvas, os, ...rest }: GLContextProps,
  ) {
    super(ctx, rest);
    this.glCanvas = glCanvas;
    this.os = os;
    this.addStatus = status.useAdder(ctx);
    const handleError = status.useErrorHandler(ctx);
    this.gl = gl;
    // The browser can give a context that is already lost, such as after the computer
    // wakes, and it sends the loss event later.
    this.loop.glLost = gl.isContextLost();
    this.buffers = new Buffers(
      createCountedGL(this.stats, gl),
      () => this._generation,
      this.glData,
    );
    this.configureGL();
    if (rest.framePort != null) this.backBuffer = this.createBackBuffer();
    this.glCanvas.addEventListener("webglcontextlost", (e) => this.lose(e));
    this.glCanvas.addEventListener("webglcontextrestored", () =>
      handleError(() => this.restore(), "Failed to restore WebGL context"),
    );
    if (this.os === "Windows")
      this.clearProgram = createPrograms(gl, () => new clear.Program(this));
  }

  /**
   * @returns the context of the nearest canvas.
   * @throws {Error} if that canvas has no WebGL, such as the canvas of a dialog.
   */
  static override use(ctx: aether.Context): GLContext {
    const render = Context.use(ctx);
    if (!isGL(render))
      throw new Error("Tried to draw with WebGL on a canvas that has only 2D canvases");
    return render;
  }

  /**
   * Increments each time the WebGL context is restored after a loss. A restore destroys
   * every GL object made in an earlier generation.
   */
  get generation(): number {
    return this._generation;
  }

  /**
   * Calls f each time the WebGL context is restored after a loss. The restore clears
   * every canvas and destroys every GL object made before it.
   * @returns a function that stops the calls.
   */
  onRestore(f: () => void): destructor.Destructor {
    this.restoreHandlers.add(f);
    return () => {
      this.restoreHandlers.delete(f);
    };
  }

  /**
   * Turns render stats on or off. While on, the context also times the GPU work of some
   * frames, when the GL context can.
   */
  override enableStats(enabled: boolean): void {
    if (this.stats.enabled === enabled) return;
    super.enableStats(enabled);
    this.resetGPUTimer();
  }

  private resetGPUTimer(): void {
    const { stats } = this;
    stats.gpu?.delete();
    stats.gpu = stats.enabled && !this.loop.glLost ? GPUTimer.create(this.gl) : null;
  }

  private configureGL(): void {
    const { gl } = this;
    gl.disable(gl.DEPTH_TEST);
    gl.disable(gl.STENCIL_TEST);
    gl.disable(gl.CULL_FACE);
    gl.disable(gl.DITHER);
  }

  private lose(event: Event): void {
    // The browser restores only a context whose loss event was canceled.
    event.preventDefault();
    this.loop.glLost = true;
    this.resetGPUTimer();
    this.addStatus({
      key: this.statusKey,
      variant: "error",
      message: "WebGL context lost",
      description: "Plots draw again once the browser restores the context.",
    });
  }

  // The 2D canvases restore first, so they come back even when the rest fails.
  private restore(): void {
    this.restore2D();
    createPrograms(this.gl, () => this.restoreGL());
    // The browser can lose the context again before the restore ends. It then sends
    // another loss event, and another restore.
    if (this.gl.isContextLost()) return;
    this.loop.glLost = false;
    this.resetGPUTimer();
    this.addStatus({
      key: this.statusKey,
      variant: "success",
      message: "WebGL context restored",
    });
  }

  private restoreGL(): void {
    this._generation++;
    this.configureGL();
    if (this.backBuffer != null) this.backBuffer = this.createBackBuffer();
    this.markDirty(["gl"]);
    if (this.os === "Windows") this.clearProgram = new clear.Program(this);
    for (const f of this.restoreHandlers) f();
  }

  protected override resizeCanvases(): void {
    const { gl, region, dpr } = this;
    this.resizeCanvas(this.glCanvas);
    super.resizeCanvases();
    gl.viewport(0, 0, box.width(region) * dpr, box.height(region) * dpr);
    if (this.backBuffer != null) this.sizeBackBuffer(this.backBuffer);
    this.markDirty(["gl"]);
  }

  private createBackBuffer(): BackBuffer {
    const { gl } = this;
    const backBuffer = {
      framebuffer: gl.createFramebuffer(),
      renderbuffer: gl.createRenderbuffer(),
    };
    gl.bindFramebuffer(gl.FRAMEBUFFER, backBuffer.framebuffer);
    this.sizeBackBuffer(backBuffer);
    gl.framebufferRenderbuffer(
      gl.FRAMEBUFFER,
      gl.COLOR_ATTACHMENT0,
      gl.RENDERBUFFER,
      backBuffer.renderbuffer,
    );
    return backBuffer;
  }

  /** Sizes the back buffer to the GL canvas, which clears it. */
  private sizeBackBuffer({ renderbuffer }: BackBuffer): void {
    const { gl, glCanvas } = this;
    gl.bindRenderbuffer(gl.RENDERBUFFER, renderbuffer);
    gl.renderbufferStorageMultisample(
      gl.RENDERBUFFER,
      Math.min(MAX_MSAA_SAMPLES, gl.getParameter(gl.MAX_SAMPLES)),
      gl.RGBA8,
      Math.max(glCanvas.width, 1),
      Math.max(glCanvas.height, 1),
    );
  }

  protected override afterRender(): void {
    this.gl.flush();
  }

  protected override toBitmap(variant: CanvasVariant): ImageBitmap | null {
    if (variant !== "gl") return super.toBitmap(variant);
    const { gl, glCanvas, backBuffer } = this;
    if (backBuffer == null || this.loop.glLost) return null;
    const { width, height } = glCanvas;
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, backBuffer.framebuffer);
    gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, null);
    gl.blitFramebuffer(
      0,
      0,
      width,
      height,
      0,
      0,
      width,
      height,
      gl.COLOR_BUFFER_BIT,
      gl.NEAREST,
    );
    gl.bindFramebuffer(gl.FRAMEBUFFER, backBuffer.framebuffer);
    return glCanvas.transferToImageBitmap();
  }

  override scissor(
    region: box.Box,
    overScan: xy.XY = xy.ZERO,
    canvases: CanvasVariant[],
  ): destructor.Destructor {
    const stop2D = super.scissor(region, overScan, canvases);
    if (!canvases.includes("gl")) return stop2D;
    const stopGL = this.scissorGL(region, overScan);
    return () => {
      stop2D();
      stopGL();
    };
  }

  /**
   * Draws on each of canvases only inside boxes until the returned destructor runs.
   * WebGL draws inside the box that bounds them.
   */
  override clip(
    boxes: readonly box.Box[],
    canvases: CanvasVariant[],
  ): destructor.Destructor {
    const stop2D = super.clip(boxes, canvases);
    if (!canvases.includes("gl")) return stop2D;
    const stopGL = this.scissorGL(box.bound(boxes));
    return () => {
      stop2D();
      stopGL();
    };
  }

  // A GL scissor inside another draws only where both boxes overlap. Its cleanup puts
  // back the box before it.
  private scissorGL(region: box.Box, overscan: xy.XY = xy.ZERO): destructor.Destructor {
    const outer = this.glScissors.at(-1);
    const b = draw2d.applyOverScan(region, overscan);
    const clipped = outer == null ? b : box.intersection(outer, b);
    this.glScissors.push(clipped);
    this.applyGLScissor(clipped);
    return () => {
      this.glScissors.pop();
      const prev = this.glScissors.at(-1);
      if (prev == null) this.gl.disable(this.gl.SCISSOR_TEST);
      else this.applyGLScissor(prev);
    };
  }

  // applyGLScissor rounds each edge to a device pixel, so two boxes that meet share an
  // edge. GL truncates each argument, which leaves a gap between them.
  private applyGLScissor(region: box.Box): void {
    this.gl.enable(this.gl.SCISSOR_TEST);
    const px = (v: number): number => Math.round(v * this.dpr);
    const height = box.height(this.region);
    const left = px(box.left(region));
    const bottom = px(height - box.bottom(region));
    this.gl.scissor(
      left,
      bottom,
      px(box.right(region)) - left,
      px(height - box.top(region)) - bottom,
    );
  }

  protected override clearRegion(region: box.Box, canvases: CanvasVariant[]): void {
    super.clearRegion(region, canvases);
    if (canvases.includes("gl")) this.clearGL(region);
  }

  private clearGL(region: box.Box): void {
    const { gl } = this;
    const removeScissor = this.scissorGL(region);
    gl.clearColor(...color.rgba1(color.TRANSPARENT));
    gl.clear(gl.COLOR_BUFFER_BIT);
    // See the documentation for the clear program for why this is necessary.
    if (this.os === "Windows") this.clearProgram?.exec();
    removeScissor();
  }
}
