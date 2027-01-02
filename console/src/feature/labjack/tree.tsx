// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { labjack, query, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Synnax } from "@synnaxlabs/pluto";

import { Device } from "@/feature/labjack/device";
import { Task } from "@/feature/labjack/task";
import { ContextMenu } from "@/platform/context-menu";
import { Device as PlatformDevice } from "@/platform/device";
import { Group } from "@/platform/group";
import { Handle } from "@/platform/handle";
import { Tree } from "@/platform/tree";

const useDeleteDevice = PlatformDevice.createUseDelete({
  type: "LabJack device",
  icon: <Icon.Logo.LabJack />,
  useUpdate: Device.useDelete,
});

const useRenameDevice = Tree.createUseRename({
  useUpdate: Device.useRename,
  resourceID: labjack.device.resourceID,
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
  icon: "Logo.LabJack",
});

const ReadTaskItem = PlatformDevice.createTaskContextMenuItem({
  itemKey: "labjack.readTask",
  label: "Create read task",
  useCreate: Task.useCreateRead,
});

const WriteTaskItem = PlatformDevice.createTaskContextMenuItem({
  itemKey: "labjack.writeTask",
  label: "Create write task",
  useCreate: Task.useCreateWrite,
});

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
  const deviceKeys = [ids[0].key];
  const configureIfNeeded = () => {
    const dev = client?.labjack.devices.watch(ids[0].key).getCached();
    if (!query.isLive(dev) || dev.identifier === "")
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
          {hasCreateTaskPermission && (
            <>
              <ReadTaskItem deviceKeys={deviceKeys} beforeCreate={configureIfNeeded} />
              <WriteTaskItem deviceKeys={deviceKeys} beforeCreate={configureIfNeeded} />
              <Menu.Divider />
            </>
          )}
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

const Content = ({ resource, icon: _icon, ...rest }: Tree.ContentProps) => {
  const { data: device } = Device.useRetrieve({ key: resource.id.key });
  return (
    <PlatformDevice.TreeItemContent
      {...rest}
      resource={resource}
      logo={Device.HARDWARE.icon}
      deviceStatus={device?.status}
      location={device?.connection ?? ""}
      locationFormat={Device.HARDWARE.location}
      ports={
        device && (
          <PlatformDevice.FreePorts
            device={resource.id}
            portsOf={(tasks) => Task.devicePorts(device, tasks)}
            name={resource.name}
            usesOf={(port) => Task.portUses(device, port)}
          />
        )
      }
      renameable
    />
  );
};

const TreeItem = Tree.createItem({
  useRename: useRenameDevice,
  icon: <Icon.Logo.LabJack />,
  typeName: "LabJack device",
  haulItems: PlatformDevice.haulItems,
  children: PlatformDevice.listChannels,
  canDrop: PlatformDevice.canDropChannels,
  useDrop: PlatformDevice.useDropChannels,
  Content,
  ContextMenu: PlatformDevice.createTreeContextMenu({
    Menu: DeviceMenu,
    useRename: useRenameDevice,
    EditMenuItems: Group.CreateFromSelectionItem,
  }),
  Menu: DeviceMenu,
});

export const TREE_ITEMS = { labjack_device: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember(
  "labjack_device",
  (c) => c.labjack.devices,
);
