// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tcp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { TCP } from "@/feature/tcp";
import { createServer } from "@/feature/tcp/testutil";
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

const client = createTestClient();

describe("TCP server tree context menu", async () => {
  const rack = await client.racks.create({ name: uniqueName("tcp_rack") });

  it("should open the connect form from Edit connection", async () => {
    const server = await createServer(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.tcp.servers,
            { where: { key: { eq: server.key } } },
            Tree.toResource("tcp_server"),
          ),
        ]),
        ...TCP.Server.TREE_ITEMS,
      },
    });
    await openTreeRowContextMenu(server.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => fireEvent.click(edit));
    expect(await screen.findByDisplayValue("127.0.0.1")).toBeTruthy();
  });

  it("should not offer Edit connection for several servers", async () => {
    const servers = [
      await createServer(client, rack.key),
      await createServer(client, rack.key),
    ];
    const { ContextMenu } = TCP.Server.TREE_ITEMS.tcp_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: servers.map((s) =>
        createResource(tcp.server.resourceID(s.key), s.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
  });
});

describe("TCP server tree row", () => {
  it("should show the address of the server", async () => {
    const rack = await client.racks.create({ name: uniqueName("tcp_rack") });
    const server = await client.tcp.servers.create({
      rack: rack.key,
      name: uniqueName("tcp_server"),
      address: { host: "fe80::1", port: 5030 },
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.tcp.servers,
            { where: { key: { eq: server.key } } },
            Tree.toResource("tcp_server"),
          ),
        ]),
        ...TCP.Server.TREE_ITEMS,
      },
    });
    const row = await findTreeRow(server.name);
    await waitFor(() => expect(row.textContent).toContain("[fe80::1]:5030"));
  });
});
