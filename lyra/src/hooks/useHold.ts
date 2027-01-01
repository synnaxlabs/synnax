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
}

// A native drag and a window that loses focus both swallow the mouseup.
const releaseTargets = (): [EventTarget, string][] => [
  [document, "mouseup"],
  [document, "dragstart"],
  [window, "blur"],
];

/**
 * Gates onClick behind a press-and-hold of onClickDelay. Only a primary press that the
 * element owns starts the hold, so a press on a nested control or in a portal does not.
 * A release, drag, window blur, unmount, or disable cancels it. The hold releases
 * itself when it fires, so the control does not read as pressed after the actuation
 * changes its state.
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
    [onClickDelay] as const,
  );
  const destructors = useDestructors();
  // The hold outlives the press's render, so it fires whatever onClick is current.
  const onClickRef = useSyncedRef(onClick);
  // WebKit sets :active on a secondary press, so pressed styling follows this flag.
  const [pressed, setPressed] = useState(false);

  useEffect(() => destructors.cleanup, [disabled, destructors]);

  const handleClick: MouseEventHandler<E> = (e) => {
    if (delay.isZero) onClick?.(e);
  };

  /** Marks the press and releases it on the first event of the targets that ends it. */
  const press = (
    targets: [EventTarget, string][],
    onRelease?: () => void,
    ends: (e: Event) => boolean = () => true,
  ): (() => void) => {
    destructors.cleanup();
    setPressed(true);
    const release = (): void => {
      setPressed(false);
      onRelease?.();
      for (const [target, ev] of targets) target.removeEventListener(ev, handle);
    };
    const handle = (e: Event): void => {
      if (ends(e)) release();
    };
    for (const [target, ev] of targets) target.addEventListener(ev, handle);
    destructors.set(release);
    return release;
  };

  const handleMouseDown: MouseEventHandler<E> = (e) => {
    onMouseDown?.(e);
    if (disabled || e.button !== 0 || !ownsEvent(e)) return;
    let timeout: ReturnType<typeof setTimeout> | null = null;
    const release = press(releaseTargets(), () => {
      if (timeout != null) clearTimeout(timeout);
    });
    if (!delay.isZero)
      timeout = setTimeout(() => {
        timeout = null;
        release();
        onClickRef.current?.(e);
      }, delay.milliseconds);
  };

  const handleKeyDown: KeyboardEventHandler<E> = (e) => {
    if (disabled || !delay.isZero || e.defaultPrevented || e.repeat) return;
    if (e.target !== e.currentTarget || !ACTIVATION_KEYS.includes(e.key)) return;
    // The key can move focus, so its keyup can land on another element.
    press(
      [
        [document, "keyup"],
        [window, "blur"],
      ],
      undefined,
      (ev) => !(ev instanceof KeyboardEvent) || ACTIVATION_KEYS.includes(ev.key),
    );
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
  };
};
