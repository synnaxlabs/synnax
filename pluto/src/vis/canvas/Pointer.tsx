// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { box, deep, xy } from "@synnaxlabs/x";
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
 * Sends the pointer of one canvas to the worker in canvas pixels. It sends at most one
 * move per frame, with the latest point. A press sends its own point at once, so a tap
 * with no move before it still reaches the worker. A release, a wheel turn, or a leave
 * sends any pending move first.
 */
export const Pointer = ({ container, children }: PointerProps): ReactElement => {
  const { setState } = Aether.useLifecycle({
    type: canvas.Pointer.TYPE,
    schema: render.pointerStateZ,
    initialState: render.ZERO_POINTER_STATE,
  });
  const pending = useRef<Move | null>(null);
  const frame = useRef<number | null>(null);
  // The target of the last move sent.
  const sent = useRef<readonly string[] | null>(null);

  const toCanvas = (client: xy.XY): xy.XY => {
    if (container.current == null)
      throw new Error("Canvas.Pointer read a point before its canvas mounted");
    return xy.sub(client, box.topLeft(container.current));
  };

  const send = (): void => {
    frame.current = null;
    const move = pending.current;
    if (move == null) return;
    pending.current = null;
    sent.current = move.target;
    setState({ position: toCanvas(move.client), target: [...move.target] });
  };

  const flush = (): void => {
    if (frame.current == null) return;
    cancelAnimationFrame(frame.current);
    send();
  };

  const move = (target: readonly string[], client: xy.XY): void => {
    pending.current = { target, client };
    if (frame.current == null) frame.current = requestAnimationFrame(send);
  };

  const leave = (target: readonly string[]): void => {
    if (pending.current != null && deep.equal(pending.current.target, target))
      pending.current = null;
    flush();
    if (sent.current == null || !deep.equal(sent.current, target)) return;
    sent.current = null;
    setState(render.ZERO_POINTER_STATE);
  };

  useEffect(
    () => () => {
      if (frame.current != null) cancelAnimationFrame(frame.current);
    },
    [],
  );

  return <Context value={{ move, leave, flush, toCanvas }}>{children}</Context>;
};

/**
 * Sends the pointer over an element to the canvas's worker, for the component at the
 * Aether path target and its children. Listens on the element itself, so a leave fires
 * when the pointer moves onto a menu or a dialog over the element. The elements of two
 * targets must not nest: a move bubbles to both, and the outer target wins.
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
    const handleMove = (e: PointerEvent): void => {
      if (enabledRef.current) move(target, xy.construct(e));
    };
    const handleDown = (e: PointerEvent): void => {
      handleMove(e);
      flush();
    };
    const handleLeave = (): void => leave(target);
    el.addEventListener("pointermove", handleMove);
    el.addEventListener("pointerleave", handleLeave);
    el.addEventListener("pointerdown", handleDown);
    el.addEventListener("pointerup", flush);
    el.addEventListener("wheel", flush, { passive: true });
    return () => {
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
