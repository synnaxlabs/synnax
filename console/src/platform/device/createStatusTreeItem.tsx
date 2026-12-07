// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type resource, status, task } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Access, type Flux, Status } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";

import { ContextMenu } from "@/platform/context-menu";
import type { TaskContextMenuItem } from "@/platform/device/TaskContextMenuItems";
import type { ConnectParams } from "@/platform/device/types";
import type { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";

export interface CreateStatusTreeItemParams {
  /** What the resource is called in a menu, such as "Modbus server". */
  typeName: string;
  icon: Icon.ReactElement;
  resourceID: (key: string) => resource.ID;
  useRetrieve: (query: { key: string }) => {
    data?: { status?: Status.IndicatorProps["status"] };
  };
  useDelete: Flux.UseUpdate<string | string[]>;
  /** Renames the resource. Without it, the item has no rename. */
  useRename?: Flux.UseUpdate<record.KeyedNamed<string>>;
  /** Opens the connect form from an edit connection item. Without it, no item. */
  useConnectModal?: Modals.PromptHook<ConnectParams, string>;
  /** Items that create a task for the resource when one resource is selected. */
  taskItems?: TaskContextMenuItem[];
  linkable?: boolean;
}

/**
 * Returns the tree item of a resource that owns a status. It shows the logo, the name,
 * and the status, and has a menu to copy, delete, and optionally rename the resource.
 */
export const createStatusTreeItem = ({
  typeName,
  icon,
  resourceID,
  useRetrieve,
  useDelete,
  useRename,
  useConnectModal,
  taskItems = [],
  linkable,
}: CreateStatusTreeItemParams): Tree.Item => {
  const useDeleteResource = Tree.createUseDelete({
    type: typeName,
    useUpdate: useDelete,
    convertKey: String,
  });

  const useConnect = useConnectModal ?? (() => null);

  const useRenameResource =
    useRename == null
      ? undefined
      : Tree.createUseRename({ useUpdate: useRename, resourceID, convertKey: String });
  const useRenameOrNull = useRenameResource ?? (() => null);
  const renamable = useRenameResource != null;

  const TreeContextMenu: Tree.ContextMenu = (props) => {
    const {
      selection: { ids },
    } = props;
    const resourceIDs = ids.map((id) => resourceID(id.key));
    const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
    const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
    const hasCreateTaskPermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
    const handleDelete = useDeleteResource(props);
    const resources = Tree.useResources(props.state, ids);
    const connect = useConnect();
    const rename = useRenameOrNull();
    if (ids.length === 0) return null;
    return (
      <ContextMenu.Menu>
        {rename != null && ids.length === 1 && hasUpdatePermission && (
          <ContextMenu.RenameItem
            onClick={() => rename(resources[0])}
            shortcut={ContextMenu.RENAME_COMMAND}
          />
        )}
        {connect != null && ids.length === 1 && hasUpdatePermission && (
          <Menu.Item
            itemKey="editConnection"
            onClick={() => void connect({ deviceKey: ids[0].key })}
          >
            <Icon.Edit />
            Edit connection
          </Menu.Item>
        )}
        {taskItems.length > 0 && ids.length === 1 && hasCreateTaskPermission && (
          <>
            <Menu.Divider />
            {taskItems.map((Item) => (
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
    const { data } = useRetrieve({ key: resource.id.key });
    const highlight = Tree.useHighlight();
    return (
      <PTree.Item {...rest}>
        <Flex.Box x grow align="center">
          {icon}
          <Text.MaybeEditable
            id={List.itemNameID(itemKey)}
            allowDoubleClick={false}
            value={resource.name}
            onChange={renamable}
            overflow="fade"
            status={status.keepVariants(data?.status?.variant, "disabled")}
            highlight={highlight}
          />
          <Tree.MatchGroup id={resource.id} />
        </Flex.Box>
        <Status.Indicator status={data?.status} />
      </PTree.Item>
    );
  };

  return Tree.createItem({
    icon,
    typeName,
    linkable,
    useRename: useRenameResource,
    Content,
    ContextMenu: TreeContextMenu,
  });
};
