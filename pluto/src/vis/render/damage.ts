// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";

import type { Canvas2DVariant, Context } from "@/vis/render/context";
import {
  drawPasses,
  type Element,
  type Entry,
  entry,
  type LayoutContext,
  type Pass,
} from "@/vis/render/element";

/** A layout that knows where its element draws. */
export interface BoxedLayout {
  /** Holds every pixel that the element draws, in canvas pixels. */
  readonly box: box.Box;
}

/** An element that a view draws by damage, and the key that the view marks it by. */
export type KeyedElement<
  C extends LayoutContext,
  L extends BoxedLayout | null,
> = Element<C, L, unknown> & { readonly key: string };

// More boxes than this merge into their bound, so the clear and the clip stay one short
// path.
const MAX_BOXES = 5;

// roundOut grows b by one pixel, for the anti-aliased edges of what an element draws,
// and rounds each edge out to a device pixel, so a clear covers whole pixels.
const roundOut = (b: box.Box, dpr: number): box.Box => {
  const out = (v: number, f: (v: number) => number): number => f(v * dpr) / dpr;
  return box.construct(
    { x: out(box.left(b) - 1, Math.floor), y: out(box.top(b) - 1, Math.floor) },
    { x: out(box.right(b) + 1, Math.ceil), y: out(box.bottom(b) + 1, Math.ceil) },
  );
};

const meets = (a: box.Box, b: box.Box): boolean =>
  !box.areaIsZero(box.intersection(a, b));

/**
 * Keeps the layout of each element of a view between frames, so a frame redraws only
 * the elements that changed and the elements under them. A view marks an element when
 * it asks to draw, gives {@link collect} to its render request as damage, and draws
 * with {@link draw}. An element that is not marked keeps its layout, so the view marks
 * every element when the context of its layouts changes.
 */
export class Damage<C extends LayoutContext, L extends BoxedLayout | null> {
  private readonly layouts = new Map<string, L>();
  private readonly marked = new Set<string>();
  // failed holds the keys whose layout threw since the last collect, so a draw in the
  // same frame does not lay them out and report them again.
  private readonly failed = new Set<string>();
  private all = true;
  private errors: unknown[] = [];

  /** Marks the element with key as changed, or every element when key is absent. */
  mark(key?: string): void {
    if (key == null) this.all = true;
    else this.marked.add(key);
  }

  /**
   * Lays out each marked element.
   * @returns the boxes that changed, in canvas pixels: the last box and the new box of
   * each marked element, and the last box of each element that is gone. Each grows by a
   * pixel and rounds out to a device pixel at dpr, and a box that repeats counts once.
   * More than five merge into their bound. When every element is marked, the region of
   * ctx.
   */
  collect(elements: readonly KeyedElement<C, L>[], ctx: C, dpr: number): box.Box[] {
    this.failed.clear();
    const changed: box.Box[] = [];
    const present = new Set(elements.map(({ key }) => key));
    this.layouts.forEach((layout, key) => {
      if (present.has(key)) return;
      if (layout != null) changed.push(layout.box);
      this.layouts.delete(key);
    });
    if (this.takeAll()) return [ctx.region];
    elements.forEach((el) => {
      if (!this.marked.has(el.key)) return;
      const last = this.layouts.get(el.key);
      if (last != null) changed.push(last.box);
      const next = this.layout(el, ctx);
      if (next != null) changed.push(next.box);
    });
    this.marked.clear();
    const rounded = changed.map((b) => roundOut(b, dpr));
    const distinct: box.Box[] = [];
    for (const b of rounded) {
      if (distinct.some((d) => box.equals(d, b))) continue;
      if (distinct.length === MAX_BOXES) return [box.bound(rounded)];
      distinct.push(b);
    }
    return distinct;
  }

  /**
   * Draws each element whose box meets damage, in order, pass by pass, and then runs
   * the side effects of every element with a layout, drawn or not. An element that is
   * still marked lays out again. An element that throws does not stop the others.
   * @returns the errors that the elements threw since the last draw, in order.
   */
  draw(
    passes: readonly Pass[],
    elements: readonly KeyedElement<C, L>[],
    ctx: C,
    damage: readonly box.Box[],
    renderCtx: Pick<Context, Canvas2DVariant | "stats">,
  ): unknown[] {
    this.takeAll();
    const drawn: Entry[] = [];
    const after: (() => void)[] = [];
    elements.forEach((el) => {
      if (this.failed.has(el.key)) return;
      const kept = this.marked.has(el.key) ? undefined : this.layouts.get(el.key);
      const layout = kept === undefined ? this.layout(el, ctx) : kept;
      if (layout == null) return;
      if (!damage.some((d) => meets(d, layout.box))) {
        after.push(() => el.afterDraw?.(layout, null));
        return;
      }
      const en = entry(el, layout);
      drawn.push(en);
      after.push(en.afterDraw);
    });
    this.marked.clear();
    this.failed.clear();
    const errors = this.errors;
    this.errors = [];
    errors.push(...drawPasses(passes, drawn, ctx.canvases, renderCtx));
    after.forEach((f) => {
      try {
        f();
      } catch (e) {
        errors.push(e);
      }
    });
    return errors;
  }

  // takeAll forgets every layout when every element is marked. @returns true if it did.
  private takeAll(): boolean {
    if (!this.all) return false;
    this.all = false;
    this.marked.clear();
    this.layouts.clear();
    return true;
  }

  // layout lays out el and keeps its layout. An element that throws keeps no layout,
  // and draws nothing.
  private layout(el: KeyedElement<C, L>, ctx: C): L | null {
    try {
      const layout = el.layout(ctx);
      this.layouts.set(el.key, layout);
      return layout;
    } catch (e) {
      this.errors.push(e);
      this.failed.add(el.key);
      this.layouts.delete(el.key);
      return null;
    }
  }
}
