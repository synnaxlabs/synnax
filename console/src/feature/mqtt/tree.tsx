// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Broker } from "@/feature/mqtt/broker";
import { Task } from "@/feature/mqtt/task";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TASK_ITEMS = [
  Device.createTaskContextMenuItem({
    itemKey: "mqtt.readTask",
    label: "Create read task",
    useCreate: Task.useCreateRead,
  }),
  Device.createTaskContextMenuItem({
    itemKey: "mqtt.writeTask",
    label: "Create write task",
    useCreate: Task.useCreateWrite,
  }),
  Device.createTaskContextMenuItem({
    itemKey: "mqtt.sparkplugEdgeTask",
    label: "Create Sparkplug edge node",
    useCreate: Task.useCreateEdge,
  }),
];

const TreeItem = Device.createStatusTreeItem({
  typeName: "MQTT broker",
  icon: <Icon.Logo.MQTT />,
  resourceID: mqtt.broker.resourceID,
  useRetrieve: Broker.useRetrieve,
  useDelete: Broker.useDelete,
  useConnectModal: Broker.useConnectModal,
  useRename: Broker.useRename,
  taskItems: TASK_ITEMS,
  children: Device.listChannels,
  location: {
    value: ({ address }) => Device.formatAddress(address.host, address.port),
    format: Broker.NETWORK.location,
  },
});

export const TREE_ITEMS = { mqtt_broker: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember("mqtt_broker", (c) => c.mqtt.brokers);
