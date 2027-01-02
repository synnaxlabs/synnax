// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeSpan, TimeSpan } from "@synnaxlabs/x";
import { type MouseEventHandler, useEffect, useRef } from "react";

import type { Mode } from "@/vis/button/use";

const LEFT_BUTTON = 0;

// A context menu swallows a secondary press's release, so momentary would stay pressed.
const primaryOnly = (
  handler?: MouseEventHandler<HTMLButtonElement>,
): MouseEventHandler<HTMLButtonElement> | undefined =>
  handler == null
    ? undefined
    : (e) => {
        if (e.button === LEFT_BUTTON) handler(e);
      };

// The release of a press can land outside the button, and a native drag or a window
// that loses focus swallows the mouseup, so each of them releases the hold.
const useWindowRelease = (onRelease?: () => void): (() => void) | undefined => {
  const stop = useRef<(() => void) | null>(null);
  useEffect(() => () => stop.current?.(), []);
  if (onRelease == null) return undefined;
  return () => {
    stop.current?.();
    const release = (): void => {
      stop.current?.();
      onRelease();
    };
    const handleUp = (e: MouseEvent): void => {
      if (e.button === LEFT_BUTTON) release();
    };
    window.addEventListener("mouseup", handleUp, true);
    document.addEventListener("dragstart", release, true);
    window.addEventListener("blur", release);
    stop.current = () => {
      window.removeEventListener("mouseup", handleUp, true);
      document.removeEventListener("dragstart", release, true);
      window.removeEventListener("blur", release);
      stop.current = null;
    };
  };
};

export interface UsePressProps {
  mode: Mode;
  /** onClickDelay is how long a person holds the button before it sends. */
  onClickDelay?: CrudeTimeSpan;
  disabled?: boolean;
  /**
   * confirmRequired sends a pulse on its click, not on its press, so that a confirm can
   * open first. It does nothing to a momentary button.
   */
  confirmRequired?: boolean;
  /** onClick sends the one value of a fire button. */
  onClick?: MouseEventHandler<HTMLButtonElement>;
  /** onMouseDown sends the press of a momentary button, or a pulse. */
  onMouseDown?: MouseEventHandler<HTMLButtonElement>;
  /** onMouseUp sends the release of a momentary button. */
  onMouseUp?: () => void;
}

export interface UsePressReturn extends Pick<UsePressProps, "onClick" | "onMouseDown"> {
  onClickDelay: TimeSpan;
}

/**
 * usePress gives a Lyra button the handlers that send a command in the given mode. A
 * momentary button always releases, also when its press ends outside the button.
 */
export const usePress = ({
  mode,
  onClickDelay = 0,
  disabled = false,
  confirmRequired = false,
  onClick,
  onMouseDown,
  onMouseUp,
}: UsePressProps): UsePressReturn => {
  const delay = new TimeSpan(onClickDelay);
  const holdRelease = useWindowRelease(onMouseUp);
  // A disabled Lyra button still passes a press and a release to their handlers.
  if (disabled) return { onClickDelay: delay };
  // The hold is the actuation of a momentary button, so a delay has no meaning there.
  if (mode === "momentary")
    return {
      onClickDelay: TimeSpan.ZERO,
      onMouseDown: primaryOnly((e) => {
        onMouseDown?.(e);
        holdRelease?.();
      }),
    };
  if (mode === "fire") return { onClickDelay: delay, onClick };
  // The delay of a Lyra button gates only its click. A pulse with no delay sends on the
  // press.
  return delay.isZero && !confirmRequired
    ? { onClickDelay: delay, onMouseDown: primaryOnly(onMouseDown) }
    : { onClickDelay: delay, onClick: onMouseDown };
};
