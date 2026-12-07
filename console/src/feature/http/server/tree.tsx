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

import { Device as HTTPDevice } from "@/feature/http/device";
import { useConnectModal } from "@/feature/http/server/Connect";
import { useDelete, useRename, useRetrieve } from "@/feature/http/server/queries";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "HTTP server",
  icon: <Icon.Logo.HTTP />,
  resourceID: http.server.resourceID,
  retrieve: async (client, key) => await client.http.servers.retrieve({ key }),
  useRetrieve,
  useDelete,
  useRename,
  useConnectModal,
  linkable: true,
  location: {
    value: ({ address, basePath }) =>
      `${Device.formatAddress(address.host, address.port)}${basePath}`,
    format: HTTPDevice.NETWORK.location,
  },
});

export const TREE_ITEMS = { http_server: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("http_server", (c) => c.http.servers);
