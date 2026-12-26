// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { useCombinedStateAndRef, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { box, deep, xy } from "@synnaxlabs/x";
import { type RefObject, useEffect } from "react";

import { extentAt } from "@/table/fill/extent";
import type { Extent } from "@/table/fill/plan";
import { useFill } from "@/table/fill/useFill";
import { type Block, blockOf, type RowLayout } from "@/table/queries";

export interface UseProps {
  rows: RowLayout[];
  columns: { size: number }[];
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
  selected: string[];
  /** Whether a drag of the handle can fill cells. */
  enabled: boolean;
  /** The table element. */
  ref: RefObject<HTMLElement | null>;
  /** Receives the block that a fill leaves: its source and the cells it changed. */
  onSelect: (cells: string[]) => void;
}

export interface UseReturn {
  /** The selected block, which has the handle, or null when there is none. */
  block: Block | null;
  /** How far the drag goes, or null between drags. */
  extent: Extent | null;
  /** Handles a press on the handle. */
  press: Cursor.UseDragStart;
}

/** Drives a fill of the selected block by its handle. Escape cancels the drag. */
export const use = ({
  rows,
  columns,
  inset,
  selected,
  enabled,
  ref,
  onSelect,
}: UseProps): UseReturn => {
  const block = enabled ? blockOf(rows, selected) : null;
  const [extent, setExtent, extentRef] = useCombinedStateAndRef<Extent | null>(null);
  const stateRef = useSyncedRef({ rows, columns, block, selected });
  const fill = useFill({ onFill: onSelect });

  const press = Cursor.useDrag({
    // The table keeps the focus, so its keys still act on the selection.
    preventDefault: true,
    onStart: () => {
      setExtent({ direction: "y", count: 0 });
      Cursor.setGlobalStyle("crosshair");
    },
    onMove: (_: box.Box, e: PointerEvent) => {
      const { rows, columns, block } = stateRef.current;
      if (extentRef.current == null || ref.current == null || block == null) return;
      const corner = box.topLeft(box.construct(ref.current));
      const pointer = xy.translate(xy.construct(e), {
        x: -corner.x - inset,
        y: -corner.y - inset,
      });
      const sizes = {
        x: columns.map(({ size }) => size),
        y: rows.map(({ size }) => size),
      };
      const next = extentAt(sizes, block, pointer);
      if (!deep.equal(extentRef.current, next)) setExtent(next);
    },
    onEnd: (_: box.Box, e: PointerEvent) => {
      const done = extentRef.current;
      setExtent(null);
      Cursor.clearGlobalStyle();
      const { block, selected } = stateRef.current;
      if (done == null || block == null || e.type === "pointercancel") return;
      if (done.count !== 0) fill({ ...done, selected });
    },
  });
  const isFilling = extent != null;
  useEffect(() => {
    if (!isFilling) return;
    const listeners = new AbortController();
    const handleKey = (e: KeyboardEvent): void => {
      if (e.key !== "Escape") return;
      // The selection stays.
      e.stopPropagation();
      setExtent(null);
      Cursor.clearGlobalStyle();
    };
    window.addEventListener("keydown", handleKey, {
      capture: true,
      signal: listeners.signal,
    });
    return () => listeners.abort();
  }, [isFilling]);
  return { block, extent: block == null ? null : extent, press };
};
