// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type group, resource, type Synnax } from "@synnaxlabs/client";
import type { Icon } from "@synnaxlabs/lyra/icon";
import { type Flux, Mosaic } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";
import type { ComponentType, FC, ReactNode } from "react";

import { CreateFromSelectionItem } from "@/platform/group/CreateFromSelectionItem";
import type { Member } from "@/platform/group/member";
import { createPanelItemContent } from "@/platform/group/PanelItem";
import { Panel } from "@/platform/panel";
import { Tree } from "@/platform/tree";

/** The props of the menu that a panel type shows in the tree. */
export interface TreeMenuProps<D extends record.KeyedNamed<string>> {
  keys: string[];
  onRename: (record: D) => void;
  editMenuItems: ReactNode;
}

export interface CreatePanelTreeParams<D extends record.KeyedNamed<string>> {
  /** The resource type of the panel. */
  type: group.MemberType;
  /** What the panel is called in a menu, such as "Line plot". */
  typeName: string;
  icon: Icon.ReactElement;
  resourceID: (key: string) => resource.ID;
  useUpdate: Flux.UseUpdate<record.KeyedNamed<string>>;
  ContextMenu: ComponentType<TreeMenuProps<D>>;
  /** Returns the typed client of the panel records. */
  retriever: (client: Synnax) => Tree.Retriever<{ groups: string[] }, D>;
  /** Deletes panel records and removes their window state, without a prompt. */
  delete: Tree.Delete;
  /**
   * The facts that tell two of the type apart, as the search palette shows them. The
   * hover card of an item shows them under its head.
   */
  Fields: FC<{ resourceKey: string }>;
}

/** Returns the group member and the tree item of a panel type that opens in a tab. */
export const createPanelTree = <D extends record.KeyedNamed<string>>({
  type,
  typeName,
  icon,
  resourceID,
  useUpdate,
  ContextMenu,
  retriever,
  delete: deleteResources,
  Fields,
}: CreatePanelTreeParams<D>): { GROUP_MEMBER: Member; TreeItem: Tree.Item } => {
  const toResource = Tree.toResource(type);
  const useRename = Tree.createUseRename({
    useUpdate,
    resourceID,
    convertKey: String,
  });
  const TreeContextMenu: Tree.ContextMenu = (props) => {
    const rename = useRename();
    return (
      <ContextMenu
        keys={props.selection.ids.map(({ key }) => key)}
        onRename={(record) => rename(toResource(record))}
        editMenuItems={<CreateFromSelectionItem {...props} />}
      />
    );
  };
  return {
    GROUP_MEMBER: {
      type,
      children: (client, key) =>
        Tree.createSource(retriever(client), { groups: [key] }, toResource),
    },
    TreeItem: Tree.createItem({
      linkable: true,
      icon,
      typeName,
      useOnSelect: Panel.useOpenResource,
      useRename,
      haulItems: ({ id }) => [Mosaic.createTabCreateHaulItem(resource.idToString(id))],
      ContextMenu: TreeContextMenu,
      delete: deleteResources,
      Content: createPanelItemContent(Fields),
    }),
  };
};
