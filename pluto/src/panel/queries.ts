// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  NotFoundError,
  panel,
  type project,
  query,
  type resource,
  UnexpectedError,
  type user,
} from "@synnaxlabs/client";
import { array, deep, type optional, verbs } from "@synnaxlabs/x";

import { Access } from "@/access";
import { Flux } from "@/flux";
import { Scope, TabScope } from "@/panel/scope";
import { Synnax } from "@/synnax";
import { User } from "@/user";

const RESOURCE_NAME = "panel";
const PLURAL_RESOURCE_NAME = "panels";

export type RetrieveQuery = { key: panel.Key };

export const {
  use,
  useEnsure,
  useInvalidate,
  useResult,
  createSelector,
  createResultSelector,
} = Flux.createRetrieve<RetrieveQuery, panel.Panel>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.panels.retrieve(query.key),
  onChange: ({ client, query }, handler) =>
    client.panels.watch(query.key).onChange(handler),
  getCached: ({ client, query }) => client.panels.watch(query.key).getCached(),
  awaitCreation: true,
});

export type RetrieveKeysByProjectQuery = { project: project.Key; user: user.Key };

const keysOf = (panels: panel.Panel[]): panel.Key[] => panels.map(({ key }) => key);

// The answer carries keys alone: consumers read each panel's own fields, so a rename
// must not re-answer the query. It holds the shared panels and the user's drafts.
export const { use: useKeysByProject } = Flux.createRetrieve<
  RetrieveKeysByProjectQuery,
  panel.Key[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { project, user } }) =>
    keysOf(
      (await client.panels.watch({ where: panel.visibleTo(project, user) }).retrieve())
        .records,
    ),
  onChange: ({ client, query: { project, user } }, handler) =>
    client.panels
      .watch({ where: panel.visibleTo(project, user) })
      .onChange((w) => handler(w == null ? undefined : keysOf(w.records))),
  getCached: ({ client, query: { project, user } }) => {
    const window = client.panels
      .watch({ where: panel.visibleTo(project, user) })
      .getCached();
    return window == null ? undefined : keysOf(window.records);
  },
  equal: array.equal,
});

export type RetrieveKeysByResourceQuery = RetrieveKeysByProjectQuery & {
  resource: resource.ID;
};

const keysHolding = (panels: panel.Panel[], id: resource.ID): panel.Key[] =>
  panels
    .filter(({ root }) => panel.findTabByResource(root, id) != null)
    .map(({ key }) => key);

/**
 * Answers the panels of {@link useKeysByProject} that hold a tab of the resource, in
 * the order the Core lists them. The answer changes only when that set changes, so a
 * rename or a move of another tab does not answer it again.
 */
export const { useResult: useResultKeysByResource } = Flux.createRetrieve<
  RetrieveKeysByResourceQuery,
  panel.Key[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { project, user, resource } }) =>
    keysHolding(
      (await client.panels.watch({ where: panel.visibleTo(project, user) }).retrieve())
        .records,
      resource,
    ),
  onChange: ({ client, query: { project, user, resource } }, handler) =>
    client.panels
      .watch({ where: panel.visibleTo(project, user) })
      .onChange((w) =>
        handler(w == null ? undefined : keysHolding(w.records, resource)),
      ),
  getCached: ({ client, query: { project, user, resource } }) => {
    const window = client.panels
      .watch({ where: panel.visibleTo(project, user) })
      .getCached();
    return window == null ? undefined : keysHolding(window.records, resource);
  },
  equal: array.equal,
});

export interface KeyParams {
  key: panel.Key;
}

const useResultOwner = createResultSelector(({ owner }) => owner ?? null);

export interface OwnedParams {
  key: panel.Key | null;
}

/**
 * Reports whether the panel is a draft of the signed-in user, who can edit it without
 * update access. False while the panel or the user loads, and for a null key.
 */
export const useOwned = ({ key }: OwnedParams): boolean => {
  const owner = useResultOwner(key == null ? null : { key }).data;
  const self = User.useResultKey({}).data;
  return owner != null && owner === self;
};

const useCanEditBase = ({ key }: KeyParams): boolean => {
  const granted = Access.useUpdateGranted(panel.resourceID(key));
  return useOwned({ key }) || granted;
};

/**
 * Reports whether the subject may restructure the panel. Every mosaic gesture, from
 * closing a tab to resizing a split, reduces to one dispatch against the panel
 * document, so update access or owning the draft answers all of them.
 */
export const useCanEdit = Scope.bindHook(useCanEditBase);

export interface TabContentParams {
  key: panel.Key;
  tabKey: panel.TabKey;
}

const requireTab = (root: panel.Node, { key, tabKey }: TabContentParams) => {
  const tab = panel.findTab(root, tabKey);
  if (tab == null)
    throw new NotFoundError(`Tab with key ${tabKey} not found in panel ${key}`);
  return tab;
};

// bindTabHook lifts a hook needing both a panel key and a tab key into one whose keys
// are sourced from the surrounding Panel and Tab scopes; either may be overridden
// explicitly. The two-level analogue of scope.bindHook.
type BoundTabHook<Args extends TabContentParams, R> = optional.Arg<
  optional.Optional<Args, "key" | "tabKey">,
  R
>;

const bindTabHook = <Args extends TabContentParams, R>(
  useHook: (args: Args) => R,
): BoundTabHook<Args, R> => {
  const useBound = (args?: optional.Optional<Args, "key" | "tabKey">): R => {
    const key = Scope.use(args?.key);
    const tabKey = TabScope.use(args?.tabKey);
    return useHook({ ...args, key, tabKey } as Args);
  };
  return useBound;
};

export interface NodeParams extends KeyParams {
  nodeKey: number;
}

const requireNode = (root: panel.Node, nodeKey: number): panel.Node => {
  const node = panel.findNode(root, nodeKey);
  if (node == null) throw new NotFoundError(`Node at path ${nodeKey} not found`);
  return node;
};

// useNodeVariant selects only the variant of the node at the given path, so a
// component that branches on split-vs-leaf does not re-render on structure changes
// within the same variant.
export const useNodeVariant = Scope.bindHook(
  createSelector<panel.Node["variant"], NodeParams>(
    ({ root }, { nodeKey }) => requireNode(root, nodeKey).variant,
  ),
);

export const useLeafNode = Scope.bindHook(
  createSelector<Omit<panel.LeafNode, "tabs"> & { tabs: panel.TabKey[] }, NodeParams>(
    ({ root }, { nodeKey }) => {
      const node = requireNode(root, nodeKey);
      if (node.variant !== "leaf") throw new UnexpectedError("node is not a leaf");
      return { ...node, tabs: node.tabs.map((t) => t.key) };
    },
    deep.equal,
  ),
);

// useSplitNode selects the split node at the given path, including its direction
// and size.
export const useSplitNode = Scope.bindHook(
  createSelector<panel.SplitNode, NodeParams>(({ root }, { nodeKey }) => {
    const node = requireNode(root, nodeKey);
    if (node.variant !== "split") throw new UnexpectedError("node is not a split");
    return node;
  }, deep.equal),
);

const tabKeysOf = (root: panel.Node): string[] => {
  const tabKeys: string[] = [];
  const visit = (node: panel.Node | undefined) => {
    if (node == null) return;
    if (node.variant === "split") {
      visit(node.first);
      visit(node.last);
    } else tabKeys.push(...node.tabs.flatMap((t) => t.key));
  };
  visit(root);
  return tabKeys.sort();
};

// useTabKeys selects every leaf's tab keys, array-equal compared so the mosaic root
// re-renders only when tab membership changes, not on a resize or a content change.
export const useTabKeys = Scope.bindHook(
  createSelector<string[]>(
    ({ root }) => tabKeysOf(root),
    (a, b) => array.equal(a, b),
  ),
);

export const useRoot = Scope.bindHook(createSelector(({ root }) => root));

export const useName = Scope.bindHook(createSelector(({ name }) => name));

export const useProject = Scope.bindHook(createSelector(({ project }) => project));

export const useIcon = Scope.bindHook(createSelector(({ icon }) => icon));

/** Reports whether the panel is a draft, which has an owner. */
export const useDraft = Scope.bindHook(createSelector(({ owner }) => owner != null));

export const useColor = Scope.bindHook(
  createSelector(({ color }) => color, deep.equal),
);

export const useTab = bindTabHook(
  createSelector<panel.Tab, TabContentParams>(({ root }, params) =>
    requireTab(root, params),
  ),
);

// useTabLeaf selects the leaf node holding the active tab. The leaf is a live
// reference into the stored tree, so immer's structural sharing gives it stable
// identity across dispatches that don't touch it.
export const useTabLeaf = bindTabHook(
  createSelector<panel.LeafNode, TabContentParams>(({ root }, { key, tabKey }) => {
    const leaf = panel.findTabLeaf(root, tabKey);
    if (leaf == null)
      throw new NotFoundError(`Leaf holding tab ${tabKey} not found in panel ${key}`);
    return leaf;
  }),
);

// useTabVariant selects only the content variant of the active tab, so a
// component that branches on resource-vs-view does not re-render on content edits
// within the same variant.
export const useTabVariant = bindTabHook(
  createSelector<panel.TabType, TabContentParams>(
    ({ root }, params) => requireTab(root, params).variant,
  ),
);

// useTabType selects the renderer type of the active tab: the resource type for
// resource tabs, the view type for view tabs.
export const useTabType = bindTabHook(
  createSelector<string, TabContentParams>(({ root }, params) => {
    const tab = requireTab(root, params);
    return tab.variant === "resource" ? tab.resource.type : tab.type;
  }),
);

// useTabResource selects the resource ID displayed by the active resource tab.
// Resource renderers call this to learn their own document key. Throws
// UnexpectedError when the active tab is not a resource tab: only renderers mounted
// for a resource tab may call this, so a wrong-variant read is a programmer bug.
export const useTabResource = bindTabHook(
  createSelector<resource.ID, TabContentParams>(({ root }, params) => {
    const tab = requireTab(root, params);
    if (tab.variant !== "resource")
      throw new UnexpectedError(`attempted to select resource on view tab ${tab.key}`);
    return tab.resource;
  }, deep.equal),
);

export interface CreateParams extends panel.New {}

export const { useUpdate: useCreate } = Flux.createUpdate<CreateParams, panel.Panel>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data, onOptimisticComplete }) =>
    await client.panels.create(data, {
      renameIfTaken: true,
      onOptimistic: async ([optimistic]) => await onOptimisticComplete(optimistic),
    }),
});

export interface RenameParams extends Pick<panel.Panel, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.panels.rename(key, name);
    return data;
  },
});

export type DeleteParams = panel.Key | panel.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.panels.delete(array.toArray(data), {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export const {
  useDispatch,
  useSingleDispatch: useSingleDispatchBase,
  useUndo: useUndoBase,
  useRedo: useRedoBase,
} = Flux.createDispatch<panel.Key, panel.Panel, panel.Action>({
  domain: (client) => client.panels,
});

export const useSingleDispatch = Scope.bindHook(useSingleDispatchBase);
export const useUndo = Scope.bindHook(useUndoBase);
export const useRedo = Scope.bindHook(useRedoBase);

// useCloseResourceTabs returns a callback closing every tab that displays one of
// the given resources, across every cached panel. Delete flows call it so the
// deleting console closes its own tabs while remote consoles tombstone theirs.
// removeTab on an absent tab is a no-op, so redundant calls are harmless.
export const useCloseResourceTabs = (): ((
  ids: resource.ID | resource.ID[],
) => void) => {
  const client = Synnax.use();
  const { dispatch } = useDispatch();
  return (ids: resource.ID | resource.ID[]) =>
    client?.panels.listCached().forEach((p) => {
      const actions = array
        .toArray(ids)
        .map((id) => panel.findTabByResource(p.root, id))
        .filter((tab) => tab != null)
        .map((tab) => panel.removeTab({ key: tab.key }));
      if (actions.length > 0) dispatch({ key: p.key, actions });
    });
};

export interface MoveTabToPanelParams extends Pick<
  panel.InsertTabsPayload,
  "targetLeaf" | "index" | "location"
> {
  /** Panel currently holding the tab. */
  source: panel.Key;
  /** Panel the tab moves into. Must differ from source. */
  destination: panel.Key;
  tab: panel.Tab;
}

/**
 * @returns the key of the tab that holds the given inserted tab in root, or undefined
 * when no tab holds it. Inserting a resource tab whose resource already backs a tab is
 * a no-op, so the tab that holds it can be the one that was already there.
 */
export const landedTabKey = (
  root: panel.Node,
  tab: panel.Tab,
): panel.TabKey | undefined => {
  if (panel.findTab(root, tab.key) != null) return tab.key;
  if (tab.variant !== "resource") return undefined;
  return panel.findTabByResource(root, tab.resource)?.key;
};

/**
 * useMoveTabToPanel moves a tab between two panels. The panels are separate documents,
 * so the move is two dispatches: the insert lands first and the source only gives the
 * tab up once it has, leaving the tab where it was if the destination rejects it.
 * @returns a callback resolving with the tab's key in the destination, or undefined
 * when the tab is not there.
 */
export const useMoveTabToPanel = (): ((
  params: MoveTabToPanelParams,
) => Promise<panel.TabKey | undefined>) => {
  const { dispatchAsync } = useDispatch();
  const client = Synnax.use();
  return async ({ source, destination, tab, targetLeaf, index, location }) => {
    const inserted = await dispatchAsync({
      key: destination,
      actions: panel.insertTabs({ tabs: [tab], targetLeaf, index, location }),
    });
    if (!inserted) return undefined;
    await dispatchAsync({ key: source, actions: panel.removeTab({ key: tab.key }) });
    const cached = client?.panels.watch(destination).getCached();
    return query.isLive(cached) ? landedTabKey(cached.root, tab) : undefined;
  };
};

// useSetCurrentTabResource swaps the current tab's content to the given resource,
// clearing any view. The selector flow uses this to fill the tab in place once the
// user picks a visualization.
export const useSetCurrentTabResource = (): ((id: resource.ID) => void) => {
  const dispatch = useSingleDispatch();
  const tabKey = TabScope.use();
  return (id: resource.ID) =>
    dispatch(panel.setTabResource({ key: tabKey, resource: id }));
};

// useSetCurrentTabView swaps the current tab's content to the given inline view,
// clearing any resource.
export const useSetCurrentTabView = (): ((view: panel.View) => void) => {
  const dispatch = useSingleDispatch();
  const tabKey = TabScope.use();
  return (view: panel.View) => dispatch(panel.setTabView({ key: tabKey, view }));
};
