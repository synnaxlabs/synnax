// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { websocket } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Server } from "@/feature/websocket/server";
import { TASK_ITEMS } from "@/feature/websocket/task/integration";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: Server.NETWORK.title,
  icon: <Icon.Network />,
  resourceID: websocket.server.resourceID,
  retrieve: async (client, key) => await client.websocket.servers.retrieve({ key }),
  useRetrieve: Server.useRetrieve,
  useDelete: Server.useDelete,
  useConnectModal: Server.useConnectModal,
  useRename: Server.useRename,
  taskItems: TASK_ITEMS,
  linkable: true,
  children: Device.listChannels,
  location: { value: Server.formatLocation, format: Server.NETWORK.location },
});

export const TREE_ITEMS = { websocket_server: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember(
  "websocket_server",
  (c) => c.websocket.servers,
);
