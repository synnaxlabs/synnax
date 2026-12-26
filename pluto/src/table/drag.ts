// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { type RefObject, useEffect, useRef } from "react";

import { CSS } from "@/css";

/** The class of the element that scrolls a table. */
export const SCROLL_CLASS = CSS.BE("table-surface", "scroll");

// How close to an edge of the view the pointer scrolls it, in px.
const REACH = 24;
// The distance past that line where the scroll is at its fastest, in px.
const FASTEST = 96;
// The speed in px per second for each px past that line.
const RATE = 18;
// The most time that one scroll covers, in ms, so a slow frame makes no jump.
const MAX_STEP = 50;

// How far a position is past the line at either edge of the view, or zero between them.
const past = (pos: number, lower: number, upper: number): number =>
  Math.max(-FASTEST, Math.min(0, pos - lower - REACH)) +
  Math.min(FASTEST, Math.max(0, pos - upper + REACH));

type Move = Parameters<NonNullable<Cursor.UseDragProps["onMove"]>>;

export interface UseDragProps extends Cursor.UseDragProps {
  /** The table element. */
  ref: RefObject<HTMLElement | null>;
}

/**
 * A {@link Cursor.useDrag} that scrolls the table while the pointer is at an edge of
 * the view, faster the further it goes, so the drag can reach cells out of view.
 * onMove gets the last move again after each scroll, so it must measure the table anew.
 */
export const useDrag = ({
  ref,
  onMove,
  onEnd,
  onCancel,
  ...rest
}: UseDragProps): Cursor.UseDragStart => {
  const moveRef = useRef<Move | null>(null);
  const frameRef = useRef<number | null>(null);
  const stop = (): void => {
    if (frameRef.current != null) cancelAnimationFrame(frameRef.current);
    frameRef.current = null;
  };
  useEffect(() => stop, []);
  // Scrolls once a frame until the pointer leaves the edge. scrolledAt is the time of
  // the last scroll, so the parts of a pixel that a browser drops add up.
  const scroll = (scrolledAt: number): void => {
    frameRef.current = requestAnimationFrame((now) => {
      frameRef.current = null;
      const view = ref.current?.closest(`.${SCROLL_CLASS}`);
      if (view == null || moveRef.current == null) return;
      const [, e] = moveRef.current;
      const { left, right, top, bottom } = view.getBoundingClientRect();
      const x = past(e.clientX, left, right);
      const y = past(e.clientY, top, bottom);
      if (x === 0 && y === 0) return;
      const { scrollLeft, scrollTop } = view;
      const by = (RATE * Math.min(now - scrolledAt, MAX_STEP)) / 1000;
      view.scrollBy(x * by, y * by);
      const moved = view.scrollLeft !== scrollLeft || view.scrollTop !== scrollTop;
      if (moved) onMove?.(...moveRef.current);
      scroll(moved ? now : scrolledAt);
    });
  };
  return Cursor.useDrag({
    ...rest,
    onMove: (...move) => {
      moveRef.current = move;
      onMove?.(...move);
      if (frameRef.current == null) scroll(performance.now());
    },
    onEnd: (b, e) => {
      stop();
      onEnd?.(b, e);
    },
    onCancel:
      onCancel == null
        ? undefined
        : () => {
            stop();
            onCancel();
          },
  });
};
