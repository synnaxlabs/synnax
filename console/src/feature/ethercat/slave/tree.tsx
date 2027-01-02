// Copyright 2027 Synnax Labs, Inc.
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

const useDeleteSlave = Device.createUseDelete({
  type: "EtherCAT slave",
  icon: <Icon.Logo.EtherCAT />,
  useUpdate: useDelete,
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

const SlaveMenu: Tree.Menu = ({ resources, onRename, editMenuItems }) => {
  const ids = resources.map(({ id }) => id);
  const { rename } = Tree.useMenuCommands();
  const selection = { ids };
  const hasUpdatePermission = Access.useUpdateGranted(ids);
  const hasDeletePermission = Access.useDeleteGranted(ids);
  const handleDelete = useDeleteSlave(resources);
  const configure = Device.useConfigureModal();
  return (
    <ContextMenu.Menu>
      <ContextMenuItems
        selection={selection}
        onConfigure={(deviceKey) => configure({ deviceKey, hardware: HARDWARE })}
      />
      {ids.length === 1 && (
        <>
          <ChangeIdentifierMenuItem selection={selection} />
          <ReplaceMenuItem selection={selection} />
          <Menu.Divider />
        </>
      )}
      {hasUpdatePermission && ids.length === 1 && onRename != null && (
        <>
          <ContextMenu.RenameItem
            onClick={() => onRename(resources[0])}
            shortcut={rename}
          />
          <Handle.ChangeMenuItem id={ids[0]} />
        </>
      )}
      {hasUpdatePermission && editMenuItems}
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
  haulItems: Device.haulItems,
  linkable: true,
  children: Device.listChannels,
  canDrop: Device.canDropChannels,
  useDrop: Device.useDropChannels,
  Content,
  ContextMenu: Device.createTreeContextMenu({
    Menu: SlaveMenu,
    useRename: useRenameSlave,
  }),
  Menu: SlaveMenu,
});

export const TREE_ITEMS = { ethercat_slave: TreeItem } satisfies Tree.Items;
