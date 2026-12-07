// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type box, id, type location, xy } from "@synnaxlabs/x";
import type * as rf from "@xyflow/react";
import { MarkerType } from "@xyflow/react";
import type React from "react";
import { z } from "zod";

export const viewportZ = z.object({
  position: xy.xyZ,
  zoom: z.number(),
});
export type Viewport = z.infer<typeof viewportZ>;

export const handleZ = z.object({
  node: z.string(),
  param: z.string(),
});
export type Handle = z.infer<typeof handleZ>;

export const edgeZ = z.object({
  key: z.string(),
  source: handleZ,
  target: handleZ,
  selectable: z.boolean().optional(),
});
export type Edge = z.infer<typeof edgeZ>;

export const nodeZ = z.object({
  key: z.string(),
  position: xy.xyZ,
  zIndex: z.number().optional(),
  type: z.string().optional(),
  draggable: z.boolean().optional(),
  selectable: z.boolean().optional(),
});
export type Node = z.infer<typeof nodeZ>;

/** The least zoom a person can reach. */
export const MIN_ZOOM = 0.25;
/** The most zoom a person can reach. A fit stops at 100%. */
export const MAX_ZOOM = 4;

export const FIT_VIEW_OPTIONS: FitViewOptions = {
  maxZoom: 1,
  minZoom: MIN_ZOOM,
  padding: "2.4%",
};

const EMPTY_DATA = {};

const MARKER_END = {
  type: MarkerType.ArrowClosed,
  strokeWidth: 2,
  color: "var(--pluto-gray-l9)",
};

export const translateNodesForward = (
  nodes: Node[],
  selected: Set<string>,
  dragHandleSelector?: string,
): rf.Node[] =>
  nodes.map((node) => ({
    id: node.key,
    type: "custom",
    zIndex: node.zIndex,
    position: node.position,
    selected: selected.has(node.key),
    draggable: node.draggable,
    selectable: node.selectable,
    data: EMPTY_DATA,
    dragHandle: dragHandleSelector,
  }));

export const translateEdgesForward = (
  edges: Edge[],
  selected: Set<string>,
): rf.Edge[] =>
  edges.map((edge) => ({
    id: edge.key,
    source: edge.source.node,
    target: edge.target.node,
    sourceHandle: edge.source.param,
    targetHandle: edge.target.param,
    selected: selected.has(edge.key),
    selectable: edge.selectable,
    markerEnd: MARKER_END,
  }));

/** sameNode returns true when two React Flow nodes draw the same. It reads each field
 * that translateNodesForward sets, and the measured size. */
export const sameNode = (a: rf.Node, b: rf.Node): boolean =>
  a.id === b.id &&
  a.type === b.type &&
  a.zIndex === b.zIndex &&
  a.position.x === b.position.x &&
  a.position.y === b.position.y &&
  a.selected === b.selected &&
  a.draggable === b.draggable &&
  a.selectable === b.selectable &&
  a.data === b.data &&
  a.dragHandle === b.dragHandle &&
  a.measured?.width === b.measured?.width &&
  a.measured?.height === b.measured?.height;

/** sameEdge returns true when two React Flow edges draw the same. It reads each field
 * that translateEdgesForward sets. */
export const sameEdge = (a: rf.Edge, b: rf.Edge): boolean =>
  a.id === b.id &&
  a.source === b.source &&
  a.target === b.target &&
  a.sourceHandle === b.sourceHandle &&
  a.targetHandle === b.targetHandle &&
  a.selected === b.selected &&
  a.selectable === b.selectable &&
  a.markerEnd === b.markerEnd;

export const translateNodesBackward = (nodes: rf.Node[]): Node[] =>
  nodes.map(({ id: key, measured, ...rest }) => ({ ...rest, key }));

export const translateViewportForward = (viewport: Viewport): rf.Viewport => ({
  ...viewport.position,
  zoom: viewport.zoom,
});

export const translateViewportBackward = (viewport: rf.Viewport): Viewport => ({
  position: xy.construct(viewport),
  zoom: viewport.zoom,
});

export const nodeConverter = (
  nodes: Node[],
  f: (nodes: rf.Node[]) => rf.Node[],
): Node[] => translateNodesBackward(f(translateNodesForward(nodes, new Set())));

export type NodeChange =
  | { type: "position"; key: string; position: xy.XY; dragging: boolean }
  | { type: "remove"; key: string }
  | { type: "select"; key: string; selected: boolean };

export const translateNodeChangeForward = (
  change: rf.NodeChange,
): NodeChange | null => {
  switch (change.type) {
    case "position":
      if (change.position == null) return null;
      return {
        type: "position",
        key: change.id,
        position: xy.construct(change.position),
        dragging: change.dragging ?? false,
      };
    case "remove":
      return { type: "remove", key: change.id };
    case "select":
      return { type: "select", key: change.id, selected: change.selected };
    default:
      return null;
  }
};

export type EdgeChange =
  | { type: "add"; edge: Edge }
  | { type: "remove"; key: string }
  | { type: "reconnect"; key: string; source: Handle; target: Handle }
  | { type: "select"; key: string; selected: boolean };

export const translateEdgeChangeForward = (
  change: rf.EdgeChange,
): EdgeChange | null => {
  switch (change.type) {
    case "add": {
      const item = change.item;
      return {
        type: "add",
        edge: {
          key: item.id,
          source: { node: item.source, param: item.sourceHandle ?? "" },
          target: { node: item.target, param: item.targetHandle ?? "" },
        },
      };
    }
    case "remove":
      return { type: "remove", key: change.id };
    case "select":
      return { type: "select", key: change.id, selected: change.selected };
    default:
      return null;
  }
};

/** The part of each side of the canvas, in pixels, that a panel over it covers. */
export type Inset = Partial<Record<location.Outer, number>>;

export interface FitViewOptions extends rf.FitViewOptions {
  /**
   * A fit frames the nodes in the part of the canvas that the inset leaves. Along an
   * axis that the inset covers, the fit uses the whole canvas.
   */
  inset?: Inset;
}

export interface EdgeEndpoint {
  position: xy.XY;
  orientation: location.Outer;
}

export interface EdgeProps {
  edgeKey: string;
  source: EdgeEndpoint;
  target: EdgeEndpoint;
  sourceNode: string;
  targetNode: string;
  selected: boolean;
}

export interface ConnectionLineProps {
  source: EdgeEndpoint;
  target: EdgeEndpoint;
  sourceBox: box.Box;
  targetBox: box.Box;
  status: "valid" | "invalid" | null;
  style: React.CSSProperties;
}

export const createEndpoint = (
  x: number,
  y: number,
  orientation: location.Outer,
): EdgeEndpoint => ({ position: { x, y }, orientation });

export const createEdgeFromConnection = (connection: rf.Connection): Edge => ({
  key: id.create(),
  source: { node: connection.source, param: connection.sourceHandle ?? "" },
  target: { node: connection.target, param: connection.targetHandle ?? "" },
});

// createReconnect builds a reconnect change repointing the edge with the given key
// onto the new connection's endpoints, preserving the edge's identity.
export const createReconnect = (
  key: string,
  connection: rf.Connection,
): EdgeChange => ({
  type: "reconnect",
  key,
  source: { node: connection.source, param: connection.sourceHandle ?? "" },
  target: { node: connection.target, param: connection.targetHandle ?? "" },
});
