// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { Camera } from "@/feature/rtsp/camera";
import { Task } from "@/feature/rtsp/task";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: Camera.NETWORK.title,
  icon: <Icon.Video />,
  resourceID: rtsp.camera.resourceID,
  retrieve: async (client, key) => await client.rtsp.cameras.retrieve({ key }),
  useRetrieve: Camera.useRetrieve,
  useDelete: Camera.useDelete,
  useConnectModal: Camera.useConnectModal,
  useRename: Camera.useRename,
  taskItems: [
    Device.createTaskContextMenuItem({
      itemKey: "rtsp.readTask",
      label: "Create read task",
      useCreate: Task.useCreateRead,
    }),
  ],
  linkable: true,
  location: { value: Camera.formatLocation, format: Camera.NETWORK.location },
});

export const TREE_ITEMS = { rtsp_camera: TreeItem } satisfies Tree.Items;

export const GROUP_MEMBER = Group.createMember("rtsp_camera", (c) => c.rtsp.cameras);
