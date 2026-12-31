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
  return (
    <>
      {canGroup && (
        <Menu.Item itemKey="group" onClick={group} shortcut={Diagram.GROUP_COMMAND}>
          <Icon.Group />
          Group
        </Menu.Item>
      )}
      {Group.canUngroup(keys, configs) && (
        <Menu.Item
          itemKey="ungroup"
          onClick={ungroup}
          shortcut={Diagram.UNGROUP_COMMAND}
        >
          <Icon.Ungroup />
          Ungroup
        </Menu.Item>
      )}
    </>
  );
};
