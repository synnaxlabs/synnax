// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { useInitializerRef, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { box, deep, scheduler, xy } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  type RefCallback,
  type RefObject,
  useEffect,
  useRef,
} from "react";

import { Aether } from "@/aether";
import { canvas } from "@/vis/canvas/aether";
import { render } from "@/vis/render";

interface ContextValue {
  move: (target: readonly string[], client: xy.XY) => void;
  leave: (target: readonly string[]) => void;
  flush: () => void;
  toCanvas: (client: xy.XY) => xy.XY;
}

const [Context, useContext] = context.create<ContextValue>({
  displayName: "Canvas.PointerContext",
  providerName: "Canvas.Pointer",
});

interface Move {
  target: readonly string[];
  client: xy.XY;
}

export interface PointerProps extends PropsWithChildren {
  /** The element the canvas fills. Canvas pixels start at its top left. */
  container: RefObject<HTMLElement | null>;
}

/**
 * Sends the pointer of one canvas to the worker in canvas pixels. It sends the first
 * move after a quiet frame at once, then at most one move per frame, with the latest
 * point. A press sends its own point at once, so a tap with no move before it still
 * reaches the worker. A release or a wheel turn sends any pending move first. A leave
 * drops a pending move to the target it leaves, and sends any other.
 */
export const Pointer = ({ container, children }: PointerProps): ReactElement => {
  const { setState } = Aether.useLifecycle({
    type: canvas.Pointer.TYPE,
    schema: render.pointerStateZ,
    initialState: render.ZERO_POINTER_STATE,
  });
  // The target of the move that waits for a frame.
  const pending = useRef<readonly string[] | null>(null);
  // The target of the last move sent.
  const sent = useRef<readonly string[] | null>(null);

  const toCanvas = (client: xy.XY): xy.XY => {
    if (container.current == null)
      throw new Error("Canvas.Pointer read a point before its canvas mounted");
    return xy.sub(client, box.topLeft(container.current));
  };

  const send = ({ target, client }: Move): void => {
    pending.current = null;
    sent.current = target;
    setState({ position: toCanvas(client), target: [...target] });
  };
  const sendRef = useSyncedRef(send);
  // A move after a quiet frame goes at once: one that waits for the frame often reaches
  // the worker while its frame runs, and the tool draws a frame later.
  const sender = useInitializerRef(() =>
    scheduler.throttleToFrame((m: Move) => sendRef.current(m), { leading: true }),
  );

  const flush = (): void => sender.current.flush();

  const move = (target: readonly string[], client: xy.XY): void => {
    pending.current = target;
    sender.current({ target, client });
  };

  const leave = (target: readonly string[]): void => {
    if (pending.current != null && deep.equal(pending.current, target)) {
      pending.current = null;
      sender.current.cancel();
    } else flush();
    if (sent.current == null || !deep.equal(sent.current, target)) return;
    sent.current = null;
    setState(render.ZERO_POINTER_STATE);
  };

  useEffect(() => {
    const { current } = sender;
    return () => current.cancel();
  }, [sender]);

  return <Context value={{ move, leave, flush, toCanvas }}>{children}</Context>;
};

/**
 * Sends the pointer over an element to the canvas's worker, for the component at the
 * Aether path target and its children. Listens on the element itself, so a leave fires
 * when the pointer moves onto a menu or a dialog over the element. The elements of two
 * targets must not nest: a move bubbles to both, and the outer target wins. A child
 * that takes the pointer, such as a floating toolbar, covers the element: a move onto
 * it is a leave.
 * @param enabled - Whether to send moves. When it turns false, the hook clears the
 * pointer it sent.
 * @returns a ref callback for the element.
 * @throws {Error} if no {@link Pointer} is above the caller.
 */
export const usePointer = (
  target: readonly string[],
  enabled: boolean = true,
): RefCallback<HTMLElement> => {
  const { move, leave, flush } = useContext("Canvas.usePointer");
  // A combined ref keeps the listeners of its first call, so they read the flag here.
  const enabledRef = useSyncedRef(enabled);
  useEffect(() => {
    if (!enabled) leave(target);
  }, [enabled, leave, target]);
  return (el) => {
    if (el == null) return;
    // A browser may hold a pointermove until the next frame, often after the worker's
    // frame starts. A pointerrawupdate comes as soon as the input arrives, and the
    // pointermove after it repeats it. Where no raw update comes (WebKit, insecure
    // origins, dispatched events), the pointermove is the move. A raw update counts
    // only after a pointermove reaches the element: the leave follows the pointermove
    // targets, so an element that a fast move crosses inside one frame gets no leave.
    let inside = false;
    let raw = false;
    const track = (e: MouseEvent): void => {
      if (e.target !== el) leave(target);
      else if (enabledRef.current) move(target, xy.construct(e));
    };
    const handleRawUpdate = (e: Event): void => {
      if (!inside) return;
      raw = true;
      // lib.dom types pointerrawupdate as an Event; every browser sends a MouseEvent.
      track(e as MouseEvent);
    };
    const handleMove = (e: PointerEvent): void => {
      inside = true;
      if (raw) raw = false;
      else track(e);
    };
    const handleDown = (e: PointerEvent): void => {
      inside = true;
      track(e);
      flush();
    };
    const handleLeave = (): void => {
      inside = false;
      raw = false;
      leave(target);
    };
    el.addEventListener("pointerrawupdate", handleRawUpdate);
    el.addEventListener("pointermove", handleMove);
    el.addEventListener("pointerleave", handleLeave);
    el.addEventListener("pointerdown", handleDown);
    el.addEventListener("pointerup", flush);
    el.addEventListener("wheel", flush, { passive: true });
    return () => {
      el.removeEventListener("pointerrawupdate", handleRawUpdate);
      el.removeEventListener("pointermove", handleMove);
      el.removeEventListener("pointerleave", handleLeave);
      el.removeEventListener("pointerdown", handleDown);
      el.removeEventListener("pointerup", flush);
      el.removeEventListener("wheel", flush);
    };
  };
};

/**
 * @returns a function that turns a point in client pixels into canvas pixels.
 * @throws {Error} if no {@link Pointer} is above the caller.
 */
export const useToCanvas = (): ((client: xy.XY) => xy.XY) =>
  useContext("Canvas.useToCanvas").toCanvas;
