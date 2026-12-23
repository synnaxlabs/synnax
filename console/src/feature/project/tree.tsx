// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, UnexpectedError } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Project as Base } from "@synnaxlabs/pluto";
import { map } from "@synnaxlabs/x";

import { Tree } from "@/platform/tree";

const DROPPABLE_TYPES = new Set<resource.Type>([...Base.VISUALIZATION_TYPES, "group"]);

// Panels are left out: the panel strip lists every one.
export const LISTED_TYPES = Base.VISUALIZATION_TYPES.filter((type) => type !== "panel");

const children: Tree.Children = ({ client, id }) => [
  Tree.createSource(client.groups, { parents: [id] }, Tree.toResource("group")),
  ...LISTED_TYPES.map((type) =>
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

// No tree shows a project as a row. The toolbar lists its children and takes drops at
// its root, and Copy in the project menu reads linkable to write a link to it.
const TreeItem = Tree.createItem({
  linkable: true,
  icon: <Icon.Project />,
  typeName: "Project",
  children,
  // Items already at the top of the project have nowhere to move.
  canDrop: ({ moved, destination }) =>
    moved.every(({ id }) => DROPPABLE_TYPES.has(id.type)) &&
    moved.some(({ ancestors }) => !resource.idsEqual(ancestors[0], destination.id)),
  drop,
});

export const TREE_ITEMS = { project: TreeItem } satisfies Tree.Items;
