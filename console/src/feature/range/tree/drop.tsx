// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/range/tree/drop.css";

import { ranger } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Access, Color, Ranger, Synnax } from "@synnaxlabs/pluto";
import { TimeStamp } from "@synnaxlabs/x";
import type { DragEvent, PropsWithChildren, ReactElement, RefObject } from "react";

import { CSS } from "@/platform/css";

interface DropState {
  /**
   * The ranges that cannot take the drag: the dragged ranges, the ranges nested in
   * them, and their shared parent, which is null when they are all top level. Null
   * while no range drags or these ranges load.
   */
  refused: Set<ranger.Key | null> | null;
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
  let refused: Set<ranger.Key | null> | null = null;
  if (related.variant === "success") {
    refused = new Set<ranger.Key | null>([
      ...dragged,
      ...related.data.map(({ key }) => key),
    ]);
    // A drop on the parent of every dragged range changes nothing.
    const parents = new Set(
      related.data.filter(({ key }) => dragged.includes(key)).map((r) => r.parent),
    );
    const [parent] = parents;
    if (parents.size === 1) refused.add(parent ?? null);
  }
  return <Context value={{ refused, resolveColorRef }}>{children}</Context>;
};

/** A null key stands for the top level, where a dropped range has no parent. */
const useDropProps = (key: ranger.Key | null, hookName: string): Haul.UseDropProps => {
  const { refused } = useContext(hookName);
  const { update } = Ranger.useSetParent();
  const client = Synnax.use();
  return {
    type: Ranger.HAUL_TYPE,
    key: key ?? undefined,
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
  };
};

/**
 * Makes an element a drop target for the range with the key. A range dropped on it
 * becomes a child of that range. It refuses a drag of that range, of a range it is
 * nested in, of its own children, and of a range the user cannot update.
 */
export const useDropTarget = (key: ranger.Key): Haul.UseDropTargetReturn =>
  Haul.useDropTarget(useDropProps(key, "Tree.useDropTarget"));

/**
 * The empty space below the last range of a list. A range dropped on it moves to the
 * top level. It refuses a drag of ranges that are all top level already.
 */
export const RootDrop = (): ReactElement => {
  const drop = Haul.useDropTarget(useDropProps(null, "Tree.RootDrop"));
  return (
    <div
      {...drop}
      role="group"
      aria-label="Top level"
      className={CSS.BE("range-tree", "root-drop")}
    />
  );
};

export interface UseDragAndDropReturn extends Haul.UseDropTargetReturn {
  /** Starts a drag of the range. */
  start: (event: DragEvent, range: ranger.Range) => void;
  onDragEnd: (event: DragEvent) => void;
}

/**
 * Makes a range a drag source and a drop target that refuses the drags that
 * {@link useDropTarget} refuses.
 */
export const useDragAndDrop = (key: ranger.Key): UseDragAndDropReturn => {
  const { resolveColorRef } = useContext("Tree.useDragAndDrop");
  const { startDrag, onDragEnd, ...drop } = Haul.useDragAndDrop(
    useDropProps(key, "Tree.useDragAndDrop"),
  );
  const start = (event: DragEvent, range: ranger.Range): void =>
    startDrag({
      event,
      items: [Ranger.createHaulItem(range.payload)],
      preview: (
        <Ranger.HaulPreview
          range={range.payload}
          now={TimeStamp.now()}
          color={resolveColorRef.current(range.color)}
        />
      ),
    });
  return { ...drop, start, onDragEnd };
};

export interface UseRowDragAndDropReturn extends Omit<UseDragAndDropReturn, "start"> {
  draggable: boolean;
  onDragStart: (event: DragEvent) => void;
}

/**
 * Makes the row of a range a drag source and a drop target. Only a user who can update
 * the range can drag it. A range drag over the row never reaches a drop target around
 * it, so a drop that the row refuses lands nowhere.
 */
export const useRowDragAndDrop = (
  key: ranger.Key,
  range: ranger.Range | undefined,
): UseRowDragAndDropReturn => {
  const { start, onDragEnter, onDragLeave, onDragOver, onDrop, ...rest } =
    useDragAndDrop(key);
  const draggingRef = Haul.useDraggingRef();
  const draggable = Access.useUpdateGranted(ranger.resourceID(key));
  const contain =
    (handle: (event: DragEvent) => void) =>
    (event: DragEvent): void => {
      handle(event);
      if (Ranger.filterHaulItems(draggingRef.current.items).length > 0)
        event.stopPropagation();
    };
  return {
    ...rest,
    onDragEnter: contain(onDragEnter),
    onDragLeave: contain(onDragLeave),
    onDragOver: contain(onDragOver),
    onDrop: contain(onDrop),
    draggable,
    // A control in the row, such as the color swatch, starts its own drag.
    onDragStart: (event) => {
      if (range != null && event.target === event.currentTarget) start(event, range);
    },
  };
};
