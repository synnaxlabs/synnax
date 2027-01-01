// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { box, type direction, xy } from "@synnaxlabs/x";
import { type RefObject, useRef } from "react";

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

// How far past the frozen cells a drag that starts on them goes before it leaves them,
// in px. A press on the fill handle can land a little past the cell that it is on.
const SLACK = 8;

const AXES = ["x", "y"] as const satisfies direction.Direction[];

export interface UseDragProps extends Omit<
  Cursor.UseDragProps,
  "onStart" | "onMove" | "onEnd"
> {
  /** The table element. */
  ref: RefObject<HTMLElement | null>;
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
  /** The size of the first columns and rows that stay in view, in px. */
  frozen: xy.XY;
  /** The one axis that the drag goes along. Without it, the drag goes along both. */
  direction?: direction.Direction;
  /** @returns where the cell under the drag starts, when it is not at the press. */
  from?: () => xy.XY | null;
  /** Called at the start with where the press was, from the first cell, in px. */
  onStart?: (at: xy.XY) => void;
  /** Called on each move and each scroll with where the pointer is. */
  onMove?: (at: xy.XY) => void;
  onEnd?: () => void;
}

/**
 * A {@link Cursor.useDrag} that scrolls the table while the pointer is at an edge of
 * the view, faster the further it goes, so the drag can reach cells out of view.
 * Escape ends the drag, with or without an onCancel.
 *
 * A drag that starts on the frozen cells stays on them until it leaves them. Any other
 * drag scrolls the table back before it goes onto them.
 */
export const useDrag = ({
  ref,
  inset,
  frozen,
  direction: only,
  from,
  onStart,
  onMove,
  onEnd,
  onCancel,
  ...rest
}: UseDragProps): Cursor.UseDragStart => {
  const layoutRef = useSyncedRef({ inset, frozen });
  const pointerRef = useRef<xy.XY | null>(null);
  const frameRef = useRef<number | null>(null);
  // Whether the drag is still on the frozen cells or the strips that it started on.
  const staysRef = useRef({ x: false, y: false });
  const stop = (): void => {
    if (frameRef.current != null) cancelAnimationFrame(frameRef.current);
    frameRef.current = null;
  };
  // Measures the table on each call, so a scroll during a drag does not matter.
  const locate = (pointer: xy.XY, isStart: boolean): xy.XY | null => {
    const table = ref.current;
    const view = table?.closest(`.${SCROLL_CLASS}`);
    if (table == null || view == null) return null;
    const { inset, frozen } = layoutRef.current;
    const first = xy.translate(box.topLeft(box.construct(table)), inset);
    const edge = xy.translate(box.topLeft(box.construct(view)), inset);
    const along = (dir: direction.Direction): number => {
      const held = Math.max(first[dir], edge[dir]);
      const scrolled = held - first[dir];
      const at = pointer[dir] - held;
      if (isStart) staysRef.current[dir] = (from?.()?.[dir] ?? at) < frozen[dir];
      else if (at >= frozen[dir] + SLACK) staysRef.current[dir] = false;
      if (scrolled === 0) return at;
      if (staysRef.current[dir]) return Math.min(at, frozen[dir] - 1);
      return Math.max(at, frozen[dir]) + scrolled;
    };
    return { x: along("x"), y: along("y") };
  };
  const report = (): void => {
    if (pointerRef.current == null) return;
    const at = locate(pointerRef.current, false);
    if (at != null) onMove?.(at);
  };
  // Scrolls once a frame until the pointer leaves the edge. scrolledAt is the time of
  // the last scroll, so the parts of a pixel that a browser drops add up.
  const scroll = (scrolledAt: number): void => {
    frameRef.current = requestAnimationFrame((now) => {
      frameRef.current = null;
      const view = ref.current?.closest(`.${SCROLL_CLASS}`);
      const pointer = pointerRef.current;
      if (view == null || pointer == null) return;
      const { inset, frozen } = layoutRef.current;
      const { left, right, top, bottom } = view.getBoundingClientRect();
      const lower = { x: left + inset + frozen.x, y: top + inset + frozen.y };
      const upper = { x: right, y: bottom };
      const by = { ...xy.ZERO };
      for (const dir of AXES)
        if (!staysRef.current[dir] && (only ?? dir) === dir)
          by[dir] = past(pointer[dir], lower[dir], upper[dir]);
      if (xy.equals(by, xy.ZERO)) return;
      const { scrollLeft, scrollTop } = view;
      // On a busy page, the time of the first frame can be before the scroll began.
      const passed = Math.min(Math.max(0, now - scrolledAt), MAX_STEP);
      const time = (RATE * passed) / 1000;
      view.scrollBy(by.x * time, by.y * time);
      const moved = view.scrollLeft !== scrollLeft || view.scrollTop !== scrollTop;
      if (moved) report();
      scroll(moved ? now : scrolledAt);
    });
  };
  return Cursor.useDrag({
    ...rest,
    onStart: (start) => {
      const at = locate(start, true);
      if (at != null) onStart?.(at);
    },
    onMove: (_, e) => {
      pointerRef.current = xy.construct(e);
      report();
      if (frameRef.current == null) scroll(performance.now());
    },
    onEnd: () => {
      stop();
      onEnd?.();
    },
    onCancel: () => {
      stop();
      onCancel?.();
    },
  });
};
