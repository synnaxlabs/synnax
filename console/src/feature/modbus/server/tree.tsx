// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Device as ModbusDevice } from "@/feature/modbus/device";
import { useConnectModal } from "@/feature/modbus/server/Connect";
import { useDelete, useRename, useRetrieve } from "@/feature/modbus/server/queries";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "Modbus server",
  icon: <Icon.Logo.Modbus />,
  resourceID: modbus.server.resourceID,
  retrieve: async (client, key) => await client.modbus.servers.retrieve({ key }),
  useRetrieve,
  useDelete,
  useRename,
  useConnectModal,
  linkable: true,
  location: {
    value: ({ connection }) =>
      connection.transport === "rtu"
        ? connection.serialPort
        : Device.formatAddress(connection.address.host, connection.address.port),
    format: ModbusDevice.NETWORK.location,
  },
});

export const TREE_ITEMS = { modbus_server: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember(
  "modbus_server",
  (c) => c.modbus.servers,
);
