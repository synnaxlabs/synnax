// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/Row.css";

import { sift, status, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Access, Location, Status } from "@synnaxlabs/pluto";

import { Environment } from "@/feature/sift/environment";
import { Task } from "@/feature/sift/task";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

const useDeleteEnvironment = Tree.createUseDelete({
  type: "Sift environment",
  icon: "Logo.Sift",
  useUpdate: Environment.useDelete,
  convertKey: String,
});

const useRenameEnvironment = Tree.createUseRename({
  useUpdate: Environment.useRename,
  resourceID: sift.environment.resourceID,
  convertKey: String,
});

const TASK_ITEMS = [
  Device.createTaskContextMenuItem({
    itemKey: "sift.streamTask",
    label: "Create stream task",
    useCreate: Task.useCreateStream,
  }),
];

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
  } = props;
  const resourceIDs = ids.map((id) => sift.environment.resourceID(id.key));
  const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
  const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
  const hasCreateTaskPermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
  const handleDelete = useDeleteEnvironment(props);
  const resources = Tree.useResources(props.state, ids);
  const rename = useRenameEnvironment();
  const connect = Environment.useConnectModal();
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

const LOCATION_FORMAT: Location.Format = { shape: "address" };

const Content = ({ resource, className, icon: _icon, ...rest }: Tree.ContentProps) => {
  const { itemKey } = rest;
  const { data: environment } = Environment.useRetrieve({ key: resource.id.key });
  const highlight = Tree.useHighlight();
  const address = environment?.address;
  const location =
    address == null
      ? ""
      : address.port == null
        ? address.host
        : `${address.host}:${address.port}`;
  return (
    <PTree.Item className={CSS.cls(className, CSS.B("device-tree-item"))} {...rest}>
      <Flex.Box x grow align="center" className={CSS.B("name-location")}>
        <span className={CSS.B("device-icon")}>
          <Icon.Logo.Sift />
        </span>
        <Text.MaybeEditable
          id={List.itemNameID(itemKey)}
          className={CSS.B("name")}
          allowDoubleClick={false}
          value={resource.name}
          onChange
          overflow="fade"
          status={status.keepVariants(environment?.status?.variant, "disabled")}
          highlight={highlight}
        />
        <Tree.MatchGroup id={resource.id} />
        {location !== "" && (
          <Location.Location
            value={location}
            format={LOCATION_FORMAT}
            className={CSS.B("device-location")}
          />
        )}
      </Flex.Box>
      <Status.Indicator status={environment?.status} />
    </PTree.Item>
  );
};

const TreeItem = Tree.createItem({
  useRename: useRenameEnvironment,
  icon: <Icon.Logo.Sift />,
  typeName: "Sift environment",
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { sift_environment: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember(
  "sift_environment",
  (c) => c.sift.environments,
);
