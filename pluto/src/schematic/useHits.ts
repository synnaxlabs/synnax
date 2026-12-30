// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import type { xy } from "@synnaxlabs/x";
import { useReactFlow, useReactFlowStoreApi } from "@xyflow/react";

import { Group } from "@/schematic/group";
import { usePinned, useRead } from "@/schematic/queries";
import { Diagram } from "@/vis/diagram";

/**
 * Hits finds what sits under a point on the screen that a press does not reach: the
 * items under the box around a selection, and those a lock holds, which take no
 * pointer.
 */
export interface Hits {
  /**
   * itemAt returns the node or line that a press at the point would reach if the box
   * around a selection did not cover it, or null. It skips the items a lock holds:
   * pinnedAt finds those.
   */
  itemAt: (client: xy.XY) => string | null;
  /** nodeInBox returns the node under a point in the box around a selection, or null
   * when the target of the press is not in the box. */
  nodeInBox: (target: Element | null, client: xy.XY) => string | null;
  /**
   * pinnedAt returns the topmost node that a lock holds under the point, or null. It
   * counts when the press hit the canvas (a null hit), or the box of a group that holds
   * the node.
   */
  pinnedAt: (client: xy.XY, hit: string | null) => string | null;
  /** pointedAt returns the node that the arrange keys act on when React Flow reports
   * none under the pointer: one that a lock holds, or one in the box. */
  pointedAt: (client: xy.XY, hit: string | null) => string | null;
}

/** useHits returns the {@link Hits} of the diagram around the caller. */
export const useHits = (): Hits => {
  const store = useReactFlowStoreApi();
  const flow = useReactFlow();
  const read = useRead();
  const pinnedRef = useSyncedRef(usePinned());

  const itemAt = (client: xy.XY): string | null => {
    const key = Diagram.itemUnder(client)?.getAttribute("data-id") ?? null;
    return key == null || pinnedRef.current.has(key) ? null : key;
  };

  const nodeInBox = (target: Element | null, client: xy.XY): string | null => {
    if (target?.closest(Diagram.BOX_SELECTOR) == null) return null;
    const key = itemAt(client);
    return key != null && store.nodesStore.getState().nodeLookup.has(key) ? key : null;
  };

  const pinnedAt = (client: xy.XY, hit: string | null): string | null => {
    const key = Diagram.nodeAt(
      store.nodesStore.getState().nodeLookup.values(),
      flow.screenToFlowPosition(client),
      (key) => pinnedRef.current.has(key),
    );
    if (key == null || key === hit) return null;
    const parentOf = Group.buildParentOf(read()?.nodes ?? []);
    return hit == null || Group.isInside(key, hit, parentOf) ? key : null;
  };

  const pointedAt = (client: xy.XY, hit: string | null): string | null =>
    pinnedAt(client, hit) ??
    (hit == null
      ? nodeInBox(document.elementFromPoint(client.x, client.y), client)
      : null);

  return { itemAt, nodeInBox, pinnedAt, pointedAt };
};
