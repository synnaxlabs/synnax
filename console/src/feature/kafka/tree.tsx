// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka, status, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Access, Status } from "@synnaxlabs/pluto";

import { Cluster } from "@/feature/kafka/cluster";
import { Task } from "@/feature/kafka/task";
import { ContextMenu } from "@/platform/context-menu";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

const useDeleteCluster = Tree.createUseDelete({
  type: "Kafka cluster",
  icon: "Logo.Kafka",
  useUpdate: Cluster.useDelete,
  convertKey: String,
});

const useRenameCluster = Tree.createUseRename({
  useUpdate: Cluster.useRename,
  resourceID: kafka.cluster.resourceID,
  convertKey: String,
});

const TASK_ITEMS = [
  Device.createTaskContextMenuItem({
    itemKey: "kafka.readTask",
    label: "Create read task",
    useCreate: Task.useCreateRead,
  }),
  Device.createTaskContextMenuItem({
    itemKey: "kafka.writeTask",
    label: "Create write task",
    useCreate: Task.useCreateWrite,
  }),
];

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
  } = props;
  const resourceIDs = ids.map((id) => kafka.cluster.resourceID(id.key));
  const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
  const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
  const hasCreateTaskPermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
  const handleDelete = useDeleteCluster(props);
  const resources = Tree.useResources(props.state, ids);
  const rename = useRenameCluster();
  const connect = Cluster.useConnectModal();
  if (ids.length === 0) return null;
  return (
    <ContextMenu.Menu>
      {hasUpdatePermission && ids.length === 1 && (
        <Menu.Item
          itemKey="editConnection"
          onClick={() => void connect({ deviceKey: ids[0].key })}
        >
          <Icon.Edit />
          Edit connection
        </Menu.Item>
      )}
      {hasUpdatePermission && ids.length === 1 && (
        <ContextMenu.RenameItem
          onClick={() => rename(resources[0])}
          shortcut={ContextMenu.RENAME_COMMAND}
        />
      )}
      {hasUpdatePermission && <Group.CreateFromSelectionItem {...props} />}
      <Menu.Divider />
      {ids.length === 1 && hasCreateTaskPermission && (
        <>
          {TASK_ITEMS.map((Item) => (
            <Item
              key={Item.itemKey}
              deviceKeys={[ids[0].key]}
              beforeCreate={() => {}}
            />
          ))}
          <Menu.Divider />
        </>
      )}
      <Tree.CopyContextMenuItem resources={resources} />
      <Menu.Divider />
      {hasDeletePermission && <ContextMenu.DeleteItem onClick={handleDelete} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const Content = ({ resource, icon: _icon, ...rest }: Tree.ContentProps) => {
  const { itemKey } = rest;
  const { data: cluster } = Cluster.useRetrieve({ key: resource.id.key });
  const highlight = Tree.useHighlight();
  return (
    <PTree.Item {...rest}>
      <Flex.Box x grow align="center">
        <Icon.Logo.Kafka />
        <Text.MaybeEditable
          id={List.itemNameID(itemKey)}
          allowDoubleClick={false}
          value={resource.name}
          onChange
          overflow="fade"
          status={status.keepVariants(cluster?.status?.variant, "disabled")}
          highlight={highlight}
        />
        <Tree.MatchGroup id={resource.id} />
      </Flex.Box>
      <Status.Indicator status={cluster?.status} />
    </PTree.Item>
  );
};

const TreeItem = Tree.createItem({
  useRename: useRenameCluster,
  icon: <Icon.Logo.Kafka />,
  typeName: "Kafka cluster",
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { kafka_cluster: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember(
  "kafka_cluster",
  (c) => c.kafka.clusters,
);
