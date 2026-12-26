// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { type DragEventHandler, useState } from "react";

import { Channel } from "@/channel";
import { Cell } from "@/table/cells";
import type { ConfirmLosses } from "@/table/change";
import { useChannels } from "@/table/drop/useChannels";
import { findCellPosition, type RowLayout } from "@/table/queries";

export interface UseProps {
  rows: RowLayout[];
  selected: string[];
  /** Whether the table takes drops. */
  enabled: boolean;
  /** Receives the cells that a drop changed, or that a cell type landed on. */
  onSelect: (cells: string[]) => void;
  /** Receives a cell type and the cells it landed on. Without it, none can land. */
  onDropVariant?: (cells: string[], variant: Cell.Variant) => void;
  /** Without it, no channels can land. */
  confirmLosses?: ConfirmLosses;
}

export interface UseReturn {
  /** Whether the table can take the current drag. */
  droppable: boolean;
  /** The cells that take a cell type when its drag ends here. */
  targets: string[];
  /** The drag of channels that is over the table. */
  hover: { channels: channel.Key[]; target: string | null } | null;
  /** Handlers for the element that holds the table and the space beside it. */
  handlers: Record<
    "onDragEnter" | "onDragLeave" | "onDragOver" | "onDrop",
    DragEventHandler
  >;
}

const NONE: string[] = [];

const channelsIn = (items: Haul.Item[]): channel.Key[] =>
  Channel.filterHaulItems(items).map(({ key }) => key);

/**
 * Takes a drag of a cell type or of channels. A cell type lands on the cell under the
 * pointer, or on the whole selection when that cell is a part of it. Channels land as
 * {@link planOf} lays them out.
 */
export const use = ({
  rows,
  selected,
  enabled,
  onSelect,
  onDropVariant,
  confirmLosses,
}: UseProps): UseReturn => {
  const [pointed, setPointed] = useState<string | null>(null);
  const { over, onDragEnter, onDragLeave } = Haul.useDragOver();
  const dropChannels = useChannels({ confirm: confirmLosses, onDrop: onSelect });
  const canDrop: Haul.CanDrop = (state) =>
    enabled &&
    ((onDropVariant != null && Cell.canDropVariant(state)) ||
      (confirmLosses != null && Channel.canDropHaulItem(state)));
  const dragging = Haul.useDraggingState();
  const droppable = canDrop(dragging);

  const cellAt = (event?: React.DragEvent): string | null => {
    const target = event?.target;
    const id = target instanceof Element ? target.closest("td")?.id : undefined;
    return id != null && findCellPosition(rows, id) != null ? id : null;
  };
  const targetsOf = (cell: string | null): string[] => {
    if (cell == null) return NONE;
    return selected.includes(cell) ? selected : [cell];
  };

  const { onDragOver, onDrop } = Haul.useDrop({
    type: "Table",
    canDrop,
    onDragOver: ({ event }) => setPointed(cellAt(event)),
    onDrop: ({ items, event }) => {
      const target = cellAt(event);
      const channels = channelsIn(items);
      if (channels.length > 0) {
        dropChannels(channels, { target, selected });
        return Channel.filterHaulItems(items);
      }
      const variant = Cell.haulVariant(items);
      const cells = targetsOf(target);
      if (variant == null || cells.length === 0) return [];
      onSelect(cells);
      onDropVariant?.(cells, variant);
      return items;
    },
  });

  const channels = channelsIn(dragging.items);
  const isOver = droppable && over;
  return {
    droppable,
    targets: isOver && channels.length === 0 ? targetsOf(pointed) : NONE,
    hover: isOver && channels.length > 0 ? { channels, target: pointed } : null,
    handlers: { onDragEnter, onDragLeave, onDragOver, onDrop },
  };
};
