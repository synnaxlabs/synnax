// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Access, Color, Ranger, Synnax } from "@synnaxlabs/pluto";
import type { DragEvent, PropsWithChildren, ReactElement, RefObject } from "react";

interface DropState {
  /**
   * The ranges that cannot take the drag: the dragged ranges, the ranges nested in
   * them, and their shared parent. Null while no range drags or these ranges load.
   */
  refused: Set<ranger.Key> | null;
  /** Only a drag preview reads the colors, so a color change renders no item. */
  resolveColorRef: RefObject<ReturnType<typeof Color.useResolve>>;
}

const [Context, useContext] = context.create<DropState>({
  displayName: "Tree.DropContext",
  providerName: "Tree.DropProvider",
});

/** Reads, once for each drag, the ranges that the dragged ranges cannot move under. */
export const DropProvider = ({ children }: PropsWithChildren): ReactElement => {
  const { items } = Haul.useDraggingState();
  const dragged = Ranger.filterHaulItems(items).map(({ key }) => key);
  const related = Ranger.useResultList(
    dragged.length === 0
      ? null
      : { where: { or: [{ ancestors: dragged }, { key: { in: dragged } }] } },
  );
  const resolveColorRef = useSyncedRef(Color.useResolve());
  let refused: Set<ranger.Key> | null = null;
  if (related.variant === "success") {
    refused = new Set([...dragged, ...related.data.map(({ key }) => key)]);
    // A drop on the parent of every dragged range changes nothing.
    const parents = new Set(
      related.data.filter(({ key }) => dragged.includes(key)).map((r) => r.parent),
    );
    const [parent] = parents;
    if (parents.size === 1 && parent != null) refused.add(parent);
  }
  return <Context value={{ refused, resolveColorRef }}>{children}</Context>;
};

export interface UseDragAndDropReturn extends Haul.UseDropTargetReturn {
  /** Starts a drag of the range. */
  start: (event: DragEvent, range: ranger.Range) => void;
  onDragEnd: (event: DragEvent) => void;
}

/**
 * Makes a range a drag source and a drop target. A range dropped on it becomes its
 * child. It refuses a drag of itself, of a range it is nested in, of its own children,
 * and of a range the user cannot update.
 */
export const useDragAndDrop = (key: ranger.Key): UseDragAndDropReturn => {
  const { refused, resolveColorRef } = useContext("Tree.useDragAndDrop");
  const { update } = Ranger.useSetParent();
  const client = Synnax.use();
  const { startDrag, onDragEnd, ...drop } = Haul.useDragAndDrop({
    type: Ranger.HAUL_TYPE,
    key,
    canDrop: ({ items }) =>
      refused != null &&
      !refused.has(key) &&
      Access.updateGranted({
        client,
        id: Ranger.filterHaulItems(items).map((item) => ranger.resourceID(item.key)),
      }),
    onDrop: ({ items }) => {
      const dropped = Ranger.filterHaulItems(items);
      dropped.forEach((item) => update({ key: item.key, parent: key }));
      return dropped;
    },
  });
  const start = (event: DragEvent, range: ranger.Range): void =>
    startDrag({
      event,
      items: [Ranger.createHaulItem(range.payload)],
      preview: (
        <Ranger.HaulPreview
          range={range.payload}
          color={resolveColorRef.current(range.color)}
        />
      ),
    });
  return { ...drop, start, onDragEnd };
};
