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
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { OPCUA } from "@/feature/opcua";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  describeResourceItem,
  findTreeRow,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

describeResourceItem("OPC UA server tree item", {
  noun: "server",
  typeName: "OPC UA server",
  items: OPCUA.TREE_ITEMS,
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
    member: OPCUA.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.opcua.servers.dispatch(
        key,
        opcua.server.set({ path: ["group"], value: group }),
      ),
  },
  extra: (renderTree) => {
    it("should offer read and write tasks from the context menu", async () => {
      const { name } = await renderTree();
      await openTreeRowContextMenu(name);
      await screen.findByText("Create read task");
      expect(screen.getByText("Create write task")).toBeTruthy();
    });

    it("should open the typed connect form from the context menu", async () => {
      const { name } = await renderTree();
      await openTreeRowContextMenu(name);
      const edit = await screen.findByText("Edit connection");
      // Opening the form suspends, so the click waits in act.
      await act(async () => fireEvent.click(edit));
      expect(await screen.findByDisplayValue(name)).toBeTruthy();
    });
  },
});

const client = createTestClient();

describe("OPC UA server tree row", () => {
  it("should show the endpoint of the server without its scheme", async () => {
    const rack = await client.racks.create({ name: uniqueName("opcua_rack") });
    const server = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("opcua_server"),
      connection: { endpoint: "opc.tcp://10.0.0.5:4840" },
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.opcua.servers,
            { where: { key: { eq: server.key } } },
            Tree.toResource("opcua_server"),
          ),
        ]),
        ...OPCUA.TREE_ITEMS,
      },
    });
    const row = await findTreeRow(server.name);
    await waitFor(() => expect(row.textContent).toContain("10.0.0.5:4840"));
    expect(row.textContent).not.toContain("opc.tcp://");
  });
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
    const { ContextMenu } = OPCUA.TREE_ITEMS.opcua_server;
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
