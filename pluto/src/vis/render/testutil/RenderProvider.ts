// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, scale } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { CSS } from "@/css";
import { canvas } from "@/vis/canvas/aether";
import { render } from "@/vis/render";

/** Mirrors the private context key set by `render.Context`. Kept in sync with that
 * module's `CSS.B("render-context")` so the recorder lands under the key
 * `render.Context.use` reads. */
const RENDER_CONTEXT_KEY = CSS.B("render-context");

export const renderProviderStateZ = z.object({ context: z.any() });

const CANVASES: render.CanvasVariant[] = ["lower2d", "gl", "upper2d"];

interface LayoutContext extends render.LayoutContext {
  viewportScale: scale.XY;
}

const descendants = (c: aether.Component): aether.Component[] =>
  c instanceof aether.Composite
    ? c.children.flatMap((child) => [child, ...descendants(child)])
    : [];

/** Thin Composite that injects a `render.Context`-shaped value into the parent context
 * under the key consumed by `render.Context.use`, and a pointer as the canvas does.
 * Lets a test recorder (or any duck-typed render context) flow into the Aether tree
 * without a real `Canvas` component, which depends on WebGL and OffscreenCanvas APIs
 * jsdom does not provide.
 *
 * It also stands in for a view, so a spec can mount an element alone: after each
 * request it draws every element below it at identity. That includes the elements of a
 * view below it, so mount lone elements or a view, not both. */
export class RenderProvider extends aether.Composite<
  typeof renderProviderStateZ,
  { pointer?: canvas.PointerContext; drawPending?: boolean }
> {
  static readonly TYPE = "render.test.RenderProvider";
  static readonly stateZ = renderProviderStateZ;
  override schema = RenderProvider.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    ctx.set(RENDER_CONTEXT_KEY, this.state.context);
    render.control(ctx, () => this.requestDraw());
    // One pointer for the provider's life, as children subscribe to it.
    this.internal.pointer ??= canvas.PointerContext.create(ctx);
  }

  // Draws once after the current task, as the render loop does. A new element asks
  // before its parent holds it, so a draw at once would miss it.
  private requestDraw(): void {
    if (this.internal.drawPending === true) return;
    this.internal.drawPending = true;
    queueMicrotask(() => {
      this.internal.drawPending = false;
      if (!this.deleted) this.drawElements();
    });
  }

  private drawElements(): void {
    const elements = descendants(this).filter((c) =>
      render.isElement<LayoutContext, aether.Component>(c),
    );
    const passes = [...new Set(elements.flatMap((el) => el.passes))];
    const { context } = this.state;
    const ctx: LayoutContext = {
      region: box.construct(context.region),
      canvases: CANVASES,
      pointer: null,
      viewportScale: scale.XY.IDENTITY,
    };
    const errors: unknown[] = [];
    const entries: render.Entry[] = [];
    elements.forEach((el) => {
      try {
        entries.push(render.entry(el, el.layout(ctx)));
      } catch (e) {
        errors.push(e);
      }
    });
    errors.push(...render.drawPasses(passes, entries, CANVASES, context));
    entries.forEach((en) => {
      try {
        en.afterDraw();
      } catch (e) {
        errors.push(e);
      }
    });
    if (errors.length === 0) return;
    const [err] = errors;
    throw err instanceof Error ? err : new Error(String(err), { cause: err });
  }

  /** The pointer the provider publishes to its children. */
  get pointer(): canvas.PointerContext {
    if (this.internal.pointer == null)
      throw new Error("RenderProvider read its pointer before its first update");
    return this.internal.pointer;
  }
}
