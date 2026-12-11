// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Port } from "@/feature/serial/port";
import { TASK_ITEMS } from "@/feature/serial/task/integration";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "Serial port",
  icon: <Icon.Serial />,
  resourceID: serial.port.resourceID,
  retrieve: async (client, key) => await client.serial.ports.retrieve({ key }),
  useRetrieve: Port.useRetrieve,
  useDelete: Port.useDelete,
  useConnectModal: Port.useConnectModal,
  location: { value: ({ path }) => path, format: Port.NETWORK.location },
  taskItems: TASK_ITEMS,
  linkable: true,
});

export const TREE_ITEMS = { serial_port: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("serial_port", (c) => c.serial.ports);
