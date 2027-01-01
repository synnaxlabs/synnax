// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sift } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Environment } from "@/feature/sift/environment";
import { Task } from "@/feature/sift/task";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TASK_ITEMS = [
  Device.createTaskContextMenuItem({
    itemKey: "sift.streamTask",
    label: "Create stream task",
    useCreate: Task.useCreateStream,
  }),
];

const TreeItem = Device.createStatusTreeItem({
  typeName: "Sift environment",
  icon: <Icon.Logo.Sift />,
  resourceID: sift.environment.resourceID,
  useRetrieve: Environment.useRetrieve,
  useDelete: Environment.useDelete,
  useConnectModal: Environment.useConnectModal,
  useRename: Environment.useRename,
  taskItems: TASK_ITEMS,
  location: {
    value: ({ address }) => Device.formatAddress(address.host, address.port),
    format: Environment.NETWORK.location,
  },
});

export const TREE_ITEMS = { sift_environment: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember(
  "sift_environment",
  (c) => c.sift.environments,
);
