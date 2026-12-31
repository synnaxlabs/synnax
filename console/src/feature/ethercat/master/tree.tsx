// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { useDelete, useRename, useRetrieve } from "@/feature/ethercat/master/queries";
import { Slave } from "@/feature/ethercat/slave";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

const useHeld = (masters: ethercat.master.Key[]) =>
  Slave.useRetrieveMultiple({ where: { master: { in: masters } } });

const TreeItem = Device.createParentTreeItem({
  typeName: "EtherCAT master",
  icon: <Icon.Logo.EtherCAT />,
  deleteDescription: "Deleting a master also deletes the slaves on its bus.",
  resourceID: ethercat.master.resourceID,
  useRetrieve,
  useDelete,
  useHeld,
  heldID: ethercat.slave.resourceID,
  useRename,
  children: ({ client, id }) => [
    Tree.createSource(
      client.ethercat.slaves,
      { where: { master: { eq: id.key } } },
      Tree.toResource("ethercat_slave"),
    ),
  ],
});

export const TREE_ITEMS = { ethercat_master: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember(
  "ethercat_master",
  (c) => c.ethercat.masters,
);
