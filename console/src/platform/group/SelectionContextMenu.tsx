// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import { Access } from "@synnaxlabs/pluto";

import { ContextMenu } from "@/platform/context-menu";
import { CreateFromSelectionItem } from "@/platform/group/CreateFromSelectionItem";
import { Tree } from "@/platform/tree";

/** The menu for a tree selection of more than one resource type. */
export const SelectionContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
    state,
  } = props;
  const hasUpdatePermission = Access.useUpdateGranted(ids);
  const resources = Tree.useResources(state, ids);
  return (
    <ContextMenu.Menu>
      {hasUpdatePermission && (
        <>
          <CreateFromSelectionItem {...props} />
          <Menu.Divider />
        </>
      )}
      <Tree.CopyContextMenuItem resources={resources} />
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};
