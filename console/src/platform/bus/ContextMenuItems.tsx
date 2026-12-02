// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import type { FC } from "react";

import { Device } from "@/platform/device";
import type { Task } from "@/platform/task";

export interface CreateContextMenuItemsParams {
  /** Is the first word of the task types of the make, such as "tcp". */
  prefix: string;
  useCreateRead: Task.UseCreate;
}

/**
 * Returns the context menu items of a device of the make: edit the connection, and
 * create a read task on the device.
 */
export const createContextMenuItems = ({
  prefix,
  useCreateRead,
}: CreateContextMenuItemsParams): FC<Device.ContextMenuItemsProps> => {
  const items = [
    Device.createTaskContextMenuItem({
      itemKey: `${prefix}.readTask`,
      label: "Create read task",
      useCreate: useCreateRead,
    }),
  ];
  const ContextMenuItems = (props: Device.ContextMenuItemsProps) => (
    <>
      <Device.EditConnectionMenuItem {...props} />
      <Menu.Divider />
      <Device.TaskContextMenuItems {...props} items={items} />
    </>
  );
  return ContextMenuItems;
};
