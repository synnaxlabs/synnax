// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { Modbus } from "@/feature/modbus";
import { Tree } from "@/platform/tree";
import { describeResourceItem } from "@/platform/tree/testutil";

describeResourceItem("Modbus server tree item", {
  noun: "server",
  typeName: "Modbus server",
  items: Modbus.Server.TREE_ITEMS,
  resourceID: modbus.server.resourceID,
  createRack: async (client) =>
    await client.racks.create({ name: uniqueName("modbus_rack") }),
  create: async (client, rack) =>
    await client.modbus.servers.create({
      rack,
      name: uniqueName("modbus_server"),
      connection: { transport: "tcp", address: { host: "localhost", port: 502 } },
    }),
  source: (c, rack) =>
    Tree.createSource(
      c.modbus.servers,
      { where: { rack: { eq: rack } } },
      Tree.toResource("modbus_server"),
    ),
  rename: async (client, key, name) =>
    await client.modbus.servers.dispatch(
      key,
      modbus.server.set({ path: ["name"], value: name }),
    ),
  group: {
    member: Modbus.Server.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.modbus.servers.dispatch(
        key,
        modbus.server.set({ path: ["group"], value: group }),
      ),
  },
});
