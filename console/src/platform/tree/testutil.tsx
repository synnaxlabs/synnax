// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, group, rack, resource, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { array, sleep, TimeSpan, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  getConfig,
  type Matcher,
  type MatcherFunction,
  render,
  type RenderOptions,
  type RenderResult,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement, ReactNode } from "react";
import { describe, expect, it, type Mock, vi } from "vitest";

import { Channel } from "@/platform/channel";
import { Device } from "@/platform/device";
import { Errors } from "@/platform/errors";
import type { Group } from "@/platform/group";
import { Link } from "@/platform/link";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import {
  CaptureStatuses,
  type ConsolePreloadedState,
  createConsoleWrapper,
  createTestStore,
  getIconButton,
  renderSuspended,
  renderWithConsole,
  selectTestProject,
  type TestStore,
  uniqueToken,
} from "@/testutil";

export interface StateOptions extends Partial<Tree.TreeState> {
  /** The nodes the state shows. Defaults to the resources, all at the top level. */
  nodes?: PTree.Node<string>[];
  expanded?: string[];
}

/**
 * Builds a {@link Tree.TreeState} backed by the given resources and nodes. getResource
 * resolves against the resources; the mutating members are no-ops unless overridden.
 */
export const createState = (
  resources: Tree.Resource[],
  {
    nodes = resources.map((r) => ({ key: resource.idToString(r.id) })),
    expanded = [],
    ...overrides
  }: StateOptions = {},
): Tree.TreeState => {
  const byKey = new Map(resources.map((r) => [resource.idToString(r.id), r]));
  const lookup = (id: resource.ID | string): Tree.Resource | undefined =>
    byKey.get(typeof id === "string" ? id : resource.idToString(id));
  const resolve = (id: resource.ID | string): Tree.Resource => {
    const found = lookup(id);
    if (found != null) return found;
    const key = typeof id === "string" ? id : resource.idToString(id);
    throw new Error(`resource ${key} not found in test state`);
  };
  // Like the tree's, the list form leaves out the IDs it holds no resource for.
  const getResource = ((id: resource.ID | string | (resource.ID | string)[]) =>
    Array.isArray(id)
      ? id.map(lookup).filter((r) => r != null)
      : resolve(id)) as Tree.GetResource;
  const children = new Map<string, string[]>();
  const parents = new Map<string, string>();
  const index = (parent: string, level: PTree.Node<string>[]) =>
    level.forEach(({ key, children: below }) => {
      parents.set(key, parent);
      if (below == null) return;
      children.set(
        key,
        below.map((child) => child.key),
      );
      index(key, below);
    });
  index("", nodes);
  return {
    shape: PTree.flatten({ nodes, expanded }),
    getChildren: (key) => children.get(key),
    getParent: (key) => parents.get(key),
    getAncestors: (key) => {
      const ancestors: Tree.Resource[] = [];
      for (let p = parents.get(key); p != null && p !== ""; p = parents.get(p)) {
        const found = lookup(p);
        if (found != null) ancestors.push(found);
      }
      return ancestors;
    },
    addDraft: () => () => {},
    getResource,
    subscribeResource: () => () => {},
    setSelection: () => {},
    expand: () => {},
    contract: () => {},
    ...overrides,
  };
};

/** Builds a tree resource for the given id and name. */
export const createResource = (id: resource.ID, name: string): Tree.Resource => ({
  key: resource.idToString(id),
  id,
  name,
});

/** Lists the groups whose parent is the node. */
const listChildGroups: Tree.Children = ({ client, id }) => [
  Tree.createSource(client.groups, { parents: [id] }, Tree.toResource("group")),
];

/**
 * Builds a group item that lists its child groups and moves dropped groups into it.
 * Params override any part of the item.
 */
export const createGroupItem = (
  params: Partial<Tree.CreateItemParams> = {},
): Tree.Item =>
  Tree.createItem({
    children: listChildGroups,
    folder: true,
    drop: async ({ client, destination, items }) =>
      await client.groups.setParent(
        items.map(({ id }) => id.key),
        destination.id,
      ),
    ...params,
  });

export interface SpiedGroupItems {
  items: Tree.Items;
  /** Called with the props of each render of the menu. */
  menuSpy: Mock<(props: Tree.ContextMenuProps) => void>;
}

/** @returns group items whose menu shows "group service menu" and spies its props. */
export const createSpiedGroupItems = (): SpiedGroupItems => {
  const menuSpy = vi.fn<(props: Tree.ContextMenuProps) => void>();
  const ContextMenu = (props: Tree.ContextMenuProps): ReactElement => {
    menuSpy(props);
    return <span>group service menu</span>;
  };
  return { items: { group: createGroupItem({ ContextMenu }) }, menuSpy };
};

const listMembers = (client: Synnax, key: group.Key): Tree.Source[] => [
  Tree.createSource(
    client.groups,
    { parents: [group.resourceID(key)] },
    Tree.toResource("group"),
  ),
  Tree.createSource(client.channels, { where: { groups: [key] } }, (ch) =>
    Tree.toResource("channel")(ch.payload),
  ),
];

/** The items of a tree and the lister of its root. */
export interface ScopeTree extends Required<
  Pick<RenderLiveTreeOptions, "items" | "listRoot">
> {}

/**
 * Builds a tree rooted at the channel scope, which offers group creation. The root
 * lists the groups and channels in the container group instead of the whole scope, and
 * so does each group. groupParams override any part of the group item.
 */
export const createScopeTree = (
  container: group.Key,
  groupParams: Partial<Tree.CreateItemParams> = {},
): ScopeTree => ({
  items: {
    group: createGroupItem({
      children: ({ client, id }) => listMembers(client, id.key),
      ...groupParams,
    }),
  },
  listRoot: (client) => listMembers(client, container),
});

/** The groups that {@link createSearchTree} makes. */
export interface SearchTree {
  root: resource.ID;
  bravo: group.Key;
  tok: string;
  names: Record<
    "alpha" | "bravo" | "charlie" | "delta" | "echo" | "golf" | "hotel",
    string
  >;
}

// root > alpha > {bravo > {charlie, hotel}, golf}, root > delta, root > echo. Only
// alpha, charlie, and delta match the token.
export const createSearchTree = async (client: Synnax): Promise<SearchTree> => {
  const tok = uniqueToken();
  const names = {
    alpha: `${tok} alpha`,
    bravo: uniqueName("bravo"),
    charlie: `${tok} charlie`,
    delta: `${tok} delta`,
    echo: uniqueName("echo"),
    golf: uniqueName("golf"),
    hotel: uniqueName("hotel"),
  };
  const root = await client.groups.create({
    scope: "channel",
    name: uniqueName("root"),
  });
  const rootID = group.resourceID(root.key);
  const alpha = await client.groups.create({ parent: rootID, name: names.alpha });
  const alphaID = group.resourceID(alpha.key);
  const bravo = await client.groups.create({ parent: alphaID, name: names.bravo });
  const bravoID = group.resourceID(bravo.key);
  await client.groups.create({ parent: bravoID, name: names.charlie });
  await client.groups.create({ parent: bravoID, name: names.hotel });
  await client.groups.create({ parent: alphaID, name: names.golf });
  await client.groups.create({ parent: rootID, name: names.delta });
  await client.groups.create({ parent: rootID, name: names.echo });
  return { root: rootID, bravo: bravo.key, tok, names };
};

/** The root of a tree whose children come from {@link createHostItems}. */
export const HOST_ID: resource.ID = { type: "builtin", key: "host" };

/**
 * Builds the item of a tree rooted at HOST_ID that lists the records of the sources,
 * for specs whose records sit in no group.
 */
export const createHostItems = (
  children: (client: Synnax) => Tree.Source[],
): Tree.Items => ({
  [HOST_ID.type]: Tree.createItem({
    children: ({ client }) => children(client),
  }),
});

/** Returns the keys of the groups whose parent is the given resource. */
export const retrieveChildGroupKeys = async (
  client: Synnax,
  parent: resource.ID,
): Promise<string[]> =>
  (await client.groups.retrieve({ parents: [parent] })).map(({ key }) => key);

export interface CreateSelectionParams {
  ids: resource.ID[];
  rootID?: resource.ID;
  parentID?: resource.ID | null;
  /** Defaults to the parent, or to the root when the parent is null. */
  ancestorID?: resource.ID;
  /** Defaults to the parent and the root for each item. */
  topAncestors?: resource.ID[][];
}

/** Builds the selection portion of {@link Tree.ContextMenuProps}. */
export const createSelection = ({
  ids,
  rootID = channel.TYPE_RESOURCE_ID,
  parentID = rootID,
  ancestorID = parentID ?? rootID,
  topAncestors = ids.map(() =>
    parentID == null || resource.idsEqual(parentID, rootID)
      ? [rootID]
      : [parentID, rootID],
  ),
}: CreateSelectionParams): Tree.ContextMenuProps["selection"] => ({
  ids: array.toArray(ids),
  top: array.toArray(ids),
  topAncestors,
  rootID,
  parentID,
  ancestorID,
});

export interface CreateBasePropsParams {
  client: Synnax;
  store: Session.Store;
  overrides?: Partial<Tree.BaseProps>;
}

/**
 * Builds {@link Tree.BaseProps} with the given client and store. The tab and error
 * callbacks default to no-ops. Pass overrides, such as vi.fn() spies, to observe them.
 */
export const createBaseProps = ({
  client,
  store,
  overrides = {},
}: CreateBasePropsParams): Tree.BaseProps => ({
  client,
  store,
  openTab: () => undefined,
  handleError: () => undefined,
  ...overrides,
});

export interface RenderCopyContextMenuItemOptions {
  /** Resources backing the tree state. */
  resources: Tree.Resource[];
  /** The selected ids; defaults to every resource. */
  selected?: resource.ID[];
  items?: Tree.Items;
  preloadedState?: ConsolePreloadedState;
}

/**
 * Renders Tree.CopyContextMenuItem in a menu. Returns a getter for the statuses it
 * raises.
 */
export const renderCopyContextMenuItem = async ({
  resources,
  selected,
  items = {},
  preloadedState,
}: RenderCopyContextMenuItemOptions): Promise<() => Status.NotificationSpec[]> => {
  const store = await createTestStore({ preloadedState });
  const keys = new Set(selected?.map((id) => resource.idToString(id)));
  const copied =
    selected == null ? resources : resources.filter(({ key }) => keys.has(key));
  let statuses: Status.NotificationSpec[] = [];
  await renderWithConsole(
    <Tree.Provider items={items}>
      <Menu.Menu>
        <Tree.CopyContextMenuItem resources={copied} />
      </Menu.Menu>
      <CaptureStatuses onStatuses={(next) => (statuses = next)} />
    </Tree.Provider>,
    { store },
  );
  return () => statuses;
};

export interface RenderLiveTreeOptions extends Pick<RenderOptions, "onCaughtError"> {
  client: Synnax;
  root: resource.ID | null;
  /** Real item overrides; every other resource type falls back to Tree.DefaultItem. */
  items?: Tree.Items;
  /** The items that take drops on the root, by the type of the root. */
  rootItems?: Tree.Items;
  listRoot?: Tree.TreeProps["listRoot"];
  /** Extra siblings rendered alongside the tree, e.g. CaptureStatuses. */
  extra?: ReactNode;
  /** The client that creates the session's project; defaults to the rendering one. */
  projectClient?: Synnax;
  /** Renders a search action and field above the tree. */
  search?: Tree.UseSearch;
  preloadedState?: ConsolePreloadedState;
  contextMenus?: Tree.ContextMenus;
  /** The keys of the commands, by command. */
  bindings?: Record<string, string[]>;
}

export interface LiveTreeHandle extends RenderResult {
  store: TestStore;
}

/**
 * Renders the real Tree.Tree against the live Core inside the full console
 * provider stack, with a mounted modal stack so context-menu flows can open prompts.
 * An active project is established so
 * onSelect handlers that place a tab have a project to create panels under.
 */
interface SearchableTreeProps extends Pick<Tree.TreeProps, "listRoot"> {
  root: resource.ID | null;
}

const createSearchableTree = (useSearch: Tree.UseSearch) => {
  const SearchableTree = ({ root, listRoot }: SearchableTreeProps): ReactElement => {
    const search = useSearch(root);
    return (
      <>
        {search.open ? (
          <Tree.SearchField search={search} />
        ) : (
          <Tree.SearchAction search={search} />
        )}
        <Tree.Tree root={root} listRoot={listRoot} search={search} />
      </>
    );
  };
  return SearchableTree;
};

export const renderLiveTree = async ({
  client,
  root,
  items = {},
  rootItems,
  listRoot,
  extra,
  projectClient = client,
  search,
  contextMenus,
  onCaughtError,
  preloadedState,
  bindings,
}: RenderLiveTreeOptions): Promise<LiveTreeHandle> => {
  const { wrapper, store } = await createConsoleWrapper({
    client,
    preloadedState,
    bindings,
  });
  // The Console shows only the tree of the selected project.
  if (root?.type === "project" && root.key !== "")
    store.dispatch(Session.Project.select(root.key));
  else await selectTestProject(store, projectClient);
  const SearchableTree = search == null ? null : createSearchableTree(search);
  // The Console renders every tree under the tooltip config of Pluto.Provider, which
  // keeps one tooltip open at a time.
  const rendered = render(
    <Tooltip.Config>
      <Haul.Provider>
        <Tree.Provider items={items} rootItems={rootItems} contextMenus={contextMenus}>
          {/* Each toolbar that lists channels reads their values for its lines. */}
          <Channel.Readouts visible>
            {SearchableTree == null ? (
              <Tree.Tree root={root} listRoot={listRoot} />
            ) : (
              <SearchableTree root={root} listRoot={listRoot} />
            )}
          </Channel.Readouts>
          <Modals.Stack />
        </Tree.Provider>
      </Haul.Provider>
      {extra}
    </Tooltip.Config>,
    { wrapper, onCaughtError },
  );
  return { ...rendered, store };
};

/** Renders a tree of groups under root that searches with search. */
export const renderSearchableTree = async (
  client: Synnax,
  root: resource.ID,
  search: Tree.UseSearch,
): Promise<LiveTreeHandle> =>
  await renderLiveTree({ client, root, items: { group: createGroupItem() }, search });

/** Returns how many trees an open search hides. */
export const countHiddenTrees = (): number =>
  document.querySelectorAll(".lyra-tree.console-tree--hidden").length;

const SCROLL_STEP = 200;
// A search hides the browse tree, so the helpers skip it as a user does.
const VISIBLE_TREE = ".lyra-tree:not(.console-tree--hidden)";
const QUERY_OPTIONS = { ignore: "script, style, .console-tree--hidden *" };

const SWEEP_INTERVAL = TimeSpan.milliseconds(50);

const rowsHeight = (container: HTMLElement): number => {
  const rows = container.querySelector<HTMLElement>(
    `${VISIBLE_TREE} .lyra-list__virtualizer`,
  );
  return rows == null ? 0 : parseInt(rows.style.minHeight, 10);
};

const SHOW_MORE = "Show more";

interface Sweep {
  /** Set when a show more node mounts during the sweep. */
  more: boolean;
}

// Sweeps from the top by default: a previous lookup can leave the tree scrolled past
// the row. Rows can land during the sweep, so it reads the height at each step.
const sweepTree = async (
  container: HTMLElement,
  text: Matcher,
  from = 0,
  sweep?: Sweep,
): Promise<HTMLElement | null> => {
  const tree = container.querySelector<HTMLElement>(VISIBLE_TREE);
  if (tree == null) return null;
  for (let offset = from; offset <= rowsHeight(container); offset += SCROLL_STEP) {
    await act(async () => {
      tree.scrollTop = offset;
      fireEvent.scroll(tree);
    });
    const label = within(container).queryByText(text, QUERY_OPTIONS);
    if (label != null) return label;
    if (sweep != null && !sweep.more)
      sweep.more =
        within(container).queryAllByText(SHOW_MORE, QUERY_OPTIONS).length > 0;
  }
  return null;
};

const MAX_PAGES = 20;
const BOTTOM_SPAN = 5 * SCROLL_STEP;

const bottomOffset = (container: HTMLElement): number =>
  Math.max(0, rowsHeight(container) - BOTTOM_SPAN);

// Loads the next page of a folder, as a user does, until the label shows. A page that
// lands where the show more node was, so the label sweep starts there. The last folder
// pages near the bottom, so the node sweep starts there. A tree with no rows has no
// page to load. Rows that land during its node sweeps would only pass under them and
// use up the timeout, so the next label sweep looks for them instead.
const pageTo = async (
  container: HTMLElement,
  text: Matcher,
): Promise<HTMLElement | null> => {
  if (rowsHeight(container) === 0) return null;
  for (let page = 0; page < MAX_PAGES; page++) {
    const height = rowsHeight(container);
    const more =
      (await sweepTree(container, SHOW_MORE, bottomOffset(container))) ??
      (await sweepTree(container, SHOW_MORE));
    if (more == null) return null;
    const at = container.querySelector<HTMLElement>(VISIBLE_TREE)?.scrollTop ?? 0;
    await act(async () => {
      fireEvent.click(more);
    });
    await waitFor(() => {
      if (more.isConnected && rowsHeight(container) === height)
        throw new Error("the next page has not landed");
    });
    const found = await sweepTree(container, text, at);
    if (found != null) return found;
  }
  return null;
};

/**
 * Finds the tree label matching text, scrolling the tree when the row sits outside the
 * window and loading the next pages of a folder. The tree keeps only the rows near the
 * window mounted, so a label further down reaches the DOM the same way a user reaches
 * it. Tries again until the label loads, or until a try that starts after the async
 * util timeout ends with the tree at the same height. Leaves the tree scrolled where
 * the label was found.
 */
const findTreeLabel = async (
  text: Matcher,
  container: HTMLElement,
): Promise<HTMLElement> => {
  const deadline = performance.now() + getConfig().asyncUtilTimeout;
  // A sweep from the top reaches the end of a full page only after a hundred steps. A
  // tree that mounted no show more node during the sweeps has no page to load.
  const attempt = async () => {
    const sweep: Sweep = { more: false };
    return (
      (await sweepTree(container, text, bottomOffset(container), sweep)) ??
      (await sweepTree(container, text, 0, sweep)) ??
      (sweep.more ? await pageTo(container, text) : null)
    );
  };
  let label = within(container).queryByText(text, QUERY_OPTIONS);
  // One attempt on a tall tree can outlast the timeout, and a row that lands above the
  // sweep waits for the next attempt. So the last attempt starts after the deadline,
  // and no row lands during it.
  while (label == null) {
    const late = performance.now() >= deadline;
    const height = rowsHeight(container);
    label = await attempt();
    if (label != null || (late && rowsHeight(container) === height)) break;
    await act(async () => await sleep.sleep(SWEEP_INTERVAL));
  }
  return label ?? within(container).getByText(text, QUERY_OPTIONS);
};

/**
 * Matches the whole name of a tree item, including a search result name that the
 * search tints in parts.
 */
export const itemName =
  (name: string): MatcherFunction =>
  (_, el) =>
    el?.matches(".lyra-text:not(.lyra-tree__item)") === true && el.textContent === name;

/**
 * Finds the rendered tree row containing the given text. A page with several trees
 * passes the element that holds the one to look in.
 */
export const findTreeRow = async (
  text: Matcher,
  container: HTMLElement = document.body,
): Promise<HTMLElement> => {
  const label = await findTreeLabel(text, container);
  const row = label.closest<HTMLElement>(".lyra-tree__item");
  if (row == null) throw new Error(`tree row for ${String(text)} not found`);
  return row;
};

/** Right-clicks the tree row containing text, opening its service context menu. A
 * menu that suspends must mount inside an async act: a suspension mounted under
 * sync act never retries when its promise resolves, so the menu stays empty. */
export const openTreeRowContextMenu = async (
  text: Matcher,
  container?: HTMLElement,
): Promise<void> => {
  const row = await findTreeRow(text, container);
  await act(async () => {
    fireEvent.contextMenu(row);
  });
};

/** Returns the icon named by its registry name inside the tree row, or null. */
export const findTreeRowIcon = async (
  text: string,
  icon: string,
): Promise<Element | null> =>
  (await findTreeRow(text)).querySelector(`.lyra-icon--${icon}`);

/** Right-clicks the tree's empty space, opening the root context menu. */
export const openTreeRootContextMenu = async (): Promise<void> => {
  const tree = await waitFor(() => {
    const el = document.querySelector(".lyra-tree");
    if (el == null) throw new Error("tree not found");
    return el;
  });
  await act(async () => {
    fireEvent.contextMenu(tree);
  });
};

export interface RenderTreeContextMenuOptions extends Pick<
  RenderOptions,
  "onCaughtError"
> {
  client: Synnax;
  /** Resources backing the tree state. */
  resources: Tree.Resource[];
  /** The selected ids; defaults to every resource. */
  selected?: resource.ID[];
  /** The tree root; defaults to the channel type ID. */
  rootID?: resource.ID;
  /** The tree parent of the selection; defaults to the root. */
  parentID?: resource.ID | null;
  store?: TestStore;
  baseOverrides?: Partial<Tree.BaseProps>;
  stateOverrides?: StateOptions;
  /** Extra siblings rendered alongside the menu, e.g. CaptureStatuses. */
  extra?: ReactNode;
  /** The tree items the menu reads, as the tree provides them. */
  items?: Tree.Items;
}

export interface TreeContextMenuHandle {
  store: TestStore;
  props: Tree.ContextMenuProps;
  /** The console wrapper backing the render, for hooks that share its queries. */
  wrapper: FC<PropsWithChildren>;
}

/**
 * Renders a domain's TreeContextMenu against the full console provider stack with a
 * live modal stack, backed by the given resources and selection. Returns the store, the
 * wrapper, and the exact props handed to the menu so specs can re-invoke handlers or
 * inspect state.
 */
export const renderTreeContextMenu = async (
  TreeContextMenu: Tree.ContextMenu,
  {
    client,
    resources,
    selected,
    rootID,
    parentID,
    store,
    baseOverrides = {},
    stateOverrides = {},
    onCaughtError,
    extra,
    items = {},
  }: RenderTreeContextMenuOptions,
): Promise<TreeContextMenuHandle> => {
  const resolvedStore = store ?? (await createTestStore());
  const props: Tree.ContextMenuProps = {
    ...createBaseProps({
      client,
      store: resolvedStore,
      overrides: baseOverrides,
    }),
    selection: createSelection({
      ids: selected ?? resources.map((r) => r.id),
      rootID,
      parentID,
    }),
    state: createState(resources, stateOverrides),
  };
  const { wrapper } = await createConsoleWrapper({ client, store: resolvedStore });
  await renderSuspended(
    <Tree.Provider items={items}>
      <Errors.SuspenseBoundary loading={null}>
        <TreeContextMenu {...props} />
      </Errors.SuspenseBoundary>
      <Modals.Stack />
      {extra}
    </Tree.Provider>,
    { wrapper, onCaughtError },
  );
  return { store: resolvedStore, props, wrapper };
};

export interface ExpectCopiesLinkOptions {
  client: Synnax;
  id: resource.ID;
  name: string;
}

/**
 * Renders the context menu on the resource, clicks "Copy link", and expects the link
 * to the resource on the clipboard.
 */
export const expectCopiesLink = async (
  TreeContextMenu: Tree.ContextMenu,
  { client, id, name }: ExpectCopiesLinkOptions,
): Promise<void> => {
  const writeText = stubClipboardWriteText();
  const core = createCore("Alpha");
  await renderTreeContextMenu(TreeContextMenu, {
    client,
    resources: [createResource(id, name)],
    store: await createTestStore({ preloadedState: createCoreState([core], core.key) }),
  });
  fireEvent.click(await screen.findByText("Copy link"));
  await waitFor(() => expect(writeText).toHaveBeenCalledWith(Link.create(core, id)));
};

export interface RenderResourceMenuOptions {
  client: Synnax;
  /** The tree items the app provides, which the copy item reads. */
  items?: Tree.Items;
  /** The session state before the first render, such as a selected Core. */
  preloadedState?: ConsolePreloadedState;
}

/**
 * Renders the shared menu of a resource type outside any tree, as a surface that holds
 * only keys, with a live modal stack. Returns the store.
 */
export const renderResourceMenu = async (
  menu: ReactElement,
  { client, items = {}, preloadedState }: RenderResourceMenuOptions,
): Promise<{ store: TestStore }> => {
  const { wrapper, store } = await createConsoleWrapper({ client, preloadedState });
  await renderSuspended(
    <Tree.Provider items={items}>
      {menu}
      <Modals.Stack />
    </Tree.Provider>,
    { wrapper },
  );
  return { store };
};

export interface RenderToolbarOptions extends Pick<RenderOptions, "onCaughtError"> {
  client: Synnax;
  /** The session state before the first render, such as a selected project. */
  preloadedState?: ConsolePreloadedState;
  /**
   * Real tree items keyed by resource type; other types fall back to Tree.DefaultItem.
   */
  items?: Tree.Items;
  /** The menus of the tree's root and of a selection of more than one type. */
  contextMenus?: Tree.ContextMenus;
}

export interface ToolbarHandle {
  store: TestStore;
}

/**
 * Renders a domain's navdrawer toolbar content inside the full console provider stack
 * with haul and tree items and a live modal stack, so the toolbar's resource tree and
 * its actions run against the real Core.
 */
export const renderToolbar = async (
  content: ReactNode,
  { client, items, contextMenus, onCaughtError, preloadedState }: RenderToolbarOptions,
): Promise<ToolbarHandle> => {
  const { wrapper: Console, store } = await createConsoleWrapper({
    client,
    preloadedState,
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Haul.Provider>
        <Tree.Provider items={items ?? {}} contextMenus={contextMenus}>
          {children}
        </Tree.Provider>
      </Haul.Provider>
    </Console>
  );
  Wrapper.displayName = "ToolbarWrapper";
  await renderSuspended(
    <>
      {content}
      <Modals.Stack />
    </>,
    { wrapper: Wrapper, onCaughtError },
  );
  return { store };
};

/**
 * Returns the empty space below the rows of a tree, which takes drops on the root, or
 * null when the tree has none.
 */
export const queryTreeRootDrop = (): HTMLElement | null =>
  document.querySelector<HTMLElement>(".console-tree__root-drop");

/** Finds the empty space below the rows of a tree, which takes drops on the root. */
export const findTreeRootDrop = async (): Promise<HTMLElement> =>
  await waitFor(() => {
    const area = queryTreeRootDrop();
    if (area == null) throw new Error("no root drop area");
    return area;
  });

/** Opens the search of a tree or toolbar and types the term. */
export const searchTree = (term: string): void => {
  fireEvent.click(getIconButton(document.body, "search"));
  fireEvent.change(screen.getByPlaceholderText(/^Search /), {
    target: { value: term },
  });
};

/**
 * Returns the tree row (`.lyra-tree__item`) whose label matches text. Text outside the
 * tree, such as the name in a drag preview, does not count.
 * @throws {Error} if no tree row or more than one matches text.
 */
export const getTreeRow = (text: string): HTMLElement => {
  const rows = screen
    .getAllByText(text)
    .map((el) => el.closest<HTMLElement>(".lyra-tree__item"))
    .filter((row) => row != null);
  if (rows.length !== 1) throw new Error(`${rows.length} tree rows for ${text}, not 1`);
  return rows[0];
};

/**
 * Clicks the expansion caret on the tree row matching text, loading its children.
 * Tree groups lazy-load their children only once expanded.
 */
export const expandTreeRow = (text: string): void => {
  const caret = getTreeRow(text).querySelector(".lyra-tree__expansion-indicator");
  if (caret == null) throw new Error(`expansion indicator for ${text} not found`);
  fireEvent.click(caret);
};

/**
 * Finds the button containing text inside the open modal dialog. Context menus render
 * items as buttons too, so an unscoped text query can hit the menu item that opened
 * the modal instead of the modal's own action.
 */
export const findModalButton = (text: string): HTMLButtonElement => {
  const dialog = screen.getByRole("dialog");
  const btn = within(dialog)
    .getAllByText(text)
    .map((el) => el.closest<HTMLButtonElement>("button"))
    .find((b) => b != null);
  if (btn == null) throw new Error(`modal button with text ${text} not found`);
  return btn;
};

export interface ResourceItemSuiteConfig<R extends { key: string; name: string }> {
  /** What a test title calls the resource, such as "server". */
  noun: string;
  /** The type name that a dragged resource previews with, such as "Modbus server". */
  typeName: string;
  /** The tree items of the resource type. */
  items: Tree.Items;
  /** Returns the ID of the resource with the key. */
  resourceID: (key: string) => resource.ID;
  /** Creates the rack that holds the resources of a suite. */
  createRack: (client: Synnax) => Promise<rack.Rack>;
  /** Creates a resource on the rack. */
  create: (client: Synnax, rack: rack.Key) => Promise<R>;
  /** Lists the resources of the rack under the host. */
  source: (client: Synnax, rack: rack.Key) => Tree.Source;
  /** Renames the resource from the client. */
  rename: (client: Synnax, key: R["key"], name: string) => Promise<unknown>;
  /** Registers more tests, which render the tree through the given function. */
  extra?: (renderTree: () => Promise<R>) => void;
  /** Lists the resources in a group, and moves a resource into a group. */
  group?: {
    member: Group.Member;
    move: (client: Synnax, key: R["key"], group: group.Key) => Promise<unknown>;
  };
}

/**
 * Tests that a tree item lists a resource of a rack, offers to group it, lists it in a
 * group, shows a rename from another client, and previews a dragged resource with its
 * type name.
 */
export const describeResourceItem = <R extends { key: string; name: string }>(
  name: string,
  cfg: ResourceItemSuiteConfig<R>,
): void => {
  const client = createTestClient();
  describe(name, async () => {
    const { key: rackKey } = await cfg.createRack(client);
    const renderTree = async (): Promise<R> => {
      const created = await cfg.create(client, rackKey);
      await renderLiveTree({
        client,
        root: HOST_ID,
        items: {
          ...createHostItems((c) => [cfg.source(c, rackKey)]),
          ...cfg.items,
        },
      });
      return created;
    };

    it(`should list the ${cfg.noun} on the rack`, async () => {
      const created = await renderTree();
      expect(await findTreeRow(created.name)).not.toBeNull();
    });

    cfg.extra?.(renderTree);

    it(`should offer to group the ${cfg.noun}`, async () => {
      const created = await cfg.create(client, rackKey);
      const id = cfg.resourceID(created.key);
      const ItemMenu = cfg.items[id.type]?.ContextMenu;
      if (ItemMenu == null) throw new Error(`no menu for ${id.type}`);
      await renderTreeContextMenu(ItemMenu, {
        client,
        resources: [createResource(id, created.name)],
        rootID: Device.SCOPE_RESOURCE_ID,
        parentID: rack.resourceID(rackKey),
        items: cfg.items,
      });
      expect(await screen.findByText("Move to new folder")).toBeTruthy();
    });

    const grouping = cfg.group;
    if (grouping != null)
      it(`should list a ${cfg.noun} in its group`, async () => {
        const created = await cfg.create(client, rackKey);
        const g = await client.groups.create({
          parent: rack.resourceID(rackKey),
          name: uniqueName("group"),
        });
        await grouping.move(client, created.key, g.key);
        const { resources } = await grouping.member.children(client, g.key).retrieve();
        expect(resources.map(({ name }) => name)).toEqual([created.name]);
      });

    it("should show a rename from another client", async () => {
      const created = await renderTree();
      await findTreeRow(created.name);
      const renamed = uniqueName("renamed");
      await cfg.rename(createTestClient(), created.key, renamed);
      await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
    });

    it(`should preview a dragged ${cfg.noun} with its type name`, () => {
      const id = cfg.resourceID(uuid.create());
      const item = cfg.items[id.type];
      if (item == null) throw new Error(`no tree item for ${id.type}`);
      render(
        item.haulPreview({
          resource: createResource(id, "Resource A"),
          client,
          count: 1,
          resolveColor: () => undefined,
        }),
      );
      expect(screen.getByText("Resource A")).toBeTruthy();
      expect(screen.getByText(cfg.typeName)).toBeTruthy();
    });
  });
};
