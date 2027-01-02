// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { video } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Video } from "@synnaxlabs/pluto";

import { ContextMenu } from "@/feature/video/ContextMenu";
import { Fields } from "@/feature/video/search";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";

const tree = Group.createPanelTree({
  type: "video",
  typeName: "Video",
  icon: <Icon.Video />,
  resourceID: video.resourceID,
  useUpdate: Video.useRename,
  ContextMenu,
  retriever: (client) => client.videos,
  delete: async ({ client, keys }) => await client.videos.delete(keys),
  Fields,
});

export const GROUP_MEMBER = tree.GROUP_MEMBER;

export const TREE_ITEMS = { video: tree.TreeItem } satisfies Tree.Items;
