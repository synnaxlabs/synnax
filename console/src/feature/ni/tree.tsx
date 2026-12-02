// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, query, status, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Access, Status } from "@synnaxlabs/pluto";

import { Device } from "@/feature/ni/device";
import { Task } from "@/feature/ni/task";
import { ContextMenu } from "@/platform/context-menu";
import { Device as PlatformDevice } from "@/platform/device";
import { Tree } from "@/platform/tree";

const useDeleteDevice = Tree.createUseDelete({
  type: "NI device",
  useUpdate: Device.useDelete,
  convertKey: String,
});

const useRenameDevice = Tree.createUseRename({
  useUpdate: Device.useRename,
  resourceID: ni.device.resourceID,
  convertKey: String,
});

const ConfigureMenuItem = PlatformDevice.createConfigureMenuItem(Device.TYPED_ADAPTER);

const ChangeIdentifierMenuItem = PlatformDevice.createChangeIdentifierMenuItem({
  adapter: Device.TYPED_ADAPTER,
  icon: "Logo.NI",
});

const TASK_ITEMS = [
  PlatformDevice.createTaskContextMenuItem({
    itemKey: "ni.analogReadTask",
    label: "Create analog read task",
    useCreate: Task.useCreateAnalogRead,
  }),
  PlatformDevice.createTaskContextMenuItem({
    itemKey: "ni.analogWriteTask",
    label: "Create analog write task",
    useCreate: Task.useCreateAnalogWrite,
  }),
  PlatformDevice.createTaskContextMenuItem({
    itemKey: "ni.counterReadTask",
    label: "Create counter read task",
    useCreate: Task.useCreateCounterRead,
  }),
  PlatformDevice.createTaskContextMenuItem({
    itemKey: "ni.digitalReadTask",
    label: "Create digital read task",
    useCreate: Task.useCreateDigitalRead,
  }),
  PlatformDevice.createTaskContextMenuItem({
    itemKey: "ni.digitalWriteTask",
    label: "Create digital write task",
    useCreate: Task.useCreateDigitalWrite,
  }),
];

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
  } = props;
  const resourceIDs = ids.map((id) => ni.device.resourceID(id.key));
  const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
  const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
  const handleDelete = useDeleteDevice(props);
  const resources = Tree.useResources(props.state, ids);
  const rename = useRenameDevice();
  const hasCreateTaskPermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
  const configure = PlatformDevice.useConfigureModal();
  if (ids.length === 0) return null;
  const deviceKeys = [ids[0].key];
  const configureIfNeeded = () => {
    const dev = props.client.ni.devices.watch(ids[0].key).getCached();
    if (!query.isLive(dev) || dev.identifier == null)
      configure({ deviceKey: ids[0].key, hardware: Device.TYPED_HARDWARE });
  };
  return (
    <ContextMenu.Menu>
      {ids.length === 1 && (
        <>
          <ConfigureMenuItem
            {...props}
            onConfigure={(deviceKey) =>
              configure({ deviceKey, hardware: Device.TYPED_HARDWARE })
            }
          />
          <ChangeIdentifierMenuItem {...props} />
          <Menu.Divider />
          {hasCreateTaskPermission && (
            <>
              {TASK_ITEMS.map((Item) => (
                <Item
                  key={Item.itemKey}
                  deviceKeys={deviceKeys}
                  beforeCreate={configureIfNeeded}
                />
              ))}
              <Menu.Divider />
            </>
          )}
        </>
      )}
      {hasUpdatePermission && ids.length === 1 && (
        <ContextMenu.RenameItem
          onClick={() => rename(resources[0])}
          triggerIndicator={ContextMenu.RENAME_TRIGGER}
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
  const { data: device } = Device.useRetrieve({ key: resource.id.key });
  const highlight = Tree.useHighlight();
  return (
    <PTree.Item {...rest}>
      <Flex.Box x grow align="center">
        <Icon.Logo.NI />
        <Text.MaybeEditable
          id={List.itemNameID(itemKey)}
          allowDoubleClick={false}
          value={resource.name}
          onChange
          overflow="fade"
          status={status.keepVariants(device?.status?.variant, "disabled")}
          highlight={highlight}
        />
        <Tree.MatchGroup id={resource.id} />
      </Flex.Box>
      <Status.Indicator status={device?.status} />
    </PTree.Item>
  );
};

const TreeItem = Tree.createItem({
  useRename: useRenameDevice,
  icon: <Icon.Logo.NI />,
  typeName: "NI device",
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { ni_device: TreeItem } satisfies Tree.Items;
