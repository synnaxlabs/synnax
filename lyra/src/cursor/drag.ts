// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/cursor/drag.css";

import { box, xy } from "@synnaxlabs/x";
import type { PointerEvent as ReactPointerEvent } from "react";

import { CSS } from "@/css";
import { useDragListener } from "@/cursor/DragScope";
import { Triggers } from "@/triggers";

/**
 * Class applying the `touch-action`/`user-select` rules a cursor-drag element needs.
 * Add it to whatever element receives the handler returned by {@link useDrag}.
 */
export const DRAG_CLASS = CSS.B("cursor-drag");

export interface UseDragProps {
  /**
   * Called once when the pointer has moved past the activation threshold, marking the
   * true start of a drag. Receives the press location, the mouse button, and the
   * element the gesture started on.
   */
  onStart?: (loc: xy.XY, mouseKey: Triggers.Key, el: HTMLElement) => void;
  /** Called on every pointer move during a drag with the box from start to current. */
  onMove?: (box: box.Box, mouseKey: Triggers.Key, e: PointerEvent) => void;
  /** Called once when the drag ends (pointer up or cancel). Not called for a click. */
  onEnd?: (box: box.Box, mouseKey: Triggers.Key, e: PointerEvent) => void;
  /**
   * Cancels the press's default action. WebKit otherwise anchors a text selection on
   * the press and extends it across whatever the pointer passes over. Only for an
   * element with nothing focusable inside it: the cancelled default also places the
   * caret and moves focus.
   */
  preventDefault?: boolean;
}

export type UseDragStart = (e: ReactPointerEvent) => void;

/** Distance in pixels the pointer must travel before a press is treated as a drag. */
const DRAG_THRESHOLD = 4;

/**
 * Returns a handler to spread onto an element's `onPointerDown` that drives a pointer
 * drag. The gesture activates only after the pointer moves past {@link DRAG_THRESHOLD},
 * so a stationary press stays a click. Once active, the pointer is captured to the
 * element so moves and the terminating up/cancel are delivered even outside its bounds.
 * Add {@link DRAG_CLASS} to the element so touch gestures and text selection don't
 * pre-empt the drag. Tells the nearest {@link DragScope} when the drag starts and ends.
 */
export const useDrag = ({
  onMove,
  onStart,
  onEnd,
  preventDefault = false,
}: UseDragProps): UseDragStart => {
  const listener = useDragListener();
  return (e) => {
    if (e.button !== 0 || e.isPrimary === false) return;
    if (preventDefault) e.preventDefault();
    const el = e.currentTarget as HTMLElement;
    const { pointerId } = e;
    const start = xy.construct(e);
    const mouseKey = Triggers.mouseKey(e.button);
    let started = false;
    const listeners = new AbortController();

    // Moves are coalesced to one onMove per animation frame: WebKit delivers
    // pointermove at input rate, not display rate, so forwarding each event
    // would run multiple render passes per frame.
    let frame: number | null = null;
    let latest: PointerEvent | null = null;

    const flush = (): void => {
      frame = null;
      if (latest == null) return;
      onMove?.(box.construct(start, xy.construct(latest)), mouseKey, latest);
    };

    const handleMove = (me: PointerEvent): void => {
      if (me.pointerId !== pointerId) return;
      const next = xy.construct(me);
      if (!started) {
        if (Math.hypot(next.x - start.x, next.y - start.y) < DRAG_THRESHOLD) return;
        started = true;
        el.setPointerCapture(pointerId);
        listener?.onStart();
        onStart?.(start, mouseKey, el);
      }
      latest = me;
      if (frame == null) frame = requestAnimationFrame(flush);
    };

    const handleEnd = (ee: PointerEvent): void => {
      if (ee.pointerId !== pointerId) return;
      listeners.abort();
      // A move queued for the next frame must still reach onMove: consumers
      // persist move-built state on end, and a release can outrun the frame.
      if (frame != null) {
        cancelAnimationFrame(frame);
        flush();
      }
      if (!started) return;
      if (el.hasPointerCapture(pointerId)) el.releasePointerCapture(pointerId);
      onEnd?.(box.construct(start, xy.construct(ee)), mouseKey, ee);
      listener?.onEnd();
    };

    const { signal } = listeners;
    window.addEventListener("pointermove", handleMove, { signal });
    window.addEventListener("pointerup", handleEnd, { signal });
    window.addEventListener("pointercancel", handleEnd, { signal });
  };
};
