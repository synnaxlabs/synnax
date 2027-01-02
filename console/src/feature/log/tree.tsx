// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Log } from "@synnaxlabs/pluto";

import { ContextMenu } from "@/feature/log/ContextMenu";
import { Fields } from "@/feature/log/search";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";
import { Session } from "@/session";

const tree = Group.createPanelTree({
  type: "log",
  typeName: "Log",
  icon: <Icon.Log />,
  resourceID: log.resourceID,
  useUpdate: Log.useRename,
  ContextMenu,
  retriever: (client) => client.logs,
  delete: async ({ client, store, keys }) => {
    store.dispatch(Session.Log.remove({ keys }));
    await client.logs.delete(keys);
  },
  Fields,
});

export const GROUP_MEMBER = tree.GROUP_MEMBER;

export const TREE_ITEMS = { log: tree.TreeItem } satisfies Tree.Items;
