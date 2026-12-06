// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { useDelete, useRetrieve } from "@/feature/opcua/server/queries";
import { Device } from "@/platform/device";
import type { Tree } from "@/platform/tree";

const TreeItem = Device.createStatusTreeItem({
  typeName: "OPC UA server",
  icon: <Icon.Logo.OPCUA />,
  resourceID: opcua.server.resourceID,
  useRetrieve,
  useDelete,
});

export const TREE_ITEMS = { opcua_server: TreeItem } satisfies Tree.Items;
