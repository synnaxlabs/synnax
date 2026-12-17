// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";
import { createRack, createTypedBroker } from "@/feature/mqtt/testutil";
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
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();

const renderBroker = async (broker: mqtt.broker.Broker) =>
  await renderLiveTree({
    client,
    root: HOST_ID,
    items: {
      ...createHostItems((c) => [
        Tree.createSource(
          c.mqtt.brokers,
          { where: { key: { eq: broker.key } } },
          Tree.toResource("mqtt_broker"),
        ),
      ]),
      ...MQTT.TREE_ITEMS,
    },
  });

const renderBrokerMenu = async (broker: mqtt.broker.Broker) => {
  const { ContextMenu } = MQTT.TREE_ITEMS.mqtt_broker;
  assertDefined(ContextMenu);
  const { store } = await renderTreeContextMenu(ContextMenu, {
    client,
    resources: [createResource(mqtt.broker.resourceID(broker.key), broker.name)],
  });
  const proj = await client.projects.create({ name: uniqueName("proj") });
  store.dispatch(Session.Project.select(proj.key));
  return store;
};

describe("MQTT broker tree context menu", async () => {
  const rack = await createRack(client);

  it("should open the connect form from Edit connection", async () => {
    const broker = await createTypedBroker(client, rack.key);
    await renderBroker(broker);
    await openTreeRowContextMenu(broker.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => {
      fireEvent.click(edit);
    });
    expect(await screen.findByDisplayValue("mqtt.example.com")).toBeTruthy();
  });

  it("should not offer Edit connection for several brokers", async () => {
    const brokers = [
      await createTypedBroker(client, rack.key),
      await createTypedBroker(client, rack.key),
    ];
    const { ContextMenu } = MQTT.TREE_ITEMS.mqtt_broker;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: brokers.map((r) =>
        createResource(mqtt.broker.resourceID(r.key), r.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it("should create read and write task drafts bound to the broker", async () => {
    const broker = await createTypedBroker(client, rack.key);
    const store = await renderBrokerMenu(broker);
    fireEvent.click(await screen.findByText("Create read task"));
    const readTab = await resolveFocusedTab(store, client);
    if (readTab.variant !== "resource") throw new Error("expected a resource tab");
    expect(readTab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
    const read = await client.tasks.retrieve({ key: readTab.resource.key });
    expect(read.type).toBe(MQTT.Task.READ_TYPE);
    expect(read.config).toMatchObject({ device: broker.key });
    fireEvent.click(screen.getByText("Create write task"));
    const writeTab = await resolveFocusedTab(
      store,
      client,
      (t) => t.variant === "resource" && t.resource.key !== readTab.resource.key,
    );
    if (writeTab.variant !== "resource") throw new Error("expected a resource tab");
    const write = await client.tasks.retrieve({ key: writeTab.resource.key });
    expect(write.type).toBe(MQTT.Task.WRITE_TYPE);
    expect(write.config).toMatchObject({ device: broker.key });
  });

  it("should create an edge node draft bound to the broker", async () => {
    const broker = await createTypedBroker(client, rack.key);
    const store = await renderBrokerMenu(broker);
    fireEvent.click(await screen.findByText("Create Sparkplug edge node"));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    const edge = await client.tasks.retrieve({ key: tab.resource.key });
    expect(edge.type).toBe(MQTT.Task.EDGE_TYPE);
    expect(edge.config).toMatchObject({ device: broker.key });
  });
});

describe("MQTT broker tree row", async () => {
  const rack = await createRack(client);

  it("should bracket an IPv6 host before the port", async () => {
    const broker = await createTypedBroker(client, rack.key, {
      address: { host: "fe80::1", port: 1883 },
    });
    await renderBroker(broker);
    const row = await findTreeRow(broker.name);
    await waitFor(() => expect(row.textContent).toContain("[fe80::1]:1883"));
  });
});
