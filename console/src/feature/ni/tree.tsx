// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, query, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Synnax } from "@synnaxlabs/pluto";
import type { FC } from "react";

import { Device } from "@/feature/ni/device";
import { Task } from "@/feature/ni/task";
import { ContextMenu } from "@/platform/context-menu";
import { Device as PlatformDevice } from "@/platform/device";
import { Group } from "@/platform/group";
import { Handle } from "@/platform/handle";
import { Task as PlatformTask } from "@/platform/task";
import { Tree } from "@/platform/tree";

const useDeleteDevice = PlatformDevice.createUseDelete({
  type: "NI device",
  icon: <Icon.Logo.NI />,
  useUpdate: Device.useDelete,
});

const useRenameDevice = Tree.createUseRename({
  useUpdate: Device.useRename,
  resourceID: ni.device.resourceID,
  convertKey: String,
});

const ConfigureMenuItem = PlatformDevice.createConfigureMenuItem(Device.ADAPTER);

const ReplaceMenuItem = PlatformDevice.createReplaceMenuItem({
  adapter: Device.ADAPTER,
  hardware: Device.HARDWARE,
  refit: { source: Task.SOURCE_CONFIG, plan: Device.planReplace },
});

const ChangeIdentifierMenuItem = PlatformDevice.createChangeIdentifierMenuItem({
  adapter: Device.ADAPTER,
  icon: "Logo.NI",
});

interface TaskItemConfig {
  itemKey: string;
  label: string;
  useCreate: PlatformTask.UseCreate;
  /** Whether the item creates one task for several devices on one rack. */
  multiDevice: boolean;
}

interface TaskItemProps {
  deviceKeys: ni.device.Key[];
  /** Runs before the item creates a task for one device. */
  beforeCreate: () => void;
}

interface TaskItem extends FC<TaskItemProps> {
  itemKey: string;
  multiDevice: boolean;
}

const createTaskItem = ({
  itemKey,
  label,
  useCreate,
  multiDevice,
}: TaskItemConfig): TaskItem => {
  const Item: TaskItem = ({ deviceKeys, beforeCreate }) => {
    const handleError = Status.useErrorHandler();
    const createTask = useCreate();
    const { updateAsync: configureMany } = Device.useConfigureMany();
    const handleClick = () => {
      if (deviceKeys.length === 1) {
        beforeCreate();
        createTask({ deviceKey: deviceKeys[0] });
        return;
      }
      handleError(async () => {
        if (await configureMany(deviceKeys)) createTask({ deviceKeys });
      }, "Failed to create task");
    };
    return (
      <PlatformTask.CreateMenuItem itemKey={itemKey} onClick={handleClick}>
        {label}
      </PlatformTask.CreateMenuItem>
    );
  };
  Item.itemKey = itemKey;
  Item.multiDevice = multiDevice;
  return Item;
};

const TASK_ITEMS = [
  createTaskItem({
    itemKey: "ni.analogReadTask",
    label: "Create analog read task",
    useCreate: Task.useCreateAnalogRead,
    multiDevice: true,
  }),
  createTaskItem({
    itemKey: "ni.analogWriteTask",
    label: "Create analog write task",
    useCreate: Task.useCreateAnalogWrite,
    multiDevice: false,
  }),
  createTaskItem({
    itemKey: "ni.counterReadTask",
    label: "Create counter read task",
    useCreate: Task.useCreateCounterRead,
    multiDevice: true,
  }),
  createTaskItem({
    itemKey: "ni.digitalReadTask",
    label: "Create digital read task",
    useCreate: Task.useCreateDigitalRead,
    multiDevice: false,
  }),
  createTaskItem({
    itemKey: "ni.digitalWriteTask",
    label: "Create digital write task",
    useCreate: Task.useCreateDigitalWrite,
    multiDevice: false,
  }),
];

const DeviceMenu: Tree.Menu = ({ resources, onRename, editMenuItems }) => {
  const client = Synnax.use();
  const ids = resources.map(({ id }) => id);
  const { rename } = Tree.useMenuCommands();
  const selection = { ids };
  const hasUpdatePermission = Access.useUpdateGranted(ids);
  const hasDeletePermission = Access.useDeleteGranted(ids);
  const handleDelete = useDeleteDevice(resources);
  const hasCreateTaskPermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
  const configure = PlatformDevice.useConfigureModal();
  const deviceKeys = ids.map(({ key }) => key);
  const several = deviceKeys.length > 1;
  const devices = Device.useTypedByKeys(deviceKeys);
  // A task runs on one rack.
  const oneRack =
    devices?.length === deviceKeys.length &&
    new Set(devices.map(({ rack }) => rack)).size === 1;
  let taskItems = TASK_ITEMS;
  if (several) taskItems = oneRack ? TASK_ITEMS.filter((i) => i.multiDevice) : [];
  const configureIfNeeded = () => {
    const dev = client?.ni.devices.watch(ids[0].key).getCached();
    if (!query.isLive(dev) || dev.identifier == null)
      configure({ deviceKey: ids[0].key, hardware: Device.HARDWARE });
  };
  return (
    <ContextMenu.Menu>
      {ids.length === 1 && (
        <>
          <ConfigureMenuItem
            selection={selection}
            onConfigure={(deviceKey) =>
              configure({ deviceKey, hardware: Device.HARDWARE })
            }
          />
          <ChangeIdentifierMenuItem selection={selection} />
          <ReplaceMenuItem selection={selection} />
          <Menu.Divider />
        </>
      )}
      {hasCreateTaskPermission && taskItems.length > 0 && (
        <>
          {taskItems.map((Item) => (
            <Item
              key={Item.itemKey}
              deviceKeys={deviceKeys}
              beforeCreate={configureIfNeeded}
            />
          ))}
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

const FolderItem = (props: Tree.ContextMenuProps) => {
  const deviceKeys = props.selection.ids.map(({ key }) => key);
  const devices = Device.useTypedByKeys(deviceKeys);
  // The Core keeps a module that a chassis holds out of every group.
  const groupable =
    devices?.length === deviceKeys.length && devices.every((d) => d.chassis == null);
  return groupable ? <Group.CreateFromSelectionItem {...props} /> : null;
};

const Content = ({ resource, icon: _icon, ...rest }: Tree.ContentProps) => {
  const { data: device } = Device.useRetrieve({ key: resource.id.key });
  return (
    <PlatformDevice.TreeItemContent
      {...rest}
      resource={resource}
      logo={Device.HARDWARE.icon}
      deviceStatus={device?.status}
      location={device?.alias ?? ""}
      locationFormat={Device.HARDWARE.location}
      ports={
        device && (
          <PlatformDevice.FreePorts
            device={resource.id}
            portsOf={(tasks) => Task.devicePorts(device, tasks)}
            name={resource.name}
            usesOf={(port) => Task.portUses(Device.toView(device), port)}
          />
        )
      }
      renameable
    />
  );
};

const TreeItem = Tree.createItem({
  useRename: useRenameDevice,
  icon: <Icon.Logo.NI />,
  typeName: "NI device",
  haulItems: PlatformDevice.haulItems,
  children: PlatformDevice.listChannels,
  canDrop: PlatformDevice.canDropChannels,
  useDrop: PlatformDevice.useDropChannels,
  Content,
  ContextMenu: PlatformDevice.createTreeContextMenu({
    Menu: DeviceMenu,
    useRename: useRenameDevice,
    EditMenuItems: FolderItem,
  }),
  Menu: DeviceMenu,
});

export const TREE_ITEMS = { ni_device: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("ni_device", (c) => c.ni.devices);
