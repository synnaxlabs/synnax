// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { useDelete, useRename, useRetrieve } from "@/feature/ni/chassis/queries";
import { Device as NIDevice } from "@/feature/ni/device";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

const useHeld = (chassis: ni.chassis.Key[]) =>
  NIDevice.useRetrieveMultiple({ where: { chassis: { in: chassis } } });

const TreeItem = Device.createParentTreeItem({
  typeName: "NI chassis",
  icon: <Icon.Logo.NI />,
  deleteDescription: "Deleting a chassis also deletes the devices it holds.",
  resourceID: ni.chassis.resourceID,
  useRetrieve,
  useDelete,
  useHeld,
  heldID: ni.device.resourceID,
  useRename,
  children: ({ client, id }) => [
    Tree.createSource(
      client.ni.devices,
      { where: { chassis: { eq: id.key } } },
      Tree.toResource("ni_device"),
    ),
  ],
});

export const TREE_ITEMS = { ni_chassis: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember("ni_chassis", (c) => c.ni.chassis);
