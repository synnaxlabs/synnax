// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, deep } from "@synnaxlabs/x";
import { type NodesStore, useEqualSelector, useNodesStore } from "@xyflow/react";

import { Keepout } from "@/schematic/keepout";
import { type Config, isLaidOut } from "@/schematic/node/groupBox/config";
import {
  Held,
  Parents,
  seenIn,
  Unseen,
  useMembers,
} from "@/schematic/node/groupBox/context";
import {
  fitsNames,
  type Frame,
  frameOf,
  labelOf,
  withIconRoom,
} from "@/schematic/node/groupBox/frame";
import { drawnBox, type Item, partIn } from "@/schematic/node/groupBox/slots";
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
  const parentOf = Parents.useEntries();
  const groups = new Set(parentOf.values());
  const unseen = new Set(Unseen.useMembers().map(String));
  const seen = new Map(
    members.flatMap((k) => (unseen.has(k) ? [[k, seenIn(k, parentOf, unseen)]] : [])),
  );
  const extents = Keepout.useExtents();
  // A tee has no extent. It is part of its lines, so a layout gives it no place.
  const isTee = (key: string): boolean => extents != null && !extents.has(key);
  const held = new Set(Held.useMembers().map(String));
  const label = extents?.get(nodeKey)?.label;
  const measuring = extents != null && label == null && labelOf(config, name) !== "";
  const laidOut = isLaidOut(config);
  const names = fitsNames(config);
  const frame = useNodesStore(
    useEqualSelector((s: NodesStore): Frame | null => {
      const self = s.nodeLookup.get(nodeKey);
      if (self == null) return null;
      // The box of a group is its frame, which holds the names of its parts.
      const boxOf = (key: string): box.Box | null => {
        const node = s.nodeLookup.get(key);
        if (node?.measured.width == null) return null;
        const body = Diagram.internalNodeBox(node);
        return groups.has(key)
          ? drawnBox({ box: body, reach: extents?.get(key) })
          : body;
      };
      const parts: Item[] = [];
      for (const key of members) {
        const b = boxOf(key);
        if (b == null) continue;
        if (laidOut && isTee(key)) continue;
        const extent = extents?.get(key);
        if (groups.has(key)) {
          const bodies = (seen.get(key) ?? []).flatMap((k) =>
            isTee(k) ? [] : (boxOf(k) ?? []),
          );
          parts.push({
            key,
            ...(bodies.length > 0 ? partIn(b, box.bound(bodies)) : { box: b }),
          });
          continue;
        }
        const icon = laidOut ? extent?.icon : undefined;
        parts.push({
          key,
          box: b,
          reach: names ? withIconRoom(extent, icon) : undefined,
          tee: isTee(key),
        });
      }
      const position = self.internals.positionAbsolute;
      return frameOf({ config, name, position, parts, label, held });
    }, deep.equal),
  );
  return frame == null ? null : { ...frame, measuring };
};
