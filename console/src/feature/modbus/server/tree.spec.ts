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
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("Modbus server tree item", async () => {
  const rack = await client.racks.create({ name: uniqueName("modbus_rack") });
  const renderServerTree = async (): Promise<modbus.server.Server> => {
    const server = await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection: { transport: "tcp", address: { host: "localhost", port: 502 } },
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.modbus.servers,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("modbus_server"),
          ),
        ]),
        ...Modbus.Server.TREE_ITEMS,
      },
    });
    return server;
  };

  it("should list the server on the rack", async () => {
    const { name } = await renderServerTree();
    expect(await findTreeRow(name)).not.toBeNull();
  });

  it("should show a rename from another client", async () => {
    const server = await renderServerTree();
    await findTreeRow(server.name);
    const renamed = uniqueName("renamed");
    await createTestClient().modbus.servers.dispatch(
      server.key,
      modbus.server.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should preview a dragged server with its type name", () => {
    const key = uuid.create();
    render(
      Modbus.Server.TREE_ITEMS.modbus_server.haulPreview({
        resource: createResource(modbus.server.resourceID(key), "Server A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Server A")).toBeTruthy();
    expect(screen.getByText("Modbus server")).toBeTruthy();
  });
});
