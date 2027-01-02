// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Server } from "@/feature/opcua/server";
import { Task } from "@/feature/opcua/task";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "OPC UA server",
  icon: <Icon.Logo.OPCUA />,
  resourceID: opcua.server.resourceID,
  retrieve: async (client, key) => await client.opcua.servers.retrieve({ key }),
  useRetrieve: Server.useRetrieve,
  useDelete: Server.useDelete,
  useRename: Server.useRename,
  useConnectModal: Server.useConnectModal,
  children: Device.listChannels,
  canDrop: Device.canDropChannels,
  useDrop: Device.useDropChannels,
  location: {
    value: ({ connection }) => connection.endpoint,
    format: Server.NETWORK.location,
  },
  taskItems: [
    Device.createTaskContextMenuItem({
      itemKey: "opc.readTask",
      label: "Create read task",
      useCreate: Task.useCreateRead,
    }),
    Device.createTaskContextMenuItem({
      itemKey: "opc.writeTask",
      label: "Create write task",
      useCreate: Task.useCreateWrite,
    }),
  ],
});

export const TREE_ITEMS = { opcua_server: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember("opcua_server", (c) => c.opcua.servers);
