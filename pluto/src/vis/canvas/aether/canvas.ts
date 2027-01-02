// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { UnexpectedError } from "@synnaxlabs/client";
import { box, type destructor, runtime } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { Pointer } from "@/vis/canvas/aether/pointer";
import { line } from "@/vis/line/aether";
import { render } from "@/vis/render";

export const canvasStateZ = z.object({
  dpr: z.number(),
  region: box.box,
  bootstrap: z.boolean().default(false),
  bootstrapped: z.boolean().default(false),
  gpuMissing: z.boolean().default(false),
  // False for a canvas that has only the 2D canvases, and never asks for WebGL.
  webgl: z.boolean().default(true),
  // Node.js cannot identify OffscreenCanvas, and a polyfill causes more problems.
  glCanvas: z.any().optional(),
  upper2dCanvas: z.any().optional(),
  lower2dCanvas: z.any().optional(),
  overlay2dCanvas: z.any().optional(),
  // Set in place of the canvases for the bitmap handoff, which posts frames to it.
  framePort: z.custom<MessagePort>().optional(),
  os: runtime.osZ,
});

interface Canvases {
  glCanvas?: OffscreenCanvas;
  lower2dCanvas?: OffscreenCanvas;
  upper2dCanvas?: OffscreenCanvas;
  overlay2dCanvas?: OffscreenCanvas;
}

const createCanvases = (webgl: boolean): Canvases => ({
  glCanvas: webgl ? new OffscreenCanvas(0, 0) : undefined,
  lower2dCanvas: new OffscreenCanvas(0, 0),
  upper2dCanvas: new OffscreenCanvas(0, 0),
  overlay2dCanvas: new OffscreenCanvas(0, 0),
});

export const canvasMethodsZ = {
  /**
   * Turns render stats on or off, and returns what they recorded. Stats stay off until
   * a call turns them on. Returns null before the canvas has a render context.
   */
  renderStats: z.function({
    input: z.tuple([
      z.object({
        enabled: z.boolean().optional(),
        /** Clears the stats after the read. */
        reset: z.boolean().optional(),
      }),
    ]),
    output: render.statsReportZ.nullable(),
  }),
  /** Draws each component on the canvas again. */
  wake: z.function({ input: z.tuple([]), output: z.void() }),
};

export class Canvas
  extends aether.Composite<
    typeof canvasStateZ,
    {},
    aether.Component,
    typeof canvasMethodsZ
  >
  implements aether.HandlersFromSchema<typeof canvasMethodsZ>
{
  static readonly TYPE = "Canvas";

  override schema = canvasStateZ;
  override methods = canvasMethodsZ;
  renderCtx: render.Context | null = null;
  private pointer: render.PointerContext | null = null;
  private stopListeningRestore?: destructor.Destructor;

  renderStats({
    enabled,
    reset,
  }: {
    enabled?: boolean;
    reset?: boolean;
  }): render.StatsReport | null {
    const { renderCtx } = this;
    if (renderCtx == null) return null;
    if (enabled != null) renderCtx.enableStats(enabled);
    return renderCtx.stats.read(reset);
  }

  wake(): void {
    // Publishing the render context again re-runs each component that reads it.
    this.runAfterUpdate();
    this.propagate();
  }

  override afterUpdate(ctx: aether.Context): void {
    // A store that attaches again builds the canvas with bootstrapped set, so the
    // pointer must not wait for the bootstrap.
    if (this.pointer == null) this.pointer = render.PointerContext.create(ctx);
    if (!this.state.bootstrapped) {
      if (!this.state.bootstrap) return;
      this.renderCtx = this.createRenderContext(ctx);
      // Without a render context, no frame will ever use the port.
      if (this.renderCtx == null) this.state.framePort?.close();
      this.setState((p) => ({
        ...p,
        bootstrapped: true,
        gpuMissing: this.renderCtx == null,
      }));
    }
    this.renderCtx?.update(ctx);
    this.renderCtx?.resize(this.state.region, this.state.dpr);
  }

  private createRenderContext(ctx: aether.Context): render.Context | null {
    const { os, framePort, webgl } = this.state;
    const canvases: Canvases = framePort == null ? this.state : createCanvases(webgl);
    const { glCanvas, lower2dCanvas, upper2dCanvas, overlay2dCanvas } = canvases;
    if (
      lower2dCanvas == null ||
      upper2dCanvas == null ||
      overlay2dCanvas == null ||
      (webgl && glCanvas == null)
    )
      throw new UnexpectedError(
        "[vis.worker.Canvas] - expected render context bootstrap to include all canvases",
      );
    const props = { lower2dCanvas, upper2dCanvas, overlay2dCanvas, framePort };
    if (!webgl || glCanvas == null) return this.create2DContext(ctx, props);
    const renderCtx = render.GLContext.create(ctx, { ...props, glCanvas, os });
    if (renderCtx != null) line.Context.create(ctx, renderCtx);
    return renderCtx;
  }

  // The browser reports the loss of the GPU only to a WebGL canvas, so a canvas with
  // none restores when the canvas around it does.
  private create2DContext(
    ctx: aether.Context,
    props: render.ContextProps,
  ): render.Context {
    const renderCtx = new render.Context(ctx, props);
    this.stopListeningRestore = render.Context.useOptional(ctx)?.on2DRestore(() =>
      renderCtx.restore2D(),
    );
    return renderCtx;
  }

  override afterDelete(): void {
    this.stopListeningRestore?.();
    this.renderCtx?.close();
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [Canvas.TYPE]: Canvas,
  [Pointer.TYPE]: Pointer,
};
