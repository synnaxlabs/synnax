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

import { ContextMenuItems } from "@/feature/ethercat/ContextMenuItems";
import { HARDWARE } from "@/feature/ethercat/device/hardware";
import { ADAPTER } from "@/feature/ethercat/slave/hardware";
import { useDelete, useRename, useRetrieve } from "@/feature/ethercat/slave/queries";
import { ContextMenu } from "@/platform/context-menu";
import { Device } from "@/platform/device";
import { Handle } from "@/platform/handle";
import { Tree } from "@/platform/tree";

const useDeleteSlave = Tree.createUseDelete({
  type: "EtherCAT slave",
  icon: "Logo.EtherCAT",
  useUpdate: useDelete,
  convertKey: String,
});

const useRenameSlave = Tree.createUseRename({
  useUpdate: useRename,
  resourceID: ethercat.slave.resourceID,
  convertKey: String,
});

const ReplaceMenuItem = Device.createReplaceMenuItem({
  adapter: ADAPTER,
  hardware: HARDWARE,
});

const ChangeIdentifierMenuItem = Device.createChangeIdentifierMenuItem({
  adapter: ADAPTER,
  icon: "Logo.EtherCAT",
});

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
  } = props;
  const resourceIDs = ids.map((id) => ethercat.slave.resourceID(id.key));
  const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
  const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
  const handleDelete = useDeleteSlave(props);
  const resources = Tree.useResources(props.state, ids);
  const rename = useRenameSlave();
  const configure = Device.useConfigureModal();
  if (ids.length === 0) return null;
  return (
    <ContextMenu.Menu>
      <ContextMenuItems
        {...props}
        onConfigure={(deviceKey) => configure({ deviceKey, hardware: HARDWARE })}
      />
      {ids.length === 1 && (
        <>
          <ChangeIdentifierMenuItem {...props} />
          <ReplaceMenuItem {...props} />
          <Menu.Divider />
        </>
      )}
      {hasUpdatePermission && ids.length === 1 && (
        <>
          <ContextMenu.RenameItem
            onClick={() => rename(resources[0])}
            shortcut={ContextMenu.RENAME_COMMAND}
          />
          <Handle.ChangeMenuItem id={ids[0]} />
        </>
      )}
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
  useRename: useRenameSlave,
  icon: <Icon.Logo.EtherCAT />,
  typeName: "EtherCAT slave",
  linkable: true,
  children: Device.listChannels,
  canDrop: Device.canDropChannels,
  useDrop: Device.useDropChannels,
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { ethercat_slave: TreeItem } satisfies Tree.Items;
