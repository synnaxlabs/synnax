// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Schematic } from "@synnaxlabs/pluto";
import { type CSSProperties, type RefObject, useEffect, useRef } from "react";

import { CSS } from "@/platform/css";

const LAYER_CLASS = CSS.BE("symbol-editor", "hit-boxes");
const BOX_CLASS = CSS.BE("symbol-editor", "hit-box");
const BOX_FOCUSED_CLASS = CSS.M("focused");
// A shape drawn smaller than HIT_SIZE pixels gets a box of that size, which the pointer
// picks as the shape. The box shows while the shape is in focus.
const HIT_SIZE = 10;

export interface HitBoxesParams {
  /** drawing is the group that holds the shapes, or null before it mounts. */
  drawing: Element | null;
  /** paints are the paints on the drawing, which can hide or show a shape. */
  paints: Schematic.Node.Custom.Paint[];
  /** wrapper is the element that pans and zooms the drawing and the boxes. */
  wrapper: RefObject<HTMLElement | null>;
  zoom: number;
  /** focused is a selector list of the shapes in focus, whose boxes show. */
  focused: string;
}

export interface HitBoxes {
  /** layer holds the props of the element of the boxes, inside the wrapper. */
  layer: {
    ref: RefObject<HTMLDivElement | null>;
    className: string;
    style: CSSProperties;
  };
  /**
   * shapeAt returns the shape that a press on target picks, or null off the drawing.
   * The box of a small shape picks the shape, and the spans of a text pick the text.
   */
  shapeAt: (target: Element) => Element | null;
}

/**
 * useHitBoxes gives each shape too small to point at a box that picks it. The boxes
 * draw again only for a new drawing, new paints, a resize, or the end of a zoom.
 */
export const useHitBoxes = ({
  drawing,
  paints,
  wrapper,
  zoom,
  focused,
}: HitBoxesParams): HitBoxes => {
  const ref = useRef<HTMLDivElement>(null);
  // The shapes that own the boxes, in the order of the boxes.
  const boxedRef = useRef<Element[]>([]);
  const focusedRef = useSyncedRef(focused);
  const boxed = (target: Element): Element | undefined =>
    target.classList.contains(BOX_CLASS)
      ? boxedRef.current[Number((target as HTMLElement).dataset.index)]
      : undefined;
  const shapeAt = (target: Element): Element | null => {
    const shape = boxed(target);
    if (shape != null) return shape;
    if (drawing == null || target === drawing || !drawing.contains(target)) return null;
    return target.closest("text") ?? target;
  };
  const markFocus = () => {
    const boxes = ref.current;
    if (drawing == null || boxes == null) return;
    const shown = focusedRef.current;
    const inFocus = new Set<Element>(
      shown === "" ? [] : Schematic.Node.Region.graphics(drawing, [shown]),
    );
    for (const [i, el] of boxedRef.current.entries())
      boxes.children[i]?.classList.toggle(BOX_FOCUSED_CLASS, inFocus.has(el));
  };
  // The boxes zoom and pan with the drawing, so a pan never draws them again.
  useEffect(() => {
    const boxes = ref.current;
    const zoomed = wrapper.current;
    if (drawing == null || boxes == null || zoomed == null) return;
    const draw = () => {
      const origin = boxes.getBoundingClientRect();
      // A zoom in transition has not reached its zoom yet.
      const { a: scale } = new DOMMatrixReadOnly(getComputedStyle(zoomed).transform);
      const small = Schematic.Node.Region.allGraphics(drawing)
        .map((el) => ({ el, b: el.getBoundingClientRect() }))
        .filter(({ b }) => b.width + b.height > 0)
        .filter(({ b }) => Math.max(b.width, b.height) < HIT_SIZE);
      boxedRef.current = small.map(({ el }) => el);
      boxes.replaceChildren(
        ...small.map(({ b }, i) => {
          const box = document.createElement("div");
          box.className = BOX_CLASS;
          box.dataset.index = String(i);
          const x = (b.left + b.width / 2 - origin.left) / scale;
          const y = (b.top + b.height / 2 - origin.top) / scale;
          box.style.setProperty("--console-symbol-editor-hit-x", `${x}px`);
          box.style.setProperty("--console-symbol-editor-hit-y", `${y}px`);
          return box;
        }),
      );
      markFocus();
    };
    const handleTransitionEnd = (e: TransitionEvent) => {
      if (e.target === zoomed) draw();
    };
    // The observer draws once when it starts, and again when the drawing resizes.
    const observer = new ResizeObserver(draw);
    observer.observe(boxes);
    zoomed.addEventListener("transitionend", handleTransitionEnd);
    return () => {
      observer.disconnect();
      zoomed.removeEventListener("transitionend", handleTransitionEnd);
      boxes.replaceChildren();
      boxedRef.current = [];
    };
  }, [drawing, paints]);
  useEffect(markFocus, [drawing, focused]);
  const style = {
    "--console-symbol-editor-hit-size": `${HIT_SIZE}px`,
    "--console-symbol-editor-zoom": zoom,
  } as CSSProperties;
  return { layer: { ref, className: LAYER_CLASS, style }, shapeAt };
};
