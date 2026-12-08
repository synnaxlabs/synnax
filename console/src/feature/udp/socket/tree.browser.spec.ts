// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createRack, createTypedSocket } from "@/feature/udp/testutil";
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
import { awaitTextEditingElement, commitTextEdit } from "@/testutil";

const client = createTestClient();

describe("UDP socket tree context menu", async () => {
  const rack = await createRack(client);
  const { ContextMenu } = UDP.Socket.TREE_ITEMS.udp_socket;
  assertDefined(ContextMenu);

  const renderMenu = async (sockets: udp.socket.Socket[]) =>
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: sockets.map((s) =>
        createResource(udp.socket.resourceID(s.key), s.name),
      ),
    });

  it("should offer Rename for one socket", async () => {
    await renderMenu([await createTypedSocket(client, rack.key)]);
    expect(await screen.findByText("Rename")).toBeTruthy();
  });

  it("should not offer Rename for several sockets", async () => {
    await renderMenu([
      await createTypedSocket(client, rack.key),
      await createTypedSocket(client, rack.key),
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
        ...UDP.Socket.TREE_ITEMS,
      },
    });

  it("should rename the socket from the tree", async () => {
    const socket = await createTypedSocket(client, rack.key);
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
    const socket = await createTypedSocket(client, rack.key);
    await renderSocketTree(socket);
    await openTreeRowContextMenu(socket.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => fireEvent.click(edit));
    expect(await screen.findByDisplayValue("5032")).toBeTruthy();
  });

  it("should not offer Edit connection for several sockets", async () => {
    await renderMenu([
      await createTypedSocket(client, rack.key),
      await createTypedSocket(client, rack.key),
    ]);
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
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
