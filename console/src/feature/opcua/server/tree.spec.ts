// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { Tree } from "@/platform/tree";
import {
  createResource,
  describeResourceItem,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

describeResourceItem("OPC UA server tree item", {
  noun: "server",
  typeName: "OPC UA server",
  items: OPCUA.Server.TREE_ITEMS,
  resourceID: opcua.server.resourceID,
  createRack: async (client) =>
    await client.racks.create({ name: uniqueName("opcua_rack") }),
  create: async (client, rack) =>
    await client.opcua.servers.create({
      rack,
      name: uniqueName("opcua_server"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    }),
  source: (c, rack) =>
    Tree.createSource(
      c.opcua.servers,
      { where: { rack: { eq: rack } } },
      Tree.toResource("opcua_server"),
    ),
  rename: async (client, key, name) =>
    await client.opcua.servers.dispatch(
      key,
      opcua.server.set({ path: ["name"], value: name }),
    ),
  group: {
    member: OPCUA.Server.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.opcua.servers.dispatch(
        key,
        opcua.server.set({ path: ["group"], value: group }),
      ),
  },
});

describe("OPC UA server tree context menu", () => {
  it("should copy the server as JSON", async () => {
    const client = createTestClient();
    const writeText = stubClipboardWriteText();
    const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
    const { ContextMenu } = OPCUA.Server.TREE_ITEMS.opcua_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(opcua.server.resourceID(server.key), server.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    expect(screen.queryByText("Copy link")).toBeNull();
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(String(writeText.mock.calls[0][0]))).toMatchObject({
      key: server.key,
      name: server.name,
    });
  });
});
