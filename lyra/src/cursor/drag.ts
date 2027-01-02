// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/cursor/drag.css";

import { box, scheduler, xy } from "@synnaxlabs/x";
import { type PointerEvent as ReactPointerEvent, useEffect, useRef } from "react";

import { CSS } from "@/css";
import { useDragListener } from "@/cursor/DragScope";

/**
 * Class applying the `touch-action`/`user-select` rules a cursor-drag element needs.
 * Add it to whatever element receives the handler returned by {@link useDrag}.
 */
export const DRAG_CLASS = CSS.B("cursor-drag");

export interface UseDragProps {
  /**
   * Called once when the pointer has moved past the activation threshold, marking the
   * true start of a drag. Receives the press location, the element the gesture started
   * on, and the press event.
   */
  onStart?: (loc: xy.XY, el: HTMLElement, e: PointerEvent) => void;
  /** Called on every pointer move during a drag with the box from start to current. */
  onMove?: (box: box.Box, e: PointerEvent) => void;
  /** Called once when the drag ends (pointer up or cancel). Not called for a click. */
  onEnd?: (box: box.Box, e: PointerEvent) => void;
  /**
   * Called once in place of `onEnd` when Escape, a lost pointer, or an unmount cancels
   * the drag. Without it, only a lost pointer ends the drag early, and calls `onEnd`.
   */
  onCancel?: () => void;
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

// Outside the hook, because the React Compiler cannot compile finally.
const callBoth = (first: () => void, second: () => void): void => {
  try {
    first();
  } finally {
    second();
  }
};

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
  onCancel,
  preventDefault = false,
}: UseDragProps): UseDragStart => {
  const listener = useDragListener();
  const cancelRef = useRef<(() => void) | null>(null);
  useEffect(() => () => cancelRef.current?.(), []);
  return (e) => {
    if (e.button !== 0 || e.isPrimary === false) return;
    if (preventDefault) e.preventDefault();
    const el = e.currentTarget as HTMLElement;
    const { pointerId } = e;
    const start = xy.construct(e);
    const press = e.nativeEvent;
    // A cancel event carries no coordinates, so the drag ends at the last move.
    let last = start;
    let started = false;
    const listeners = new AbortController();

    // WebKit sends pointermove at input rate, not display rate, so a call per event
    // would draw more than once per frame.
    const move = scheduler.throttleToFrame((me: PointerEvent) =>
      onMove?.(box.construct(start, xy.construct(me)), me),
    );

    const handleMove = (me: PointerEvent): void => {
      if (me.pointerId !== pointerId) return;
      const next = xy.construct(me);
      last = next;
      if (!started) {
        if (Math.hypot(next.x - start.x, next.y - start.y) < DRAG_THRESHOLD) return;
        started = true;
        el.setPointerCapture(pointerId);
        listener?.onStart();
        onStart?.(start, el, press);
      }
      move(me);
    };

    const finish = (report: () => void): void => {
      listeners.abort();
      cancelRef.current = null;
      if (!started) return;
      callBoth(report, () => listener?.onEnd());
    };

    // The capture stays until the pointer is up, so the click that follows Escape lands
    // on the element, and not on what is under the pointer.
    const cancel = (): void =>
      finish(() => {
        move.cancel();
        onCancel?.();
      });

    const handleEnd = (ee: PointerEvent): void => {
      if (ee.pointerId !== pointerId) return;
      if (ee.type === "pointercancel" && onCancel != null) return cancel();
      finish(() =>
        // A move queued for the next frame must still reach onMove: consumers
        // persist move-built state on end, and a release can outrun the frame.
        callBoth(move.flush, () => {
          if (el.hasPointerCapture(pointerId)) el.releasePointerCapture(pointerId);
          const end = ee.type === "pointercancel" ? last : xy.construct(ee);
          onEnd?.(box.construct(start, end), ee);
        }),
      );
    };

    const handleKey = (ke: KeyboardEvent): void => {
      if (!started || ke.key !== "Escape") return;
      // The key ends the drag only, so the selection stays.
      ke.stopPropagation();
      ke.preventDefault();
      cancel();
    };

    const { signal } = listeners;
    window.addEventListener("pointermove", handleMove, { signal });
    window.addEventListener("pointerup", handleEnd, { signal });
    window.addEventListener("pointercancel", handleEnd, { signal });
    if (onCancel == null) return;
    window.addEventListener("keydown", handleKey, { capture: true, signal });
    cancelRef.current = cancel;
  };
};
