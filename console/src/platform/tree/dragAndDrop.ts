// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, type Synnax } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import type { Status } from "@synnaxlabs/lyra/status";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Access, Color } from "@synnaxlabs/pluto";
import { type DragEvent, type RefObject, useRef } from "react";

import type { CanDropProps, Drop, Dropped, Item } from "@/platform/tree/item";
import { Store } from "@/platform/tree/store";
import { createHaulItem, movedInto, type Tier } from "@/platform/tree/tier";
import type { GetResource } from "@/platform/tree/types";

export interface UseDragAndDropProps {
  client: Synnax;
  store: Store.Store;
  root: resource.ID;
  /** The tier that the tree shows, when it shows one. */
  tier: Tier | undefined;
  resolveItem: (type: resource.Type) => Item;
  /** The item that takes drops on the root. */
  rootItem: Item;
  selectedRef: RefObject<string[]>;
  contract: (...keys: string[]) => void;
  getResource: GetResource;
  handleError: Status.ErrorHandler;
}

export interface DragAndDrop {
  /**
   * Returns whether a drop on the node of the key, or on the root for its key, would
   * move the dragged items.
   */
  canDrop: (key: string, dragging: Haul.DraggingState) => boolean;
  /**
   * Moves the dropped items under the node of the key, or under the root for its key,
   * with drop, the handler of the node's item. Returns the items it moves.
   */
  onDrop: (key: string, props: Haul.OnDropProps, drop: Drop | undefined) => Haul.Item[];
  onDragStart: (key: string, event: DragEvent) => void;
  onDragEnd: (e: DragEvent) => void;
}

/** Drags the selection, or the item alone when it is not selected, between items. */
export const useDragAndDrop = ({
  client,
  store,
  root,
  tier,
  resolveItem,
  rootItem,
  selectedRef,
  contract,
  getResource,
  handleError,
}: UseDragAndDropProps): DragAndDrop => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: Tree.HAUL_TYPE });
  // A record can show under several parents, so its ID does not give the dragged node.
  const nodesRef = useRef<ReadonlyMap<string, string>>(new Map());
  // Only a drag preview reads the colors, so a color change must not re-render rows.
  const resolveColorRef = useSyncedRef(Color.useResolve());

  const rootKey = resource.idToString(root);

  // An item inside another dragged item travels with it. Moving it explicitly would
  // re-parent it onto the destination as a sibling of its own parent.
  const resolveMoved = (keys: string[]): Dropped[] => {
    const nodeOf = (key: string): string => nodesRef.current.get(key) ?? key;
    const contained = store.getContained(keys.map(nodeOf));
    return keys
      .filter((key) => !contained.has(nodeOf(key)))
      .map((key) => ({
        id: resource.parseID(key),
        name: store.get(nodeOf(key))?.name ?? key,
        ancestors: store.getAncestors(nodeOf(key)),
      }));
  };

  // Returns null when the drop moves nothing, moves an item into itself, breaks a rule
  // of the destination's item, or lacks the permission to move.
  const resolveMove = (
    key: string,
    { source, items }: Haul.DraggingState,
  ): CanDropProps | null => {
    const dropped = Tree.filterHaulItems(items);
    if (dropped.length === 0 || source.type !== Tree.HAUL_TYPE) return null;
    const atRoot = key === rootKey;
    // The part that holds the tree takes the items of another tier at the top.
    const entering = movedInto(tier, items);
    if (entering != null && atRoot) return null;
    // The tree does not show its root, so the root has no name to give.
    const destination = atRoot ? { key, id: root, name: "" } : store.get(key);
    if (destination == null) return null;
    const item = atRoot ? rootItem : resolveItem(destination.id.type);
    const moved = entering ?? resolveMoved(dropped.map(({ key }) => key));
    const ancestors = atRoot ? [] : store.getAncestors(key);
    const above = new Set([key, ...resource.idToString(ancestors)]);
    if (
      moved.length === 0 ||
      moved.some(({ id }) => above.has(resource.idToString(id)))
    )
      return null;
    if (moved.every(({ ancestors }) => resource.idToString(ancestors[0]) === key))
      return null;
    const move = { source, items, root, destination, ancestors, moved };
    if (!item.canDrop(move)) return null;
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
    return keys.map(Tree.createHaulItem);
  };

  const onDragStart = (key: string, event: DragEvent): void => {
    const nodes = (
      selectedRef.current.includes(key) ? selectedRef.current : [key]
    ).filter((node) => !Store.isMoreKey(node));
    const dragged = Store.parseKeys(nodes);
    nodesRef.current = new Map(
      nodes.map((node) => [resource.idToString(Store.parseKey(node)), node]),
    );
    const resources = getResource(dragged);
    const items = resources.flatMap((res) => [
      Tree.createHaulItem(resource.idToString(res.id)),
      ...resolveItem(res.id.type).haulItems(res, client),
    ]);
    Map.groupBy(resources, ({ id }) => id.type).forEach((ofType, type) =>
      items.push(...resolveItem(type).haulSelection(ofType, client)),
    );
    if (tier !== undefined)
      items.push(createHaulItem(tier, resolveMoved(resource.idToString(dragged))));
    const pressed = getResource(key);
    const preview = resolveItem(pressed.id.type).haulPreview({
      resource: pressed,
      client,
      count: dragged.length,
      resolveColor: resolveColorRef.current,
    });
    startDrag({ event, items, preview });
  };

  const handleDragEnd = (event: DragEvent): void => {
    nodesRef.current = new Map();
    onDragEnd(event);
  };

  return { canDrop, onDrop, onDragStart, onDragEnd: handleDragEnd };
};
