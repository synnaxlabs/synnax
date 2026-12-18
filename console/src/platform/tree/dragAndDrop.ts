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
import { Color } from "@synnaxlabs/pluto";
import type { DragEvent, RefObject } from "react";

import type { Drop, Item } from "@/platform/tree/item";
import { Store } from "@/platform/tree/store";
import type { GetResource } from "@/platform/tree/types";

export interface UseDragAndDropProps {
  client: Client;
  store: Store.Store;
  root: resource.ID;
  resolveItem: (type: resource.Type) => Item;
  /** The item that takes drops on the root. Without it, the root takes none. */
  rootItem?: Item;
  selectedRef: RefObject<string[]>;
  contract: (...keys: string[]) => void;
  getResource: GetResource;
  handleError: Status.ErrorHandler;
}

export interface DragAndDrop {
  /**
   * Moves the dropped items under the node of the key, or under the root for its key,
   * with drop, the handler of the node's item. Returns the items it moves.
   */
  onDrop: (key: string, props: Haul.OnDropProps, drop: Drop | undefined) => Haul.Item[];
  /** Returns whether a drop on the node of the key would move the dragged items. */
  canDrop: (key: string, state: Haul.DraggingState) => boolean;
  onDragStart: (key: string, event: DragEvent) => void;
  onDragEnd: (e: DragEvent) => void;
}

/** Drags the selection, or the item alone when it is not selected, between items. */
export const useDragAndDrop = ({
  client,
  store,
  root,
  resolveItem,
  rootItem,
  selectedRef,
  contract,
  getResource,
  handleError,
}: UseDragAndDropProps): DragAndDrop => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: Base.HAUL_TYPE });
  // Only a drag preview reads the colors, so a color change must not re-render rows.
  const resolveColorRef = useSyncedRef(Color.useResolve());

  const rootKey = resource.idToString(root);

  // Returns null when the drop moves nothing, moves an item into itself, or breaks a
  // rule of the destination's item.
  const resolveMove = (key: string, { source, items }: Haul.DraggingState) => {
    const dropped = Base.filterHaulItems(items);
    if (dropped.length === 0 || source.type !== Base.HAUL_TYPE) return null;
    const isRoot = key === rootKey;
    const destination = isRoot ? { key, id: root, name: "" } : store.get(key);
    if (destination == null) return null;
    const item = isRoot ? rootItem : resolveItem(destination.id.type);
    if (item == null) return null;
    // An item inside another dragged item travels with it. Moving it explicitly would
    // re-parent it onto the destination as a sibling of its own parent.
    const contained = store.getContained(dropped.map(({ key }) => key));
    const haulMoved = dropped.filter(({ key }) => !contained.has(key));
    const ancestors = isRoot ? [] : store.getAncestors(key);
    const above = new Set([key, ...resource.idToString(ancestors)]);
    if (haulMoved.length === 0 || haulMoved.some(({ key }) => above.has(key)))
      return null;
    const moved = haulMoved.map(({ key }) => ({
      id: resource.parseID(key),
      name: store.get(key)?.name ?? key,
      ancestors: store.getAncestors(key),
    }));
    if (moved.every(({ ancestors }) => resource.idToString(ancestors[0]) === key))
      return null;
    if (!item.canDrop({ source, items, root, destination, ancestors, moved }))
      return null;
    return { destination, ancestors, moved, haulMoved };
  };

  const onDrop = (
    key: string,
    props: Haul.OnDropProps,
    drop: Drop | undefined,
  ): Haul.Item[] => {
    if (drop == null) return [];
    const move = resolveMove(key, props);
    if (move == null) return [];
    const { destination, ancestors, moved, haulMoved } = move;
    contract(...haulMoved.map(({ key }) => key));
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
    return haulMoved;
  };

  const canDrop = (key: string, state: Haul.DraggingState): boolean =>
    resolveMove(key, state) != null;

  const onDragStart = (key: string, event: DragEvent): void => {
    const dragged = selectedRef.current.includes(key)
      ? selectedRef.current.filter((k) => !Store.isMoreKey(k))
      : [key];
    const items = getResource(dragged).flatMap((res) => [
      Base.createHaulItem(resource.idToString(res.id)),
      ...resolveItem(res.id.type).haulItems(res, client),
    ]);
    const pressed = getResource(key);
    const preview = resolveItem(pressed.id.type).haulPreview({
      resource: pressed,
      client,
      count: dragged.length,
      resolveColor: resolveColorRef.current,
    });
    startDrag({ event, items, preview });
  };

  return { onDrop, canDrop, onDragStart, onDragEnd };
};
