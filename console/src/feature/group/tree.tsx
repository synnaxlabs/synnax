// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, impact, resource, type Synnax } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Flux, Group } from "@synnaxlabs/pluto";

import { ContextMenu } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { Framer } from "@/platform/framer";
import { Group as PlatformGroup } from "@/platform/group";
import { Impact } from "@/platform/impact";
import { Link } from "@/platform/link";
import { Retention } from "@/platform/retention";
import { Tree } from "@/platform/tree";

// A folder on several Cores keeps one name, so the other Cores take it first.
const useRenameOthers = (): ((params: Tree.BeforeRenameParams) => Promise<void>) => {
  const partsOf = Tree.useParts();
  return async ({ id, name, previous, rollbacks }) => {
    const others = partsOf(id).filter((part) => !resource.idsEqual(part.id, id));
    for (const { client, id: other } of others) {
      const rename = async (to: string) =>
        await client.batch.send([client.groups.renameRequest(other.key, to)]);
      await rename(name);
      rollbacks.push(() => {
        rename(previous).catch(console.error);
      });
    }
  };
};

const useRenameInPlace = Tree.createUseRename({
  useUpdate: Group.useRename,
  resourceID: group.resourceID,
  convertKey: String,
  useBefore: useRenameOthers,
});

// A channel group's name is part of each channel path in it, so its rename and its
// moves plan through the Core first, which edits the text that names those paths.
const useRenameUnder = () => {
  const renameInPlace = useRenameInPlace();
  const renameThroughPlan = Impact.useRename();
  return (resource: Tree.Resource, root: resource.ID) => {
    if (root.type !== "channel") {
      renameInPlace(resource);
      return;
    }
    const { key } = resource.id;
    renameThroughPlan({ resource, changeOf: (name) => impact.renameGroup(key, name) });
  };
};

const useRename = () => {
  const root = Tree.useRoot();
  const rename = useRenameUnder();
  return (resource: Tree.Resource) => rename(resource, root);
};

const useDrop = (): Tree.Drop => {
  const root = Tree.useRoot();
  const move = Impact.useMove();
  return async ({ client, destination, ancestors, items }) => {
    // A root that is not a group is the top of its scope, outside every group.
    const top = resource.idsEqual(destination.id, root) && root.type !== "group";
    if (root.type === "channel") {
      await move({ items, into: top ? [] : [destination, ...ancestors] });
      return;
    }
    await client.batch.send(
      client.groups.moveRequests(
        items.map(({ id }) => id),
        top ? undefined : destination.id,
      ),
    );
  };
};

const parentOf = ({ parentID }: Tree.ContextMenuProps["selection"]): resource.ID => {
  if (parentID == null)
    throw new Error("Cannot delete folders that sit under more than one parent");
  return parentID;
};

const retrieve: Tree.Retrieve = async (c, key) => await c.groups.retrieve({ key });

/**
 * Returns the tree items of groups. A group lists its child groups and the members of
 * its scope.
 */
export const createTreeItems = (
  members: PlatformGroup.Member[],
): { group: Tree.Item } => {
  const membersOf = ({ type }: resource.ID): PlatformGroup.Member[] => {
    if (!PlatformGroup.isScope(type)) throw new Error(`no tree holds ${type} groups`);
    return members.filter((m) => group.MEMBER_RULES[m.type].scope === type);
  };

  const children: Tree.Children = ({ client, id, root }) => [
    Tree.createSource(client.groups, { parents: [id] }, Tree.toResource("group")),
    ...membersOf(root).map((m) => m.children(client, id.key)),
  ];

  const retrieveChildren = async (
    props: Tree.ChildrenProps,
  ): Promise<resource.ID[]> => {
    const resources = await Promise.all(
      children(props).map(async (source) => await source.retrieveAll()),
    );
    return resources.flat().map(({ id }) => id);
  };

  // Ungroup reads children from the Core, since the tree holds only the pages it shows.
  // Channel folders plan through the Core instead, which also moves their deleted
  // channels.
  const ungroupOn = async (
    client: Synnax,
    ids: resource.ID[],
    rootID: resource.ID,
    parentID: resource.ID,
  ): Promise<void> => {
    const selected = new Set(resource.idToString(ids));
    const childIDs = (
      await Promise.all(
        ids.map(async (id) => await retrieveChildren({ client, id, root: rootID })),
      )
    )
      .flat()
      .filter((id) => !selected.has(resource.idToString(id)));
    const parent = PlatformGroup.parentFor(parentID);
    const keys = ids.map(({ key }) => key);
    // A child that moves out can have the name of a group that the batch deletes
    // later, so each group first takes its key as its name.
    const renames =
      childIDs.length === 0
        ? []
        : keys.map((key) => client.groups.renameRequest(key, key));
    await client.batch.send([
      ...renames,
      ...client.groups.moveRequests(childIDs, parent),
      client.groups.deleteRequest(keys),
    ]);
  };

  interface UngroupParams extends Tree.ContextMenuProps {
    others: Tree.CorePart[];
  }

  const ungroup = Flux.createUpdate<UngroupParams>({
    name: "folders",
    verbs: {
      present: "delete",
      past: "deleted",
      participle: "deleting",
    },
    update: async ({ client, data }) => {
      const { selection, others } = data;
      const parentID = parentOf(selection);
      // The other Cores go first, so a Core that is away stops the delete.
      for (const other of others) {
        const parent = (await other.client.groups.retrieve({ key: other.id.key }))
          .parent;
        await ungroupOn(other.client, [other.id], other.root, parent ?? other.root);
      }
      await ungroupOn(client, selection.ids, selection.rootID, parentID);
      return data;
    },
  });

  const TreeContextMenu: Tree.ContextMenu = (props) => {
    const {
      selection: { ids, top, rootID, parentID },
      state,
    } = props;
    const { getChildren } = state;
    const hasUpdatePermission = Access.useUpdateGranted(ids);
    const hasDeletePermission = Access.useDeleteGranted(ids);
    const { update: ungroupInBatch } = ungroup.useUpdate();
    const partsOf = Tree.useParts();
    const others = ids.flatMap((id) =>
      partsOf(id).filter((part) => !resource.idsEqual(part.id, id)),
    );
    const openPlan = Impact.useDialog();
    const createEmptyGroup = PlatformGroup.useCreateEmpty({
      parent: ids[0],
      state,
      root: rootID,
    });
    const handleLink = Core.useCopyLinkToClipboard();
    const firstID = ids[0];
    const keys = ids.map(({ key }) => key);
    const resources = Tree.useResources(state, ids);
    const first = resources[0];
    const rename = useRenameUnder();
    const isSingle = ids.length === 1;
    // A closed group has unknown children, so it shows "Delete folder only".
    const isDelete = ids.every(
      (id) => getChildren(resource.idToString(id))?.length === 0,
    );
    const ungroupIcon = isDelete ? <Icon.Delete /> : <Icon.Group />;
    const handleUngroup = () => {
      if (rootID.type !== "channel") {
        ungroupInBatch({ ...props, others });
        return;
      }
      void openPlan({
        change: isDelete ? impact.deleteGroups(keys) : impact.ungroupGroups(keys),
        names: resources.map(({ name }) => name),
      });
    };
    const creators = isSingle ? membersOf(rootID) : [];
    return (
      <ContextMenu.Menu>
        {isSingle && hasUpdatePermission && (
          <ContextMenu.RenameItem
            onClick={() => rename(first, rootID)}
            shortcut={ContextMenu.RENAME_COMMAND}
          />
        )}
        <Menu.Divider />
        {isSingle && hasUpdatePermission && (
          <Menu.Item itemKey="newGroup" onClick={createEmptyGroup}>
            <Icon.Group />
            Create folder
          </Menu.Item>
        )}
        {creators.map(
          ({ type, CreateItems }) =>
            CreateItems != null && <CreateItems key={type} group={firstID.key} />,
        )}
        {hasUpdatePermission && <PlatformGroup.CreateFromSelectionItem {...props} />}
        <Impact.MoveToTierItem ids={top} />
        <Menu.Divider />
        <Tree.CopyContextMenuItem resources={resources} />
        {isSingle && (
          <>
            <Link.CopyContextMenuItem
              onClick={() => handleLink({ name: first.name, resourceID: firstID })}
            />
            <Tree.CopyJSONContextMenuItem resource={first} retrieve={retrieve} />
          </>
        )}
        {rootID.type === "channel" && (
          <>
            <Framer.DownloadDataMenuItem
              folders={keys}
              name={isSingle ? first.name : `${ids.length} folders`}
              icon={<Icon.Group />}
            />
            {isSingle && <Retention.RuleMenuItem id={firstID} name={first.name} />}
            <Framer.DeleteDataMenuItem folders={keys} />
          </>
        )}
        <Menu.Divider />
        {hasDeletePermission && (parentID != null || rootID.type === "channel") && (
          <Menu.Item itemKey="ungroup" onClick={handleUngroup}>
            {ungroupIcon}
            {isDelete ? "Delete" : `Delete ${isSingle ? "folder" : "folders"} only`}
          </Menu.Item>
        )}
        <Menu.Divider />
        <ContextMenu.ReloadConsoleItem />
      </ContextMenu.Menu>
    );
  };

  const TreeItem = Tree.createItem({
    useRename,
    icon: <Icon.Group />,
    typeName: "Folder",
    children,
    folder: true,
    canDrop: (props) => {
      const types = new Set<resource.Type>([
        "group",
        ...membersOf(props.root).map(({ type }) => type),
      ]);
      return (
        props.moved.every(({ id }) => types.has(id.type)) &&
        group.canMove({ ...props, destination: props.destination.id })
      );
    },
    useDrop,
    haulItems: ({ id }) => [id],
    ContextMenu: TreeContextMenu,
  });

  return { group: TreeItem };
};
