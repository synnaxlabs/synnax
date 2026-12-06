// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus, status, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Access, Status } from "@synnaxlabs/pluto";

import { Server } from "@/feature/modbus/server";
import { Task } from "@/feature/modbus/task";
import { ContextMenu } from "@/platform/context-menu";
import { Device as PlatformDevice } from "@/platform/device";
import { Tree } from "@/platform/tree";

const useDeleteServer = Tree.createUseDelete({
  type: "Modbus server",
  useUpdate: Server.useDelete,
  convertKey: String,
});

const TASK_ITEMS = [
  PlatformDevice.createTaskContextMenuItem({
    itemKey: "modbus.readTask",
    label: "Create read task",
    useCreate: Task.useCreateRead,
  }),
  PlatformDevice.createTaskContextMenuItem({
    itemKey: "modbus.writeTask",
    label: "Create write task",
    useCreate: Task.useCreateWrite,
  }),
];

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
  } = props;
  const resourceIDs = ids.map((id) => modbus.server.resourceID(id.key));
  const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
  const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
  const hasCreateTaskPermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
  const handleDelete = useDeleteServer(props);
  const resources = Tree.useResources(props.state, ids);
  const connect = Server.useConnectModal();
  if (ids.length === 0) return null;
  const deviceKeys = [ids[0].key];
  return (
    <ContextMenu.Menu>
      {ids.length === 1 && (
        <>
          {hasUpdatePermission && (
            <Menu.Item
              itemKey="editConnection"
              onClick={() => void connect({ deviceKey: ids[0].key })}
            >
              <Icon.Edit />
              Edit connection
            </Menu.Item>
          )}
          <Menu.Divider />
          {hasCreateTaskPermission && (
            <>
              {TASK_ITEMS.map((Item) => (
                <Item
                  key={Item.itemKey}
                  deviceKeys={deviceKeys}
                  beforeCreate={() => {}}
                />
              ))}
              <Menu.Divider />
            </>
          )}
        </>
      )}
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
  const { data: server } = Server.useRetrieve({ key: resource.id.key });
  const highlight = Tree.useHighlight();
  return (
    <PTree.Item {...rest}>
      <Flex.Box x grow align="center">
        <Icon.Logo.Modbus />
        <Text.Text
          id={List.itemNameID(itemKey)}
          overflow="fade"
          status={status.keepVariants(server?.status?.variant, "disabled")}
          highlight={highlight}
        >
          {resource.name}
        </Text.Text>
        <Tree.MatchGroup id={resource.id} />
      </Flex.Box>
      <Status.Indicator status={server?.status} />
    </PTree.Item>
  );
};

const TreeItem = Tree.createItem({
  icon: <Icon.Logo.Modbus />,
  typeName: "Modbus server",
  linkable: true,
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { modbus_server: TreeItem } satisfies Tree.Items;
