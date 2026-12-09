// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Kafka } from "@/feature/kafka";
import { createRack, createTypedCluster } from "@/feature/kafka/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import { resolveFocusedTab } from "@/testutil";

const client = createTestClient();

describe("Kafka cluster tree context menu", async () => {
  const rack = await createRack(client);

  it("should open the connect form from Edit connection", async () => {
    const cluster = await createTypedCluster(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.kafka.clusters,
            { where: { key: { eq: cluster.key } } },
            Tree.toResource("kafka_cluster"),
          ),
        ]),
        ...Kafka.TREE_ITEMS,
      },
    });
    await openTreeRowContextMenu(cluster.name);
    const edit = await screen.findByText("Edit connection");
    await act(async () => {
      fireEvent.click(edit);
    });
    expect(await screen.findByDisplayValue("kafka.example.com")).toBeTruthy();
  });

  it("should not offer Edit connection for several clusters", async () => {
    const clusters = [
      await createTypedCluster(client, rack.key),
      await createTypedCluster(client, rack.key),
    ];
    const { ContextMenu } = Kafka.TREE_ITEMS.kafka_cluster;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: clusters.map((r) =>
        createResource(kafka.cluster.resourceID(r.key), r.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it("should offer to create a read task and a write task for one cluster", async () => {
    const cluster = await createTypedCluster(client, rack.key);
    const { ContextMenu } = Kafka.TREE_ITEMS.kafka_cluster;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(kafka.cluster.resourceID(cluster.key), cluster.name)],
    });
    expect(await screen.findByText("Create read task")).toBeTruthy();
    expect(screen.getByText("Create write task")).toBeTruthy();
  });

  it("should not offer task creation for several clusters", async () => {
    const clusters = [
      await createTypedCluster(client, rack.key),
      await createTypedCluster(client, rack.key),
    ];
    const { ContextMenu } = Kafka.TREE_ITEMS.kafka_cluster;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: clusters.map((r) =>
        createResource(kafka.cluster.resourceID(r.key), r.name),
      ),
    });
    await screen.findByText("Delete");
    expect(screen.queryByText("Create read task")).toBeNull();
  });

  it("should create read and write task drafts bound to the cluster", async () => {
    const cluster = await createTypedCluster(client, rack.key);
    const { ContextMenu } = Kafka.TREE_ITEMS.kafka_cluster;
    assertDefined(ContextMenu);
    const { store } = await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(kafka.cluster.resourceID(cluster.key), cluster.name)],
    });
    const proj = await client.projects.create({ name: uniqueName("proj") });
    store.dispatch(Session.Project.select(proj.key));
    fireEvent.click(await screen.findByText("Create read task"));
    const readTab = await resolveFocusedTab(store, client);
    if (readTab.variant !== "resource") throw new Error("expected a resource tab");
    expect(readTab.resource.type).toBe(task.TYPE_RESOURCE_ID.type);
    const read = await client.tasks.retrieve({ key: readTab.resource.key });
    expect(read.type).toBe(Kafka.Task.READ_TYPE);
    expect(read.config).toMatchObject({ device: cluster.key });
    fireEvent.click(screen.getByText("Create write task"));
    const writeTab = await resolveFocusedTab(
      store,
      client,
      (t) => t.variant === "resource" && t.resource.key !== readTab.resource.key,
    );
    if (writeTab.variant !== "resource") throw new Error("expected a resource tab");
    const write = await client.tasks.retrieve({ key: writeTab.resource.key });
    expect(write.type).toBe(Kafka.Task.WRITE_TYPE);
    expect(write.config).toMatchObject({ device: cluster.key });
  });
});
