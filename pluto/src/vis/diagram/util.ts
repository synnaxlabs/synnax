// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, dimensions, location, scale, xy } from "@synnaxlabs/x";
import type {
  InternalNode,
  NodeChange as RFNodeChange,
  ReactFlowInstance,
  ViewportStore,
} from "@xyflow/react";

import type { diagram } from "@/vis/diagram/aether";
import type { snap } from "@/vis/diagram/snap";

export const selectNode = (key: string): HTMLDivElement => {
  const el = document.querySelector(`[data-id="${key}"]`);
  if (el == null) throw new Error(`[diagram] - cannot find node with key: ${key}`);
  return el as HTMLDivElement;
};

const NODE_CONTENT_SELECTOR = ".react-flow__node, .react-flow__node *";
const SELECTED_CONTENT_SELECTOR =
  ".react-flow__node.selected, .react-flow__node.selected *, .react-flow__edge.selected path";

/// @returns the screen bounds of every node under root and everything rendered inside
/// it, or null when no node is rendered. React Flow only measures a node's own box,
/// which misses content positioned outside it (a label). With selected, the bounds
/// span only the selected nodes and edges.
export const selectNodesScreenBounds = (
  root: HTMLElement,
  selected: boolean = false,
): box.Box | null => {
  const selector = selected ? SELECTED_CONTENT_SELECTOR : NODE_CONTENT_SELECTOR;
  const rects = Array.from(root.querySelectorAll(selector), (el) =>
    el.getBoundingClientRect(),
  ).filter((r) => r.width !== 0 && r.height !== 0);
  return rects.length === 0 ? null : box.bound(rects);
};

/// @returns the viewport zoom held in React Flow's store.
export const selectZoom = ({ transform }: ViewportStore): number => transform[2];

/// @returns the box, in flow coordinates, occupied by the given react-flow internal
/// node. Returns box.ZERO when the node is null or has not been measured yet, which is
/// the case for the connection target while the user is dragging over empty space.
export const internalNodeBox = (node: InternalNode | null): box.Box => {
  if (node == null) return box.ZERO;
  const { width, height } = node.measured;
  if (width == null || height == null) return box.ZERO;
  return box.construct(node.internals.positionAbsolute, { width, height });
};

/**
 * nodeAt returns the key of the topmost node that holds a point in flow coordinates,
 * among the nodes that keep accepts, or null when none does. A node holds a point
 * within its measured box.
 */
export const nodeAt = (
  nodes: Iterable<InternalNode>,
  point: xy.XY,
  keep: (key: string) => boolean,
): string | null => {
  let top: InternalNode | null = null;
  for (const node of nodes) {
    if (!keep(node.id)) continue;
    const b = internalNodeBox(node);
    if (box.areaIsZero(b) || !box.contains(b, point)) continue;
    if (top == null || node.internals.z >= top.internals.z) top = node;
  }
  return top?.id ?? null;
};

interface HandleGeometry {
  id?: string | null;
  position: string;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface NodeGeometry {
  positionAbsolute: xy.XY;
  handleBounds?: {
    source?: HandleGeometry[] | null;
    target?: HandleGeometry[] | null;
  } | null;
}

/// @brief the connection point and side of a node's handle, matching React Flow's
/// getHandlePosition (the point sits on the handle's edge for its side, not its
/// center). Returns null when the named handle is absent; an empty handleKey uses the
/// first handle.
export const resolveEndpoint = (
  { positionAbsolute, handleBounds }: NodeGeometry,
  handleKey: string,
): diagram.EdgeEndpoint | null => {
  const handles = [...(handleBounds?.source ?? []), ...(handleBounds?.target ?? [])];
  const handle = handleKey ? handles.find((h) => h.id === handleKey) : handles[0];
  if (handle == null) return null;
  const { x, y, width: w, height: h, position: orientation } = handle;
  if (!location.isOuter(orientation)) return null;
  const origin = xy.translate(positionAbsolute, { x, y });
  switch (orientation) {
    case "top":
      return { position: xy.translateX(origin, w / 2), orientation };
    case "right":
      return { position: xy.translate(origin, { x: w, y: h / 2 }), orientation };
    case "bottom":
      return { position: xy.translate(origin, { x: w / 2, y: h }), orientation };
    default:
      return { position: xy.translateY(origin, h / 2), orientation };
  }
};

/** @returns the handles of a node as a snap reads them, from its top left corner. */
export const snapHandlesOf = ({
  handleBounds,
}: Pick<NodeGeometry, "handleBounds">): snap.Handle[] => {
  if (handleBounds == null) return [];
  const geometry = { positionAbsolute: xy.ZERO, handleBounds };
  const all = [...(handleBounds.source ?? []), ...(handleBounds.target ?? [])];
  return all.flatMap(({ id }) => {
    if (id == null) return [];
    const end = resolveEndpoint(geometry, id);
    if (end == null) return [];
    return [{ id, offset: end.position, side: end.orientation }];
  });
};

export const selectNodeBox = (flow: ReactFlowInstance, key: string): box.Box => {
  const n = selectNode(key);
  const flowN = flow.getNodes().find((n) => n.id === key);
  if (flowN == null) throw new Error(`[diagram] - cannot find node with key: ${key}`);
  return box.construct(
    flowN.position,
    dimensions.scale(box.dims(box.construct(n)), 1 / flow.getZoom()),
  );
};

export const selectNodeLayout = (key: string, flow: ReactFlowInstance): NodeLayout =>
  NodeLayout.fromFlow(key, flow);

export class HandleLayout {
  node_: NodeLayout | null = null;
  position: xy.XY;
  orientation: location.Outer;

  constructor(position: xy.XY, orientation: location.Outer) {
    this.position = position;
    this.orientation = orientation;
  }

  set node(node: NodeLayout) {
    this.node_ = node;
  }

  get node(): NodeLayout {
    if (this.node_ == null) throw new Error(`[schematic] - handle has no node`);
    return this.node_;
  }

  get absolutePosition(): xy.XY {
    return xy.translate(box.topLeft(this.node.box), this.position);
  }
}

export class NodeLayout {
  key: string;
  box: box.Box;
  handles: HandleLayout[];

  constructor(key: string, box: box.Box, handles: HandleLayout[]) {
    this.key = key;
    this.box = box;
    this.handles = handles;
    handles.forEach((h) => (h.node = this));
  }

  /** @returns a copy whose box and handles change apart from this layout's. */
  clone(): NodeLayout {
    const handles = this.handles.map(
      (h) => new HandleLayout(h.position, h.orientation),
    );
    return new NodeLayout(this.key, this.box, handles);
  }

  static fromFlow(key: string, flow: ReactFlowInstance): NodeLayout {
    const nodeBox = selectNodeBox(flow, key);
    const nodeEl = selectNode(key);
    const handleEls = nodeEl.getElementsByClassName("react-flow__handle");
    const nodeElBox = box.construct(nodeEl);
    const handles = Array.from(handleEls).map((el) => {
      const pos = box.center(box.construct(el));
      const dist = xy.sub(pos, box.topLeft(nodeElBox));
      const orientation = el.className.match(/react-flow__handle-(\w+)/)?.[1];
      if (orientation == null || !location.isOuter(orientation))
        throw new Error(`[schematic] - cannot find handle orientation`);
      return new HandleLayout(dist, orientation);
    });
    return new NodeLayout(key, nodeBox, handles);
  }
}

export const calculateCursorPosition = (
  region: box.Box,
  cursor: xy.Crude,
  viewport: diagram.Viewport,
): xy.XY => {
  const zoomXY = xy.construct(viewport.zoom);
  const s = scale.XY.translate(xy.scale(box.topLeft(region), -1))
    .translate(xy.scale(viewport.position, -1))
    .magnify(xy.reciprocal(zoomXY));
  return s.pos(xy.construct(cursor));
};

export interface PartitionedNodeChanges {
  /// @brief changes that should be forwarded to the diagram's onNodesChange handler.
  passthrough: RFNodeChange[];
  /// @brief finalized measured dimensions keyed by node id. Excludes in-progress
  /// resizes and zero-area measurements, which react-flow emits before a node has
  /// actually been laid out.
  sizes: [string, dimensions.Dimensions][];
  /// @brief ids of removed nodes, whose stale measurements should be discarded.
  removed: string[];
}

/// @brief splits raw react-flow node changes into measured dimensions, removals, and
/// the changes that should be passed through to the diagram. Dimension changes that are
/// still resizing or report a zero width or height are dropped, since react-flow emits
/// those before a node has settled into its final layout.
export const partitionNodeChanges = (
  changes: Iterable<RFNodeChange>,
): PartitionedNodeChanges => {
  const passthrough: RFNodeChange[] = [];
  const sizes: [string, dimensions.Dimensions][] = [];
  const removed: string[] = [];
  for (const change of changes) {
    if (change.type === "dimensions") {
      const d = change.dimensions;
      if (d == null || d.width === 0 || d.height === 0 || change.resizing) continue;
      sizes.push([change.id, { width: d.width, height: d.height }]);
      continue;
    }
    if (change.type === "remove") removed.push(change.id);
    passthrough.push(change);
  }
  return { passthrough, sizes, removed };
};
