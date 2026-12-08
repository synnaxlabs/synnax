// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka } from "@synnaxlabs/client";

import { Kafka } from "@/feature/kafka";
import { createRack, createTypedCluster } from "@/feature/kafka/testutil";
import { Tree } from "@/platform/tree";
import { describeResourceItem } from "@/platform/tree/testutil";

describeResourceItem("Kafka cluster tree item", {
  noun: "cluster",
  typeName: "Kafka cluster",
  items: Kafka.Cluster.TREE_ITEMS,
  resourceID: kafka.cluster.resourceID,
  createRack,
  create: async (client, rack) => await createTypedCluster(client, rack),
  source: (c, rack) =>
    Tree.createSource(
      c.kafka.clusters,
      { where: { rack: { eq: rack } } },
      Tree.toResource("kafka_cluster"),
    ),
  rename: async (client, key, name) =>
    await client.kafka.clusters.dispatch(
      key,
      kafka.cluster.set({ path: ["name"], value: name }),
    ),
  group: {
    member: Kafka.Cluster.GROUP_MEMBER,
    move: async (client, key, group) =>
      await client.kafka.clusters.dispatch(
        key,
        kafka.cluster.set({ path: ["group"], value: group }),
      ),
  },
});
