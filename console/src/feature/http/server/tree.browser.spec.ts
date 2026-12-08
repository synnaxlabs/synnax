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
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";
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

describe("HTTP server tree context menu", async () => {
  const rack = await client.racks.create({ name: uniqueName("http_rack") });
  const createServer = async (): Promise<http.server.Server> =>
    await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("http_server"),
      address: { host: "plc.local" },
    });

  it("should open the connect form from Edit connection", async () => {
    const server = await createServer();
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.http.servers,
            { where: { key: { eq: server.key } } },
            Tree.toResource("http_server"),
          ),
        ]),
        ...HTTP.Server.TREE_ITEMS,
      },
    });
    await openTreeRowContextMenu(server.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => {
      fireEvent.click(edit);
    });
    expect(await screen.findByDisplayValue("plc.local")).toBeTruthy();
  });

  it("should not offer Edit connection for several servers", async () => {
    const servers = [await createServer(), await createServer()];
    const { ContextMenu } = HTTP.Server.TREE_ITEMS.http_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: servers.map((s) =>
        createResource(http.server.resourceID(s.key), s.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it("should copy the server as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const server = await createServer();
    const { ContextMenu } = HTTP.Server.TREE_ITEMS.http_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(http.server.resourceID(server.key), server.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(String(writeText.mock.calls[0][0]))).toMatchObject({
      key: server.key,
      name: server.name,
    });
  });
});

describe("HTTP server tree row", () => {
  it("should show the address and base path of the server", async () => {
    const rack = await client.racks.create({ name: uniqueName("http_rack") });
    const server = await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("http_server"),
      address: { host: "plc.local", port: 8080 },
      basePath: "/api",
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.http.servers,
            { where: { key: { eq: server.key } } },
            Tree.toResource("http_server"),
          ),
        ]),
        ...HTTP.Server.TREE_ITEMS,
      },
    });
    const row = await findTreeRow(server.name);
    await waitFor(() => expect(row.textContent).toContain("plc.local:8080/api"));
  });
});
