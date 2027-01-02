// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Server } from "@/feature/modbus/server";
import { Task } from "@/feature/modbus/task";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "Modbus server",
  icon: <Icon.Logo.Modbus />,
  resourceID: modbus.server.resourceID,
  retrieve: async (client, key) => await client.modbus.servers.retrieve({ key }),
  useRetrieve: Server.useRetrieve,
  useDelete: Server.useDelete,
  useRename: Server.useRename,
  useConnectModal: Server.useConnectModal,
  taskItems: [
    Device.createTaskContextMenuItem({
      itemKey: "modbus.readTask",
      label: "Create read task",
      useCreate: Task.useCreateRead,
    }),
    Device.createTaskContextMenuItem({
      itemKey: "modbus.writeTask",
      label: "Create write task",
      useCreate: Task.useCreateWrite,
    }),
  ],
  linkable: true,
  children: Device.listChannels,
  canDrop: Device.canDropChannels,
  useDrop: Device.useDropChannels,
  location: {
    value: ({ connection }) =>
      connection.transport === "rtu"
        ? connection.serialPort
        : Device.formatAddress(connection.address.host, connection.address.port),
    format: Server.NETWORK.location,
  },
});

export const TREE_ITEMS = { modbus_server: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember(
  "modbus_server",
  (c) => c.modbus.servers,
);
