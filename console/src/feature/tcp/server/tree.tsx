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

import { Device as TCPDevice } from "@/feature/tcp/device";
import { useConnectModal } from "@/feature/tcp/server/Connect";
import { useDelete, useRename, useRetrieve } from "@/feature/tcp/server/queries";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "TCP server",
  icon: <Icon.Network />,
  resourceID: tcp.server.resourceID,
  retrieve: async (client, key) => await client.tcp.servers.retrieve({ key }),
  useRetrieve,
  useDelete,
  useConnectModal,
  useRename,
  linkable: true,
  location: {
    value: ({ address }) => Device.formatAddress(address.host, address.port),
    format: TCPDevice.NETWORK.location,
  },
});

export const TREE_ITEMS = { tcp_server: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("tcp_server", (c) => c.tcp.servers);
