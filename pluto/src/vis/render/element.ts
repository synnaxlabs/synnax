// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { box, xy } from "@synnaxlabs/x";

import type { Canvas2DVariant, CanvasVariant, Context } from "@/vis/render/context";

/** One step of a view's draw, on one canvas. A view draws its passes in order. */
export interface Pass {
  readonly key: string;
  readonly canvas: CanvasVariant;
}

/** A pass on the lower 2D canvas, which draws under the GL canvas. */
export const LOWER_2D: Pass = { key: "lower2d", canvas: "lower2d" };

/** A pass on the upper 2D canvas, which draws over the GL canvas. */
export const UPPER_2D: Pass = { key: "upper2d", canvas: "upper2d" };

/**
 * What a view gives each element to lay out. A view extends it with its coordinates.
 */
export interface LayoutContext {
  /** The region that the view draws in, in canvas pixels. */
  region: box.Box;
  /** The canvases that the frame draws on. */
  canvases: readonly CanvasVariant[];
  /** The pointer in canvas pixels while it is over the view, or null. */
  pointer: xy.XY | null;
}

/** What an element gets to draw one pass. */
export interface DrawContext<H> {
  readonly pass: Pass;
  /** What the element has under the pointer, when the view gave it the topmost hit. */
  readonly hit: H | null;
}

/**
 * A part of a view that draws. In each frame the view lays out each element, gives the
 * topmost hit to its element, draws every layout pass by pass, and then runs the side
 * effects of each element. A layout and a draw set no state, and a draw starts no
 * query.
 */
export interface Element<C extends LayoutContext, L, H = never> {
  /** The passes that the element draws in. */
  readonly passes: readonly Pass[];
  /** @returns what the element draws in this frame. */
  layout: (ctx: C) => L;
  /** @returns what the element drew at point, or null. */
  hit?: (layout: L, point: xy.XY) => H | null;
  /**
   * Draws the layout in the pass of ctx. It can leave the transform, clip, and styles
   * of a 2D canvas set: the view puts them back after each element.
   */
  draw: (layout: L, ctx: DrawContext<H>) => void;
  /** Sets state for main, starts queries, and asks for later frames. */
  afterDraw?: (layout: L, hit: H | null) => void;
}

/**
 * @returns true when c has the shape of an element. The check cannot see the context
 * that c lays out with or the layout it returns, so the caller must give it a context of
 * type C and take a layout of type L.
 */
export const isElement = <
  C extends LayoutContext,
  T extends object = object,
  L = unknown,
>(
  c: T,
): c is T & Element<C, L, unknown> =>
  "passes" in c &&
  "layout" in c &&
  "draw" in c &&
  typeof c.layout === "function" &&
  typeof c.draw === "function";

/** An element and the layout that it made for this frame. */
export interface Entry {
  readonly passes: readonly Pass[];
  /** Asks the element what it drew at point. @returns true when it drew something. */
  hit: (point: xy.XY) => boolean;
  draw: (pass: Pass) => void;
  afterDraw: () => void;
}

/** @returns the entry of element with its layout for this frame. */
export const entry = <C extends LayoutContext, L, H>(
  element: Element<C, L, H>,
  layout: L,
): Entry => {
  let hit: H | null = null;
  return {
    passes: element.passes,
    hit: (point) => {
      hit = element.hit?.(layout, point) ?? null;
      return hit != null;
    },
    draw: (pass) => element.draw(layout, { pass, hit }),
    afterDraw: () => element.afterDraw?.(layout, hit),
  };
};

/** @returns true when one of passes draws on one of canvases. */
export const drawsOn = (
  passes: readonly Pass[],
  canvases: readonly CanvasVariant[],
): boolean => passes.some(({ canvas }) => canvases.includes(canvas));

/**
 * Gives point to the element drawn on top of it. The passes ask from the last down, and
 * inside a pass the entries ask in reverse order. Only the first element that drew
 * something at point keeps its hit.
 * @returns the entry that took the hit, or null.
 */
export const findHit = (
  passes: readonly Pass[],
  entries: readonly Entry[],
  point: xy.XY,
): Entry | null => {
  const asked = new Set<Entry>();
  for (let p = passes.length - 1; p >= 0; p--)
    for (let e = entries.length - 1; e >= 0; e--) {
      const en = entries[e];
      if (asked.has(en) || !en.passes.includes(passes[p])) continue;
      asked.add(en);
      if (en.hit(point)) return en;
    }
  return null;
};

/**
 * Draws entries pass by pass, in order inside each pass, on canvases only. After each
 * element, it puts back the transform, clip, and styles of the 2D canvas of the pass,
 * so an element can leave them set. An element that throws does not stop the others.
 * @returns the errors that the draws threw, in draw order.
 */
export const drawPasses = (
  passes: readonly Pass[],
  entries: readonly Entry[],
  canvases: readonly CanvasVariant[],
  renderCtx: Pick<Context, Canvas2DVariant>,
): unknown[] => {
  const errors: unknown[] = [];
  passes.forEach((pass) => {
    if (!canvases.includes(pass.canvas)) return;
    const canvas = pass.canvas === "gl" ? null : renderCtx[pass.canvas];
    entries.forEach((en) => {
      if (!en.passes.includes(pass)) return;
      const saves = canvas?.saves ?? 0;
      canvas?.save();
      try {
        en.draw(pass);
      } catch (e) {
        errors.push(e);
      } finally {
        while (canvas != null && canvas.saves > saves) canvas.restore();
      }
    });
  });
  return errors;
};

/**
 * Lays out each element with ctx, draws the layouts pass by pass on the canvases of
 * ctx, and then runs the side effects of each element. An element that throws does not
 * stop the others. See {@link drawPasses} for what each draw may leave set.
 * @returns the errors that the elements threw, in order.
 */
export const drawElements = <C extends LayoutContext, L, H>(
  passes: readonly Pass[],
  elements: readonly Element<C, L, H>[],
  ctx: C,
  renderCtx: Pick<Context, Canvas2DVariant>,
): unknown[] => {
  const errors: unknown[] = [];
  const entries: Entry[] = [];
  elements.forEach((el) => {
    try {
      entries.push(entry(el, el.layout(ctx)));
    } catch (e) {
      errors.push(e);
    }
  });
  errors.push(...drawPasses(passes, entries, ctx.canvases, renderCtx));
  entries.forEach((en) => {
    try {
      en.afterDraw();
    } catch (e) {
      errors.push(e);
    }
  });
  return errors;
};
