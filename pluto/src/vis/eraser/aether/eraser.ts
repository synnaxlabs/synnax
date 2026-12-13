// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { render } from "@/vis/render";

export const eraserStateZ = z.object({
  region: box.box,
  enabled: z.boolean().default(false),
});

interface InternalState {
  renderCtx: render.Context | null;
}

const CANVASES: render.CanvasVariant[] = ["gl", "lower2d", "upper2d"];

const drawNothing = (): void => {};

/**
 * Erases its region from the canvases on lifecycle changes, while it is enabled. When
 * no canvas render context exists (a canvas-less mount), there is nothing to erase and
 * Eraser no-ops.
 */
export class Eraser extends aether.Leaf<typeof eraserStateZ, InternalState> {
  static readonly TYPE = "eraser";
  static readonly stateZ = eraserStateZ;
  override schema = eraserStateZ;

  override afterUpdate(ctx: aether.Context): void {
    if (this.deleted) return;
    this.internal.renderCtx = render.Context.useOptional(ctx);
    this.renderOnLifecycleChange();
  }

  override afterDelete(): void {
    this.internal.renderCtx?.loop.remove(this.renderKey);
  }

  private get renderKey(): string {
    return `${this.type}-${this.key}`;
  }

  // The loop clears the region of each request, so the request draws nothing.
  renderOnLifecycleChange(): void {
    const { renderCtx } = this.internal;
    if (renderCtx == null) return;
    if (!this.state.enabled) {
      renderCtx.loop.remove(this.renderKey);
      return;
    }
    renderCtx.loop.set({
      key: this.renderKey,
      render: drawNothing,
      priority: "high",
      canvases: CANVASES,
      region: this.state.region,
    });
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [Eraser.TYPE]: Eraser,
};
