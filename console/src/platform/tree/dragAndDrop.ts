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

import { CoreScope } from "@/platform/core-scope";
import type { CanDropProps, Drop, Dropped, Item } from "@/platform/tree/item";
import { Store } from "@/platform/tree/store";
import { createHaulItem, movedInto, type Tier } from "@/platform/tree/tier";
import type { GetResource } from "@/platform/tree/types";

export interface UseDragAndDropProps {
  client: Synnax;
  partners: { core: string; client: Synnax; root: resource.ID }[];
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
  partners,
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

  const atCore = (core: string | null) =>
    core == null ? { client, root } : partners.find((p) => p.core === core);

  const byCore = (keys: string[]) => Map.groupBy(keys, CoreScope.coreOf);

  // Returns the folder of the node on the Core, and makes its path there when it is
  // missing. An item moves on the Core that has it.
  const ensurePart = async (
    key: string,
    core: string | null,
  ): Promise<resource.ID | undefined> => {
    const existing = store.partOn(key, core);
    if (existing != null || key === rootKey) return existing;
    const at = atCore(core);
    const node = store.get(key);
    if (at == null || node?.id.type !== "group") return undefined;
    const parent = await ensurePart(store.getParent(key) ?? rootKey, core);
    if (parent == null) return undefined;
    const { key: made } = await at.client.groups.create({
      name: node.name,
      scope: root.type,
      parent,
    });
    return { type: "group", key: made };
  };

  const nodeOf = (key: string): string => nodesRef.current.get(key) ?? key;

  // An item of another Core keeps the key of its node, which names the Core.
  const haulKeyOf = (node: string): string =>
    CoreScope.coreOf(node) == null ? resource.idToString(Store.parseKey(node)) : node;

  // An item inside another dragged item travels with it. Moving it explicitly would
  // re-parent it onto the destination as a sibling of its own parent.
  const resolveTop = (keys: string[]): string[] => {
    const contained = store.getContained(keys.map(nodeOf));
    return keys.filter((key) => !contained.has(nodeOf(key)));
  };

  const resolveMoved = (top: string[]): Dropped[] =>
    top.map((key) => ({
      id: Store.parseKey(key),
      name: store.get(nodeOf(key))?.name ?? key,
      ancestors: store.getAncestors(nodeOf(key)),
    }));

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
    const top =
      entering?.map(({ id }) => resource.idToString(id)) ??
      resolveTop(dropped.map(({ key }) => key));
    const ancestors = atRoot ? [] : store.getAncestors(key);
    const above = new Set([key, ...resource.idToString(ancestors)]);
    if (top.length === 0 || top.some((key) => above.has(key))) return null;
    const moved = entering ?? resolveMoved(top);
    // Each item has the IDs of its own Core above it, so the nodes tell where it sits.
    if (
      entering == null
        ? top.every((k) => (store.getParent(nodeOf(k)) ?? rootKey) === key)
        : moved.every((m) => resource.idToString(m.ancestors[0]) === key)
    )
      return null;
    const move = { source, items, root, destination, ancestors, moved };
    if (!item.canDrop(move)) return null;
    // A drop re-parents the dragged items, so the grant is read on them and not on the
    // destination.
    const granted = [...byCore(dropped.map((item) => item.key))].every(
      ([core, keys]) => {
        const at = atCore(core);
        return (
          at != null &&
          Access.updateGranted({ client: at.client, id: keys.map(Store.parseKey) })
        );
      },
    );
    return granted ? move : null;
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
    const keys = Tree.filterHaulItems(props.items)
      .map((item) => item.key)
      .filter((k) => moved.some(({ id }) => resource.idsEqual(id, Store.parseKey(k))));
    contract(...keys);
    // A folder moves on every Core that has it.
    const parts = keys.flatMap((k) => {
      const own = store.getParts(nodeOf(k));
      return own.length === 0 ? [k] : own;
    });
    const linked = parts.some((k) => CoreScope.coreOf(k) != null);
    if (linked || store.partOn(key, null) == null) {
      handleError(async () => {
        const groups = [...byCore(parts)];
        // The other Cores go first, so a Core that is away stops the move here.
        groups.sort(([a], [b]) => Number(a == null) - Number(b == null));
        for (const [core, items] of groups) {
          const at = atCore(core);
          const id = await ensurePart(key, core);
          if (at == null || id == null)
            throw new Error("The folder does not exist on the Core that has the item.");
          await at.client.batch.send(
            at.client.groups.moveRequests(items.map(Store.parseKey), id),
          );
        }
      }, "Failed to move resources");
      return keys.map(Tree.createHaulItem);
    }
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
    ).filter((k) => !Store.isMoreKey(k));
    nodesRef.current = new Map(nodes.map((node) => [haulKeyOf(node), node]));
    const dragged = [...nodesRef.current.keys()];
    const items = getResource(dragged).flatMap((res) => [
      Tree.createHaulItem(
        CoreScope.coreOf(res.key) == null ? resource.idToString(res.id) : res.key,
      ),
      ...resolveItem(res.id.type).haulItems(res, client),
    ]);
    // Another tier is on this Core, so an item of another Core stays in its tree.
    if (tier !== undefined && dragged.every((k) => CoreScope.coreOf(k) == null))
      items.push(createHaulItem(tier, resolveMoved(resolveTop(dragged))));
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
