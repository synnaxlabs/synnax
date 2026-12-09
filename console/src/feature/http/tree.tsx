// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Server } from "@/feature/http/server";
import { Task } from "@/feature/http/task";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "HTTP server",
  icon: <Icon.Logo.HTTP />,
  resourceID: http.server.resourceID,
  retrieve: async (client, key) => await client.http.servers.retrieve({ key }),
  useRetrieve: Server.useRetrieve,
  useDelete: Server.useDelete,
  useRename: Server.useRename,
  useConnectModal: Server.useConnectModal,
  taskItems: [
    Device.createTaskContextMenuItem({
      itemKey: "http.readTask",
      label: "Create read task",
      useCreate: Task.useCreateRead,
    }),
    Device.createTaskContextMenuItem({
      itemKey: "http.writeTask",
      label: "Create write task",
      useCreate: Task.useCreateWrite,
    }),
  ],
  linkable: true,
  location: {
    value: ({ address, basePath }) =>
      `${Device.formatAddress(address.host, address.port)}${basePath}`,
    format: Server.NETWORK.location,
  },
});

export const TREE_ITEMS = { http_server: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("http_server", (c) => c.http.servers);
