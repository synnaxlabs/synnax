// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, type resource, type task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { type Flux, Task } from "@synnaxlabs/pluto";

import { useDelete, useRename, useRetrieve } from "@/feature/ethercat/master/queries";
import { Slave } from "@/feature/ethercat/slave";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

/** The tasks that use a slave on the bus of one of the masters. */
const useTasks = (masters: resource.ID[]): Flux.Result<task.Task[]> => {
  const held = Slave.useRetrieveMultiple({
    where: { master: { in: masters.map(({ key }) => key) } },
  });
  const devices = held.data?.map(({ key }) => ethercat.slave.resourceID(key));
  const tasks = Task.useResultMultiple(devices == null ? null : { where: { devices } });
  return held.data == null ? { ...held, data: undefined } : tasks;
};

const TreeItem = Device.createParentTreeItem({
  typeName: "EtherCAT master",
  icon: <Icon.Logo.EtherCAT />,
  deleteDescription: "Deleting a master also deletes the slaves on its bus.",
  resourceID: ethercat.master.resourceID,
  useRetrieve,
  useDelete,
  useTasks,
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
