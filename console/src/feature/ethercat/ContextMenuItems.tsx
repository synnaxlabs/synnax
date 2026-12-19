// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Access } from "@synnaxlabs/pluto";
import { unique } from "@synnaxlabs/x";

import { Device } from "@/feature/ethercat/device";
import { useRetrieveMultiple } from "@/feature/ethercat/slave/queries";
import { Task } from "@/feature/ethercat/task";
import type { Device as PlatformDevice } from "@/platform/device";
import { Task as PlatformTask } from "@/platform/task";

interface ConfigureItemProps extends Pick<
  PlatformDevice.ContextMenuItemsProps,
  "onConfigure"
> {
  slaveKey: ethercat.slave.Key;
}

const ConfigureItem = ({ slaveKey, onConfigure }: ConfigureItemProps) => (
  <Menu.Item itemKey="ethercat.configure" onClick={() => onConfigure(slaveKey)}>
    <Icon.Hardware />
    Configure
  </Menu.Item>
);

interface CreateTaskItemProps extends Pick<
  PlatformDevice.ContextMenuItemsProps,
  "onConfigure"
> {
  slaves: ethercat.slave.Slave[];
}

interface CreateTaskItemConfig {
  itemKey: string;
  label: string;
  useCreate: PlatformTask.UseCreate;
}

/**
 * Builds the item that creates a task on the slaves. One slave that is not configured
 * opens its configure form first; several get free identifiers first.
 */
const createTaskItem = ({ itemKey, label, useCreate }: CreateTaskItemConfig) => {
  const Item = ({ slaves, onConfigure }: CreateTaskItemProps) => {
    const handleError = Status.useErrorHandler();
    const createTask = useCreate();
    const { updateAsync: configureMany } = Device.useConfigureMany();
    const handleClick = () => {
      const deviceKeys = slaves.map(({ key }) => key);
      if (slaves.length > 1) {
        handleError(async () => {
          if (await configureMany({ keys: deviceKeys })) createTask({ deviceKeys });
        }, "Failed to create task");
        return;
      }
      if (!Device.isConfigured(slaves[0])) onConfigure(slaves[0].key);
      createTask({ deviceKeys });
    };
    return (
      <PlatformTask.CreateMenuItem itemKey={itemKey} onClick={handleClick}>
        {label}
      </PlatformTask.CreateMenuItem>
    );
  };
  return Item;
};

const TASK_ITEMS = [
  {
    itemKey: "ethercat.readTask",
    Item: createTaskItem({
      itemKey: "ethercat.readTask",
      label: "Create read task",
      useCreate: Task.useCreateRead,
    }),
    side: "inputs",
  },
  {
    itemKey: "ethercat.writeTask",
    Item: createTaskItem({
      itemKey: "ethercat.writeTask",
      label: "Create write task",
      useCreate: Task.useCreateWrite,
    }),
    side: "outputs",
  },
] as const;

export const ContextMenuItems = (props: PlatformDevice.ContextMenuItemsProps) => {
  const keys = props.selection.ids.map((id) => id.key);
  const hasUpdatePermission = Access.useUpdateGranted(
    keys.map((key) => ethercat.slave.resourceID(key)),
  );
  const hasCreatePermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
  const { update: toggleEnabled } = Device.useToggleEnabled();
  const slaves =
    useRetrieveMultiple(keys.length === 0 ? null : { where: { key: { in: keys } } })
      .data ?? [];
  const disabledCount = slaves.filter(({ disabled }) => disabled).length;
  // A task takes only the slaves with entries on its side, all on one bus.
  const usedOn = (side: Task.PDOType) => {
    const used = slaves.filter(({ pdos }) => pdos[side].length > 0);
    return unique.unique(used.map(({ master }) => master)).length === 1 ? used : [];
  };
  const taskItems = hasCreatePermission
    ? TASK_ITEMS.flatMap((item) => {
        const used = usedOn(item.side);
        return used.length === 0 ? [] : [{ ...item, slaves: used }];
      })
    : [];
  return (
    <>
      {hasUpdatePermission && keys.length === 1 && (
        <ConfigureItem slaveKey={keys[0]} onConfigure={props.onConfigure} />
      )}
      <Menu.Divider />
      {taskItems.length > 0 && (
        <>
          {taskItems.map(({ itemKey, Item, slaves: used }) => (
            <Item key={itemKey} slaves={used} onConfigure={props.onConfigure} />
          ))}
          <Menu.Divider />
        </>
      )}
      {hasUpdatePermission && disabledCount < slaves.length && (
        <Menu.Item
          itemKey="ethercat.disable"
          onClick={() => toggleEnabled({ keys, enabled: false })}
        >
          <Icon.Disable />
          Disable
        </Menu.Item>
      )}
      {hasUpdatePermission && disabledCount > 0 && (
        <Menu.Item
          itemKey="ethercat.enable"
          onClick={() => toggleEnabled({ keys, enabled: true })}
        >
          <Icon.Enable />
          Enable
        </Menu.Item>
      )}
    </>
  );
};
