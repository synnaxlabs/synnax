// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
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
import { Session } from "@/session";
import { createTestStore, resolveFocusedTab } from "@/testutil";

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
        ...HTTP.TREE_ITEMS,
      },
    });
    await openTreeRowContextMenu(server.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => {
      fireEvent.click(edit);
    });
    expect(await screen.findByDisplayValue("plc.local")).toBeTruthy();
  });

  it("should create read and write tasks bound to the server", async () => {
    const server = await createServer();
    const store = await createTestStore();
    const proj = await client.projects.create({ name: uniqueName("proj") });
    store.dispatch(Session.Project.select(proj.key));
    const { ContextMenu } = HTTP.TREE_ITEMS.http_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      store,
      resources: [createResource(http.server.resourceID(server.key), server.name)],
    });
    fireEvent.click(await screen.findByText("Create read task"));
    const readTab = await resolveFocusedTab(store, client);
    if (readTab.variant !== "resource") throw new Error("expected a resource tab");
    expect(readTab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
    const read = await client.tasks.retrieve({ key: readTab.resource.key });
    expect(read.type).toBe(HTTP.Task.READ_TYPE);
    expect(read.config).toMatchObject({ device: server.key });
    fireEvent.click(screen.getByText("Create write task"));
    const writeTab = await resolveFocusedTab(
      store,
      client,
      (t) => t.variant === "resource" && t.resource.key !== readTab.resource.key,
    );
    if (writeTab.variant !== "resource") throw new Error("expected a resource tab");
    const write = await client.tasks.retrieve({ key: writeTab.resource.key });
    expect(write.type).toBe(HTTP.Task.WRITE_TYPE);
    expect(write.config).toMatchObject({ device: server.key });
  });

  it("should not offer Edit connection for several servers", async () => {
    const servers = [await createServer(), await createServer()];
    const { ContextMenu } = HTTP.TREE_ITEMS.http_server;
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
    const { ContextMenu } = HTTP.TREE_ITEMS.http_server;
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
          ...HTTP.TREE_ITEMS,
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

    it("should offer read and write tasks from the context menu", async () => {
      const { name } = await renderServerTree();
      await openTreeRowContextMenu(name);
      await screen.findByText("Create read task");
      expect(screen.getByText("Create write task")).toBeTruthy();
    });

    it("should preview a dragged server with its type name", () => {
      const key = uuid.create();
      render(
        HTTP.TREE_ITEMS.http_server.haulPreview({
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
      const children = HTTP.GROUP_MEMBER.children(client, g.key);
      const { resources } = await children.retrieve();
      expect(resources.map(({ name }) => name)).toEqual([server.name]);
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
        ...HTTP.TREE_ITEMS,
      },
    });
    const row = await findTreeRow(server.name);
    await waitFor(() => expect(row.textContent).toContain("plc.local:8080/api"));
  });
});
