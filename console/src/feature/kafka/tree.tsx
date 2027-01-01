// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Cluster } from "@/feature/kafka/cluster";
import { Task } from "@/feature/kafka/task";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TASK_ITEMS = [
  Device.createTaskContextMenuItem({
    itemKey: "kafka.readTask",
    label: "Create read task",
    useCreate: Task.useCreateRead,
  }),
  Device.createTaskContextMenuItem({
    itemKey: "kafka.writeTask",
    label: "Create write task",
    useCreate: Task.useCreateWrite,
  }),
];

const TreeItem = Device.createStatusTreeItem({
  typeName: "Kafka cluster",
  icon: <Icon.Logo.Kafka />,
  resourceID: kafka.cluster.resourceID,
  useRetrieve: Cluster.useRetrieve,
  useDelete: Cluster.useDelete,
  useConnectModal: Cluster.useConnectModal,
  useRename: Cluster.useRename,
  taskItems: TASK_ITEMS,
  children: Device.listChannels,
  location: { value: () => "" },
});

export const TREE_ITEMS = { kafka_cluster: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember(
  "kafka_cluster",
  (c) => c.kafka.clusters,
);
