// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access } from "@synnaxlabs/pluto";

import { useDelete, useRename, useRetrieve } from "@/feature/ethercat/master/queries";
import { ContextMenu } from "@/platform/context-menu";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

const useDeleteMaster = Tree.createUseDelete({
  type: "EtherCAT master",
  icon: "Logo.EtherCAT",
  description: "Deleting a master also deletes the slaves on its bus.",
  useUpdate: useDelete,
  convertKey: String,
});

const useRenameMaster = Tree.createUseRename({
  useUpdate: useRename,
  resourceID: ethercat.master.resourceID,
  convertKey: String,
});

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
  } = props;
  const resourceIDs = ids.map((id) => ethercat.master.resourceID(id.key));
  const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
  const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
  const handleDelete = useDeleteMaster(props);
  const resources = Tree.useResources(props.state, ids);
  const rename = useRenameMaster();
  if (ids.length === 0) return null;
  return (
    <ContextMenu.Menu>
      {hasUpdatePermission && ids.length === 1 && (
        <ContextMenu.RenameItem
          onClick={() => rename(resources[0])}
          shortcut={ContextMenu.RENAME_COMMAND}
        />
      )}
      {hasUpdatePermission && <Group.CreateFromSelectionItem {...props} />}
      <Menu.Divider />
      <Tree.CopyContextMenuItem resources={resources} />
      <Menu.Divider />
      {hasDeletePermission && <ContextMenu.DeleteItem onClick={handleDelete} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const Content = Tree.createStatusContent(useRetrieve);

const TreeItem = Tree.createItem({
  useRename: useRenameMaster,
  icon: <Icon.Logo.EtherCAT />,
  typeName: "EtherCAT master",
  children: ({ client, id }) => [
    Tree.createSource(
      client.ethercat.slaves,
      { where: { master: { eq: id.key } } },
      Tree.toResource("ethercat_slave"),
    ),
  ],
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { ethercat_master: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember(
  "ethercat_master",
  (c) => c.ethercat.masters,
);
