// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tcp } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Server } from "@/feature/tcp/server";
import { TASK_ITEMS } from "@/feature/tcp/task/integration";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "TCP server",
  icon: <Icon.Network />,
  resourceID: tcp.server.resourceID,
  retrieve: async (client, key) => await client.tcp.servers.retrieve({ key }),
  useRetrieve: Server.useRetrieve,
  useDelete: Server.useDelete,
  useConnectModal: Server.useConnectModal,
  useRename: Server.useRename,
  taskItems: TASK_ITEMS,
  linkable: true,
  location: {
    value: ({ address }) => Device.formatAddress(address.host, address.port),
    format: Server.NETWORK.location,
  },
});

export const TREE_ITEMS = { tcp_server: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("tcp_server", (c) => c.tcp.servers);
