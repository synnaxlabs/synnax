// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Haul } from "@synnaxlabs/lyra/haul";
import { type DragEventHandler, useState } from "react";

import { Cell } from "@/table/cells";
import { findCellPosition, type RowLayout } from "@/table/queries";

export interface UseProps {
  rows: RowLayout[];
  selected: string[];
  /** Whether the table takes drops. */
  enabled: boolean;
  /** Receives the cells that a cell type landed on. */
  onDrop: (cells: string[], variant: Cell.Variant) => void;
}

export interface UseReturn {
  /** Whether the table can take the current drag. */
  droppable: boolean;
  /** The cells that take the current drag when it ends here. */
  targets: string[];
  /** Handlers for the table element. */
  handlers: Record<
    "onDragEnter" | "onDragLeave" | "onDragOver" | "onDrop",
    DragEventHandler
  >;
}

const NONE: string[] = [];

/**
 * Takes a drag of a cell type. It lands on the cell under the pointer, or on the whole
 * selection when that cell is a part of it.
 */
export const use = ({ rows, selected, enabled, onDrop }: UseProps): UseReturn => {
  const [pointed, setPointed] = useState<string | null>(null);
  const { over, onDragEnter, onDragLeave } = Haul.useDragOver();
  const canDrop: Haul.CanDrop = (state) => enabled && Cell.canDropVariant(state);
  const droppable = canDrop(Haul.useDraggingState());

  const cellAt = (event?: React.DragEvent): string | null => {
    const target = event?.target;
    const id = target instanceof Element ? target.closest("td")?.id : undefined;
    return id != null && findCellPosition(rows, id) != null ? id : null;
  };
  const targetsOf = (cell: string | null): string[] => {
    if (cell == null) return NONE;
    return selected.includes(cell) ? selected : [cell];
  };

  const { onDragOver, onDrop: handleDrop } = Haul.useDrop({
    type: "Table",
    canDrop,
    onDragOver: ({ event }) => setPointed(cellAt(event)),
    onDrop: ({ items, event }) => {
      const variant = Cell.haulVariant(items);
      const cells = targetsOf(cellAt(event));
      if (variant == null || cells.length === 0) return [];
      onDrop(cells, variant);
      return items;
    },
  });

  return {
    droppable,
    targets: droppable && over ? targetsOf(pointed) : NONE,
    handlers: { onDragEnter, onDragLeave, onDragOver, onDrop: handleDrop },
  };
};
