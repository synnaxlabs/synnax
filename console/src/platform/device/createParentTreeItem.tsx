// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import type { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, type Flux, type Status } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";

import { ContextMenu } from "@/platform/context-menu";
import { Group } from "@/platform/group";
import { Handle } from "@/platform/handle";
import { Tree } from "@/platform/tree";

interface StatusRecord {
  status?: Status.IndicatorProps["status"];
}

export interface CreateParentTreeItemParams<R extends StatusRecord> {
  /** What the resource is called in a menu, such as "NI chassis". */
  typeName: string;
  icon: Icon.ReactElement;
  /** The text of the delete prompt, which names what the delete also removes. */
  deleteDescription: string;
  resourceID: (key: string) => resource.ID;
  useRetrieve: (query: { key: string }) => { data?: R };
  useDelete: Flux.UseUpdate<string | string[]>;
  useRename: Flux.UseUpdate<record.KeyedNamed<string>>;
  /** Lists the resources that the resource holds. */
  children: Tree.Children;
}

/**
 * Returns the tree item of a resource that owns a status and holds other resources,
 * such as a chassis that holds devices. Its menu renames, groups, copies, and deletes
 * the resource.
 */
export const createParentTreeItem = <R extends StatusRecord>({
  typeName,
  icon,
  deleteDescription,
  resourceID,
  useRetrieve,
  useDelete,
  useRename,
  children,
}: CreateParentTreeItemParams<R>): Tree.Item => {
  const useDeleteResource = Tree.createUseDelete({
    type: typeName,
    icon,
    description: deleteDescription,
    useUpdate: useDelete,
    convertKey: String,
  });
  const useRenameResource = Tree.createUseRename({
    useUpdate: useRename,
    resourceID,
    convertKey: String,
  });

  const TreeContextMenu: Tree.ContextMenu = (props) => {
    const {
      selection: { ids },
    } = props;
    const resourceIDs = ids.map((id) => resourceID(id.key));
    const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
    const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
    const handleDelete = useDeleteResource(props);
    const resources = Tree.useResources(props.state, ids);
    const rename = useRenameResource();
    if (ids.length === 0) return null;
    return (
      <ContextMenu.Menu>
        {hasUpdatePermission && ids.length === 1 && (
          <>
            <ContextMenu.RenameItem
              onClick={() => rename(resources[0])}
              shortcut={ContextMenu.RENAME_COMMAND}
            />
            <Handle.ChangeMenuItem id={ids[0]} />
          </>
        )}
        {hasUpdatePermission && <Group.CreateFromSelectionItem {...props} />}
        <Menu.Divider />
        <Tree.CopyContextMenuItem resources={resources} />
        <Menu.Divider />
        {hasDeletePermission && <ContextMenu.DeleteItem onClick={handleDelete} />}
        <Menu.Divider />
        <ContextMenu.ReloadConsoleItem />
      </ContextMenu.Menu>
    );
  };

  return Tree.createItem({
    useRename: useRenameResource,
    icon,
    typeName,
    children,
    Content: Tree.createStatusContent(useRetrieve),
    ContextMenu: TreeContextMenu,
  });
};
