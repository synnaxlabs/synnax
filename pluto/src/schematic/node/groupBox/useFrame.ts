// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";
import { type NodesStore, useEqualSelector, useNodesStore } from "@xyflow/react";

import { Keepout } from "@/schematic/keepout";
import { type Config, isLaidOut } from "@/schematic/node/groupBox/config";
import { Held, Parents, useMembers } from "@/schematic/node/groupBox/context";
import {
  fitsNames,
  type Frame,
  frameOf,
  labelOf,
  withIconRoom,
} from "@/schematic/node/groupBox/frame";
import { drawnBox, type Item, type Part } from "@/schematic/node/groupBox/slots";
import { Diagram } from "@/vis/diagram";

export interface UseFrameParams {
  nodeKey: string;
  config: Config;
  name: string;
}

export interface UseFrameReturn extends Frame {
  /** measuring is true until the canvas has the size of the label. */
  measuring: boolean;
}

/**
 * useFrame returns the frame of a group around what its parts draw now, or null while
 * the canvas does not hold the group.
 */
export const useFrame = ({
  nodeKey,
  config,
  name,
}: UseFrameParams): UseFrameReturn | null => {
  const members = useMembers(nodeKey);
  const groups = new Set(Parents.useEntries().values());
  const extents = Keepout.useExtents();
  const held = new Set(Held.useMembers().map(String));
  const label = extents?.get(nodeKey)?.label;
  const measuring = extents != null && label == null && labelOf(config, name) !== "";
  const laidOut = isLaidOut(config);
  const names = fitsNames(config);
  const frame = useNodesStore(
    useEqualSelector((s: NodesStore): Frame | null => {
      const self = s.nodeLookup.get(nodeKey);
      if (self == null) return null;
      const parts: Item[] = [];
      for (const key of members) {
        const node = s.nodeLookup.get(key);
        if (node?.measured.width == null) continue;
        const body = Diagram.internalNodeBox(node);
        const extent = extents?.get(key);
        // A tee has no extent. It is part of its lines, so a layout gives it no place.
        if (laidOut && extents != null && extent == null) continue;
        const icon = laidOut ? extent?.icon : undefined;
        const reach = names ? withIconRoom(extent, icon) : undefined;
        const part: Part = { box: body, reach };
        // A group lines up by its frame, as its layout places it.
        parts.push({ key, ...(groups.has(key) ? { box: drawnBox(part) } : part) });
      }
      const position = self.internals.positionAbsolute;
      return frameOf({ config, name, position, parts, label, held });
    }, deep.equal),
  );
  return frame == null ? null : { ...frame, measuring };
};
