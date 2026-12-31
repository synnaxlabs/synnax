// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, type Synnax } from "@synnaxlabs/client";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { Status } from "@synnaxlabs/lyra/status";
import { Tree } from "@synnaxlabs/lyra/tree";
import { unique } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";
import { useStore } from "react-redux";

import { ContextMenu } from "@/platform/context-menu";
import { CoreScope } from "@/platform/core-scope";
import { Errors } from "@/platform/errors";
import { Panel } from "@/platform/panel";
import { CopyContextMenuItem } from "@/platform/tree/CopyContextMenuItem";
import type { Item } from "@/platform/tree/item";
import { Store } from "@/platform/tree/store";
import type {
  ContextMenuProps,
  GetResource,
  RootContextMenuProps,
  TreeState,
} from "@/platform/tree/types";
import { useResources } from "@/platform/tree/useResource";
import type { Session } from "@/session";

/** A menu that holds only the reload of the Console. */
export const FallbackContextMenu = (): ReactElement => (
  <ContextMenu.Menu>
    <ContextMenu.ReloadConsoleItem />
  </ContextMenu.Menu>
);

/**
 * A menu that holds Copy and the reload of the Console, for a selection with no menu of
 * its own. Cmd+C copies a resource of any type.
 */
export const CopyContextMenu = ({
  selection: { ids },
  state,
}: ContextMenuProps): ReactElement => {
  const resources = useResources(state, ids);
  return (
    <ContextMenu.Menu>
      <CopyContextMenuItem resources={resources} />
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

interface SelectionContextMenuProps extends ContextMenuProps {
  menu: FC<ContextMenuProps>;
}

// A resource deleted while its menu is open stays in the selection. A menu reads every
// selected resource as present.
const SelectionContextMenu = ({ menu: M, ...props }: SelectionContextMenuProps) => {
  const resources = useResources(props.state, props.selection.ids);
  if (resources.length < props.selection.ids.length) return <FallbackContextMenu />;
  return <M {...props} />;
};

export interface UseMenuProps {
  client: Synnax;
  partners: { core: string; client: Synnax; root: resource.ID }[];
  store: Store.Store;
  root: resource.ID;
  selected: string[];
  state: TreeState;
  /** The menu for a right-click on empty space. */
  rootContextMenu: FC<RootContextMenuProps>;
  /** The menu for a selection of more than one resource type. */
  mixedContextMenu: FC<ContextMenuProps>;
  resolveItem: (type: resource.Type) => Item;
  handleError: Status.ErrorHandler;
}

/** Returns the context menu of a tree: for the selection, or for empty space. */
export const useMenu = ({
  client: windowClient,
  partners,
  store,
  root: windowRoot,
  selected,
  state,
  rootContextMenu: RootContextMenu,
  mixedContextMenu,
  resolveItem,
  handleError,
}: UseMenuProps): ((props: Menu.ContextMenuMenuProps) => ReactElement) => {
  const openTab = Panel.useOpenTab();
  const session = useStore<Session.State, Session.Action>();

  const render = ({ keys: targets }: Menu.ContextMenuMenuProps): ReactElement => {
    // The node that loads more names no resource, so it opens the root menu.
    const clicked = targets.filter((key) => !Store.isMoreKey(key));
    const chosen = selected.filter((key) => !Store.isMoreKey(key));
    if (clicked.length === 0)
      return <RootContextMenu root={windowRoot} state={state} />;
    const rightClickedButNotSelected = clicked.find((v) => !chosen.includes(v));
    // A right-click outside the selection shows a menu for that item alone. Otherwise
    // the selection state gives the keys, since the virtual tree can lack the DOM
    // elements.
    const keys =
      rightClickedButNotSelected != null ? [rightClickedButNotSelected] : chosen;
    const ids = Store.parseKeys(keys);
    // A menu acts on the Core that has the items.
    const cores = unique.unique(keys.map(CoreScope.coreOf));
    const partner = partners.find(({ core }) => core === cores[0]);
    const { client, root } = partner ?? { client: windowClient, root: windowRoot };
    // A selected node's own children do not count, since an action on the node carries
    // them along. Flat search results show both at the same depth.
    const contained = store.getContained(keys);
    const { keys: top } = Tree.filterShape(
      state.shape,
      (key) => keys.includes(key) && !contained.has(key),
    );
    const ancestors = top.map((key) => store.getAncestors(key));
    const parents = unique.by(
      ancestors.map(([parent]) => parent),
      (id) => resource.idToString(id),
    );
    const ancestorKeys = ancestors.map((list) => new Set(resource.idToString(list)));
    // The top is empty when each selected resource was deleted while the menu is open.
    const ancestorID =
      ancestors[0]?.find((id) =>
        ancestorKeys.every((keys) => keys.has(resource.idToString(id))),
      ) ?? root;
    // A record that shows under several parents counts once, at its first node.
    const topNodes = unique.by(top, (key) => resource.idToString(Store.parseKey(key)));
    // A record can show under several parents, so its ID gives the clicked node.
    const nodes = new Map(
      keys.map((key) => [resource.idToString(Store.parseKey(key)), key]),
    );
    const nodeOf = (id: resource.ID | string): string => {
      const key = Store.toKey(id);
      return nodes.get(key) ?? key;
    };
    const getResource = ((id: resource.ID | string | (resource.ID | string)[]) =>
      Array.isArray(id)
        ? state.getResource(id.map(nodeOf))
        : state.getResource(nodeOf(id))) as GetResource;
    const props: ContextMenuProps = {
      selection: {
        rootID: root,
        parentID: parents.length === 1 ? parents[0] : null,
        ancestorID,
        ids,
        top: topNodes.map(Store.parseKey),
        topAncestors: topNodes.map((key) => store.getAncestors(key)),
      },
      state: { ...state, getResource },
      client,
      store: session,
      openTab,
      handleError,
    };
    // Items of two Cores have no action in common yet but the copy of their names.
    if (cores.length > 1)
      return <SelectionContextMenu menu={CopyContextMenu} {...props} />;
    const allSameType = ids.every((id) => id.type === ids[0].type);
    const M = allSameType
      ? (resolveItem(ids[0].type).ContextMenu ?? CopyContextMenu)
      : mixedContextMenu;
    const menu = <SelectionContextMenu menu={M} {...props} />;
    if (partner == null) return menu;
    return (
      <CoreScope.Page core={partner.core} client={partner.client}>
        {menu}
      </CoreScope.Page>
    );
  };

  return (props) => (
    <Errors.SuspenseBoundary loading={null}>{render(props)}</Errors.SuspenseBoundary>
  );
};
