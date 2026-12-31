// Copyright 2026 Synnax Labs, Inc.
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
import { Access } from "@synnaxlabs/pluto";
import type { FC } from "react";

import { Device } from "@/feature/ni/device";
import { Task } from "@/feature/ni/task";
import { ContextMenu } from "@/platform/context-menu";
import { Device as PlatformDevice } from "@/platform/device";
import { Group } from "@/platform/group";
import { Handle } from "@/platform/handle";
import { Task as PlatformTask } from "@/platform/task";
import { Tree } from "@/platform/tree";

const useDeleteDevice = Tree.createUseDelete({
  type: "NI device",
  icon: "Logo.NI",
  useUpdate: Device.useDelete,
  convertKey: String,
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
  const deviceKeys = ids.map(({ key }) => key);
  const several = deviceKeys.length > 1;
  const devices = Device.useTypedByKeys(deviceKeys);
  if (ids.length === 0) return null;
  // The Core keeps a module that a chassis holds out of every group.
  const groupable =
    devices?.length === deviceKeys.length && devices.every((d) => d.chassis == null);
  // A task runs on one rack.
  const oneRack =
    devices?.length === deviceKeys.length &&
    new Set(devices.map(({ rack }) => rack)).size === 1;
  let taskItems = TASK_ITEMS;
  if (several) taskItems = oneRack ? TASK_ITEMS.filter((i) => i.multiDevice) : [];
  const configureIfNeeded = () => {
    const dev = props.client.ni.devices.watch(ids[0].key).getCached();
    if (!query.isLive(dev) || dev.identifier == null)
      configure({ deviceKey: ids[0].key, hardware: Device.HARDWARE });
  };
  return (
    <ContextMenu.Menu>
      {ids.length === 1 && (
        <>
          <ConfigureMenuItem
            {...props}
            onConfigure={(deviceKey) =>
              configure({ deviceKey, hardware: Device.HARDWARE })
            }
          />
          <ChangeIdentifierMenuItem {...props} />
          <ReplaceMenuItem {...props} />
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
      {hasUpdatePermission && ids.length === 1 && (
        <>
          <ContextMenu.RenameItem
            onClick={() => rename(resources[0])}
            shortcut={ContextMenu.RENAME_COMMAND}
          />
          <Handle.ChangeMenuItem id={ids[0]} />
        </>
      )}
      {hasUpdatePermission && groupable && <Group.CreateFromSelectionItem {...props} />}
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
  children: PlatformDevice.listChannels,
  canDrop: PlatformDevice.canDropChannels,
  useDrop: PlatformDevice.useDropChannels,
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { ni_device: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("ni_device", (c) => c.ni.devices);
