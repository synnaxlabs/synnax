// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  project,
  type resource,
  type Synnax as Client,
  UnexpectedError,
} from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Project as Base, Synnax } from "@synnaxlabs/pluto";
import { map } from "@synnaxlabs/x";

import { ContextMenu } from "@/feature/project/ContextMenu";
import { ContextMenu as PlatformContextMenu } from "@/platform/context-menu";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

const toResource = Tree.toResource("project");

const useRename = Tree.createUseRename({
  useUpdate: Base.useRename,
  resourceID: project.resourceID,
  convertKey: String,
});

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const rename = useRename();
  return (
    <ContextMenu
      keys={props.selection.ids.map(({ key }) => key)}
      onRename={(record) => rename(toResource(record))}
      renameShortcut={PlatformContextMenu.RENAME_COMMAND}
      editMenuItems={<Group.CreateFromSelectionItem {...props} />}
    />
  );
};

const useOnSelect = (): ((resource: Tree.Resource) => void) => {
  const client = Synnax.use();
  const store = Session.useStore();
  const handleError = Status.useErrorHandler();
  return (resource) => {
    if (client == null) return;
    handleError(
      async () => {
        const proj = await client.projects.retrieve(resource.id.key);
        store.dispatch(Session.Project.select(proj.key));
      },
      { message: "Failed to select project", name: resource.name },
    );
  };
};

const DROPPABLE_TYPES = new Set<resource.Type>([...Base.VISUALIZATION_TYPES, "group"]);

/** Lists the projects that sit in a group. */
export const GROUP_MEMBER: Group.Member = {
  type: "project",
  children: (client, key) =>
    Tree.createSource(client.projects, { groups: [key] }, toResource),
};

/** Lists the top level of the project tree: its groups and the projects in no group. */
export const listTreeRoot = (client: Client): Tree.Source[] => [
  Tree.createSource(
    client.groups,
    { scope: "project", nested: false },
    Tree.toResource("group"),
  ),
  Tree.createSource(client.projects, { grouped: false }, toResource),
];

const children: Tree.Children = ({ client, id }) => [
  Tree.createSource(client.groups, { parents: [id] }, Tree.toResource("group")),
  ...Base.VISUALIZATION_TYPES.map((type) =>
    Tree.createSource(
      Base.VISUALIZATIONS[type](client),
      { projects: [id.key], grouped: false },
      Tree.toResource(type),
    ),
  ),
];

// A dropped visualization leaves its group. The Core moves the visualizations in a
// dropped group along with it.
const drop: Tree.Drop = async ({ client, destination, items }) => {
  const groups: resource.ID[] = [];
  const byType = new Map<Base.VisualizationType, string[]>();
  items.forEach(({ id }) => {
    if (id.type === "group") groups.push(id);
    else if (Base.isVisualizationType(id.type))
      map.getOrInsert(byType, id.type, () => []).push(id.key);
    else throw new UnexpectedError(`a ${id.type} does not belong to a project`);
  });
  await client.batch.send([
    ...client.groups.moveRequests(groups, destination.id),
    ...[...byType].flatMap(([type, keys]) =>
      Base.VISUALIZATIONS[type](client).setProjectRequest(keys, destination.id.key),
    ),
  ]);
};

const TreeItem = Tree.createItem({
  linkable: true,
  icon: <Icon.Project />,
  typeName: "Project",
  useOnSelect,
  useRename,
  children,
  ContextMenu: TreeContextMenu,
  canDrop: ({ moved }) => moved.every(({ id }) => DROPPABLE_TYPES.has(id.type)),
  drop,
});

export const TREE_ITEMS = { project: TreeItem } satisfies Tree.Items;
