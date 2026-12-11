// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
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

// Renders a live tree whose host lists the record with the key.
const renderTree = async (key: can.bus.Key) =>
  await renderLiveTree({
    client,
    root: HOST_ID,
    items: {
      ...createHostItems((c) => [
        Tree.createSource(
          c.can.buses,
          { where: { key: { eq: key } } },
          Tree.toResource("can_bus"),
        ),
      ]),
      ...CAN.TREE_ITEMS,
    },
  });

describe("CAN bus tree context menu", async () => {
  const rack = await createBusRack(client);

  it("should open the connect form from Edit connection", async () => {
    const bus = await createBus(client, rack.key);
    await renderTree(bus.key);
    await openTreeRowContextMenu(bus.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => fireEvent.click(edit));
    expect(await screen.findByDisplayValue("can0")).toBeTruthy();
  });

  it("should offer read and write tasks for one bus", async () => {
    const bus = await createBus(client, rack.key);
    const { ContextMenu } = CAN.TREE_ITEMS.can_bus;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(can.bus.resourceID(bus.key), bus.name)],
    });
    await screen.findByText("Create read task");
    expect(screen.getByText("Create write task")).toBeTruthy();
  });

  it("should rename the bus from the tree", async () => {
    const bus = await createBus(client, rack.key);
    await renderTree(bus.key);
    await openTreeRowContextMenu(bus.name);
    fireEvent.click(await screen.findByText("Rename"));
    const renamed = uniqueName("renamed");
    commitTextEdit(await awaitTextEditingElement(), renamed);
    await waitFor(async () =>
      expect((await client.can.buses.retrieve({ key: bus.key })).name).toBe(renamed),
    );
  });

  it("should not offer Edit connection for several buses", async () => {
    const buses = [
      await createBus(client, rack.key),
      await createBus(client, rack.key),
    ];
    const { ContextMenu } = CAN.TREE_ITEMS.can_bus;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: buses.map((p) => createResource(can.bus.resourceID(p.key), p.name)),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
  });
});

describe("CAN bus tree row", () => {
  it("should show the interface of the bus", async () => {
    const rack = await createBusRack(client);
    const bus = await createBus(client, rack.key);
    await renderTree(bus.key);
    const row = await findTreeRow(bus.name);
    await waitFor(() => expect(row.textContent).toContain("can0"));
  });
});

describe("CAN bus tree link", () => {
  it("should copy a link to the bus", async () => {
    const writeText = stubClipboardWriteText();
    const rack = await createBusRack(client);
    const bus = await createBus(client, rack.key);
    const { ContextMenu } = CAN.TREE_ITEMS.can_bus;
    assertDefined(ContextMenu);
    const id = can.bus.resourceID(bus.key);
    const core = createCore("Alpha", { clusterKey: "cluster-1" });
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(id, bus.name)],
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
