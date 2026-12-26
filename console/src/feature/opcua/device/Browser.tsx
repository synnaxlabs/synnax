// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, type Synnax as Client } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Status } from "@synnaxlabs/lyra/status";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { unique } from "@synnaxlabs/x";
import { useState } from "react";

import { Details } from "@/feature/opcua/device/Details";
import { createHaulItem, HAUL_TYPE } from "@/feature/opcua/device/haul";
import { HaulPreview, resolveIcon } from "@/feature/opcua/device/HaulPreview";
import {
  BROWSE_COMMAND_TYPE,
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
import { Device } from "@/platform/device";

// A node can sit under more than one parent, and so can each of its parents, so its key
// holds the key of its parent.
const nodeKey = (node: ScannedNode, parent?: ScannedNode): string =>
  `${nodeIdentity(node)}---${parent?.key ?? ""}`;

export interface BrowserProps {
  /** The server to browse. */
  target: ScanTarget;
}

const createPreview = (node: ScannedNode, count: number) => (
  <HaulPreview node={node} count={count} />
);

const NodeItem = (props: Tree.ItemRenderProps<string>) => (
  <Device.BrowserItem<ScannedNode>
    {...props}
    haulType={HAUL_TYPE}
    createHaulItem={createHaulItem}
    createPreview={createPreview}
    resolveIcon={resolveIcon}
  />
);

const itemRenderProp = Component.renderProp(NodeItem);

const matches = ({ name, nodeId }: ScannedNode, search: string): boolean =>
  name.toLowerCase().includes(search) || nodeId.toLowerCase().includes(search);

// A typed value with '=' names a node ID, such as ns=2;s=Tank1 or i=2258.
const isNodeID = (value: string): boolean => value.includes("=");

export const Browser = ({ target }: BrowserProps) => {
  const [lookup, setLookup] = useState<string | null>(null);
  const [detailsCollapsed, setDetailsCollapsed] = useState(false);
  const addStatus = Status.useAdder();
  const browse = async (
    client: Client,
    parent?: ScannedNode,
  ): Promise<Device.BrowseResult<ScannedNode>> => {
    const res = await sendScanCommand(client, target.rack, {
      type: BROWSE_COMMAND_TYPE,
      args: {
        ...targetArgs(target),
        node_id: parent?.nodeId ?? "",
        field: parent?.field ?? "",
      },
    });
    if (res.variant === "error") throw status.toError(res);
    const { channels, truncated } = browseResponseZ.parse(res.details?.data);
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
    // The warning says why the children leave out the members of the node's structure.
    return { nodes, warning: res.variant === "warning" ? res.description : undefined };
  };
  const handleSearchEnter = (query: string) => {
    // A string identifier can end with spaces, so only the start is trimmed.
    const nodeId = query.trimStart();
    if (isNodeID(nodeId)) setLookup(nodeId);
  };
  const footer = (selected?: ScannedNode) => {
    // An entered node ID shows until the user selects a node in the tree.
    const node = lookup != null ? { nodeId: lookup, field: "" } : selected;
    if (node == null) return null;
    return (
      <Details
        target={target}
        nodeId={node.nodeId}
        field={node.field}
        name={"name" in node ? node.name : undefined}
        collapsed={detailsCollapsed}
        onCollapsedChange={setDetailsCollapsed}
      />
    );
  };
  return (
    <Device.Browser<ScannedNode>
      browse={browse}
      failureMessage="Failed to browse OPC UA nodes"
      matches={matches}
      placeholder="Filter, or enter a node ID"
      unmatchedMessage="No loaded node matches. Expand a folder to load its nodes, or enter a node ID and press Enter."
      onSearchEnter={handleSearchEnter}
      onSelect={() => setLookup(null)}
      footer={footer}
      className={CSS.B("opc-browser")}
    >
      {itemRenderProp}
    </Device.Browser>
  );
};
