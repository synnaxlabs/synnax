// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { Group } from "@/schematic/group";
import { useContext } from "@/schematic/menu/context";
import { useAllConfigs, useAllNodes, useParentOf } from "@/schematic/queries";
import { Diagram } from "@/vis/diagram";

/**
 * Group, for several symbols that can group, and Ungroup, for a selection that holds a
 * group. Renders nothing otherwise, for a locked selection, and in view mode.
 */
export const GroupItems = (): ReactElement | null => {
  const { editable, target, keys, locked, group, ungroup } = useContext();
  const nodes = useAllNodes();
  const configs = useAllConfigs();
  const parentOf = useParentOf();
  if (!editable || locked) return null;
  const canGroup = target === "symbols" && Group.canGroup(keys, nodes, parentOf);
  const canUngroup = Group.canUngroup(keys, configs);
  if (!canGroup && !canUngroup) return null;
  return (
    <Diagram.Menu.GroupItems
      group={group}
      ungroup={ungroup}
      canGroup={canGroup}
      canUngroup={canUngroup}
    />
  );
};
