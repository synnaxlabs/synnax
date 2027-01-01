// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/Browser.css";

import { status, type Synnax as Client } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import type { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Header } from "@synnaxlabs/lyra/header";
import { useCombinedStateAndRef, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Synnax } from "@synnaxlabs/pluto";
import { array } from "@synnaxlabs/x";
import {
  type DragEvent,
  type KeyboardEvent,
  type ReactElement,
  type ReactNode,
  useEffect,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";
import { Section } from "@/platform/section";

/** Something that a device holds, such as a node or a tag. */
export interface BrowserNode {
  /** Differs from the key of each other node in the tree. */
  key: string;
  name: string;
  /** Whether no nodes are under this one, so it does not open. */
  leaf?: boolean;
}

type Entry<N extends BrowserNode> = N & {
  /** Why nodes under this one are missing. */
  error?: string;
};

export interface BrowserItemProps<
  N extends BrowserNode,
> extends Tree.ItemRenderProps<string> {
  haulType: string;
  /** @returns what a drag of the node carries, or null when it cannot be dragged. */
  createHaulItem: (node: N) => Haul.Item | null;
  /** @returns the picture of a drag that starts on node and carries count nodes. */
  createPreview: (node: N, count: number) => ReactElement;
  resolveIcon: (node: N) => ReactElement | undefined;
  /** @returns a short fact to show after the name, such as a data type. */
  resolveDetail?: (node: N) => string;
}

/** A node in a {@link Browser}. A drag of a selected node carries the selection. */
export const BrowserItem = <N extends BrowserNode>({
  haulType,
  createHaulItem,
  createPreview,
  resolveIcon,
  resolveDetail,
  ...rest
}: BrowserItemProps<N>): ReactElement | null => {
  const node = List.useItem<string, Entry<N>>(rest.itemKey);
  const { getState } = Select.useContext<string>();
  const { getItem } = List.useUtilContext<string, Entry<N>>();
  const { startDrag } = Haul.useDrag({ type: haulType, key: node?.key });
  if (node == null) return null;
  const draggable = createHaulItem(node) != null;
  const handleDragStart = (event: DragEvent<HTMLElement>) => {
    const selected = array.toArray(getState().value);
    const nodes =
      getItem != null && selected.includes(rest.itemKey) ? getItem(selected) : [node];
    const items = nodes.map(createHaulItem).filter((item) => item != null);
    startDrag({ event, items, preview: createPreview(node, items.length) });
  };
  const detail = resolveDetail?.(node) ?? "";
  return (
    <Tree.Item
      {...rest}
      draggable={draggable}
      onDragStart={draggable ? handleDragStart : undefined}
    >
      <Text.Text color={10} gap="small" overflow="fade">
        {resolveIcon(node)}
        {node.name}
      </Text.Text>
      {detail !== "" && (
        <Text.Text level="small" color={9}>
          {detail}
        </Text.Text>
      )}
      {node.error != null && (
        <Tooltip.Dialog>
          <Text.Text level="small">{node.error}</Text.Text>
          <Text.Text level="small" status="error" aria-label={node.error}>
            <Icon.Warning />
          </Text.Text>
        </Tooltip.Dialog>
      )}
    </Tree.Item>
  );
};

const SEARCH_ICON = <Icon.Search color={9} />;

/**
 * @returns the nodes that match with all their loaded children, and the nodes that hold
 * a node that matches. Adds the key of each node that holds a match to holders.
 */
const filterNodes = (
  nodes: Tree.Node[],
  matches: (key: string) => boolean,
  holders: string[],
): Tree.Node[] =>
  nodes.flatMap((node) => {
    const children = filterNodes(node.children ?? [], matches, holders);
    if (children.length > 0) holders.push(node.key);
    if (matches(node.key)) return [node];
    return children.length === 0 ? [] : [{ ...node, children }];
  });

export interface BrowseResult<N extends BrowserNode> {
  nodes: N[];
  /** What is under some of the nodes, by key. They open without another browse. */
  children?: ReadonlyMap<string, N[]>;
  /** How many nodes the list holds, when a limit cut it. A status then says so. */
  truncatedAt?: number;
  /** Why nodes are missing. The parent shows it, or a status for the first nodes. */
  warning?: string;
}

const createTreeNodes = <N extends BrowserNode>(
  nodes: N[],
  children?: ReadonlyMap<string, N[]>,
): Tree.Node[] =>
  nodes.map(({ key, leaf = false }) =>
    leaf ? { key } : { key, children: createTreeNodes(children?.get(key) ?? []) },
  );

const collectKeys = (nodes: Tree.Node[] | undefined, keys: Set<string>): void =>
  nodes?.forEach(({ key, children }) => {
    keys.add(key);
    collectKeys(children, keys);
  });

export interface BrowserProps<N extends BrowserNode> {
  /** Loads the nodes under parent, or the first ones without it. */
  browse: (client: Client, parent?: N) => Promise<BrowseResult<N>>;
  /** The name of the device. */
  name: string;
  /** What a browse that fails says, such as "Failed to browse tags". */
  failureMessage: string;
  /** The singular noun for a node, such as "tag". */
  noun: string;
  /** Describes a list that stops at a limit: why, and how to use what is not shown. */
  truncatedDescription: string;
  /** @returns whether the node matches a search, which is in lowercase. */
  matches: (node: N, search: string) => boolean;
  placeholder: string;
  /** Shown when no loaded node matches the search. */
  unmatchedMessage: string;
  /** Renders each node, as a {@link BrowserItem}. */
  children: Component.RenderProp<Tree.ItemRenderProps<string>>;
  /** Called with the text of the search when the user presses Enter in it. */
  onSearchEnter?: (query: string) => void;
  onSelect?: () => void;
  /** Renders under the tree, for the node selected last. */
  footer?: (selected?: N) => ReactNode;
  className?: string;
}

/** Shows what a device holds as a tree that loads each level when it opens. */
export const Browser = <N extends BrowserNode>({
  browse,
  name,
  failureMessage,
  noun,
  truncatedDescription,
  matches,
  placeholder,
  unmatchedMessage,
  children,
  onSearchEnter,
  onSelect,
  footer,
  className,
}: BrowserProps<N>): ReactElement => {
  const [treeNodes, setTreeNodes, treeNodesRef] = useCombinedStateAndRef<Tree.Node[]>(
    [],
  );
  const store = List.useMapData<string, Entry<N>>();
  const [failure, setFailure] = useState<status.Status | null>(null);
  const [loading, setLoading] = useState(false);
  const [query, setQuery] = useState("");
  // The nodes whose children loaded. Opening one again loads nothing, since a new load
  // would drop the nodes under its children while they stay open.
  const loadedRef = useRef<ReadonlySet<string>>(new Set());
  // The nodes whose children are loading, so opening one again does not load twice.
  const pendingRef = useRef(new Set<string>());
  // Counts the refreshes, so a reply to a browse from before the last one is dropped.
  const refreshesRef = useRef(0);
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const load = (parent?: Entry<N>) => {
    if (client == null) return;
    const refreshes = refreshesRef.current;
    if (parent == null) setFailure(null);
    const pending = pendingRef.current;
    if (parent != null) {
      if (pending.has(parent.key)) return;
      pending.add(parent.key);
    }
    handleError(async () => {
      let result: BrowseResult<N> | null = null;
      let error: status.Status | null = null;
      try {
        result = await browse(client, parent);
      } catch (e) {
        error = status.fromException(e, failureMessage);
      }
      if (parent != null) pending.delete(parent.key);
      if (refreshes !== refreshesRef.current) return;
      // A failed child marks its node and leaves the rest of the tree alone.
      if (parent != null)
        store.setItem({ ...parent, error: error?.description ?? result?.warning });
      if (result == null) {
        if (parent == null) setFailure(error);
        return;
      }
      if (result.truncatedAt != null)
        addStatus({
          variant: "warning",
          name: parent?.name ?? name,
          message: `Showing the first ${result.truncatedAt.toLocaleString()} ${noun}s`,
          description: truncatedDescription,
        });
      // The first nodes have no parent in the tree to mark.
      if (parent == null && result.warning != null)
        addStatus({
          variant: "warning",
          name,
          message: `Some ${noun}s are missing`,
          description: result.warning,
        });
      let additions = createTreeNodes(result.nodes, result.children);
      if (parent == null) {
        store.setItem(result.nodes);
        if (result.children != null)
          for (const nodes of result.children.values()) store.setItem(nodes);
        loadedRef.current = new Set(result.children?.keys());
        setLoading(false);
        setTreeNodes(additions);
        return;
      }
      // Only a node with a warning loads again. A child that is already there keeps
      // what is under it, since the user can have it open. A warning leaves the
      // parent unloaded, so opening it again tries the missing children again.
      const previous = new Map(
        Tree.findNode({ tree: treeNodesRef.current, key: parent.key })?.children?.map(
          (child) => [child.key, child],
        ),
      );
      const kept = new Set<string>();
      const replaced = new Set<string>();
      additions = additions.map((node) => {
        const old = previous.get(node.key);
        if (old == null) return node;
        const loaded =
          loadedRef.current.has(old.key) || (old.children?.length ?? 0) > 0;
        if (node.children != null && old.children != null && loaded) {
          kept.add(node.key);
          return { ...node, children: old.children };
        }
        collectKeys([old], replaced);
        return node;
      });
      // A kept child keeps its mark, and the entries under it stay in step with the
      // tree.
      store.setItem(
        result.nodes.map((node) =>
          kept.has(node.key)
            ? { ...node, error: store.getItem(node.key)?.error }
            : node,
        ),
      );
      if (result.children != null)
        for (const [key, nodes] of result.children)
          if (!kept.has(key)) store.setItem(nodes);
      loadedRef.current = new Set([
        ...[...loadedRef.current].filter((key) => !replaced.has(key)),
        ...(result.warning == null ? [parent.key] : []),
        ...[...(result.children?.keys() ?? [])].filter((key) => !kept.has(key)),
      ]);
      // A new load of a node above can drop the parent before its children load.
      const tree = Tree.setNode({
        tree: treeNodesRef.current,
        destination: parent.key,
        additions,
        throwOnMissing: false,
      });
      setTreeNodes([...tree]);
    }, failureMessage);
  };

  const treeProps = Tree.use({
    nodes: treeNodes,
    onExpand: ({ clicked, action }) => {
      if (action === "expand" && !loadedRef.current.has(clicked))
        load(store.getItem(clicked));
    },
    onSelectedChange: onSelect,
  });
  const { shape, clearExpanded, selected, expanded } = treeProps;
  const refresh = () => {
    refreshesRef.current++;
    pendingRef.current = new Set();
    setLoading(true);
    load();
    clearExpanded();
  };
  const search = query.trim().toLowerCase();
  let visibleShape = shape;
  let unmatched = false;
  if (search !== "") {
    const holders: string[] = [];
    const filtered = filterNodes(
      treeNodes,
      (key) => {
        const node = store.getItem(key);
        return node != null && matches(node, search);
      },
      holders,
    );
    unmatched = filtered.length === 0;
    // A node that holds a match stays open. The others open as the user sets them.
    visibleShape = Tree.flatten({
      nodes: filtered,
      expanded: [...holders, ...expanded],
    });
  }
  const handleSearchKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Enter") onSearchEnter?.(query);
  };
  const refreshRef = useSyncedRef(refresh);
  useEffect(() => refreshRef.current(), [refreshRef]);
  let content: ReactElement;
  if (failure != null)
    content = (
      <Flex.Box center className={CSS.BE("device-browser", "failure")}>
        <Status.Summary center status={failure} />
      </Flex.Box>
    );
  else if (loading)
    content = (
      <Flex.Box center>
        <Icon.Loading className={CSS.BE("device-browser", "loading-icon")} color={9} />
      </Flex.Box>
    );
  else if (unmatched)
    content = (
      <Flex.Box center>
        <Text.Text
          level="small"
          status="disabled"
          className={CSS.BE("device-browser", "empty")}
        >
          {unmatchedMessage}
        </Text.Text>
      </Flex.Box>
    );
  else
    content = (
      <Tree.Tree
        {...treeProps}
        shape={visibleShape}
        getItem={store.getItem}
        subscribe={store.subscribe}
      >
        {children}
      </Tree.Tree>
    );
  const selectedKey = selected.at(-1);
  return (
    <Flex.Box empty className={CSS.cls(CSS.B("device-browser"), className)}>
      <Section.Header>
        <Header.Title weight={500} color={10}>
          Browser
        </Header.Title>
        <Header.Actions>
          <Button.Button
            onClick={refresh}
            disabled={loading && failure == null}
            size="medium"
            variant="text"
            tooltip="Browse again"
          >
            <Icon.Refresh />
          </Button.Button>
        </Header.Actions>
      </Section.Header>
      <Input.Text
        size="small"
        variant="text"
        value={query}
        onChange={setQuery}
        onKeyDown={handleSearchKeyDown}
        startContent={SEARCH_ICON}
        placeholder={placeholder}
        className={CSS.BE("device-browser", "search")}
      />
      {content}
      {footer?.(selectedKey == null ? undefined : store.getItem(selectedKey))}
    </Flex.Box>
  );
};
