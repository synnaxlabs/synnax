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
import { deep, type xy } from "@synnaxlabs/x";
import { type RefObject, useEffect, useState } from "react";

import { useDrag } from "@/table/drag";
import { extentAt } from "@/table/fill/extent";
import type { Extent } from "@/table/fill/plan";
import { useFill } from "@/table/fill/useFill";
import { type Block, blockOf, type RowLayout } from "@/table/layout";
import { rectOf, sizesOf } from "@/table/sizing";

export interface UseProps {
  rows: RowLayout[];
  columns: { size: number }[];
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
  /** The size of the first columns and rows that stay in view, in px. */
  frozen: xy.XY;
  selected: string[];
  /** Whether a drag of the handle can fill cells. */
  enabled: boolean;
  /** The table element. */
  ref: RefObject<HTMLElement | null>;
  /** Receives the block that a fill leaves: its source and the cells it changed. */
  onSelect: (cells: string[]) => void;
}

export interface UseReturn {
  /** The selected block, which has the handle, or null when no drag can start. */
  block: Block | null;
  /** How far the drag goes, or null between drags. It stays until the fill lands. */
  extent: Extent | null;
  /** Handles a press on the handle. */
  press: Cursor.UseDragStart;
}

/** Drives a fill of the selected block by its handle. Escape cancels the drag. */
export const use = ({
  rows,
  columns,
  inset,
  frozen,
  selected,
  enabled,
  ref,
  onSelect,
}: UseProps): UseReturn => {
  const block = enabled ? blockOf(rows, selected) : null;
  const [extent, setExtent, extentRef] = useCombinedStateAndRef<Extent | null>(null);
  // The cells that a released drag repeats, while the fill looks up its channels.
  const [filling, setFilling] = useState<string[] | null>(null);
  const stateRef = useSyncedRef({ rows, columns, block, selected });
  const fill = useFill();

  const end = (): void => {
    setExtent(null);
    setFilling(null);
    Cursor.clearGlobalStyle();
  };
  const release = async (extent: Extent, selected: string[]): Promise<void> => {
    setFilling(selected);
    Cursor.clearGlobalStyle();
    const isCurrent = () => extentRef.current === extent;
    const cells = await fill({ ...extent, selected, isCurrent });
    if (!isCurrent()) return;
    end();
    // A selection that someone makes in the meantime stays.
    if (cells != null && deep.equal(stateRef.current.selected, selected))
      onSelect(cells);
  };
  const press = useDrag({
    ref,
    inset,
    frozen,
    from: () => {
      const { rows, columns, block } = stateRef.current;
      if (block == null) return null;
      const { left, top } = rectOf(sizesOf({ rows, columns }), block.end);
      return { x: left, y: top };
    },
    // The table keeps the focus, so its keys still act on the selection.
    preventDefault: true,
    onStart: () => {
      setExtent({ direction: "y", count: 0 });
      Cursor.setGlobalStyle("crosshair");
    },
    onMove: (pointer: xy.XY) => {
      const { rows, columns, block } = stateRef.current;
      if (extentRef.current == null || block == null) return;
      const next = extentAt(sizesOf({ rows, columns }), block, pointer);
      if (!deep.equal(extentRef.current, next)) setExtent(next);
    },
    onEnd: () => {
      const done = extentRef.current;
      const { block, selected } = stateRef.current;
      if (done == null || done.count === 0 || block == null) end();
      else void release(done, selected);
    },
    onCancel: end,
  });
  // Escape also drops a released fill that still looks up its channels.
  const isFilling = filling != null;
  useEffect(() => {
    if (!isFilling) return;
    const listeners = new AbortController();
    const handleKey = (e: KeyboardEvent): void => {
      if (e.key !== "Escape") return;
      // The selection stays.
      e.stopPropagation();
      e.preventDefault();
      end();
    };
    window.addEventListener("keydown", handleKey, {
      capture: true,
      signal: listeners.signal,
    });
    return () => listeners.abort();
  }, [isFilling]);
  const isShown = block != null && (filling == null || deep.equal(filling, selected));
  return {
    block: filling == null ? block : null,
    extent: isShown ? extent : null,
    press,
  };
};
