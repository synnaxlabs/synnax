// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { UnexpectedError } from "@synnaxlabs/client";
import { box, runtime } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { Pointer, PointerContext } from "@/vis/canvas/aether/pointer";
import { line } from "@/vis/line/aether";
import { render } from "@/vis/render";

export const canvasStateZ = z.object({
  dpr: z.number(),
  region: box.box,
  bootstrap: z.boolean().default(false),
  bootstrapped: z.boolean().default(false),
  gpuMissing: z.boolean().default(false),
  // Node.js cannot identify OffscreenCanvas, and a polyfill causes more problems.
  glCanvas: z.any().optional(),
  upper2dCanvas: z.any().optional(),
  lower2dCanvas: z.any().optional(),
  // Set in place of the canvases for the bitmap handoff, which posts frames to it.
  framePort: z.custom<MessagePort>().optional(),
  os: runtime.osZ,
});

const createCanvases = () => ({
  glCanvas: new OffscreenCanvas(0, 0),
  lower2dCanvas: new OffscreenCanvas(0, 0),
  upper2dCanvas: new OffscreenCanvas(0, 0),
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
  private pointer: PointerContext | null = null;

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
    if (this.pointer == null) this.pointer = PointerContext.create(ctx);
    if (!this.state.bootstrapped) {
      if (!this.state.bootstrap) return;
      const { os, framePort } = this.state;
      const { glCanvas, lower2dCanvas, upper2dCanvas } =
        framePort == null ? this.state : createCanvases();
      if (glCanvas == null || lower2dCanvas == null || upper2dCanvas == null)
        throw new UnexpectedError(
          "[vis.worker.Canvas] - expected render context bootstrap to include all canvases",
        );
      this.renderCtx = render.Context.create(
        ctx,
        glCanvas as OffscreenCanvas,
        lower2dCanvas as OffscreenCanvas,
        upper2dCanvas as OffscreenCanvas,
        os,
        framePort,
      );
      if (this.renderCtx != null) line.Context.create(ctx, this.renderCtx);
      // Without a render context, no frame will ever use the port.
      else framePort?.close();
      this.setState((p) => ({
        ...p,
        bootstrapped: true,
        gpuMissing: this.renderCtx == null,
      }));
    }
    this.renderCtx?.update(ctx);
    this.renderCtx?.resize(this.state.region, this.state.dpr);
  }

  override afterDelete(): void {
    this.renderCtx?.close();
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [Canvas.TYPE]: Canvas,
  [Pointer.TYPE]: Pointer,
};
