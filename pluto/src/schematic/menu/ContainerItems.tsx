// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { dimensions, xy } from "@synnaxlabs/x";
import { useReactFlowStoreApi } from "@xyflow/react";
import type { ReactElement } from "react";

import type { ElementConfig } from "@/schematic/element";
import { Group } from "@/schematic/group";
import { useContext } from "@/schematic/menu/context";
import { Node } from "@/schematic/node";
import {
  useAllConfigs,
  useAllEdges,
  useAllNodes,
  useParentOf,
  useSingleDispatch,
} from "@/schematic/queries";

// convertible returns whether a box or a group box that is not a container draws the
// config.
const convertible = (config: ElementConfig | undefined): boolean =>
  config?.variant === "box" ||
  (config?.variant === Node.GroupBox.VARIANT &&
    config.wall == null &&
    !config.assembly);

/**
 * Convert to container, for one box or one group that is not a container, in edit
 * mode. The container keeps the size the box draws at, and takes in the parts whose
 * centers it holds. Renders nothing otherwise, and for a locked selection.
 */
export const ContainerItems = (): ReactElement | null => {
  const { editable, target, keys, locked } = useContext();
  const nodes = useAllNodes();
  const edges = useAllEdges();
  const configs = useAllConfigs();
  const parentOf = useParentOf();
  const dispatch = useSingleDispatch();
  const { nodesStore } = useReactFlowStoreApi();
  if (!editable || locked || (target !== "symbol" && target !== "group")) return null;
  const [unit] = Group.unitsOf(keys, parentOf, edges);
  const config = unit == null ? undefined : configs[unit];
  if (unit == null || !convertible(config)) return null;
  const handleClick = () => {
    const { nodeLookup } = nodesStore.getState();
    const sizeOf = (key: string): dimensions.Dimensions | null => {
      const { width, height } = nodeLookup.get(key)?.measured ?? {};
      return width == null || height == null ? null : { width, height };
    };
    const centerOf = (key: string): xy.XY | null => {
      const node = nodeLookup.get(key);
      const size = sizeOf(key);
      if (node == null || size == null) return null;
      const { x, y } = node.internals.positionAbsolute;
      return { x: x + size.width / 2, y: y + size.height / 2 };
    };
    const size = config?.variant === "box" ? config.dimensions : sizeOf(unit);
    if (size == null) return;
    const actions = Group.convertActions({ nodes, key: unit, size, centerOf });
    if (actions != null) dispatch(actions);
  };
  return (
    <Menu.Item itemKey="convertToContainer" onClick={handleClick}>
      <Icon.Box />
      Convert to container
    </Menu.Item>
  );
};
