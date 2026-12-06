// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { xy } from "@synnaxlabs/x";
import { useReactFlow, useReactFlowStoreApi } from "@xyflow/react";

import { Edge } from "@/schematic/edge";
import { usePinned } from "@/schematic/queries";
import { Diagram } from "@/vis/diagram";

/**
 * LINE_REACH is how near, in screen pixels, a press must be to take a line: half the
 * press zone that `Segmented.css` gives a line, so the box takes the same presses.
 */
const LINE_REACH = 9;

/** BOX_SELECTOR matches the box around a selection, which covers its items. */
export const BOX_SELECTOR = ".react-flow__nodesselection";

/** Hits finds what sits under a point on the screen. */
export interface Hits {
  /** pinnedAt returns the topmost node that a lock holds under the point, or null. */
  pinnedAt: (client: xy.XY) => string | null;
  /**
   * itemAt returns the node, or else the nearest line, under a point in the box around
   * a selection, or null. The box covers them, so it finds them by position. It skips
   * the items a lock holds: pinnedAt finds those.
   */
  itemAt: (client: xy.XY) => string | null;
}

/**
 * useHits finds the items that a press does not reach: those under the box around a
 * selection, and those a lock holds, which take no pointer. Call it inside the diagram.
 */
export const useHits = (lines: Edge.Lines.Store): Hits => {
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
    const free = (key: string): boolean => !pinnedRef.current.has(key);
    const node = nodeAt(client, free);
    if (node != null) return node;
    const at = flow.screenToFlowPosition(client);
    const zoom = flow.getZoom();
    let item: string | null = null;
    let near = Infinity;
    for (const line of lines.get()) {
      if (!free(line.key)) continue;
      const hit = Edge.Path.nearest(line.points, at);
      if (hit == null) continue;
      const d = xy.distance(Edge.Path.pointAt(line.points, hit.at), at);
      const reach = Math.max(line.width / 2 + 2, LINE_REACH / zoom);
      if (d <= reach && d < near) {
        near = d;
        item = line.key;
      }
    }
    return item;
  };

  return {
    pinnedAt: (client) => nodeAt(client, (key) => pinnedRef.current.has(key)),
    itemAt,
  };
};
