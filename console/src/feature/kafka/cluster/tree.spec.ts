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
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Kafka } from "@/feature/kafka";
import { createRack, createTypedCluster } from "@/feature/kafka/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("Kafka cluster tree item", async () => {
  const rack = await createRack(client);
  const renderClusterTree = async (): Promise<kafka.cluster.Cluster> => {
    const cluster = await createTypedCluster(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.kafka.clusters,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("kafka_cluster"),
          ),
        ]),
        ...Kafka.Cluster.TREE_ITEMS,
      },
    });
    return cluster;
  };

  it("should list the cluster on the rack", async () => {
    const cluster = await renderClusterTree();
    expect(await findTreeRow(cluster.name)).not.toBeNull();
  });

  it("should show a rename from another client", async () => {
    const cluster = await renderClusterTree();
    await findTreeRow(cluster.name);
    const renamed = uniqueName("renamed");
    await createTestClient().kafka.clusters.dispatch(
      cluster.key,
      kafka.cluster.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should preview a dragged cluster with its type name", () => {
    render(
      Kafka.Cluster.TREE_ITEMS.kafka_cluster.haulPreview({
        resource: createResource(kafka.cluster.resourceID(uuid.create()), "Cluster A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Cluster A")).toBeTruthy();
    expect(screen.getByText("Kafka cluster")).toBeTruthy();
  });
});
