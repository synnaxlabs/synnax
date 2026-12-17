// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, query, type resource } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Arc } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Arc as PlatformArc } from "@/platform/arc";
import { ContextMenu } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { Link } from "@/platform/link";
import { Panel } from "@/platform/panel";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

const toResource = Tree.toResource("arc");

const useRename = Tree.createUseRename({
  useUpdate: Arc.useRename,
  resourceID: arc.resourceID,
  convertKey: String,
});

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids, parentID },
  } = props;
  const hasUpdatePermission = Access.useUpdateGranted(ids);
  const canCreateDirectory = Access.useCreateGranted(arc.directory.TYPE_RESOURCE_ID);
  const createDirectory = PlatformArc.useCreateDirectoryFromSelection();
  const rename = useRename();
  return (
    <PlatformArc.ContextMenu
      keys={ids.map(({ key }) => key)}
      primaryMenuItems={
        canCreateDirectory &&
        hasUpdatePermission &&
        parentID != null && (
          <Menu.Item itemKey="newDirectory" onClick={() => createDirectory(props)}>
            <Icon.Group />
            New directory
          </Menu.Item>
        )
      }
      onRename={(record) => rename(toResource(record))}
    />
  );
};

interface TypeIconProps extends Icon.IconProps {
  arcKey: arc.Key;
}

const TypeIcon = ({ arcKey, ...rest }: TypeIconProps): ReactElement | null => {
  const { data: type } = Arc.useResultType({ key: arcKey });
  if (type == null) return null;
  const C = PlatformArc.TYPE_ICONS[type];
  return <C {...rest} />;
};

const FACTS = ["Arc"];

const haulPreview: Tree.HaulPreview = ({ resource, client, count }) => {
  const cached = client.arcs.watch({ key: resource.id.key }).getCached();
  const TypeGlyph = query.isLive(cached)
    ? PlatformArc.TYPE_ICONS[cached.type]
    : Icon.Arc;
  return (
    <Haul.Preview
      icon={<TypeGlyph />}
      name={resource.name}
      facts={FACTS}
      count={count}
    />
  );
};

const TreeItem = Tree.createItem({
  linkable: true,
  icon: ({ id }) => <TypeIcon arcKey={id.key} />,
  typeName: "Arc",
  haulPreview,
  hasChildren: false,
  useOnSelect: Panel.useOpenResource,
  useRename,
  ContextMenu: TreeContextMenu,
  delete: async ({ client, store, keys }) => {
    store.dispatch(Session.Arc.remove({ keys }));
    await client.arcs.delete(keys);
  },
});

const useRenameDirectory = Tree.createUseRename({
  useUpdate: Arc.Directory.useRename,
  resourceID: arc.directory.resourceID,
  convertKey: String,
});

const useDeleteDirectory = Tree.createUseDelete({
  type: "Directory",
  icon: "Group",
  useUpdate: Arc.Directory.useDelete,
  convertKey: String,
});

const DirectoryContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids, rootID },
    state,
  } = props;
  const hasCreatePermission = Access.useCreateGranted(arc.directory.TYPE_RESOURCE_ID);
  const hasUpdatePermission = Access.useUpdateGranted(ids);
  const hasDeletePermission = Access.useDeleteGranted(ids);
  const firstID = ids[0];
  const createDirectory = PlatformArc.useCreateDirectory({
    parent: firstID,
    state,
    root: rootID,
  });
  const rename = useRenameDirectory();
  const handleDelete = useDeleteDirectory(props);
  const handleLink = Core.useCopyLinkToClipboard();
  const resources = Tree.useResources(state, ids);
  const isSingle = ids.length === 1;
  return (
    <ContextMenu.Menu>
      {isSingle && hasCreatePermission && (
        <Menu.Item itemKey="newDirectory" onClick={createDirectory}>
          <Icon.Group />
          New directory
        </Menu.Item>
      )}
      <Menu.Divider />
      {isSingle && hasUpdatePermission && (
        <ContextMenu.RenameItem
          onClick={() => rename(resources[0])}
          shortcut={ContextMenu.RENAME_COMMAND}
        />
      )}
      <Menu.Divider />
      <Tree.CopyContextMenuItem resources={resources} />
      {isSingle && (
        <Link.CopyContextMenuItem
          onClick={() =>
            handleLink({ name: state.getResource(firstID).name, resourceID: firstID })
          }
        />
      )}
      <Menu.Divider />
      {hasDeletePermission && <ContextMenu.DeleteItem onClick={handleDelete} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

/** The menu for a right-click on empty space in a tree of Arcs. */
export const RootContextMenu = ({
  root,
  state,
}: Tree.RootContextMenuProps): ReactElement => {
  const createArc = PlatformArc.useCreate();
  const createDirectory = PlatformArc.useCreateDirectory({ parent: root, state, root });
  const canCreateArc = Access.useCreateGranted(arc.TYPE_RESOURCE_ID);
  const canCreateDirectory = Access.useCreateGranted(arc.directory.TYPE_RESOURCE_ID);
  return (
    <ContextMenu.Menu>
      {canCreateArc && (
        <Menu.Item itemKey="createArc" onClick={createArc}>
          <Icon.Add />
          Create Arc
        </Menu.Item>
      )}
      {canCreateDirectory && (
        <Menu.Item itemKey="newDirectory" onClick={createDirectory}>
          <Icon.Group />
          New directory
        </Menu.Item>
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const ENTRY_TYPES = new Set<resource.Type>(["arc", "arc_directory"]);

const DirectoryItem = Tree.createItem({
  icon: <Icon.Group />,
  typeName: "Directory",
  folder: true,
  children: ({ client, id }) => [
    Tree.createSource(
      client.arcs.directories,
      { parents: [id.key] },
      Tree.toResource("arc_directory"),
    ),
    Tree.createSource(client.arcs, { directories: [id.key] }, toResource),
  ],
  canDrop: ({ moved }) => moved.every(({ id }) => ENTRY_TYPES.has(id.type)),
  drop: async ({ client, destination, items }) => {
    await client.arcs.directories.move(destination.id, ...items.map(({ id }) => id));
  },
  haulItems: ({ id }) => [id],
  useRename: useRenameDirectory,
  ContextMenu: DirectoryContextMenu,
});

export const TREE_ITEMS = {
  arc: TreeItem,
  arc_directory: DirectoryItem,
} satisfies Tree.Items;
