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

/**
 * A pass on the lower 2D canvas that a view draws before LOWER_2D, so what it draws
 * sits under what LOWER_2D draws, whatever the order of the elements.
 */
export const BACK_2D: Pass = { key: "back2d", canvas: "lower2d" };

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
 * A part of a view that draws. In a frame the view lays out elements, gives the topmost
 * hit to its element, draws the layouts pass by pass, and then runs the side effects of
 * each element. A layout and a draw set no state, and a draw starts no query.
 *
 * A view that draws by damage (`Damage`), such as the schematic and the table, keeps
 * the layout of an element until the element asks for a frame with its own key
 * (`useRequestor(ctx, key)`) or the view marks every element. It draws only the
 * elements that meet the damage. So a layout must read only inputs whose change
 * reaches a requestor with the element's key. Else the view keeps the old layout, and
 * stale pixels stay on screen.
 */
export interface Element<C extends LayoutContext, L, H = never, P = never> {
  /** The passes that the element draws in. */
  readonly passes: readonly Pass[];
  /**
   * The place of the element among the elements of its view, 0 when absent. A lower
   * order draws first in each pass and takes a hit last. Equal orders keep the order of
   * the view's children.
   */
  readonly order?: number;
  /** @returns what the element draws until it lays out again. */
  layout: (ctx: C) => L;
  /** @returns what the element drew at point in pass, or null. */
  hit?: (layout: L, point: xy.XY, pass: Pass) => H | null;
  /**
   * Draws the layout in the pass of ctx. It can leave the transform, clip, and styles
   * of a 2D canvas set: the view puts them back after each element.
   */
  draw: (layout: L, ctx: DrawContext<H>) => void;
  /** Sets state for main, starts queries, and asks for later frames. */
  afterDraw?: (layout: L, hit: H | null) => void;
  /** @returns what main acts on when a press lands on hit, or null. */
  pick?: (layout: L, hit: H) => P | null;
}

/**
 * @returns true when c has the shape of an element. The check cannot see the context
 * that c lays out with or the layout it returns, so the caller must give it a context
 * of type C and take a layout of type L.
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
export interface Entry<P = unknown> {
  readonly passes: readonly Pass[];
  /**
   * Asks the element what it drew at point in pass.
   * @returns true when it drew something.
   */
  hit: (point: xy.XY, pass: Pass) => boolean;
  draw: (pass: Pass) => void;
  afterDraw: () => void;
  /** @returns what main acts on for a press on the last hit, or null. */
  pick: () => P | null;
}

/** @returns the entry of element with its layout for this frame. */
export const entry = <C extends LayoutContext, L, H, P = never>(
  element: Element<C, L, H, P>,
  layout: L,
): Entry<P> => {
  let hit: H | null = null;
  return {
    passes: element.passes,
    hit: (point, pass) => {
      hit = element.hit?.(layout, point, pass) ?? null;
      return hit != null;
    },
    draw: (pass) => element.draw(layout, { pass, hit }),
    afterDraw: () => element.afterDraw?.(layout, hit),
    pick: () => (hit == null ? null : (element.pick?.(layout, hit) ?? null)),
  };
};

/** @returns true when one of passes draws on one of canvases. */
export const drawsOn = (
  passes: readonly Pass[],
  canvases: readonly CanvasVariant[],
): boolean => passes.some(({ canvas }) => canvases.includes(canvas));

/**
 * Gives point to the element drawn on top of it. The passes ask from the last down, and
 * inside a pass the entries ask in reverse order. An element asks once in each of its
 * passes, so what it draws in a low pass stays under what others draw above it. Only
 * the first element that drew something at point keeps its hit.
 * @returns the entry that took the hit, or null.
 */
export const findHit = <P>(
  passes: readonly Pass[],
  entries: readonly Entry<P>[],
  point: xy.XY,
): Entry<P> | null => {
  for (let p = passes.length - 1; p >= 0; p--)
    for (let e = entries.length - 1; e >= 0; e--) {
      const en = entries[e];
      if (en.passes.includes(passes[p]) && en.hit(point, passes[p])) return en;
    }
  return null;
};

/**
 * Draws entries pass by pass, in order inside each pass, on canvases only. After each
 * element, it puts back the transform, clip, and styles of the 2D canvas of the pass,
 * so an element can leave them set. An element that throws does not stop the others.
 * Each pass that draws an entry counts in the render stats.
 * @returns the errors that the draws threw, in draw order.
 */
export const drawPasses = (
  passes: readonly Pass[],
  entries: readonly Entry[],
  canvases: readonly CanvasVariant[],
  renderCtx: Pick<Context, Canvas2DVariant | "stats">,
): unknown[] => {
  const errors: unknown[] = [];
  const { stats } = renderCtx;
  for (const pass of passes) {
    if (!canvases.includes(pass.canvas)) continue;
    const canvas = pass.canvas === "gl" ? null : renderCtx[pass.canvas];
    let begun = false;
    try {
      for (const en of entries) {
        if (!en.passes.includes(pass)) continue;
        if (!begun) {
          stats.beginPass(pass.key);
          begun = true;
        }
        const saves = canvas?.saves ?? 0;
        canvas?.save();
        try {
          en.draw(pass);
        } catch (e) {
          errors.push(e);
        } finally {
          while (canvas != null && canvas.saves > saves) canvas.restore();
        }
      }
    } finally {
      if (begun) stats.endPass();
    }
  }
  return errors;
};
