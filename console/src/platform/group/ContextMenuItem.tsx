// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Access } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CoreScope } from "@/platform/core-scope";
import { canHold, isScope } from "@/platform/group/member";

export interface ContextMenuItemProps extends Omit<Menu.ItemProps, "itemKey"> {
  ids: resource.ID[];
  rootID: resource.ID;
  shape: Tree.Shape;
}

export const ContextMenuItem = ({
  ids,
  shape,
  rootID,
  ...rest
}: ContextMenuItemProps): ReactElement | null => {
  const hasCreatePermission = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  if (!hasCreatePermission || !canGroupSelection(ids, shape, rootID)) return null;
  return (
    <Menu.Item itemKey="group" {...rest}>
      <Icon.Group />
      Move to new folder
    </Menu.Item>
  );
};

const canGroupSelection = (
  selection: resource.ID[],
  shape: Tree.Shape,
  rootID: resource.ID,
): boolean => {
  if (!isScope(rootID.type)) return false;
  // The device tree shows channels too, and only the channel tree has groups for them.
  if (!selection.every(({ type }) => canHold(rootID.type, type))) return false;
  const strIDs = selection.map((id) => resource.idToString(id));
  const filteredShape = Tree.filterShape(shape, (key) =>
    strIDs.includes(CoreScope.stripKey(key)),
  );
  return Tree.getAllNodesOfMinDepth(filteredShape).length > 0;
};
