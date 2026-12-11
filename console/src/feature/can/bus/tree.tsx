// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { useConnectModal } from "@/feature/can/bus/Connect";
import { useDelete, useRename, useRetrieve } from "@/feature/can/bus/queries";
import { Device as CANDevice } from "@/feature/can/device";
import { Device } from "@/platform/device";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "CAN bus",
  icon: <Icon.CAN />,
  resourceID: can.bus.resourceID,
  retrieve: async (client, key) => await client.can.buses.retrieve({ key }),
  useRetrieve,
  useDelete,
  useRename,
  useConnectModal,
  linkable: true,
  location: {
    value: ({ interface: iface }) => iface,
    format: CANDevice.NETWORK.location,
  },
});

export const TREE_ITEMS = { can_bus: TreeItem } satisfies Tree.Items;
