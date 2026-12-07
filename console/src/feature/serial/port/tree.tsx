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

import { Device as SerialDevice } from "@/feature/serial/device";
import { useConnectModal } from "@/feature/serial/port/Connect";
import { useDelete, useRetrieve } from "@/feature/serial/port/queries";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "Serial port",
  icon: <Icon.Serial />,
  resourceID: serial.port.resourceID,
  retrieve: async (client, key) => await client.serial.ports.retrieve({ key }),
  useRetrieve,
  useDelete,
  useConnectModal,
  linkable: true,
  location: { value: ({ path }) => path, format: SerialDevice.NETWORK.location },
});

export const TREE_ITEMS = { serial_port: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("serial_port", (c) => c.serial.ports);
