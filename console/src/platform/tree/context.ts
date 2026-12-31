// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { type FC, use } from "react";

import type { Items } from "@/platform/tree/item";
import type { ContextMenu, Menu, RootContextMenuProps } from "@/platform/tree/types";

export interface ContextMenus {
  /** The menu for a right-click on empty space. */
  root: FC<RootContextMenuProps>;
  /** The menu for a selection of more than one resource type. */
  mixed: ContextMenu;
}

interface ContextValue {
  items: Items;
  /** The items that take drops on the root of a tree, by the type of the root. */
  rootItems: Items;
  contextMenus: ContextMenus;
}

const [Context, useContext] = context.create<ContextValue>({
  displayName: "Tree.Context",
  providerName: "Tree.Provider",
});

export { Context };

export const useItems = (): Items => useContext("Tree.useItems").items;

/**
 * @returns the menu of the records of the type on a surface outside a tree. Undefined
 * for a type with no such menu, and with no provider above.
 */
export const useRecordMenu = (type: resource.Type): Menu | undefined =>
  use(Context)?.items[type]?.Menu;

export const useRootItems = (): Items => useContext("Tree.useRootItems").rootItems;

export const useContextMenus = (): ContextMenus =>
  useContext("Tree.useContextMenus").contextMenus;

/**
 * The commands whose keys act on the resources a menu opened on. The tree provides
 * them, so a shared menu shows the keys of copy and rename only where the tree opened
 * it.
 */
export interface MenuCommands {
  copy?: string;
  rename?: string;
}

const [MenuCommandsContext, useMenuCommands] = context.create<MenuCommands>({
  displayName: "Tree.MenuCommandsContext",
  defaultValue: {},
});

export { MenuCommandsContext, useMenuCommands };
