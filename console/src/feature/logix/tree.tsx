// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Controller } from "@/feature/logix/controller";
import { Task } from "@/feature/logix/task";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: Controller.NETWORK.title,
  icon: <Icon.Logo.Rockwell />,
  resourceID: logix.controller.resourceID,
  retrieve: async (client, key) => await client.logix.controllers.retrieve({ key }),
  useRetrieve: Controller.useRetrieve,
  useDelete: Controller.useDelete,
  useConnectModal: Controller.useConnectModal,
  useRename: Controller.useRename,
  taskItems: [
    Device.createTaskContextMenuItem({
      itemKey: "logix.readTask",
      label: "Create read task",
      useCreate: Task.useCreateRead,
    }),
    Device.createTaskContextMenuItem({
      itemKey: "logix.writeTask",
      label: "Create write task",
      useCreate: Task.useCreateWrite,
    }),
  ],
  linkable: true,
  children: Device.listChannels,
  canDrop: Device.canDropChannels,
  useDrop: Device.useDropChannels,
  location: { value: Controller.formatLocation, format: Controller.NETWORK.location },
});

export const TREE_ITEMS = { logix_controller: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember(
  "logix_controller",
  (c) => c.logix.controllers,
);
