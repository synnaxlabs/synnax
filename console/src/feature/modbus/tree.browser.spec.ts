// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("Modbus server tree context menu", async () => {
  const rack = await client.racks.create({ name: uniqueName("modbus_rack") });
  const createServer = async (): Promise<modbus.server.Server> =>
    await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection: { transport: "tcp", address: { host: "plc.local", port: 502 } },
    });

  it("should open the connect form from Edit connection", async () => {
    const server = await createServer();
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.modbus.servers,
            { where: { key: { eq: server.key } } },
            Tree.toResource("modbus_server"),
          ),
        ]),
        ...Modbus.TREE_ITEMS,
      },
    });
    await openTreeRowContextMenu(server.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => fireEvent.click(edit));
    expect(await screen.findByDisplayValue("plc.local")).toBeTruthy();
  });

  it("should offer read and write tasks for one server", async () => {
    const server = await createServer();
    const { ContextMenu } = Modbus.TREE_ITEMS.modbus_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(modbus.server.resourceID(server.key), server.name)],
    });
    await screen.findByText("Create read task");
    expect(screen.getByText("Create write task")).toBeTruthy();
  });

  it("should not offer Edit connection for several servers", async () => {
    const servers = [await createServer(), await createServer()];
    const { ContextMenu } = Modbus.TREE_ITEMS.modbus_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: servers.map((s) =>
        createResource(modbus.server.resourceID(s.key), s.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
    expect(screen.queryByText("Create read task")).toBeNull();
  });
});
