// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("HTTP server tree item", async () => {
  const rack = await client.racks.create({ name: uniqueName("http_rack") });
  const renderServerTree = async (): Promise<http.server.Server> => {
    const server = await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("http_server"),
      address: { host: "api.example.com" },
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.http.servers,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("http_server"),
          ),
        ]),
        ...HTTP.Server.TREE_ITEMS,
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
    await createTestClient().http.servers.dispatch(
      server.key,
      http.server.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should preview a dragged server with its type name", () => {
    const key = uuid.create();
    render(
      HTTP.Server.TREE_ITEMS.http_server.haulPreview({
        resource: createResource(http.server.resourceID(key), "Server A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Server A")).toBeTruthy();
    expect(screen.getByText("HTTP server")).toBeTruthy();
  });

  it("should list a server in its group", async () => {
    const g = await client.groups.create({
      parent: { type: "rack", key: String(rack.key) },
      name: uniqueName("group"),
    });
    const server = await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("http_server"),
      address: { host: "api.example.com" },
      group: g.key,
    });
    const children = HTTP.Server.GROUP_MEMBER.children(client, g.key);
    const { resources } = await children.retrieve();
    expect(resources.map(({ name }) => name)).toEqual([server.name]);
  });
});
