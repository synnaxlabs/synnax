// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Schematic as Base } from "@synnaxlabs/pluto";

import { ContextMenu } from "@/feature/schematic/ContextMenu";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";
import { Session } from "@/session";

const tree = Group.createPanelTree({
  type: "schematic",
  typeName: "Schematic",
  icon: <Icon.Schematic />,
  resourceID: schematic.resourceID,
  useUpdate: Base.useRename,
  ContextMenu,
  retriever: (client) => client.schematics,
  delete: async ({ client, store, keys }) => {
    store.dispatch(Session.Schematic.remove({ keys }));
    await client.schematics.delete(keys);
  },
});

export const GROUP_MEMBER = tree.GROUP_MEMBER;

export const TREE_ITEMS = { schematic: tree.TreeItem } satisfies Tree.Items;
