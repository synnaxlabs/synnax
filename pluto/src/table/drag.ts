// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Cursor } from "@synnaxlabs/lyra/cursor";
import type { box } from "@synnaxlabs/x";
import { type RefObject, useEffect, useRef } from "react";

import { CSS } from "@/css";

/** The class of the element that scrolls a table. */
export const SCROLL_CLASS = CSS.BE("table-surface", "scroll");

// How close to an edge of the view the pointer scrolls it, in px.
const REACH = 24;
// The part of the distance past that line that one frame scrolls.
const RATE = 0.3;

// How far a position is past the line at either edge of the view, or zero between them.
const past = (pos: number, lower: number, upper: number): number =>
  Math.min(0, pos - lower - REACH) + Math.max(0, pos - upper + REACH);

export interface UseDragProps extends Cursor.UseDragProps {
  /** The table element. */
  ref: RefObject<HTMLElement | null>;
}

/**
 * A {@link Cursor.useDrag} that scrolls the table while the pointer is at an edge of
 * the view, faster the further it goes, so the drag can reach cells out of view.
 * onMove gets the last move again after each scroll, so it must measure the table anew.
 */
export const useDrag = ({
  ref,
  onMove,
  onEnd,
  onCancel,
  ...rest
}: UseDragProps): Cursor.UseDragStart => {
  const frameRef = useRef<number | null>(null);
  const stop = (): void => {
    if (frameRef.current != null) cancelAnimationFrame(frameRef.current);
    frameRef.current = null;
  };
  useEffect(() => stop, []);
  const scroll = (b: box.Box, e: PointerEvent): void => {
    frameRef.current = null;
    const view = ref.current?.closest(`.${SCROLL_CLASS}`);
    if (view == null) return;
    const { left, right, top, bottom } = view.getBoundingClientRect();
    const x = past(e.clientX, left, right) * RATE;
    const y = past(e.clientY, top, bottom) * RATE;
    if (x === 0 && y === 0) return;
    const { scrollLeft, scrollTop } = view;
    view.scrollBy(x, y);
    if (view.scrollLeft === scrollLeft && view.scrollTop === scrollTop) return;
    onMove?.(b, e);
    frameRef.current = requestAnimationFrame(() => scroll(b, e));
  };
  return Cursor.useDrag({
    ...rest,
    onMove: (b, e) => {
      stop();
      onMove?.(b, e);
      scroll(b, e);
    },
    onEnd: (b, e) => {
      stop();
      onEnd?.(b, e);
    },
    onCancel:
      onCancel == null
        ? undefined
        : () => {
            stop();
            onCancel();
          },
  });
};
