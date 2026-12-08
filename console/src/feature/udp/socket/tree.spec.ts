// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";

import { UDP } from "@/feature/udp";
import { createRack, createTypedSocket } from "@/feature/udp/testutil";
import { Tree } from "@/platform/tree";
import { describeResourceItem } from "@/platform/tree/testutil";

describeResourceItem("UDP socket tree item", {
  noun: "socket",
  typeName: "UDP socket",
  items: UDP.Socket.TREE_ITEMS,
  resourceID: udp.socket.resourceID,
  createRack,
  create: async (client, rack) => await createTypedSocket(client, rack),
  source: (c, rack) =>
    Tree.createSource(
      c.udp.sockets,
      { where: { rack: { eq: rack } } },
      Tree.toResource("udp_socket"),
    ),
  rename: async (client, key, name) =>
    await client.udp.sockets.dispatch(
      key,
      udp.socket.set({ path: ["name"], value: name }),
    ),
});
