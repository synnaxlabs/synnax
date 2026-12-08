// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task, udp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createRack, createSocket } from "@/feature/udp/testutil";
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
import {
  awaitTextEditingElement,
  commitTextEdit,
  createTestStore,
  resolveFocusedTab,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

describe("UDP socket tree context menu", async () => {
  const rack = await createRack(client);
  const { ContextMenu } = UDP.TREE_ITEMS.udp_socket;
  assertDefined(ContextMenu);

  const renderMenu = async (sockets: udp.socket.Socket[], store?: TestStore) =>
    await renderTreeContextMenu(ContextMenu, {
      client,
      store,
      resources: sockets.map((s) =>
        createResource(udp.socket.resourceID(s.key), s.name),
      ),
    });

  it("should offer Rename for one socket", async () => {
    await renderMenu([await createSocket(client, rack.key)]);
    expect(await screen.findByText("Rename")).toBeTruthy();
  });

  it("should not offer Rename for several sockets", async () => {
    await renderMenu([
      await createSocket(client, rack.key),
      await createSocket(client, rack.key),
    ]);
    await screen.findByText("Delete");
    expect(screen.queryByText("Rename")).toBeNull();
  });

  const renderSocketTree = async (socket: udp.socket.Socket) =>
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.udp.sockets,
            { where: { key: { eq: socket.key } } },
            Tree.toResource("udp_socket"),
          ),
        ]),
        ...UDP.TREE_ITEMS,
      },
    });

  it("should rename the socket from the tree", async () => {
    const socket = await createSocket(client, rack.key);
    await renderSocketTree(socket);
    await openTreeRowContextMenu(socket.name);
    fireEvent.click(await screen.findByText("Rename"));
    const renamed = uniqueName("renamed");
    commitTextEdit(await awaitTextEditingElement(), renamed);
    await waitFor(async () =>
      expect((await client.udp.sockets.retrieve({ key: socket.key })).name).toBe(
        renamed,
      ),
    );
  });

  it("should open the connect form from Edit connection", async () => {
    const socket = await createSocket(client, rack.key);
    await renderSocketTree(socket);
    await openTreeRowContextMenu(socket.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => fireEvent.click(edit));
    expect(await screen.findByDisplayValue("5032")).toBeTruthy();
  });

  it("should not offer Edit connection for several sockets", async () => {
    await renderMenu([
      await createSocket(client, rack.key),
      await createSocket(client, rack.key),
    ]);
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it.each([
    ["read", UDP.Task.READ_TYPE],
    ["write", UDP.Task.WRITE_TYPE],
  ])("should create a %s task draft bound to the socket", async (verb, type) => {
    const socket = await createSocket(client, rack.key);
    const store = await createTestStore();
    const proj = await client.projects.create({ name: uniqueName("proj") });
    store.dispatch(Session.Project.select(proj.key));
    await renderMenu([socket], store);
    fireEvent.click(await screen.findByText(`Create ${verb} task`));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
    const created = await client.tasks.retrieve({ key: tab.resource.key });
    expect(created.type).toBe(type);
    expect(created.config).toMatchObject({ device: socket.key });
  });

  it("should not offer to create tasks for several sockets", async () => {
    await renderMenu([
      await createSocket(client, rack.key),
      await createSocket(client, rack.key),
    ]);
    await screen.findByText("Delete");
    expect(screen.queryByText("Create read task")).toBeNull();
  });
});

describe("UDP socket tree row", async () => {
  const rack = await createRack(client);
  const renderRow = async (socket: udp.socket.Socket): Promise<Element> => {
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.udp.sockets,
            { where: { key: { eq: socket.key } } },
            Tree.toResource("udp_socket"),
          ),
        ]),
        ...UDP.Socket.TREE_ITEMS,
      },
    });
    return await findTreeRow(socket.name);
  };

  it("should show the remote of a socket that has one", async () => {
    const row = await renderRow(
      await client.udp.sockets.create({
        rack: rack.key,
        name: uniqueName("udp_socket"),
        local: { port: 5032 },
        remote: { host: "10.0.0.9", port: 6000 },
      }),
    );
    await waitFor(() => expect(row.textContent).toContain("10.0.0.9:6000"));
    expect(row.textContent).not.toContain("5032");
  });

  it("should show the local address of a socket with no remote", async () => {
    const row = await renderRow(
      await client.udp.sockets.create({
        rack: rack.key,
        name: uniqueName("udp_socket"),
        local: { host: "127.0.0.1", port: 5033 },
      }),
    );
    await waitFor(() => expect(row.textContent).toContain("127.0.0.1:5033"));
  });
});
