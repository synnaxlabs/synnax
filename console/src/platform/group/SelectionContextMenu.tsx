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
import { Impact } from "@/platform/impact";
import { Tree } from "@/platform/tree";

/** The menu for a tree selection of more than one resource type. */
export const SelectionContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids, top },
    state,
  } = props;
  const hasUpdatePermission = Access.useUpdateGranted(ids);
  const resources = Tree.useResources(state, ids);
  const handleDelete = Tree.useDeleteSelection(props);
  // The tree lists an NI module on its rack, so only the NI device menu, which reads
  // the chassis of each device, can tell whether a module may sit in a group.
  const groupable = !ids.some(({ type }) => type === "ni_device");
  return (
    <ContextMenu.Menu>
      {hasUpdatePermission && groupable && (
        <>
          <CreateFromSelectionItem {...props} />
          <Impact.MoveToTierItem ids={top} />
          <Menu.Divider />
        </>
      )}
      <Tree.CopyContextMenuItem resources={resources} />
      <Menu.Divider />
      {handleDelete != null && (
        <>
          <ContextMenu.DeleteItem onClick={handleDelete} />
          <Menu.Divider />
        </>
      )}
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};
