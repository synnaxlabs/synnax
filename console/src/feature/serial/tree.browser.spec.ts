// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Serial } from "@/feature/serial";
import { createPort, createPortRack } from "@/feature/serial/testutil";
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
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import { createTestStore, resolveFocusedTab } from "@/testutil";

const client = createTestClient();

describe("Serial port tree context menu", async () => {
  const rack = await createPortRack(client);

  it("should open the connect form from Edit connection", async () => {
    const port = await createPort(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.serial.ports,
            { where: { key: { eq: port.key } } },
            Tree.toResource("serial_port"),
          ),
        ]),
        ...Serial.TREE_ITEMS,
      },
    });
    await openTreeRowContextMenu(port.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => fireEvent.click(edit));
    expect(await screen.findByDisplayValue("/dev/ttyUSB0")).toBeTruthy();
  });

  it("should offer read and write tasks for one port", async () => {
    const port = await createPort(client, rack.key);
    const { ContextMenu } = Serial.TREE_ITEMS.serial_port;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(serial.port.resourceID(port.key), port.name)],
    });
    await screen.findByText("Create read task");
    expect(screen.getByText("Create write task")).toBeTruthy();
  });

  it.each(["read", "write"])(
    "should create a %s task draft bound to the port from its menu",
    async (verb) => {
      const port = await createPort(client, rack.key);
      const { ContextMenu } = Serial.TREE_ITEMS.serial_port;
      assertDefined(ContextMenu);
      const store = await createTestStore();
      await renderTreeContextMenu(ContextMenu, {
        client,
        store,
        resources: [createResource(serial.port.resourceID(port.key), port.name)],
      });
      const proj = await client.projects.create({ name: uniqueName("proj") });
      store.dispatch(Session.Project.select(proj.key));
      fireEvent.click(await screen.findByText(`Create ${verb} task`));
      const tab = await resolveFocusedTab(store, client);
      if (tab.variant !== "resource") throw new Error("expected a resource tab");
      const created = await client.tasks.retrieve({ key: tab.resource.key });
      expect(created.type).toBe(`serial_${verb}`);
      expect(created.config).toMatchObject({ device: port.key });
    },
  );

  it("should not offer Edit connection for several ports", async () => {
    const ports = [
      await createPort(client, rack.key),
      await createPort(client, rack.key),
    ];
    const { ContextMenu } = Serial.TREE_ITEMS.serial_port;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: ports.map((p) =>
        createResource(serial.port.resourceID(p.key), p.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
    expect(screen.queryByText("Create read task")).toBeNull();
  });
});

describe("Serial port tree row", () => {
  it("should show the path of the port", async () => {
    const rack = await createPortRack(client);
    const port = await createPort(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.serial.ports,
            { where: { key: { eq: port.key } } },
            Tree.toResource("serial_port"),
          ),
        ]),
        ...Serial.TREE_ITEMS,
      },
    });
    const row = await findTreeRow(port.name);
    await waitFor(() => expect(row.textContent).toContain("/dev/ttyUSB0"));
  });
});

describe("Serial port tree link", () => {
  it("should copy a link to the port", async () => {
    const writeText = stubClipboardWriteText();
    const rack = await createPortRack(client);
    const port = await createPort(client, rack.key);
    const { ContextMenu } = Serial.TREE_ITEMS.serial_port;
    assertDefined(ContextMenu);
    const id = serial.port.resourceID(port.key);
    const core = createCore("Alpha", { clusterKey: "cluster-1" });
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(id, port.name)],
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
