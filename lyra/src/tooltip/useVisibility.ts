// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, TimeSpan } from "@synnaxlabs/x";
import { useEffect, useRef, useState } from "react";

import { useSyncedRef } from "@/hooks";
import { useConfig } from "@/tooltip/Config";

const CLOSE_DURATION = TimeSpan.milliseconds(150);

export interface UseVisibilityProps {
  /** Never opens while another tooltip is open. */
  yielding?: boolean;
}

export interface UseVisibilityReturn {
  /** The element the tooltip sits beside, or null while it is closed. */
  anchor: HTMLElement | null;
  /** True while the tooltip plays its exit. */
  closing: boolean;
  /**
   * Opens beside the anchor after the hover delay, or at once while warm or while a
   * yielding tooltip is open.
   */
  hover: (anchor: HTMLElement) => void;
  /** Opens beside the anchor at once. */
  open: (anchor: HTMLElement) => void;
  /**
   * Opens beside the anchor at once and holds it open. A hover that ends and a scroll
   * that keeps the anchor in view leave it open, and when another tooltip takes its
   * place, it opens again once that one closes. An immediate close ends the hold.
   */
  hold: (anchor: HTMLElement) => void;
  /**
   * Closes the tooltip, skipping its exit when immediate. A held tooltip closes only
   * when immediate.
   */
  close: (immediate?: boolean) => void;
}

const inView = (anchor: HTMLElement, scrolled: EventTarget): boolean => {
  const a = anchor.getBoundingClientRect();
  const view =
    scrolled instanceof Element
      ? scrolled.getBoundingClientRect()
      : new DOMRect(0, 0, window.innerWidth, window.innerHeight);
  return a.bottom > view.top && a.top < view.bottom;
};

/**
 * Runs the open and close cycle of one tooltip: the hover delay, the warm window, one
 * open tooltip at a time, and closing on Escape or when the anchor scrolls.
 */
export const useVisibility = ({
  yielding = false,
}: UseVisibilityProps = {}): UseVisibilityReturn => {
  const { delay, isWarm, isOpen, isYielding, markClosed, acquire, forget } =
    useConfig();
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [closing, setClosing] = useState(false);
  const anchorRef = useRef<HTMLElement | null>(null);
  const openTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const closeTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const releaseRef = useRef<destructor.Destructor | null>(null);
  const visibleRef = useRef(false);
  const reopenRef = useRef<(() => void) | null>(null);
  const delayRef = useSyncedRef(delay);

  const clearOpenTimeout = (): void => {
    if (openTimeoutRef.current == null) return;
    clearTimeout(openTimeoutRef.current);
    openTimeoutRef.current = null;
  };
  const clearCloseTimeout = (): void => {
    if (closeTimeoutRef.current == null) return;
    clearTimeout(closeTimeoutRef.current);
    closeTimeoutRef.current = null;
  };

  const hide = (immediate: boolean): void => {
    clearOpenTimeout();
    if (!visibleRef.current) return;
    markClosed();
    releaseRef.current?.();
    releaseRef.current = null;
    if (immediate) {
      visibleRef.current = false;
      clearCloseTimeout();
      setClosing(false);
      setAnchor(null);
      return;
    }
    if (closeTimeoutRef.current != null) return;
    setClosing(true);
    closeTimeoutRef.current = setTimeout(() => {
      visibleRef.current = false;
      closeTimeoutRef.current = null;
      setClosing(false);
      setAnchor(null);
    }, CLOSE_DURATION.milliseconds);
  };
  const close = (immediate: boolean = false): void => {
    if (immediate && reopenRef.current != null) {
      forget(reopenRef.current);
      reopenRef.current = null;
    } else if (reopenRef.current != null) return;
    hide(immediate);
  };
  // Another tooltip takes the place of this one, which keeps its hold.
  const yieldPlace = (): void => hide(true);

  const show = (): void => {
    releaseRef.current?.();
    releaseRef.current = null;
    if (yielding && isOpen()) return close(true);
    clearCloseTimeout();
    setClosing(false);
    releaseRef.current = acquire(yieldPlace, yielding, reopenRef.current ?? undefined);
    visibleRef.current = true;
    setAnchor(anchorRef.current);
  };

  const open = (next: HTMLElement): void => {
    clearOpenTimeout();
    anchorRef.current = next;
    show();
  };

  const hold = (next: HTMLElement): void => {
    reopenRef.current = () => hold(next);
    open(next);
  };

  const hover = (next: HTMLElement): void => {
    clearOpenTimeout();
    anchorRef.current = next;
    if (visibleRef.current || isYielding() || isWarm()) return show();
    openTimeoutRef.current = setTimeout(
      show,
      new TimeSpan(delayRef.current).milliseconds,
    );
  };

  useEffect(() => {
    if (anchor == null) return;
    const handleScroll = (e: Event): void => {
      if (
        !(e.target instanceof Node) ||
        (e.target !== anchor && !e.target.contains(anchor))
      )
        return;
      if (reopenRef.current != null && inView(anchor, e.target)) return;
      close(true);
    };
    window.addEventListener("scroll", handleScroll, { capture: true, passive: true });
    return () => window.removeEventListener("scroll", handleScroll, { capture: true });
  }, [anchor, close]);

  // Escape closes the tooltip without taking the key, so it also closes a dialog. The
  // capture phase sees the key before a command stops it.
  useEffect(() => {
    if (anchor == null) return;
    const handleKeyDown = (e: KeyboardEvent): void => {
      if (e.key === "Escape" && !e.repeat) close(true);
    };
    window.addEventListener("keydown", handleKeyDown, { capture: true });
    return () =>
      window.removeEventListener("keydown", handleKeyDown, { capture: true });
  }, [anchor, close]);

  useEffect(
    () => () => {
      clearOpenTimeout();
      clearCloseTimeout();
      if (reopenRef.current != null) forget(reopenRef.current);
      releaseRef.current?.();
    },
    [clearOpenTimeout, clearCloseTimeout, forget],
  );

  return { anchor, closing, hover, open, hold, close };
};
