// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { type RefObject, useEffect } from "react";

import type { UseDragProps } from "@/cursor/drag";
import { useDragListener } from "@/cursor/DragScope";
import { useStateRef, useSyncedRef } from "@/hooks";

export interface UseVirtualDragProps extends UseDragProps {
  ref: RefObject<HTMLElement | null>;
  /**
   * The mouse buttons that start a gesture, by `PointerEvent.button`. Defaults to the
   * left button.
   */
  buttons?: number[];
  /**
   * Whether only a press on the element itself starts a gesture. A press on a child,
   * such as a button drawn over the element, then stays with the child and keeps its
   * click.
   */
  targetMustBeElement?: boolean;
}

interface RefState {
  start: xy.XY;
  // A cancel event carries no coordinates, so the gesture ends at the last move.
  last: xy.XY;
  // pointerId identifies the pointer that owns the active gesture, or null when idle.
  // Moves and the terminating up or cancel from any other pointer are ignored.
  pointerId: number | null;
}

const LEFT = [0];

const INITIAL_STATE: RefState = {
  start: xy.ZERO,
  last: xy.ZERO,
  pointerId: null,
};

/**
 * A variant of {@link useDrag} that attaches its own `pointerdown` listener to a ref'd
 * element, for cases where the gesture initiator cannot receive an `onPointerDown` prop
 * directly. Activates immediately on press (no movement threshold). Like
 * {@link useDrag}, it calls `onMove` at most once per animation frame, with the latest
 * move, and calls it with any pending move before `onEnd`. Tells the nearest
 * {@link DragScope} when each press starts and ends.
 */
export const useVirtualDrag = ({
  ref,
  onMove,
  onStart,
  onEnd,
  buttons = LEFT,
  targetMustBeElement = false,
}: UseVirtualDragProps): void => {
  const [stateRef, setRef] = useStateRef<RefState>(INITIAL_STATE);
  const listener = useDragListener();
  // A new callback must not drop the pointerup listener of an active gesture.
  const callbacksRef = useSyncedRef({
    onMove,
    onStart,
    onEnd,
    buttons,
    targetMustBeElement,
    listener,
  });
  useEffect(() => {
    if (ref.current == null) return;
    const { current: el } = ref;
    // The scope that heard the active gesture start also hears it end.
    let heard: typeof listener = null;
    let frame: number | null = null;
    let latest: PointerEvent | null = null;

    const flush = (): void => {
      frame = null;
      if (latest == null) return;
      const e = latest;
      latest = null;
      callbacksRef.current.onMove?.(
        box.construct(stateRef.current.start, xy.construct(e)),
        e,
      );
    };

    const handleMove = (e: PointerEvent): void => {
      if (e.pointerId !== stateRef.current.pointerId) return;
      setRef((prev) => ({ ...prev, last: xy.construct(e) }));
      latest = e;
      if (frame == null) frame = requestAnimationFrame(flush);
    };

    const handleDown = (e: PointerEvent): void => {
      const { buttons, targetMustBeElement } = callbacksRef.current;
      if (!buttons.includes(e.button) || e.isPrimary === false) return;
      if (targetMustBeElement && e.target !== el) return;
      el.setPointerCapture(e.pointerId);
      el.onpointermove = handleMove;
      const start = xy.construct(e);
      setRef({ start, last: start, pointerId: e.pointerId });
      heard = callbacksRef.current.listener;
      heard?.onStart();
      callbacksRef.current.onStart?.(start, el, e);
      el.addEventListener("pointerup", handleEnd);
      el.addEventListener("pointercancel", handleEnd);
    };
    el.addEventListener("pointerdown", handleDown);

    const handleEnd = (e: PointerEvent): void => {
      if (e.pointerId !== stateRef.current.pointerId) return;
      el.removeEventListener("pointerup", handleEnd);
      el.removeEventListener("pointercancel", handleEnd);
      el.onpointermove = null;
      el.releasePointerCapture(e.pointerId);
      if (frame != null) {
        cancelAnimationFrame(frame);
        flush();
      }
      const { start, last } = stateRef.current;
      setRef((prev) => ({ ...prev, pointerId: null }));
      const end = e.type === "pointercancel" ? last : xy.construct(e);
      callbacksRef.current.onEnd?.(box.construct(start, end), e);
      heard?.onEnd();
      heard = null;
    };

    return () => {
      if (frame != null) cancelAnimationFrame(frame);
      heard?.onEnd();
      el.removeEventListener("pointerdown", handleDown);
      el.removeEventListener("pointerup", handleEnd);
      el.removeEventListener("pointercancel", handleEnd);
    };
  }, [ref]);
};
