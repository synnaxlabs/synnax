// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, schematic } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Mosaic, Schematic as Base } from "@synnaxlabs/pluto";

import { ContextMenu } from "@/feature/schematic/ContextMenu";
import { ContextMenu as PlatformContextMenu } from "@/platform/context-menu";
import { Group } from "@/platform/group";
import { Panel } from "@/platform/panel";
import { Tree } from "@/platform/tree";

const toResource = Tree.toResource("schematic");

const useRename = Tree.createUseRename({
  useUpdate: Base.useRename,
  resourceID: schematic.resourceID,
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

/** Lists the schematics that sit in a group. */
export const GROUP_MEMBER: Group.Member = {
  type: "schematic",
  children: (client, key) =>
    Tree.createSource(client.schematics, { groups: [key] }, toResource),
};

const TreeItem = Tree.createItem({
  linkable: true,
  icon: <Icon.Schematic />,
  typeName: "Schematic",
  useOnSelect: Panel.useOpenResource,
  useRename,
  haulItems: ({ id }) => [Mosaic.createTabCreateHaulItem(resource.idToString(id))],
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { schematic: TreeItem } satisfies Tree.Items;
