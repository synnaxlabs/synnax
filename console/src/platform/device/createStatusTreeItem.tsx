// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type resource, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, type Flux, type Location, type Status } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";

import { ContextMenu } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import type { TaskContextMenuItem } from "@/platform/device/TaskContextMenuItems";
import { TreeItemContent } from "@/platform/device/TreeItemContent";
import type { ConnectParams } from "@/platform/device/types";
import { Group } from "@/platform/group";
import { Handle } from "@/platform/handle";
import { Link } from "@/platform/link";
import type { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";

interface StatusRecord {
  status?: Status.IndicatorProps["status"];
}

export interface StatusTreeItemLocation<R> {
  /** @returns where the resource sits, such as "10.0.0.5:502". Hidden when empty. */
  value: (record: R) => string;
  format?: Location.Format;
}

export interface CreateStatusTreeItemParams<R extends StatusRecord> extends Pick<
  Tree.CreateItemParams,
  "canDrop" | "useDrop"
> {
  /** What the resource is called in a menu, such as "Modbus server". */
  typeName: string;
  icon: Icon.ReactElement;
  resourceID: (key: string) => resource.ID;
  useRetrieve: (query: { key: string }) => { data?: R };
  useDelete: Flux.UseUpdate<string | string[]>;
  /** Renames the resource. Without it, the item has no rename. */
  useRename?: Flux.UseUpdate<record.KeyedNamed<string>>;
  /** Opens the connect form from an edit connection item. Without it, no item. */
  useConnectModal?: Modals.PromptHook<ConnectParams, string>;
  /** Items that create a task for the resource when one resource is selected. */
  taskItems?: TaskContextMenuItem[];
  /** Retrieves the record for a copy as JSON item. Without it, no item. */
  retrieve?: Tree.Retrieve;
  linkable?: boolean;
  /** Lists what shows under the resource. Without it, the item does not expand. */
  children?: Tree.Children;
  /** Shows where the resource sits, as a device row does. */
  location: StatusTreeItemLocation<R>;
  /** Whether nothing checks the resource, so its status holds in an outage. */
  connectionless?: boolean;
}

/**
 * Returns the tree item of a resource that owns a status. It shows the logo, the name,
 * the location, and the status, and has a menu to copy, delete, and optionally rename
 * the resource.
 */
export const createStatusTreeItem = <R extends StatusRecord>({
  typeName,
  icon,
  resourceID,
  useRetrieve,
  useDelete,
  useRename,
  useConnectModal,
  taskItems = [],
  retrieve,
  linkable,
  children,
  location,
  connectionless,
  canDrop,
  useDrop,
}: CreateStatusTreeItemParams<R>): Tree.Item => {
  const useDeleteResource = Tree.createUseDelete({
    type: typeName,
    icon,
    useUpdate: useDelete,
    convertKey: String,
  });

  const useConnect = useConnectModal ?? (() => null);

  const useRenameResource =
    useRename == null
      ? undefined
      : Tree.createUseRename({ useUpdate: useRename, resourceID, convertKey: String });
  const useRenameOrNull = useRenameResource ?? (() => null);
  const renameable = useRenameResource != null;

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
    const handleLink = Core.useCopyLinkToClipboard();
    if (ids.length === 0) return null;
    return (
      <ContextMenu.Menu>
        {rename != null && ids.length === 1 && hasUpdatePermission && (
          <>
            <ContextMenu.RenameItem
              onClick={() => rename(resources[0])}
              shortcut={ContextMenu.RENAME_COMMAND}
            />
            <Handle.ChangeMenuItem id={ids[0]} />
          </>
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
        {hasUpdatePermission && <Group.CreateFromSelectionItem {...props} />}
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
        {linkable === true && resources.length === 1 && (
          <Link.CopyContextMenuItem
            onClick={() =>
              handleLink({ name: resources[0].name, resourceID: resources[0].id })
            }
          />
        )}
        {retrieve != null && resources.length === 1 && (
          <Tree.CopyJSONContextMenuItem resource={resources[0]} retrieve={retrieve} />
        )}
        <Menu.Divider />
        {hasDeletePermission && <ContextMenu.DeleteItem onClick={handleDelete} />}
        <Menu.Divider />
        <ContextMenu.ReloadConsoleItem />
      </ContextMenu.Menu>
    );
  };

  const Content = ({ resource, icon: _icon, ...rest }: Tree.ContentProps) => {
    const { data } = useRetrieve({ key: resource.id.key });
    return (
      <TreeItemContent
        {...rest}
        resource={resource}
        logo={icon}
        deviceStatus={data?.status}
        connectionless={connectionless}
        location={data == null ? "" : location.value(data)}
        locationFormat={location.format}
        renameable={renameable}
      />
    );
  };

  return Tree.createItem({
    icon,
    typeName,
    linkable,
    children,
    useRename: useRenameResource,
    Content,
    ContextMenu: TreeContextMenu,
    canDrop,
    useDrop,
  });
};
