// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { websocket } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { WebSocket } from "@/feature/websocket";
import { createServer } from "@/feature/websocket/testutil";
import { Tree } from "@/platform/tree";
import {
  createResource,
  describeResourceItem,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

describeResourceItem("WebSocket server tree item", {
  noun: "server",
  typeName: "WebSocket server",
  items: WebSocket.TREE_ITEMS,
  resourceID: websocket.server.resourceID,
  createRack: async (client) =>
    await client.racks.create({ name: uniqueName("websocket_rack") }),
  create: createServer,
  source: (c, rack) =>
    Tree.createSource(
      c.websocket.servers,
      { where: { rack: { eq: rack } } },
      Tree.toResource("websocket_server"),
    ),
  rename: async (client, key, name) =>
    await client.websocket.servers.dispatch(
      key,
      websocket.server.set({ path: ["name"], value: name }),
    ),
  group: {
    member: WebSocket.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.websocket.servers.dispatch(
        key,
        websocket.server.set({ path: ["group"], value: group }),
      ),
  },
});

describe("WebSocket server tree context menu", () => {
  it("should copy the server as JSON", async () => {
    const client = createTestClient();
    const writeText = stubClipboardWriteText();
    const rack = await client.racks.create({ name: uniqueName("websocket_rack") });
    const server = await createServer(client, rack.key);
    const { ContextMenu } = WebSocket.TREE_ITEMS.websocket_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(websocket.server.resourceID(server.key), server.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(String(writeText.mock.calls[0][0]))).toMatchObject({
      key: server.key,
      name: server.name,
    });
  });
});
