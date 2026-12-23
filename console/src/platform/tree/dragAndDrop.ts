// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, type Synnax as Client } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import type { Status } from "@synnaxlabs/lyra/status";
import { Tree as Base } from "@synnaxlabs/lyra/tree";
import { Access, Color } from "@synnaxlabs/pluto";
import type { DragEvent, RefObject } from "react";

import { LinePlot } from "@/platform/lineplot";
import type { CanDropProps, Drop, Item } from "@/platform/tree/item";
import { Store } from "@/platform/tree/store";
import type { GetResource } from "@/platform/tree/types";

export interface UseDragAndDropProps {
  client: Client;
  store: Store.Store;
  root: resource.ID;
  resolveItem: (type: resource.Type) => Item;
  selectedRef: RefObject<string[]>;
  contract: (...keys: string[]) => void;
  getResource: GetResource;
  handleError: Status.ErrorHandler;
}

export interface DragAndDrop {
  /**
   * Returns whether the item of the key accepts the dragged items. The key of the root
   * asks the item of the root's type.
   */
  canDrop: (key: string, dragging: Haul.DraggingState) => boolean;
  /** Moves the dropped items under the item of the key with drop, the item's handler.
   * Returns the items it moves. */
  onDrop: (key: string, props: Haul.OnDropProps, drop: Drop | undefined) => Haul.Item[];
  onDragStart: (key: string, event: DragEvent) => void;
  onDragEnd: (e: DragEvent) => void;
}

/** Drags the selection, or the item alone when it is not selected, between items. */
export const useDragAndDrop = ({
  client,
  store,
  root,
  resolveItem,
  selectedRef,
  contract,
  getResource,
  handleError,
}: UseDragAndDropProps): DragAndDrop => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: Base.HAUL_TYPE });
  // Only a drag preview reads the colors, so a color change must not re-render rows.
  const resolveColorRef = useSyncedRef(Color.useResolve());
  const addPlotItem = LinePlot.useAddCreateHaulItem();

  // Returns the move that a drop on the item of the key makes, or null when the item
  // does not accept it.
  const resolveMove = (
    key: string,
    { source, items }: Haul.DraggingState,
  ): CanDropProps | null => {
    const dropped = Base.filterHaulItems(items);
    if (dropped.length === 0 || source.type !== Base.HAUL_TYPE) return null;
    if (dropped.some((item) => item.key === key)) return null;
    const atRoot = key === resource.idToString(root);
    // The tree does not show its root, so the root has no name to give.
    const destination = atRoot ? { key, id: root, name: "" } : store.get(key);
    if (destination == null) return null;
    // An item inside another dragged item travels with it. Moving it explicitly would
    // re-parent it onto the destination as a sibling of its own parent.
    const contained = store.getContained(dropped.map(({ key }) => key));
    const haulMoved = dropped.filter(({ key }) => !contained.has(key));
    const moved = haulMoved.map(({ key }) => ({
      id: resource.parseID(key),
      name: store.get(key)?.name ?? key,
      ancestors: store.getAncestors(key),
    }));
    const ancestors = atRoot ? [] : store.getAncestors(key);
    const move = { source, items, root, destination, ancestors, moved };
    if (!resolveItem(destination.id.type).canDrop(move)) return null;
    // A drop re-parents the dragged items, so the grant is read on them and not on the
    // destination.
    const id = dropped.map((item) => resource.parseID(item.key));
    return Access.updateGranted({ client, id }) ? move : null;
  };

  const canDrop = (key: string, dragging: Haul.DraggingState): boolean =>
    resolveMove(key, dragging) != null;

  const onDrop = (
    key: string,
    props: Haul.OnDropProps,
    drop: Drop | undefined,
  ): Haul.Item[] => {
    const move = resolveMove(key, props);
    if (move == null || drop == null) return [];
    const { destination, ancestors, moved } = move;
    const keys = moved.map(({ id }) => resource.idToString(id));
    contract(...keys);
    handleError(
      async () =>
        await drop({
          client,
          destination,
          ancestors: ancestors.flatMap(
            (id) => store.get(resource.idToString(id)) ?? [],
          ),
          items: moved,
        }),
      "Failed to move resources",
    );
    return keys.map(Base.createHaulItem);
  };

  const onDragStart = (key: string, event: DragEvent): void => {
    const dragged = selectedRef.current.includes(key)
      ? selectedRef.current.filter((k) => !Store.isMoreKey(k))
      : [key];
    const items = addPlotItem(
      getResource(dragged).flatMap((res) => [
        Base.createHaulItem(resource.idToString(res.id)),
        ...resolveItem(res.id.type).haulItems(res, client),
      ]),
    );
    const pressed = getResource(key);
    const preview = resolveItem(pressed.id.type).haulPreview({
      resource: pressed,
      client,
      count: dragged.length,
      resolveColor: resolveColorRef.current,
    });
    startDrag({ event, items, preview });
  };

  return { canDrop, onDrop, onDragStart, onDragEnd };
};
