// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FC } from "react";

import { Tree } from "@/platform/tree";

export interface CreateTreeContextMenuParams {
  /** The menu of the devices on every surface. */
  Menu: Tree.Menu;
  /** Renames a device in place. Without it, the menu has no Rename. */
  useRename?: () => (device: Tree.Resource) => void;
  /** An item that only a tree has, such as Move to new folder. */
  TreeItem?: FC<Tree.ContextMenuProps>;
}

/** Returns the menu of the devices in a tree, with the items that need the tree. */
export const createTreeContextMenu = ({
  Menu,
  useRename,
  TreeItem,
}: CreateTreeContextMenuParams): Tree.ContextMenu => {
  const useOnRename = useRename ?? (() => undefined);
  const TreeContextMenu: Tree.ContextMenu = (props) => {
    const {
      selection: { ids },
      state,
    } = props;
    const resources = Tree.useResources(state, ids);
    const rename = useOnRename();
    if (ids.length === 0) return null;
    return (
      <Menu
        resources={resources}
        onRename={rename}
        editMenuItems={TreeItem != null && <TreeItem {...props} />}
      />
    );
  };
  return TreeContextMenu;
};
