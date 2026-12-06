// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { type xy } from "@synnaxlabs/x";
import { useReactFlow, useReactFlowStoreApi } from "@xyflow/react";

import { usePinned } from "@/schematic/queries";
import { Diagram } from "@/vis/diagram";

/** BOX_SELECTOR matches the box around a selection, which covers its items. */
export const BOX_SELECTOR = ".react-flow__nodesselection";

const ITEM_SELECTOR = ".react-flow__node, .react-flow__edge";

/** Hits finds what sits under a point on the screen. */
export interface Hits {
  /** pinnedAt returns the topmost node that a lock holds under the point, or null. */
  pinnedAt: (client: xy.XY) => string | null;
  /**
   * itemAt returns the node or line that a press at the point would reach if the box
   * around a selection did not cover it, or null. It skips the items a lock holds:
   * pinnedAt finds those.
   */
  itemAt: (client: xy.XY) => string | null;
}

/**
 * useHits finds the items that a press does not reach: those under the box around a
 * selection, and those a lock holds, which take no pointer. Call it inside the diagram.
 */
export const useHits = (): Hits => {
  const store = useReactFlowStoreApi();
  const flow = useReactFlow();
  const pinnedRef = useSyncedRef(usePinned());

  const nodeAt = (client: xy.XY, keep: (key: string) => boolean): string | null =>
    Diagram.nodeAt(
      store.nodesStore.getState().nodeLookup.values(),
      flow.screenToFlowPosition(client),
      keep,
    );

  const itemAt = (client: xy.XY): string | null => {
    const under = document
      .elementsFromPoint(client.x, client.y)
      .find((el) => el.closest(BOX_SELECTOR) == null);
    const key = under?.closest(ITEM_SELECTOR)?.getAttribute("data-id") ?? null;
    return key == null || pinnedRef.current.has(key) ? null : key;
  };

  return {
    pinnedAt: (client) => nodeAt(client, (key) => pinnedRef.current.has(key)),
    itemAt,
  };
};
