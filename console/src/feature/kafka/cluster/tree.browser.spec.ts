// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { assertDefined } from "@synnaxlabs/x/testutil";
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
        ...Kafka.Cluster.TREE_ITEMS,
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
    const { ContextMenu } = Kafka.Cluster.TREE_ITEMS.kafka_cluster;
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
});
