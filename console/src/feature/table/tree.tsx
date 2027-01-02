// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Table } from "@synnaxlabs/pluto";

import { ContextMenu } from "@/feature/table/ContextMenu";
import { Fields } from "@/feature/table/search";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";
import { Session } from "@/session";

const tree = Group.createPanelTree({
  type: "table",
  typeName: "Table",
  icon: <Icon.Table />,
  resourceID: table.resourceID,
  useUpdate: Table.useRename,
  ContextMenu,
  retriever: (client) => client.tables,
  delete: async ({ client, store, keys }) => {
    store.dispatch(Session.Table.remove({ keys }));
    await client.tables.delete(keys);
  },
  Fields,
});

export const GROUP_MEMBER = tree.GROUP_MEMBER;

export const TREE_ITEMS = { table: tree.TreeItem } satisfies Tree.Items;
