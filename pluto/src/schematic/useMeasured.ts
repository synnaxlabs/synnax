// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type dimensions, type xy } from "@synnaxlabs/x";
import { useReactFlowStoreApi } from "@xyflow/react";
import { use } from "react";

import type { Group } from "@/schematic/group";
import { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import { Diagram } from "@/vis/diagram";

/** GAP is the space between nodes and a copy of them. */
const GAP = Diagram.snap.MAJOR_GRID;

/** Measured holds what only the diagram measures of each node. */
export interface Measured {
  /** portsOf returns the handles of a node and where they meet pipes. */
  portsOf: (node: string) => Diagram.Port[];
  /** sizeOf returns the size a node draws at, or null before it has one. */
  sizeOf: (node: string) => dimensions.Dimensions | null;
  /** centerOf returns the center of a node, or null before it has a size. */
  centerOf: (node: string) => xy.XY | null;
  /** boxOf returns the box that a node draws in, with its names and its frame, or null
   * before it has a size. */
  boxOf: Group.BoxOf;
  /** besideOf returns the shift that puts a copy of the nodes to their right, on the
   * grid. */
  besideOf: (nodes: readonly string[]) => xy.XY;
}

/** useMeasured reads what the diagram measures of each node when it is called. */
export const useMeasured = (): Measured => {
  const { nodesStore } = useReactFlowStoreApi();
  const keepout = use(Keepout.Context);
  const nodeOf = (key: string) => nodesStore.getState().nodeLookup.get(key);
  const sizeOf = (key: string): dimensions.Dimensions | null => {
    const { width, height } = nodeOf(key)?.measured ?? {};
    return width == null || height == null ? null : { width, height };
  };
  return {
    portsOf: (key) => {
      const node = nodeOf(key);
      return node == null ? [] : Diagram.portsOf(node.internals);
    },
    sizeOf,
    centerOf: (key) => {
      const node = nodeOf(key);
      const size = sizeOf(key);
      if (node == null || size == null) return null;
      const { x, y } = node.internals.positionAbsolute;
      return { x: x + size.width / 2, y: y + size.height / 2 };
    },
    boxOf: (key) => {
      const node = nodeOf(key);
      if (node == null || sizeOf(key) == null) return null;
      const body = Diagram.internalNodeBox(node);
      return Node.GroupBox.drawnBox({ box: body, reach: keepout?.extents().get(key) });
    },
    besideOf: (keys) => {
      const boxes = keys.flatMap((key) => {
        const node = nodeOf(key);
        return node == null ? [] : [Diagram.internalNodeBox(node)];
      });
      const width = boxes.length === 0 ? 0 : box.width(box.bound(boxes));
      const { GRID } = Diagram.snap;
      return { x: Math.ceil((width + GAP) / GRID) * GRID, y: 0 };
    },
  };
};
