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

import { useConnectModal } from "@/feature/udp/socket/Connect";
import { useDelete, useRename, useRetrieve } from "@/feature/udp/socket/queries";
import { Device } from "@/platform/device";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "UDP socket",
  icon: <Icon.Network />,
  resourceID: udp.socket.resourceID,
  useRetrieve,
  useDelete,
  useRename,
  useConnectModal,
});

export const TREE_ITEMS = { udp_socket: TreeItem } satisfies Tree.Items;
