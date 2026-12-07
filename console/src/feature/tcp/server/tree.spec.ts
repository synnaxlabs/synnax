// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tcp } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { TCP } from "@/feature/tcp";
import { createServer } from "@/feature/tcp/testutil";
import { Tree } from "@/platform/tree";
import { describeResourceItem } from "@/platform/tree/testutil";

describeResourceItem("TCP server tree item", {
  noun: "server",
  typeName: "TCP server",
  items: TCP.Server.TREE_ITEMS,
  resourceID: tcp.server.resourceID,
  createRack: async (client) =>
    await client.racks.create({ name: uniqueName("tcp_rack") }),
  create: createServer,
  source: (c, rack) =>
    Tree.createSource(
      c.tcp.servers,
      { where: { rack: { eq: rack } } },
      Tree.toResource("tcp_server"),
    ),
  rename: async (client, key, name) =>
    await client.tcp.servers.dispatch(
      key,
      tcp.server.set({ path: ["name"], value: name }),
    ),
});
