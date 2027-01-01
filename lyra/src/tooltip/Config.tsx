// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimeSpan,
  type destructor,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useRef } from "react";

import { context } from "@/context";
import { useSyncedRef } from "@/hooks";

export interface ContextValue {
  delay: CrudeTimeSpan;
  /** Returns true if a tooltip closed recently enough to skip the open delay. */
  isWarm: () => boolean;
  /** Returns true while a tooltip is open. */
  isOpen: () => boolean;
  /** Returns true while the open tooltip gives way to other tooltips. */
  isYielding: () => boolean;
  /** Records a tooltip close, starting the warm window. */
  markClosed: () => void;
  /**
   * Registers the currently open tooltip's close function, closing any other open
   * tooltip. Returns a destructor that deregisters the tooltip. A tooltip that passes
   * `reopen` is held: when another tooltip takes its place, `reopen` runs once that
   * tooltip closes and no other is open.
   */
  acquire: (
    close: () => void,
    yielding?: boolean,
    reopen?: () => void,
  ) => destructor.Destructor;
  /** Stops a held tooltip from opening again after the tooltip that took its place. */
  forget: (reopen: () => void) => void;
}

export interface ConfigProps extends PropsWithChildren {
  delay?: CrudeTimeSpan;
  skipDelay?: CrudeTimeSpan;
}

const DEFAULT_DELAY = TimeSpan.milliseconds(700);
const DEFAULT_SKIP_DELAY = TimeSpan.milliseconds(300);

const [Context, useConfig] = context.create<ContextValue>({
  defaultValue: {
    delay: DEFAULT_DELAY,
    isWarm: () => false,
    isOpen: () => false,
    isYielding: () => false,
    markClosed: () => {},
    acquire: () => () => {},
    forget: () => {},
  },
  displayName: "Tooltip.Context",
});
export { useConfig };

/**
 * Sets the configuration for all tooltips in its children.
 * @param props.delay - The delay before a tooltip opens on hover.
 * @default 700ms.
 * @param props.skipDelay - How long after a tooltip closes a new hover opens instantly.
 * @default 300ms.
 */
export const Config = ({
  delay = DEFAULT_DELAY,
  skipDelay = DEFAULT_SKIP_DELAY,
  children,
}: ConfigProps): ReactElement => {
  const lastClosed = useRef<TimeStamp | null>(null);
  const open = useRef<(() => void) | null>(null);
  const yieldingRef = useRef(false);
  const skipDelayRef = useSyncedRef(skipDelay);

  const isWarm = (): boolean => {
    if (lastClosed.current == null) return false;
    const since = TimeStamp.since(lastClosed.current);
    return since.valueOf() < new TimeSpan(skipDelayRef.current).valueOf();
  };
  const isOpen = (): boolean => open.current != null;
  const isYielding = (): boolean => isOpen() && yieldingRef.current;
  const markClosed = (): void => {
    lastClosed.current = TimeStamp.now();
  };
  const openReopen = useRef<(() => void) | null>(null);
  const waiting = useRef<(() => void) | null>(null);
  const acquire = (
    close: () => void,
    yielding: boolean = false,
    reopen?: () => void,
  ): destructor.Destructor => {
    if (open.current !== close) {
      if (openReopen.current != null) waiting.current = openReopen.current;
      open.current?.();
    }
    open.current = close;
    openReopen.current = reopen ?? null;
    yieldingRef.current = yielding;
    return () => {
      if (open.current !== close) return;
      open.current = null;
      openReopen.current = null;
      const next = waiting.current;
      if (next == null || next === reopen) return;
      // A tooltip that opens next in the same task takes the place first.
      queueMicrotask(() => {
        if (open.current != null || waiting.current !== next) return;
        waiting.current = null;
        next();
      });
    };
  };
  const forget = (reopen: () => void): void => {
    if (waiting.current === reopen) waiting.current = null;
  };

  const value: ContextValue = {
    delay,
    isWarm,
    isOpen,
    isYielding,
    markClosed,
    acquire,
    forget,
  };
  return <Context value={value}>{children}</Context>;
};
