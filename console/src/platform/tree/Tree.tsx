// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/tree/Tree.css";

import { NotFoundError, resource, type Synnax as Client } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useCombinedRefs, useCombinedStateAndRef } from "@synnaxlabs/lyra/hooks";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as Base } from "@synnaxlabs/lyra/tree";
import { Access, Synnax } from "@synnaxlabs/pluto";
import { array, state as xstate } from "@synnaxlabs/x";
import {
  type DragEvent,
  type DragEventHandler,
  type FC,
  type KeyboardEvent,
  type ReactElement,
  type ReactNode,
  type RefObject,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { Clipboard } from "@/platform/clipboard";
import { ContextMenu } from "@/platform/context-menu";
import { CoreScope } from "@/platform/core-scope";
import { CSS } from "@/platform/css";
import { fromCore, type Source } from "@/platform/tree/children";
import {
  type MenuCommands,
  MenuCommandsContext,
  useContextMenus,
  useItems,
  useRootItems,
} from "@/platform/tree/context";
import { LIMIT } from "@/platform/tree/createSearch";
import { type DragAndDrop, useDragAndDrop } from "@/platform/tree/dragAndDrop";
import { DefaultItem, type Drop, type Item } from "@/platform/tree/item";
import { useMenu } from "@/platform/tree/menu";
import { MatchProvider, type Search, type SearchAnswer } from "@/platform/tree/search";
import { Store } from "@/platform/tree/store";
import { useTier } from "@/platform/tree/tier";
import type {
  GetResource,
  Resource,
  RootContextMenuProps,
  TreeState,
} from "@/platform/tree/types";
import { useCopy } from "@/platform/tree/useCopy";
import type { ResourceSource } from "@/platform/tree/useResource";

interface InternalProps
  extends Pick<List.ScrollProps, "ref" | "onKeyDown">, Pick<TreeProps, "Selection"> {
  client: Client;
  root: resource.ID;
  /** The roots of linked Cores that show as one with the root. */
  partners?: Partner[];
  /**
   * Lists the children of the root. Defaults to the children the item of the root's
   * type lists, for a root that is a resource.
   */
  listRoot?: (client: Client) => Source[];
  emptyContent?: ReactNode;
  /** The menu for a right-click on empty space. Defaults to the provider's menu. */
  rootContextMenu?: FC<RootContextMenuProps>;
  /**
   * Whether a drop on empty space, or on a row at the top of the tree, moves the items
   * to the top of the root.
   */
  rootDroppable?: boolean;
  results?: Store.Results;
  className?: string;
}

/** A root on a linked Core that shows as one with the root of a tree. */
export interface Partner {
  core: string;
  client: Client;
  root: resource.ID;
}

/** A folder on one of the Cores that have it. */
export interface CorePart {
  /** The cluster key of the linked Core, or null for the Core of the window. */
  core: string | null;
  client: Client;
  id: resource.ID;
  root: resource.ID;
}

interface DropTarget {
  key: string;
  Item: Item;
}

interface ContextValue extends DragAndDrop {
  store: Store.Store;
  root: resource.ID;
  partners: Partner[];
  partsOf: (id: resource.ID) => CorePart[];
  /** Returns the node that takes a drop on the node of the key. */
  targetOf: (key: string) => DropTarget | null;
}

const [Context, useContext] = context.create<ContextValue>({
  displayName: "Tree.Context",
  providerName: "Tree.Tree",
});

/** Returns the root of the tree that shows the calling item or menu. */
export const useRoot = (): resource.ID => useContext("Tree.useRoot").root;

/** Returns a function that returns a folder on each Core that has it, its own first. */
export const useParts = (): ((id: resource.ID) => CorePart[]) =>
  useContext("Tree.useParts").partsOf;

// Loads the next page of its folder on a click, or on Enter, which double-clicks it.
const MoreItem = ({ onDrop: _, ...rest }: Base.ItemProps<string>) => {
  const { itemKey } = rest;
  const { store } = useContext("Tree.MoreItem");
  const loading = useSyncExternalStore(
    (handler) => store.subscribeKey(handler, itemKey),
    () => store.isLoading(itemKey),
  );
  const handleMore = () => store.more(itemKey);
  return (
    <Base.Item
      {...rest}
      onClick={handleMore}
      onDoubleClick={handleMore}
      loading={loading}
    >
      <Text.Text level="small" color={9}>
        Show more
      </Text.Text>
    </Base.Item>
  );
};

interface ResourceItemProps extends Base.ItemProps<string> {
  /** The key of the node that takes a drop on the row. */
  targetKey: string | undefined;
  drop: Drop | undefined;
}

const ResourceItem = ({ onDrop: _, targetKey, drop, ...rest }: ResourceItemProps) => {
  const { itemKey } = rest;
  const id = Store.parseKey(itemKey);
  const treeResource = List.useItem<string, Resource>(itemKey);
  const Item = useItems()[id.type] ?? DefaultItem;
  const { store, canDrop, onDrop, onDragStart, onDragEnd } =
    useContext("Tree.itemRenderProp");
  const loading = useSyncExternalStore(
    (handler) => store.subscribeKey(handler, itemKey),
    () => store.isLoading(itemKey),
  );
  const canMove = Access.useUpdateGranted(id);

  const [draggingOver, setDraggingOver] = useState(false);

  const onDropDrops = Haul.useDrop({
    type: Base.HAUL_TYPE,
    key: itemKey,
    canDrop: (dragging) => {
      setDraggingOver(false);
      return (
        targetKey != null &&
        dragging.items.every(({ key }) => key !== itemKey) &&
        canDrop(targetKey, dragging)
      );
    },
    onDrop: (props) => (targetKey == null ? [] : onDrop(targetKey, props, drop)),
    onDragOver: () => setDraggingOver(true),
  });

  // The virtualizer has already reserved this row's slot. Rendering nothing would
  // leave a gap, so the row stays empty until the resource loads.
  if (treeResource == null) return <Base.Item {...rest} />;

  return (
    <Item
      {...rest}
      draggingOver={draggingOver}
      onDragStart={(e) => onDragStart(itemKey, e)}
      draggable={canMove}
      {...onDropDrops}
      onDragLeave={() => setDraggingOver(false)}
      onDragEnd={onDragEnd}
      resource={treeResource}
      loading={loading}
    />
  );
};

const TargetedItem = (props: Base.ItemProps<string>) => {
  const { store, targetOf } = useContext("Tree.TargetedItem");
  const targetKey = useSyncExternalStore(
    store.subscribe,
    () => targetOf(props.itemKey)?.key,
  );
  const Target =
    (targetKey == null ? null : targetOf(props.itemKey)?.Item) ?? DefaultItem;
  return (
    <Target.OnDrop>
      {(drop) => <ResourceItem {...props} targetKey={targetKey} drop={drop} />}
    </Target.OnDrop>
  );
};

interface CoreOfProps {
  itemKey: string;
  children: ReactNode;
}

// Points its children at the Core that has the record of the node.
const CoreOf = ({ itemKey, children }: CoreOfProps): ReactNode => {
  const { partners } = useContext("Tree.CoreOf");
  const core = CoreScope.coreOf(itemKey);
  const partner = partners.find((p) => p.core === core);
  if (partner == null) return children;
  return (
    <CoreScope.Page core={partner.core} client={partner.client}>
      {children}
    </CoreScope.Page>
  );
};

const TreeItem = (props: Base.ItemProps<string>) =>
  Store.isMoreKey(props.itemKey) ? (
    <MoreItem {...props} />
  ) : (
    <CoreOf itemKey={props.itemKey}>
      <TargetedItem {...props} />
    </CoreOf>
  );

interface RootDropAreaProps {
  drop: Drop | undefined;
}

// The empty space below the rows, which moves dropped items to the root.
const RootDropArea = ({ drop }: RootDropAreaProps): ReactElement => {
  const { root, canDrop, onDrop } = useContext("Tree.RootDropArea");
  const key = resource.idToString(root);
  const dropProps = Haul.useDropTarget({
    type: Base.HAUL_TYPE,
    key,
    canDrop: (dragging) => canDrop(key, dragging),
    onDrop: (props) => onDrop(key, props, drop),
  });
  return <div className={CSS.BE("tree", "root-drop")} {...dropProps} />;
};

const itemRenderProp = Component.renderProp(TreeItem);

const ROW_SELECTOR = '[role="treeitem"]';

const MENU_COMMANDS: MenuCommands = {
  copy: Shortcut.COPY_COMMAND,
  rename: ContextMenu.RENAME_COMMAND,
};

interface RenameCommandProps {
  /** Renames the selected item. Without it, the command renames nothing. */
  onRename?: () => void;
}

// A press inside a name that is being edited renames nothing.
const RenameCommand = ({ onRename }: RenameCommandProps): null => {
  Shortcut.useCommand(ContextMenu.RENAME_COMMAND, () => {
    const { activeElement } = document;
    if (activeElement instanceof HTMLElement && activeElement.isContentEditable) return;
    onRename?.();
  });
  return null;
};

interface RenameKeysProps extends RenameCommandProps {
  treeRef: RefObject<HTMLDivElement | null>;
}

// Provides the rename command while the tree has the focus, even with nothing to
// rename, so that the key never renames the focused tab from inside the tree.
const RenameKeys = ({ treeRef, onRename }: RenameKeysProps): ReactElement => (
  <Shortcut.Area active focus={treeRef}>
    <RenameCommand onRename={onRename} />
  </Shortcut.Area>
);

interface SelectedRenameKeysProps extends Pick<RenameKeysProps, "treeRef"> {
  itemKey: string;
  store: Store.Store;
  onRename: (resource: Resource) => void;
}

// Renames the one selected item when the user may rename it.
const SelectedRenameKeys = ({
  itemKey,
  store,
  treeRef,
  onRename,
}: SelectedRenameKeysProps): ReactElement => {
  const canRename = Access.useUpdateGranted(Store.parseKey(itemKey));
  const handleRename = () => {
    const renamed = store.get(itemKey);
    if (renamed != null) onRename(renamed);
  };
  return (
    <RenameKeys treeRef={treeRef} onRename={canRename ? handleRename : undefined} />
  );
};

interface CreateStoreParams extends Pick<
  InternalProps,
  "client" | "root" | "listRoot" | "results"
> {
  resolveItem: (type: resource.Type) => Item;
  handleError: Status.ErrorHandler;
}

const toStorePartner = (
  { core, client, root }: Partner,
  resolveItem: (type: resource.Type) => Item,
): Store.Partner => ({
  core,
  root,
  list: (id) =>
    (resolveItem(id.type).children?.({ client, id, root }) ?? []).map((source) =>
      fromCore(core, source),
    ),
});

const createStore = ({
  client,
  root,
  listRoot,
  results,
  resolveItem,
  handleError,
}: CreateStoreParams): Store.Store =>
  new Store.Store({
    root,
    list: (id) => {
      if (listRoot != null && resource.idsEqual(id, root)) return listRoot(client);
      const { children } = resolveItem(id.type);
      if (children == null) throw new Error(`no children resolver for ${id.type}`);
      return children({ client, id, root });
    },
    hasChildren: (type) => resolveItem(type).hasChildren,
    isFolder: (type) => resolveItem(type).folder,
    onError: (e) => handleError(e, "Failed to retrieve resources"),
    results,
  });

interface RootDropTargetProps {
  onDragOver?: DragEventHandler;
  onDrop?: DragEventHandler;
  onDragLeave: () => void;
  "data-droppable"?: true;
  "data-drag-over"?: true;
}

interface RootDropProps extends RootDropAreaProps {
  enabled: boolean;
  children: (props: RootDropTargetProps) => ReactElement;
}

// The list takes a drop that no row claims, but only over empty space or over a row at
// the top of the tree. Over a row inside a group, it would silently pull the dragged
// items out of that group.
const RootDrop = ({ enabled, drop, children }: RootDropProps): ReactElement => {
  const { store, root, canDrop, onDrop } = useContext("Tree.RootDrop");
  const rootKey = resource.idToString(root);
  const [over, setOver] = useState(false);
  const dropProps = Haul.useDrop({
    type: Base.HAUL_TYPE,
    key: rootKey,
    canDrop: (dragging) => {
      setOver(false);
      return enabled && canDrop(rootKey, dragging);
    },
    onDrop: (props) => {
      setOver(false);
      return onDrop(rootKey, props, drop);
    },
    onDragOver: () => setOver(true),
  });
  const takes = ({ target }: DragEvent): boolean => {
    const row = target instanceof Element ? target.closest(ROW_SELECTOR) : null;
    return row == null || store.getParent(row.id) === rootKey;
  };
  const handleDragOver: DragEventHandler = (event) => {
    if (takes(event)) dropProps.onDragOver(event);
    else setOver(false);
  };
  const handleDrop: DragEventHandler = (event) => {
    if (takes(event)) dropProps.onDrop(event);
  };
  return children({
    ...(enabled && { onDragOver: handleDragOver, onDrop: handleDrop }),
    onDragLeave: () => setOver(false),
    ...(over && { "data-droppable": true, "data-drag-over": true }),
  });
};

const NO_PARTNERS: Partner[] = [];

const Internal = ({
  client,
  root,
  listRoot,
  emptyContent,
  rootContextMenu,
  rootDroppable = false,
  partners = NO_PARTNERS,
  results,
  className,
  Selection,
  ref,
  onKeyDown,
}: InternalProps): ReactElement => {
  const items = useItems();
  const contextMenus = useContextMenus();
  const resolveItem = (type: resource.Type): Item => items[type] ?? DefaultItem;
  const rootItem = useRootItems()[root.type];
  const tier = useTier();
  const RootItem = rootItem ?? resolveItem(root.type);
  const handleError = Status.useErrorHandler();
  const rootKey = resource.idToString(root);
  const create = () =>
    createStore({ client, root, listRoot, results, resolveItem, handleError });
  // The store reads cached lists as it is made, so the first render paints them.
  const [held, setHeld] = useState(() => ({ client, store: create() }));
  let { store } = held;
  if (held.client !== client) {
    store = create();
    setHeld({ client, store });
  }
  const nodes = useSyncExternalStore(store.subscribe, store.getNodes);
  const expanded = useSyncExternalStore(store.subscribe, store.getExpanded);
  const [selected, setSelected, selectedRef] = useCombinedStateAndRef<string[]>([]);

  const handleExpandedChange = (arg: xstate.SetArg<string[]>) =>
    store.setExpanded(xstate.resolve(arg, store.getExpanded()));

  useEffect(() => store.start(), [store]);

  // Keeps the entry of each partner that did not change, so its folders stay open.
  const heldPartnersRef = useRef(new Map<Client, Store.Partner>());
  useEffect(() => {
    const next = new Map(
      partners.map((p) => [
        p.client,
        heldPartnersRef.current.get(p.client) ?? toStorePartner(p, resolveItem),
      ]),
    );
    heldPartnersRef.current = next;
    store.setPartners([...next.values()]);
  }, [store, partners]);

  useEffect(() => {
    if (results != null) store.setResults(results);
  }, [store, results]);

  // Selection drives the context menu, and a key with no node poisons every later
  // right-click, so a node that leaves the tree leaves the selection with it.
  useEffect(() => {
    setSelected((prev) => {
      const next = prev.filter((key) => store.getParent(key) != null);
      return next.length === prev.length ? prev : next;
    });
  }, [nodes, setSelected]);

  const treeProps = Base.use({
    nodes,
    selected,
    onSelectedChange: setSelected,
    expanded,
    onExpandedChange: handleExpandedChange,
  });
  const { shape, expand, contract } = treeProps;

  const getResource = ((id: resource.ID | resource.ID[] | string | string[]) => {
    const keys = array.toArray(id).map(Store.toKey);
    const resources = keys.map(store.get).filter((r) => r != null);
    if (Array.isArray(id)) return resources;
    if (resources[0] == null) throw new NotFoundError(`Resource ${keys[0]} not found`);
    return resources[0];
  }) as GetResource;

  const getItem = List.createGetItem<string, Resource>(store.get, (keys) =>
    keys.map(store.get).filter((r) => r != null),
  );

  const state: TreeState = {
    shape,
    getChildren: (key) => store.getChildren(key),
    getParent: (key) => store.getParent(key),
    getAncestors: (key) =>
      store.getAncestors(key).flatMap((id) => store.get(resource.idToString(id)) ?? []),
    addDraft: (draft) => store.addDraft(draft),
    getResource,
    subscribeResource: store.subscribeKey,
    setSelection: setSelected,
    expand: (key) => expand(store.resolve(key)),
    contract,
  };

  const partsOf = (id: resource.ID): CorePart[] =>
    store.getParts(resource.idToString(id)).flatMap((key): CorePart[] => {
      const core = CoreScope.coreOf(key);
      const at =
        core == null ? { client, root } : partners.find((p) => p.core === core);
      if (at == null) return [];
      return [{ core, client: at.client, id: Store.parseKey(key), root: at.root }];
    });

  const dragAndDrop = useDragAndDrop({
    client,
    partners,
    store,
    root,
    tier,
    resolveItem,
    rootItem: RootItem,
    selectedRef,
    contract,
    getResource,
    handleError,
  });
  const renderMenu = useMenu({
    client,
    partners,
    store,
    root,
    selected,
    state,
    rootContextMenu: rootContextMenu ?? contextMenus.root,
    mixedContextMenu: contextMenus.mixed,
    resolveItem,
    handleError,
  });
  const menuProps = Menu.useContextMenu();
  const { content } = useCopy();
  const copyProps = Clipboard.useItemCopy(() => {
    const resources = getResource(Store.parseKeys(selectedRef.current));
    return resources.length === 0 ? null : content(resources);
  });
  const treeRef = useRef<HTMLDivElement>(null);
  const combinedRef = useCombinedRefs(ref, treeRef);
  const shown =
    Selection != null && selected.length > 0 ? new Set(shape.keys) : undefined;
  const visible = (keys: string[]) =>
    Store.parseKeys(
      keys.filter(
        (key) => shown?.has(key) && !store.isDraft(key) && store.getParent(key) != null,
      ),
    );
  const renameKey =
    selected.length === 1 && !Store.isMoreKey(selected[0]) ? selected[0] : null;
  const RenameItem =
    renameKey == null ? null : resolveItem(Store.parseKey(renameKey).type);

  // A drop on a node whose item takes none goes to the node's parent. A search match
  // shows under the root, so its parent is the nearest of its ancestors.
  const targetOf = (key: string): DropTarget | null => {
    const Item = resolveItem(Store.parseKey(key).type);
    if (Item.droppable) return { key, Item };
    const [parentID] = store.getAncestors(key);
    if (parentID == null) return null;
    const core = CoreScope.coreOf(key);
    const shown = store.getParent(key);
    const parent =
      core == null || shown == null ? resource.idToString(parentID) : shown;
    const ParentItem = parent === rootKey ? rootItem : resolveItem(parentID.type);
    return ParentItem?.droppable === true ? { key: parent, Item: ParentItem } : null;
  };

  return (
    <Context value={{ store, root, partners, partsOf, targetOf, ...dragAndDrop }}>
      <MenuCommandsContext value={MENU_COMMANDS}>
        <Menu.ContextMenu menu={renderMenu} {...menuProps} />
      </MenuCommandsContext>
      {renameKey != null && RenameItem?.renameable === true ? (
        <CoreOf itemKey={renameKey}>
          <RenameItem.OnRename>
            {(onRename) => (
              <SelectedRenameKeys
                itemKey={renameKey}
                store={store}
                treeRef={treeRef}
                onRename={onRename}
              />
            )}
          </RenameItem.OnRename>
        </CoreOf>
      ) : (
        <RenameKeys treeRef={treeRef} />
      )}
      <RootItem.OnDrop>
        {(drop) => (
          <RootDrop enabled={rootDroppable} drop={drop}>
            {(rootDropProps) => (
              <Base.Tree<string, Resource>
                {...treeProps}
                shape={shape}
                subscribe={store.subscribeKey}
                // Not getResource: it throws, and a resource may not be cached before
                // the tree attempts to render it.
                getItem={getItem}
                // The root's children are unknown until its lists answer, and an empty
                // answer alone shows the empty content.
                emptyContent={store.getChildren(rootKey) == null ? null : emptyContent}
                className={className}
                // A draft's row stays mounted, so its rename can start out of view.
                // Focusing the editable then scrolls the row into view.
                pinned={shape.keys.filter(store.isDraft)}
                onContextMenu={menuProps.open}
                {...copyProps}
                {...rootDropProps}
                ref={combinedRef}
                onKeyDown={onKeyDown}
                footer={
                  rootItem != null &&
                  shape.keys.length > 0 && <RootDropArea drop={drop} />
                }
              >
                {itemRenderProp}
              </Base.Tree>
            )}
          </RootDrop>
        )}
      </RootItem.OnDrop>
      {Selection != null && (
        <Selection
          state={state}
          ids={visible(selected)}
          current={() => visible(selectedRef.current)}
        />
      )}
    </Context>
  );
};

interface NoMatchesProps {
  noun: string;
  term: string;
}

const NoMatches = ({ noun, term }: NoMatchesProps): ReactElement => (
  <Text.Text level="small" color={9} className={CSS.BE("tree-search", "message")}>
    No {noun} match{term === "" ? "" : ` “${term}”`}
  </Text.Text>
);

interface AnswerProps
  extends
    Pick<TreeProps, "Selection">,
    Pick<Search, "noun" | "layout" | "fieldRef" | "resultsRef"> {
  client: Client;
  root: resource.ID;
  answer: SearchAnswer;
  emptyMatches?: ReactNode;
}

const Answer = ({
  client,
  root,
  noun,
  layout,
  answer,
  fieldRef,
  resultsRef,
  emptyMatches,
  Selection,
}: AnswerProps): ReactElement => {
  // A second Escape, in the field, closes the search.
  const handleKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "Escape" || e.target !== e.currentTarget) return;
    e.stopPropagation();
    fieldRef.current?.focus();
  };
  if (answer.variant === "error")
    return (
      <Status.Summary
        className={CSS.BE("tree-search", "message")}
        variant="error"
        message={`Failed to search ${noun}`}
        description={answer.description}
      />
    );
  return (
    <MatchProvider value={answer.match}>
      <Internal
        key={layout}
        client={client}
        root={root}
        results={answer.results}
        Selection={Selection}
        ref={resultsRef}
        onKeyDown={handleKeyDown}
        emptyContent={
          emptyMatches ?? <NoMatches noun={noun} term={answer.match.term} />
        }
      />
      {answer.more && (
        <Text.Text level="small" color={9} className={CSS.BE("tree-search", "more")}>
          Showing the first {LIMIT} matches.{" "}
          {answer.match.term === ""
            ? "Search or add a filter to narrow them, or use the list to see them all."
            : "Type more to narrow the search."}
        </Text.Text>
      )}
    </MatchProvider>
  );
};

export interface SelectionProps {
  state: ResourceSource;
  ids: resource.ID[];
  /** Reads the visible selection again before acting on it. */
  current: () => resource.ID[];
}

export interface TreeProps {
  root?: resource.ID | null;
  /** The roots of linked Cores that show as one with the root. */
  partners?: Partner[];
  /**
   * Lists the children of the root. Defaults to the children the item of the root's
   * type lists, for a root that is a resource.
   */
  listRoot?: (client: Client) => Source[];
  emptyContent?: ReactNode;
  /** The menu for a right-click on empty space. Defaults to the provider's menu. */
  rootContextMenu?: FC<RootContextMenuProps>;
  /**
   * Whether a drop on empty space moves the items to the top of the root, through the
   * drop of the root's item. For a root that no row shows, such as a project.
   */
  rootDroppable?: boolean;
  /** Shows the search answer in place of the tree while the search has one. */
  search?: Search;
  /** Shows when the search finds nothing. Defaults to a line that names the term. */
  emptyMatches?: ReactNode;
  /** Shows the selection of the visible tree below its rows. */
  Selection?: FC<SelectionProps>;
}

export const Tree = ({
  root,
  partners,
  listRoot,
  emptyContent,
  rootContextMenu,
  rootDroppable,
  search,
  emptyMatches,
  Selection,
}: TreeProps): ReactElement | null => {
  const client = Synnax.use();
  if (root == null || client == null) return null;
  const rootKey = resource.idToString(root);
  return (
    <>
      {/* The results come ahead of the hidden tree, so a lookup by item ID, such as
          the start of a rename, finds the result first. */}
      {search?.answer != null && (
        <Answer
          client={client}
          root={root}
          noun={search.noun}
          layout={search.layout}
          answer={search.answer}
          fieldRef={search.fieldRef}
          resultsRef={search.resultsRef}
          emptyMatches={emptyMatches}
          Selection={Selection}
        />
      )}
      <Internal
        key={rootKey}
        client={client}
        root={root}
        partners={partners}
        listRoot={listRoot}
        ref={search?.treeRef}
        Selection={search?.answer == null ? Selection : undefined}
        emptyContent={emptyContent}
        rootContextMenu={rootContextMenu}
        rootDroppable={rootDroppable}
        className={search?.answer != null ? CSS.BM("tree", "hidden") : undefined}
      />
    </>
  );
};
