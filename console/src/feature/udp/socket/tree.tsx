// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Device as UDPDevice } from "@/feature/udp/device";
import { useConnectModal } from "@/feature/udp/socket/Connect";
import { useDelete, useRename, useRetrieve } from "@/feature/udp/socket/queries";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "UDP socket",
  icon: <Icon.Network />,
  resourceID: udp.socket.resourceID,
  retrieve: async (client, key) => await client.udp.sockets.retrieve({ key }),
  useRetrieve,
  linkable: true,
  useDelete,
  useRename,
  useConnectModal,
  location: {
    value: ({ local, remote }) =>
      remote == null
        ? Device.formatAddress(local.host ?? "", local.port)
        : Device.formatAddress(remote.host, remote.port),
    format: UDPDevice.NETWORK.location,
  },
});

export const TREE_ITEMS = { udp_socket: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("udp_socket", (c) => c.udp.sockets);
