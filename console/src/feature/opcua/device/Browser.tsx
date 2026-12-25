// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/device/Browser.css";

import { status, type Synnax as Client } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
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
import { array, type optional, unique } from "@synnaxlabs/x";
import {
  type DragEvent,
  type KeyboardEvent,
  type ReactElement,
  useEffect,
  useState,
} from "react";

import { Details } from "@/feature/opcua/device/Details";
import { createHaulItem, HAUL_TYPE } from "@/feature/opcua/device/haul";
import { HaulPreview, resolveIcon } from "@/feature/opcua/device/HaulPreview";
import {
  BROWSE_COMMAND_TYPE,
  type BrowseResponse,
  browseResponseZ,
  nodeIdentity,
  type ScannedNode,
} from "@/feature/opcua/device/scan";
import {
  type ScanTarget,
  sendScanCommand,
  targetArgs,
} from "@/feature/opcua/device/scanCommand";
import { CSS } from "@/platform/css";
import { Section } from "@/platform/section";

/** A node in the browser, with the error of its last browse. */
interface BrowserNode extends ScannedNode {
  error?: string;
}

// A node can sit under more than one parent, and so can each of its parents, so its key
// holds the key of its parent.
const nodeKey = (node: ScannedNode, parent?: ScannedNode): string =>
  `${nodeIdentity(node)}---${parent?.key ?? ""}`;

export interface BrowserProps {
  /** The server to browse. */
  target: ScanTarget;
}

const NodeItem = (props: Tree.ItemRenderProps<string>) => {
  const node = List.useItem<string, BrowserNode>(props.itemKey);
  const { getState } = Select.useContext<string>();
  const { getItem } = List.useUtilContext<string, ScannedNode>();
  const { startDrag } = Haul.useDrag({
    type: HAUL_TYPE,
    key: node?.key,
  });
  if (node == null) return null;
  const handleDragStart = (event: DragEvent<HTMLElement>) => {
    const selected = array.toArray(getState().value);
    const nodes =
      getItem != null && selected.includes(props.itemKey) ? getItem(selected) : [node];
    startDrag({
      event,
      items: nodes.map(createHaulItem),
      preview: <HaulPreview node={node} count={nodes.length} />,
    });
  };
  const icon = resolveIcon(node);
  return (
    <Tree.Item {...props} draggable onDragStart={handleDragStart}>
      <Text.Text color={10} gap="small">
        {icon}
        {node.name}
      </Text.Text>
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

const itemRenderProp = Component.renderProp(NodeItem);

const SEARCH_ICON = <Icon.Search color={9} />;

interface Browse extends BrowseResponse {
  /** Why the nodes leave out children or structure members of the parent. */
  warning?: string;
}

const browseNodes = async (
  client: Client,
  target: ScanTarget,
  parent?: ScannedNode,
): Promise<Browse> => {
  const res = await sendScanCommand(client, target.rack, {
    type: BROWSE_COMMAND_TYPE,
    args: {
      ...targetArgs(target),
      node_id: parent?.nodeId ?? "",
      field: parent?.field ?? "",
    },
  });
  if (res.variant === "error") throw status.toError(res);
  const warning = res.variant === "warning" ? res.description : undefined;
  return { ...browseResponseZ.parse(res.details?.data), warning };
};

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

// A typed value with '=' names a node ID, such as ns=2;s=Tank1 or i=2258.
const isNodeID = (value: string): boolean => value.includes("=");

interface Selection {
  nodeId: string;
  field: string;
  name?: string;
}

export const Browser = ({ target }: BrowserProps) => {
  const [treeNodes, setTreeNodes, treeNodesRef] = useCombinedStateAndRef<Tree.Node[]>(
    [],
  );
  const opcNodesStore = List.useMapData<string, BrowserNode>();
  const [stat, setStat] = useState<status.Status | null>(null);
  const [initialLoading, setInitialLoading] = useState(false);
  const [query, setQuery] = useState("");
  const [lookup, setLookup] = useState<string | null>(null);
  const [detailsCollapsed, setDetailsCollapsed] = useState(false);
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  const retrieveNodes = (parent?: BrowserNode) => {
    if (client == null) return;
    if (parent == null)
      setStat(status.create({ variant: "loading", message: "Browsing OPC UA nodes" }));
    handleError(async () => {
      let channels: ScannedNode[] = [];
      let truncated = false;
      let warning: string | undefined;
      let failure: status.Status | null = null;
      try {
        ({ channels, truncated, warning } = await browseNodes(client, target, parent));
      } catch (e) {
        failure = status.fromException(e, "Failed to browse OPC UA nodes");
      }
      // A failed child marks its node and leaves the rest of the tree alone.
      if (parent != null)
        opcNodesStore.setItem({ ...parent, error: failure?.description ?? warning });
      if (failure != null) {
        if (parent == null) setStat(failure);
        return;
      }
      // A member's name carries its structure's name, so channels made from members of
      // different structures do not collide.
      // A server lists a node once for each reference to it, so a node can repeat.
      const nodes = unique.by(
        channels.map((node) => ({
          ...node,
          name:
            parent == null || node.field === ""
              ? node.name
              : `${parent.name}.${node.name}`,
          key: nodeKey(node, parent),
        })),
        ({ key }) => key,
      );
      if (truncated)
        addStatus({
          variant: "warning",
          name: parent?.name ?? target.name,
          message: `Showing the first ${nodes.length.toLocaleString()} nodes`,
          description:
            "The Driver stopped at a limit before it loaded every node. Enter a node ID in the search to open a node that is not shown.",
        });
      // The root has no row in the tree to mark.
      if (parent == null && warning != null)
        addStatus({
          variant: "warning",
          name: target.name,
          message: "Some nodes are missing",
          description: warning,
        });
      setStat(status.create({ variant: "success", message: "Browsed OPC UA nodes" }));
      opcNodesStore.setItem(nodes);
      const newNodes = nodes.map(({ key }): Tree.Node => ({ key, children: [] }));
      setInitialLoading(false);
      if (parent == null) setTreeNodes(newNodes);
      else
        setTreeNodes([
          ...Tree.setNode({
            tree: treeNodesRef.current,
            destination: parent.key,
            additions: newNodes,
          }),
        ]);
    }, "Failed to browse OPC UA nodes");
  };

  const expand = ({
    clicked,
    action,
  }: optional.Optional<Tree.HandleExpandProps, "clicked">) => {
    if (action === "contract") return;
    retrieveNodes(clicked == null ? undefined : opcNodesStore.getItem(clicked));
  };

  const treeProps = Tree.use({
    nodes: treeNodes,
    onExpand: expand,
    onSelectedChange: () => setLookup(null),
  });
  const { shape, clearExpanded, selected, expanded } = treeProps;
  const selectedKey = selected.at(-1);
  const selectedNode =
    selectedKey == null ? undefined : opcNodesStore.getItem(selectedKey);
  // An entered node ID shows until the user selects a node in the tree.
  let selection: Selection | null = null;
  if (lookup != null) selection = { nodeId: lookup, field: "" };
  else if (selectedNode != null)
    selection = {
      nodeId: selectedNode.nodeId,
      field: selectedNode.field,
      name: selectedNode.name,
    };
  const refresh = () => {
    setInitialLoading(true);
    expand({ action: "expand", current: [] });
    clearExpanded();
  };
  const search = query.trim().toLowerCase();
  const matches = (key: string): boolean => {
    const node = opcNodesStore.getItem(key);
    return (
      node != null &&
      (node.name.toLowerCase().includes(search) ||
        node.nodeId.toLowerCase().includes(search))
    );
  };
  let visibleShape = shape;
  let unmatched = false;
  if (search !== "") {
    const holders: string[] = [];
    const filtered = filterNodes(treeNodes, matches, holders);
    unmatched = filtered.length === 0;
    // A node that holds a match stays open. The others open as the user sets them.
    visibleShape = Tree.flatten({
      nodes: filtered,
      expanded: [...holders, ...expanded],
    });
  }
  const handleSearchKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    // A string identifier can end with spaces, so only the start is trimmed.
    const nodeId = query.trimStart();
    if (e.key !== "Enter" || !isNodeID(nodeId)) return;
    setLookup(nodeId);
  };
  const refreshRef = useSyncedRef(refresh);
  useEffect(() => refreshRef.current(), [refreshRef]);
  let content: ReactElement;
  if (stat?.variant === "error") content = <Status.Summary center status={stat} />;
  else if (initialLoading)
    content = (
      <Flex.Box center>
        <Icon.Loading className={CSS.BE("opc-browser", "loading-icon")} color={9} />
      </Flex.Box>
    );
  else if (unmatched)
    content = (
      <Flex.Box center>
        <Text.Text
          level="small"
          status="disabled"
          className={CSS.BE("opc-browser", "empty")}
        >
          No loaded node matches. Expand a folder to load its nodes, or enter a node ID
          and press Enter.
        </Text.Text>
      </Flex.Box>
    );
  else
    content = (
      <Tree.Tree
        {...treeProps}
        shape={visibleShape}
        getItem={opcNodesStore.getItem}
        subscribe={opcNodesStore.subscribe}
      >
        {itemRenderProp}
      </Tree.Tree>
    );
  return (
    <Flex.Box empty className={CSS.B("opc-browser")}>
      <Section.Header>
        <Header.Title weight={500} color={10}>
          Browser
        </Header.Title>
        <Header.Actions>
          <Button.Button
            onClick={refresh}
            disabled={initialLoading && stat?.variant !== "error"}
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
        placeholder="Filter, or enter a node ID"
        className={CSS.BE("opc-browser", "search")}
      />
      {content}
      {selection != null && (
        <Details
          target={target}
          {...selection}
          collapsed={detailsCollapsed}
          onCollapsedChange={setDetailsCollapsed}
        />
      )}
    </Flex.Box>
  );
};
