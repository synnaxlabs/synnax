// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { type RefCallback, useLayoutEffect, useRef, useState } from "react";

import { CSS } from "@/css";

const PRIMITIVE_SELECTOR = `.${CSS.B("symbol-primitive")}`;
const NODE_SELECTOR = ".react-flow__node";

// The node sits at the position, so a box in a diagram measures from it. A primitive
// sits inside the node's border, whose width depends on the screen. A symbol outside a
// diagram measures from its primitive.
const rootOf = (el: HTMLElement): HTMLElement => {
  const root = el.closest(NODE_SELECTOR) ?? el.closest(PRIMITIVE_SELECTOR);
  if (!(root instanceof HTMLElement))
    throw new Error(
      "useCanvasBox needs an element inside a symbol primitive or a node",
    );
  return root;
};

// The diagram zooms with a transform. Layout sizes such as offsetWidth ignore it and
// client rects include it, so their ratio is the zoom.
const measure = (el: HTMLElement, root: HTMLElement): box.Box => {
  // A hidden symbol has no layout to draw into.
  if (root.offsetWidth === 0) return box.ZERO;
  const rootRect = root.getBoundingClientRect();
  const rect = el.getBoundingClientRect();
  const zoom = rootRect.width / root.offsetWidth;
  const style = getComputedStyle(el);
  const padLeft = parseFloat(style.paddingLeft);
  const padTop = parseFloat(style.paddingTop);
  return box.construct(
    {
      x: (rect.left - rootRect.left) / zoom + el.clientLeft + padLeft,
      y: (rect.top - rootRect.top) / zoom + el.clientTop + padTop,
    },
    {
      width: el.clientWidth - padLeft - parseFloat(style.paddingRight),
      height: el.clientHeight - padTop - parseFloat(style.paddingBottom),
    },
  );
};

export interface UseCanvasBoxReturn<E extends HTMLElement> {
  /** ref takes the element to measure. */
  ref: RefCallback<E>;
  /** box is the element's content box in diagram coordinates. Empty until the browser
   * lays the element out. */
  box: box.Box;
}

/**
 * useCanvasBox measures where an element sits in a symbol, so the worker can draw into
 * it. It measures again when the element, the symbol, or anything between them resizes,
 * and when layout changes.
 * @param position - The node's position. The symbol's root must sit at it.
 * @param layout - Names what places the element with no resize, such as the insets of
 * the body it sits beside.
 * @throws {Error} if the element is not inside a symbol primitive or a node.
 */
export const useCanvasBox = <E extends HTMLElement>(
  position: xy.XY = xy.ZERO,
  layout?: string,
): UseCanvasBoxReturn<E> => {
  const [offset, setOffset] = useState<box.Box>(box.ZERO);
  const disconnectRef = useRef<(() => void) | null>(null);
  const updateRef = useRef<(() => void) | null>(null);
  const layoutRef = useRef(layout);
  const ref = (el: E | null): void => {
    disconnectRef.current?.();
    disconnectRef.current = null;
    updateRef.current = null;
    if (el == null) return;
    const root = rootOf(el);
    const update = (): void => {
      const next = measure(el, root);
      setOffset((prev) => (box.equals(prev, next) ? prev : next));
    };
    const observer = new ResizeObserver(update);
    // A sibling that grows moves the element without resizing it, but resizes what
    // holds both, such as a slot or the root.
    for (let at: HTMLElement | null = el; at != null; at = at.parentElement) {
      observer.observe(at);
      if (at === root) break;
    }
    updateRef.current = update;
    disconnectRef.current = () => observer.disconnect();
  };
  useLayoutEffect(() => {
    // The observer reports the first box once every symbol has drawn. A read on mount
    // would lay the page out once per symbol.
    if (layoutRef.current === layout) return;
    layoutRef.current = layout;
    updateRef.current?.();
  }, [layout]);
  return { ref, box: box.translate(offset, position) };
};
