// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/groupBox/groupBox.css";

import type { schematic } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import type { xy } from "@synnaxlabs/x";
import { type NodesStore, useEqualSelector, useNodesStore } from "@xyflow/react";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { PADDING, TOP_PADDING } from "@/schematic/node/groupBox/config";
import { Wall } from "@/schematic/node/groupBox/Wall";

export interface PrimitiveProps {
  nodeKey: string;
  members: string[];
  /** wall makes the box a container of the wall's size, which draws the wall. */
  wall?: schematic.Wall;
  /** name is the name of the group, which a container draws above its wall. */
  name?: string;
  /** position is where the group sits in its diagram. */
  position?: xy.XY;
  className?: string;
}

interface Size {
  width: number;
  height: number;
}

// Fitted renders the box of a group, sized from its members' rendered bounds.
const Fitted = ({
  nodeKey,
  members,
  className,
}: Omit<PrimitiveProps, "wall" | "name" | "position">): ReactElement => {
  const size = useNodesStore(
    useEqualSelector(
      (s: NodesStore): Size => {
        const self = s.nodeLookup.get(nodeKey);
        let maxX = -Infinity;
        let maxY = -Infinity;
        for (const m of members) {
          const node = s.nodeLookup.get(m);
          if (node == null) continue;
          const { x, y } = node.internals.positionAbsolute;
          maxX = Math.max(maxX, x + (node.measured.width ?? 0));
          maxY = Math.max(maxY, y + (node.measured.height ?? 0));
        }
        if (self == null || maxX === -Infinity)
          return { width: 2 * PADDING, height: TOP_PADDING + PADDING };
        const { x, y } = self.internals.positionAbsolute;
        return { width: maxX - x + PADDING, height: maxY - y + PADDING };
      },
      (a, b) => a.width === b.width && a.height === b.height,
    ),
  );
  return (
    <div
      className={CSS.cls(className, CSS.B("group-box"))}
      style={{ width: size.width, height: size.height }}
    />
  );
};

/**
 * Primitive renders the group's box. A group sizes it from the members' rendered
 * bounds rather than stored state, and a container from its wall. A container draws
 * its name above its wall, as a symbol draws its label.
 */
export const Primitive = ({
  wall,
  name = "",
  position,
  className,
  nodeKey,
  ...rest
}: PrimitiveProps): ReactElement =>
  wall == null ? (
    <Fitted className={className} nodeKey={nodeKey} {...rest} />
  ) : (
    <div
      className={CSS.cls(className, CSS.B("group-box"))}
      style={{ width: wall.dimensions.width, height: wall.dimensions.height }}
    >
      <Wall wall={wall} nodeKey={nodeKey} position={position} />
      {name !== "" && (
        <Text.Text level="h5" className={CSS.BE("group-box", "name")}>
          {name}
        </Text.Text>
      )}
    </div>
  );
