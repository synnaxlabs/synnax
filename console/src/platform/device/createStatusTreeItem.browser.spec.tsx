// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua, query, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Flux } from "@synnaxlabs/pluto";
import { verbs } from "@synnaxlabs/x";
import { assertDefined, expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { createTestClientWithGrants } from "@/testutil";

const client = createTestClient();

const { useUpdate: useDelete } = Flux.createUpdate<string | string[]>({
  name: "Spec device",
  verbs: verbs.DELETE,
  update: async ({ data }) => data,
});

const { useResult: useServer } = Flux.createRetrieve<
  { key: string },
  opcua.server.Server
>({
  name: "Spec server",
  retrieve: async ({ client, query }) => await client.opcua.servers.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.opcua.servers.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.opcua.servers.watch(query).getCached(),
});

const SpecTaskItem: Device.TaskContextMenuItem = Object.assign(
  ({ deviceKey }: Device.TaskContextMenuItemProps) => (
    <span>Create spec task on {deviceKey}</span>
  ),
  { itemKey: "spec.task" },
);

const { ContextMenu } = Device.createStatusTreeItem({
  typeName: "Spec device",
  icon: <Icon.Device />,
  resourceID: opcua.server.resourceID,
  useRetrieve: () => ({}),
  useDelete,
  taskItems: [SpecTaskItem],
  location: { value: () => "" },
});

describe("Device.createStatusTreeItem", () => {
  it("should offer the task items for one resource", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(opcua.server.resourceID("one"), "One")],
    });
    expect(await screen.findByText("Create spec task on one")).toBeTruthy();
  });

  it("should not offer the task items for several resources", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [
        createResource(opcua.server.resourceID("one"), "One"),
        createResource(opcua.server.resourceID("two"), "Two"),
      ],
    });
    await screen.findByText("Delete");
    expect(screen.queryByText(/Create spec task/)).toBeNull();
  });

  it("should offer the task items to a user who can create tasks", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client: await createTestClientWithGrants(client, {
        retrieve: [opcua.server.TYPE_RESOURCE_ID],
        create: [task.TYPE_RESOURCE_ID],
      }),
      resources: [createResource(opcua.server.resourceID("one"), "One")],
    });
    expect(await screen.findByText("Create spec task on one")).toBeTruthy();
  });

  it("should not offer the task items to a user who cannot create tasks", async () => {
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client: await createTestClientWithGrants(client, {
        retrieve: [opcua.server.TYPE_RESOURCE_ID],
        delete: [opcua.server.TYPE_RESOURCE_ID],
      }),
      resources: [createResource(opcua.server.resourceID("one"), "One")],
    });
    await screen.findByText("Delete");
    await expectAlways(() => expect(screen.queryByText(/Create spec task/)).toBeNull());
  });

  it("should show the location of the record in the format given", async () => {
    const rack = await client.racks.create({ name: uniqueName("rack") });
    const dev = await client.opcua.servers.create({
      rack: rack.key,
      name: uniqueName("server"),
      connection: { endpoint: "opc.tcp://10.0.0.5:4840" },
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.opcua.servers,
            query.keysRequest([dev.key]),
            Tree.toResource("opcua_server"),
          ),
        ]),
        opcua_server: Device.createStatusTreeItem({
          typeName: "Server",
          icon: <Icon.Logo.OPCUA />,
          resourceID: opcua.server.resourceID,
          useRetrieve: useServer,
          useDelete,
          location: {
            value: ({ connection }) => connection.endpoint,
            format: { shape: "address", hiddenSchemes: ["opc.tcp://"] },
          },
        }),
      },
    });
    const row = await findTreeRow(dev.name);
    await waitFor(() => expect(row.textContent).toContain("10.0.0.5:4840"));
    expect(row.textContent).not.toContain("opc.tcp://");
  });
});
