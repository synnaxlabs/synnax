// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Mosaic } from "@synnaxlabs/pluto";

import { Panel } from "@/platform/panel";
import { Tree } from "@/platform/tree";

const TreeItem = Tree.createItem({
  icon: <Icon.Task />,
  typeName: "Task",
  useOnSelect: Panel.useOpenResource,
  haulItems: ({ id }) => [Mosaic.createTabCreateHaulItem(resource.idToString(id))],
});

export const TREE_ITEMS = { task: TreeItem } satisfies Tree.Items;
