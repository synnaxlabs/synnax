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
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { WebSocket } from "@/feature/websocket";
import { createServer } from "@/feature/websocket/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import { createTestStore, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

const renderTree = async (key: websocket.server.Key) =>
  await renderLiveTree({
    client,
    root: HOST_ID,
    items: {
      ...createHostItems((c) => [
        Tree.createSource(
          c.websocket.servers,
          { where: { key: { eq: key } } },
          Tree.toResource("websocket_server"),
        ),
      ]),
      ...WebSocket.TREE_ITEMS,
    },
  });

describe("WebSocket server tree context menu", async () => {
  const rack = await client.racks.create({ name: uniqueName("websocket_rack") });

  it("should open the connect form from Edit connection", async () => {
    const server = await createServer(client, rack.key);
    await renderTree(server.key);
    await openTreeRowContextMenu(server.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => fireEvent.click(edit));
    expect(await screen.findByDisplayValue("127.0.0.1")).toBeTruthy();
  });

  it("should offer read and write tasks for one server", async () => {
    const server = await createServer(client, rack.key);
    const { ContextMenu } = WebSocket.TREE_ITEMS.websocket_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(websocket.server.resourceID(server.key), server.name)],
    });
    await screen.findByText("Create read task");
    expect(screen.getByText("Create write task")).toBeTruthy();
  });

  it.each(["read", "write"])(
    "should create a %s task draft bound to the server from its menu",
    async (verb) => {
      const server = await createServer(client, rack.key);
      const { ContextMenu } = WebSocket.TREE_ITEMS.websocket_server;
      assertDefined(ContextMenu);
      const store = await createTestStore();
      await renderTreeContextMenu(ContextMenu, {
        client,
        store,
        resources: [
          createResource(websocket.server.resourceID(server.key), server.name),
        ],
      });
      const proj = await client.projects.create({ name: uniqueName("proj") });
      store.dispatch(Session.Project.select(proj.key));
      fireEvent.click(await screen.findByText(`Create ${verb} task`));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      const created = await client.tasks.retrieve({ key: tab.resource.key });
      expect(created.type).toBe(`websocket_${verb}`);
      expect(created.config).toMatchObject({ device: server.key });
    },
  );

  it("should not offer Edit connection for several servers", async () => {
    const servers = [
      await createServer(client, rack.key),
      await createServer(client, rack.key),
    ];
    const { ContextMenu } = WebSocket.TREE_ITEMS.websocket_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: servers.map((s) =>
        createResource(websocket.server.resourceID(s.key), s.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
    expect(screen.queryByText("Create read task")).toBeNull();
  });
});

describe("WebSocket server tree row", () => {
  it("should show the address and path of the server without the scheme", async () => {
    const rack = await client.racks.create({ name: uniqueName("websocket_rack") });
    const server = await client.websocket.servers.create({
      rack: rack.key,
      name: uniqueName("websocket_server"),
      address: { host: "fe80::1", port: 8765 },
      path: "/stream",
    });
    await renderTree(server.key);
    const row = await findTreeRow(server.name);
    await waitFor(() => expect(row.textContent).toContain("[fe80::1]:8765/stream"));
    expect(row.textContent).not.toContain("wss://");
  });
});
