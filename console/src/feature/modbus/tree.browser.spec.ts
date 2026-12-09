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
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { Link } from "@/platform/link";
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
import { createCore, createCoreState } from "@/session/core/testutil";
import { awaitTextEditingElement, commitTextEdit, createTestStore } from "@/testutil";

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

  it("should rename the server inline from Rename", async () => {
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
    fireEvent.click(await screen.findByText("Rename"));
    const editable = await awaitTextEditingElement();
    const name = uniqueName("renamed");
    await act(async () => {
      commitTextEdit(editable, name);
    });
    await waitFor(async () =>
      expect((await client.modbus.servers.retrieve({ key: server.key })).name).toBe(
        name,
      ),
    );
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
    expect(screen.queryByText("Copy as JSON")).toBeNull();
    expect(screen.queryByText("Copy link")).toBeNull();
  });

  it("should copy the server as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const server = await createServer();
    const { ContextMenu } = Modbus.TREE_ITEMS.modbus_server;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(modbus.server.resourceID(server.key), server.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(String(writeText.mock.calls[0][0]))).toMatchObject({
      key: server.key,
      name: server.name,
    });
  });

  it("should copy a link to the server", async () => {
    const writeText = stubClipboardWriteText();
    const server = await createServer();
    const { ContextMenu } = Modbus.TREE_ITEMS.modbus_server;
    assertDefined(ContextMenu);
    const id = modbus.server.resourceID(server.key);
    const core = createCore("Alpha", { clusterKey: "cluster-1" });
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(id, server.name)],
      store: await createTestStore({
        preloadedState: createCoreState([core], core.key),
      }),
    });
    fireEvent.click(await screen.findByText("Copy link"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(Link.create("cluster-1", id)),
    );
  });
});

describe("Modbus server tree row", async () => {
  const rack = await client.racks.create({ name: uniqueName("modbus_rack") });
  const renderRow = async (
    connection: modbus.server.New["connection"],
  ): Promise<Element> => {
    const server = await client.modbus.servers.create({
      rack: rack.key,
      name: uniqueName("modbus_server"),
      connection,
    });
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
    return await findTreeRow(server.name);
  };

  it("should show the host and port of a TCP server", async () => {
    const row = await renderRow({
      transport: "tcp",
      address: { host: "fe80::1", port: 5020 },
    });
    await waitFor(() => expect(row.textContent).toContain("[fe80::1]:5020"));
  });

  it("should show the serial port of an RTU server", async () => {
    const row = await renderRow({ transport: "rtu", serialPort: "/dev/ttyUSB0" });
    await waitFor(() => expect(row.textContent).toContain("/dev/ttyUSB0"));
  });
});
