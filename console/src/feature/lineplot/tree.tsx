// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { LinePlot } from "@synnaxlabs/pluto";

import { ContextMenu } from "@/feature/lineplot/ContextMenu";
import { Fields } from "@/feature/lineplot/search";
import { Group } from "@/platform/group";
import type { Tree } from "@/platform/tree";
import { Session } from "@/session";

const tree = Group.createPanelTree({
  type: "lineplot",
  typeName: "Line plot",
  icon: <Icon.LinePlot />,
  resourceID: lineplot.resourceID,
  useUpdate: LinePlot.useRename,
  ContextMenu,
  retriever: (client) => client.linePlots,
  delete: async ({ client, store, keys }) => {
    store.dispatch(Session.LinePlot.remove({ keys }));
    await client.linePlots.delete(keys);
  },
  Fields,
});

export const GROUP_MEMBER = tree.GROUP_MEMBER;

export const TREE_ITEMS = { lineplot: tree.TreeItem } satisfies Tree.Items;
