// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeSpan, TimeSpan } from "@synnaxlabs/x";
import {
  type KeyboardEventHandler,
  type MouseEventHandler,
  useEffect,
  useRef,
  useState,
} from "react";

import { useSyncedRef } from "@/hooks/ref";
import { useDestructors } from "@/hooks/useDestructors";
import { useMemoCompare } from "@/memo";
import { ACTIVATION_KEYS, ownsEvent } from "@/util";

export interface UseHoldProps<E extends Element> {
  onClick?: MouseEventHandler<E>;
  onMouseDown?: MouseEventHandler<E>;
  onClickDelay?: CrudeTimeSpan;
  /** Ignores presses and cancels a hold in progress. */
  disabled?: boolean;
}

export interface UseHoldReturn<E extends Element> {
  /** The activation delay. Zero means a click actuates at once. */
  delay: TimeSpan;
  /** Whether a primary-button or activation-key press is in progress. */
  pressed: boolean;
  onClick: MouseEventHandler<E>;
  onMouseDown: MouseEventHandler<E>;
  /** Paints the pressed state for Space and Enter. Never starts a hold. */
  onKeyDown: KeyboardEventHandler<E>;
  onKeyUp: KeyboardEventHandler<E>;
  /**
   * Starts a hold for a press the element does not receive, such as a shortcut. When
   * the hold completes, it calls click, which must click the element; onClick gets
   * that click. Does nothing without a delay.
   */
  press: (click: () => void) => void;
  /** Ends the hold in progress without firing it. */
  release: () => void;
}

// A native drag and a window that loses focus both swallow the mouseup.
const releaseTargets = (): [EventTarget, string][] => [
  [document, "mouseup"],
  [document, "dragstart"],
  [window, "blur"],
];

/**
 * Gates onClick behind a press-and-hold of onClickDelay. A primary press that the
 * element owns starts the hold, so a press on a nested control or in a portal does not.
 * A caller can also start one with press, for a held shortcut. A release, drag, window
 * blur, unmount, or disable cancels it. The hold releases itself when it fires, so the
 * control does not read as pressed after the actuation changes its state.
 */
export const useHold = <E extends Element>({
  onClick,
  onMouseDown,
  onClickDelay = 0,
  disabled = false,
}: UseHoldProps<E>): UseHoldReturn<E> => {
  // Keyed on length, not identity, so a caller's fresh TimeSpan keeps the same delay.
  const delay = useMemoCompare(
    () => new TimeSpan(onClickDelay),
    ([prev], [next]) => new TimeSpan(prev).equals(next),
    [onClickDelay],
  );
  const destructors = useDestructors();
  // The hold outlives the press's render, so it fires whatever onClick is current.
  const onClickRef = useSyncedRef(onClick);
  // WebKit sets :active on a secondary press, so pressed styling follows this flag.
  const [pressed, setPressed] = useState(false);

  useEffect(() => destructors.cleanup, [disabled, destructors]);

  // True only while a completed press dispatches its click, so that click gets through.
  const actuatingRef = useRef(false);

  const handleClick: MouseEventHandler<E> = (e) => {
    if (delay.isZero || actuatingRef.current) onClick?.(e);
  };

  const start = (fire: () => void, targets: [EventTarget, string][]): void => {
    destructors.cleanup();
    setPressed(true);
    let timeout: ReturnType<typeof setTimeout> | null = null;
    const release = (): void => {
      setPressed(false);
      if (timeout != null) clearTimeout(timeout);
      for (const [target, ev] of targets) target.removeEventListener(ev, release);
    };
    if (!delay.isZero)
      timeout = setTimeout(() => {
        timeout = null;
        release();
        fire();
      }, delay.milliseconds);
    for (const [target, ev] of targets) target.addEventListener(ev, release);
    destructors.set(release);
  };

  const handleMouseDown: MouseEventHandler<E> = (e) => {
    onMouseDown?.(e);
    if (disabled || e.button !== 0 || !ownsEvent(e)) return;
    start(() => onClickRef.current?.(e), releaseTargets());
  };

  // The caller owns the release, so the hold listens for nothing of its own.
  const press = (click: () => void): void => {
    if (disabled || delay.isZero) return;
    start(() => {
      actuatingRef.current = true;
      click();
      actuatingRef.current = false;
    }, []);
  };

  const handleKeyDown: KeyboardEventHandler<E> = (e) => {
    if (disabled || !delay.isZero || e.defaultPrevented || e.repeat) return;
    if (e.target !== e.currentTarget || !ACTIVATION_KEYS.includes(e.key)) return;
    setPressed(true);
  };

  const handleKeyUp: KeyboardEventHandler<E> = (e) => {
    if (ACTIVATION_KEYS.includes(e.key)) setPressed(false);
  };

  return {
    delay,
    pressed,
    onClick: handleClick,
    onMouseDown: handleMouseDown,
    onKeyDown: handleKeyDown,
    onKeyUp: handleKeyUp,
    press,
    release: destructors.cleanup,
  };
};
