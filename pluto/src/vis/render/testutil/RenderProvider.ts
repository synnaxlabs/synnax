// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { aether } from "@/aether/aether";
import { CSS } from "@/css";
import { canvas } from "@/vis/canvas/aether";

/** Mirrors the private context key set by `render.Context`. Kept in sync with that
 * module's `CSS.B("render-context")` so the recorder lands under the key
 * `render.Context.use` reads. */
const RENDER_CONTEXT_KEY = CSS.B("render-context");

export const renderProviderStateZ = z.object({ context: z.any() });

/** Thin Composite that injects a `render.Context`-shaped value into the parent context
 * under the key consumed by `render.Context.use`, and a pointer as the canvas does.
 * Lets a test recorder (or any duck-typed render context) flow into the Aether tree
 * without a real `Canvas` component, which depends on WebGL and OffscreenCanvas APIs
 * jsdom does not provide. */
export class RenderProvider extends aether.Composite<
  typeof renderProviderStateZ,
  { pointer?: canvas.PointerContext }
> {
  static readonly TYPE = "render.test.RenderProvider";
  static readonly stateZ = renderProviderStateZ;
  override schema = RenderProvider.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    ctx.set(RENDER_CONTEXT_KEY, this.state.context);
    // One pointer for the provider's life, as children subscribe to it.
    this.internal.pointer ??= canvas.PointerContext.create(ctx);
  }

  /** The pointer the provider publishes to its children. */
  get pointer(): canvas.PointerContext {
    if (this.internal.pointer == null)
      throw new Error("RenderProvider read its pointer before its first update");
    return this.internal.pointer;
  }
}
