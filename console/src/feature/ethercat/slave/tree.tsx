// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, status } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Access, Status } from "@synnaxlabs/pluto";

import { ContextMenuItems } from "@/feature/ethercat/ContextMenuItems";
import { HARDWARE } from "@/feature/ethercat/device/hardware";
import { ADAPTER } from "@/feature/ethercat/slave/hardware";
import { useDelete, useRename, useRetrieve } from "@/feature/ethercat/slave/queries";
import { ContextMenu } from "@/platform/context-menu";
import { Device as PlatformDevice } from "@/platform/device";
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

const ChangeIdentifierMenuItem = PlatformDevice.createChangeIdentifierMenuItem({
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
  const configure = PlatformDevice.useConfigureModal();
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
          <Menu.Divider />
        </>
      )}
      {hasUpdatePermission && ids.length === 1 && (
        <ContextMenu.RenameItem
          onClick={() => rename(resources[0])}
          shortcut={ContextMenu.RENAME_COMMAND}
        />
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

const Content = ({ resource, icon: _icon, ...rest }: Tree.ContentProps) => {
  const { itemKey } = rest;
  const { data: slave } = useRetrieve({ key: resource.id.key });
  const highlight = Tree.useHighlight();
  return (
    <PTree.Item {...rest}>
      <Flex.Box x grow align="center">
        <Icon.Logo.EtherCAT />
        <Text.MaybeEditable
          id={List.itemNameID(itemKey)}
          allowDoubleClick={false}
          value={resource.name}
          onChange
          overflow="fade"
          status={status.keepVariants(slave?.status?.variant, "disabled")}
          highlight={highlight}
        />
        <Tree.MatchGroup id={resource.id} />
      </Flex.Box>
      <Status.Indicator status={slave?.status} />
    </PTree.Item>
  );
};

const TreeItem = Tree.createItem({
  useRename: useRenameSlave,
  icon: <Icon.Logo.EtherCAT />,
  typeName: "EtherCAT slave",
  haulItems: PlatformDevice.haulItems,
  linkable: true,
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { ethercat_slave: TreeItem } satisfies Tree.Items;
